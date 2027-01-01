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


def test_new_schema_uses_only_personal_accounts(isolated):
    db.init_db()
    inspector = inspect(isolated)
    tables = set(inspector.get_table_names())
    assert {'users', 'teams', 'team_members', 'team_invites', 'account_sessions', 'login_sessions'} <= tables
    assert not tables.intersection({'access_gate', 'access_sessions'})
    assert {'passphrase_hash', 'legacy_access'}.isdisjoint(c['name'] for c in inspector.get_columns('teams'))
    assert {'review_as_id', 'review_as_team_id'}.isdisjoint(c['name'] for c in inspector.get_columns('users'))


def test_startup_leaves_existing_teams_and_unrelated_old_sessions_untouched(isolated):
    expiry = int(time.time()) + 3600
    with isolated.begin() as conn:
        conn.exec_driver_sql(
            'CREATE TABLE teams (id VARCHAR(32) PRIMARY KEY, slug VARCHAR(64) UNIQUE, '
            'name VARCHAR(100), passphrase_hash TEXT NOT NULL, legacy_access BOOLEAN NOT NULL, created_at VARCHAR(40))')
        conn.exec_driver_sql("INSERT INTO teams VALUES ('default','default','旧团队','previous',TRUE,'2025')")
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
    db.init_db()
    with db.Session() as session:
        assert session.get(db.Team, 'default').name == '旧团队'
        assert session.get(db.User, 'old').name == '同名'
        login = session.get(db.LoginSession, 'admin-token')
        assert (login.user_id, login.csrf, login.expires) == ('manager', 'old-csrf', expiry)
        assert login.team_id is None and login.access_id is None
        # Obsolete credentials remain inert. Routine startup does not reset the database.
        assert session.execute(text('SELECT user_id, csrf, expires FROM access_sessions')).one() == (
            'old', 'original', expiry)
        assert session.scalar(select(db.TeamMember.id)) is None
        assert session.scalar(select(db.AccountSession.id)) is None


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
                db._archive_orphan_grants(session)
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


def test_authorship_and_reviews_do_not_grant_membership(isolated):
    db.init_db()
    with db.Session.begin() as session:
        session.add(db.Team(id='second', slug='second'))
        for ident in ('author', 'reviewer', 'voter', 'blocked', 'stranger'):
            session.add(db.User(id=ident, name='同名', username=ident, password='hash'))
        session.flush()
        session.add(db.TeamMember(team_id='default', user_id='blocked', active=False, joined_at='2025'))
        session.add(db.Entry(id='entry', team_id='second', path='common/海.md', assignee_id='stranger'))
        session.flush()
        session.add(db.Revision(id='revision', team_id='second', entry_id='entry', number=1, path='common/海.md',
                                content='正文', digest='data', title='海', category='common', author_id='author'))
        session.flush()
        session.add_all([
            db.Batch(team_id='default', author_id='blocked', name='旧投稿'),
            db.Review(revision_id='revision', author_id='reviewer', verdict='reply', body='旧审核'),
            db.QuickVote(revision_id='revision', author_id='voter', part='line', choice='ok'),
            db.Notice(team_id='default', user_id='stranger', text='通知'),
            db.Audit(team_id='default', actor_id='stranger', action='legacy'),
        ])
    db.init_db()
    with db.Session() as session:
        blocked = session.scalars(select(db.TeamMember)).one()
        assert (blocked.team_id, blocked.user_id, blocked.joined_at, blocked.active) == (
            'default', 'blocked', '2025', False)
        assert set(session.execute(db.team_author_ids())) == {
            ('default', 'blocked'), ('second', 'author'), ('second', 'reviewer'), ('second', 'voter')}
        assert session.get(db.Revision, 'revision').author_id == 'author'
        assert session.scalars(select(db.Review.author_id)).one() == 'reviewer'
        assert session.scalars(select(db.QuickVote.author_id)).one() == 'voter'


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
