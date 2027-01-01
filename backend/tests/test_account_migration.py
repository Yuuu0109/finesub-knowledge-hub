"""Upgrade old account data using a disposable SQLite database or PostgreSQL schema."""
from concurrent.futures import ThreadPoolExecutor
import os
from threading import Barrier
import time

import pytest
from sqlalchemy import create_engine, event, inspect, select, text
from sqlalchemy.exc import IntegrityError
from sqlalchemy.orm import sessionmaker
from sqlalchemy.schema import CreateSchema, DropSchema

from app import db


@pytest.fixture
def isolated(tmp_path, monkeypatch):
    url = os.environ.get('TEST_DATABASE_URL', '')
    admin = None
    if url.startswith('postgresql'):
        assert url.rsplit('/', 1)[-1].endswith('_test')
        schema = 'account_' + db.uid()
        admin = create_engine(url)
        with admin.begin() as connection:
            connection.execute(CreateSchema(schema))
        engine = create_engine(url, connect_args={'options': '-csearch_path=' + schema})
    else:
        engine = create_engine(f'sqlite:///{tmp_path / "accounts.db"}')

        @event.listens_for(engine, 'connect')
        def foreign_keys(conn, _):
            conn.execute('PRAGMA foreign_keys=ON')

    monkeypatch.setattr(db, 'engine', engine)
    monkeypatch.setattr(db, 'Session', sessionmaker(engine, expire_on_commit=False))
    try:
        yield engine
    finally:
        engine.dispose()
        if admin is not None:
            with admin.begin() as connection:
                connection.execute(DropSchema(schema, cascade=True))
            admin.dispose()


def test_old_columns_and_live_session_survive_repeated_upgrade(isolated):
    expiry = int(time.time()) + 3600
    with isolated.begin() as conn:
        conn.exec_driver_sql(
            'CREATE TABLE teams (id VARCHAR(32) PRIMARY KEY, slug VARCHAR(64) UNIQUE, '
            'name VARCHAR(100), passphrase_hash TEXT, created_at VARCHAR(40))')
        conn.exec_driver_sql("INSERT INTO teams VALUES ('default','default','旧团队','previous','2025')")
        conn.exec_driver_sql(
            'CREATE TABLE users (id VARCHAR(32) PRIMARY KEY, username VARCHAR(80) UNIQUE, '
            'name VARCHAR(80), password TEXT, role VARCHAR(16), active BOOLEAN, created_at VARCHAR(40))')
        conn.exec_driver_sql("INSERT INTO users VALUES ('old','visitor','同名','','member',TRUE,'2025')")
        conn.exec_driver_sql("INSERT INTO users VALUES ('manager','manager','管理员','hash','admin',TRUE,'2025')")
        conn.exec_driver_sql(
            'CREATE TABLE login_sessions (id VARCHAR(64) PRIMARY KEY, user_id VARCHAR(32) REFERENCES users(id), '
            'csrf VARCHAR(64), expires INTEGER)')
        conn.execute(text("INSERT INTO login_sessions VALUES ('admin-token','manager','old-csrf',:expiry)"),
                     {'expiry': expiry})
        conn.exec_driver_sql(
            'CREATE TABLE access_sessions (id VARCHAR(64) PRIMARY KEY, user_id VARCHAR(32) REFERENCES users(id), '
            'csrf VARCHAR(64), expires INTEGER)')
        conn.execute(text("INSERT INTO access_sessions VALUES ('visitor-token','old','original',:expiry)"),
                     {'expiry': expiry})
    db.init_db()
    with db.Session() as session:
        member = session.scalars(select(db.TeamMember)).one()
        assert (member.team_id, member.user_id, member.active) == ('default', 'old', True)
        expected = member.id, member.joined_at
    db.init_db()
    with db.Session() as session:
        saved = session.scalars(select(db.TeamMember)).one()
        assert (saved.id, saved.joined_at) == expected
        old = session.get(db.AccessSession, 'visitor-token')
        assert (old.csrf, old.expires, old.team_id, old.user_id) == ('original', expiry, 'default', 'old')
        login = session.get(db.LoginSession, 'admin-token')
        assert (login.user_id, login.csrf, login.expires) == ('manager', 'old-csrf', expiry)
        assert login.team_id is None and login.access_id is None
        team = session.get(db.Team, 'default')
        assert team.legacy_access and team.passphrase_hash == 'previous' and team.name == '旧团队'
        assert session.get(db.User, 'old').review_as_id is None
        assert session.scalar(select(db.AccountSession.id)) is None
    assert {'team_members', 'team_invites', 'account_sessions'} <= set(inspect(isolated).get_table_names())


def test_concurrent_migrations_archive_each_dormant_grant_once(isolated):
    db.init_db()
    ids = [f'former-{i}' for i in range(120)]
    with isolated.begin() as conn:
        users = [dict(id=u, username=u, name=u, password='hash', role='member') for u in [*ids, 'appointed']]
        users.append(dict(id='manager', username='manager', name='管理员', password='hash', role='admin'))
        conn.execute(db.User.__table__.insert(), users)
        conn.execute(db.TeamAdmin.__table__.insert(), [
            dict(id=u + '-grant', user_id=u, team_id='default') for u in [*ids, 'manager', 'appointed']])
        conn.execute(db.TeamMember.__table__.insert(), dict(user_id='appointed', team_id='default'))

    ready = Barrier(2)

    def migrate():
        with db.Session() as session:
            # Check out separate connections before racing the actual startup
            # migration. SQLite serializes here, PostgreSQL locks grant rows.
            session.connection()
            ready.wait(timeout=30)
            with db._schema_lock():
                db._backfill_legacy_members(session)
                session.commit()

    with ThreadPoolExecutor(max_workers=2) as pool:
        workers = [pool.submit(migrate) for _ in range(2)]
        for worker in workers:
            worker.result(timeout=60)
    db.init_db()
    with db.Session() as session:
        assert set(session.scalars(select(db.TeamAdmin.user_id))) == {'manager', 'appointed'}
        assert list(session.scalars(select(db.TeamMember.user_id))) == ['appointed']
        records = session.scalars(select(db.Audit).where(db.Audit.action == 'team.legacy_grant.archive')).all()
        assert len(records) == len(ids)
        assert {(r.team_id, r.target_id, r.detail['grant_id']) for r in records} == {
            ('default', u, u + '-grant') for u in ids}


def test_only_valid_sessions_enable_legacy_membership(isolated):
    db.init_db()
    expiry = int(time.time()) + 3600
    with db.Session.begin() as session:
        session.add_all([db.Team(id='second', slug='second', legacy_access=False),
                         db.Team(id='closed', slug='closed', active=False)])
        for ident in ('live', 'inactive', 'expired', 'blocked', 'author', 'reviewer', 'voter', 'other',
                      'password', 'admin', 'stranger', 'old'):
            session.add(db.User(id=ident, name='同名', username=ident, active=ident != 'inactive',
                                password='hash' if ident in ('password', 'admin') else '',
                                role='admin' if ident == 'admin' else 'member',
                                review_as_id='stranger' if ident == 'live' else None))
        session.flush()
        session.add(db.TeamAdmin(team_id='default', user_id='admin'))
        session.add(db.TeamMember(team_id='default', user_id='blocked', active=False, joined_at='2025'))
        for team, ident in [('default', 'live'), ('default', 'live'), ('default', 'inactive'), ('default', 'blocked'),
                            ('default', 'password'), ('default', 'admin'), ('default', 'expired'), ('second', 'other'),
                            ('closed', 'live'), ('absent', 'live')]:
            session.add(db.AccessSession(id=db.uid(), user_id=ident, team_id=team, csrf='token',
                                         expires=0 if ident == 'expired' else expiry))
        session.add(db.Entry(id='entry', team_id='second', path='common/海.md', assignee_id='stranger'))
        session.flush()
        session.add(db.Revision(id='revision', team_id='second', entry_id='entry', number=1, path='common/海.md',
                                content='正文', digest='data', title='海', category='common', author_id='author'))
        session.flush()
        session.add_all([
            db.Batch(team_id='default', author_id='live', name='旧投稿'),
            db.Batch(team_id='second', author_id='live', name='无有效会话'),
            db.Batch(team_id='second', author_id='password', name='只有历史记录的账号'),
            db.Batch(team_id='default', author_id='old', name='只有历史记录的口令身份'),
            db.Review(revision_id='revision', author_id='reviewer', verdict='reply', body='旧审核'),
            db.QuickVote(revision_id='revision', author_id='voter', part='alias', choice='keep'),
            db.Notice(team_id='default', user_id='stranger', text='通知'),
            db.Audit(team_id='default', actor_id='stranger', action='legacy'),
        ])
    db.init_db()
    with db.Session.begin() as session:
        members = {(m.team_id, m.user_id): m for m in session.scalars(select(db.TeamMember))}
        assert {key: m.active for key, m in members.items()} == {
            ('default', 'live'): True, ('default', 'blocked'): False, ('default', 'old'): False,
            ('second', 'other'): True, ('second', 'live'): False, ('second', 'author'): False,
            ('second', 'reviewer'): False, ('second', 'voter'): False}
        assert members['default', 'blocked'].joined_at == '2025'
        assert session.get(db.User, 'live').review_as_id == 'stranger'
        assert session.get(db.Revision, 'revision').author_id == 'author'
        assert session.scalars(select(db.Review.author_id)).one() == 'reviewer'
        assert session.scalars(select(db.TeamAdmin.user_id)).one() == 'admin'
        before = {k: (m.id, m.joined_at) for k, m in members.items()}
        members['default', 'live'].active = False
    db.init_db()
    with db.Session() as session:
        after = {(m.team_id, m.user_id): m for m in session.scalars(select(db.TeamMember))}
        assert before == {k: (m.id, m.joined_at) for k, m in after.items()}
        assert not after['default', 'live'].active
        assert not session.get(db.Team, 'second').legacy_access


def test_invite_membership_and_login_constraints(isolated):
    db.init_db()
    with db.Session.begin() as session:
        session.add(db.User(id='account', username='account', name='成员', password='hash'))
        session.flush()
        session.add(db.AccountSession(id='a' * 64, user_id='account', csrf='token', expires=4_000_000_000))
        invite = db.TeamInvite(team_id='default', code_hash='b' * 64, hint='4321',
                               created_by='account', expires_at=4_000_000_000)
        session.add(invite)
        session.flush()
        session.add(db.TeamMember(team_id='default', user_id='account', invite_id=invite.id))
    db.init_db()
    with db.Session() as session:
        saved = session.get(db.TeamInvite, invite.id)
        assert saved.hint == '4321' and saved.expires_at == 4_000_000_000
        assert saved.uses == 0 and saved.max_uses is None and saved.revoked_at is None
        assert session.get(db.AccountSession, 'a' * 64).team_id is None
        assert session.scalars(select(db.TeamMember.invite_id)).one() == invite.id
    for invalid in [db.TeamMember(team_id='default', user_id='account'),
                    db.TeamInvite(team_id='default', code_hash='b' * 64, hint='4321', created_by='account'),
                    db.AccountSession(id='c' * 64, user_id='account', team_id='absent', csrf='token', expires=1)]:
        with pytest.raises(IntegrityError), db.Session.begin() as session:
            session.add(invalid)
    if isolated.dialect.name == 'sqlite':
        with isolated.connect() as conn:
            assert not conn.exec_driver_sql('PRAGMA foreign_key_check').fetchall()
