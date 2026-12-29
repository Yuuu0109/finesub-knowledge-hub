"""Multi-team isolation, super-admin / team-admin authorization, and legacy schema migration."""
from fastapi.testclient import TestClient
from sqlalchemy import create_engine, select, text

from app.db import DEFAULT_TEAM_ID, Session, Team, TeamAdmin, User, init_db
from app.main import app
from app.security import hash_password
from test_workflow import PASSPHRASE, PASSWORD, approve, client, document, isolated_database, latest, publish, upload

TEAM_B_PASS = 'Team-B-passphrase-2026'


def promote_super_admin(username='admin'):
    with Session.begin() as db:
        user = db.scalar(select(User).where(User.username == username))
        user.is_super_admin = True
        return user.id


def enter_team(slug, passphrase, admin_user=None, admin_password=PASSWORD):
    c = TestClient(app)
    res = c.post('/api/auth/enter', json={'team': slug, 'passphrase': passphrase})
    assert res.status_code == 200, res.text
    c.headers['X-CSRF-Token'] = res.json()['csrf']
    if admin_user:
        login = c.post('/api/auth/login', json={'username': admin_user, 'password': admin_password})
        assert login.status_code == 200, login.text
        c.headers['X-CSRF-Token'] = login.json()['csrf']
    return c


def test_single_team_default_and_super_admin_creates_isolated_team():
    anonymous = TestClient(app)
    boot = anonymous.get('/api/bootstrap').json()
    assert boot['multi_team'] is False
    assert len(boot['teams']) == 1 and boot['teams'][0]['slug'] == DEFAULT_TEAM_ID

    # Legacy non-super admin cannot create new teams.
    legacy_admin = client()
    denied = legacy_admin.post('/api/teams', json={
        'slug': 'team-b', 'name': 'B 组知识库', 'profile': 'legacy-preserve', 'passphrase': TEAM_B_PASS})
    assert denied.status_code == 403

    # Promote to super admin and create team-b with dedicated team admin.
    promote_super_admin('admin')
    res_user = legacy_admin.post('/api/users', json={
        'username': 'admin_b', 'name': 'B 组管理员', 'password': PASSWORD, 'role': 'admin'})
    assert res_user.status_code == 200
    admin_b_id = res_user.json()['id']

    created = legacy_admin.post('/api/teams', json={
        'slug': 'team-b', 'name': 'B 组知识库', 'profile': 'legacy-preserve',
        'passphrase': TEAM_B_PASS, 'admin_ids': [admin_b_id]})
    assert created.status_code == 200, created.text
    team_b = created.json()
    assert team_b['slug'] == 'team-b'

    # Restrict admin_b to team-b only.
    with Session.begin() as db:
        default_grants = db.scalars(select(TeamAdmin).where(
            TeamAdmin.team_id == DEFAULT_TEAM_ID, TeamAdmin.user_id == admin_b_id)).all()
        for g in default_grants:
            db.delete(g)

    boot2 = anonymous.get('/api/bootstrap').json()
    assert boot2['multi_team'] is True
    assert {t['slug'] for t in boot2['teams']} == {DEFAULT_TEAM_ID, 'team-b'}

    # Wrong team passphrase is rejected.
    wrong = anonymous.post('/api/auth/enter', json={'team': 'team-b', 'passphrase': PASSPHRASE})
    assert wrong.status_code == 401

    # admin_b cannot login as admin in default team, but succeeds in team-b.
    m_default = enter_team(DEFAULT_TEAM_ID, PASSPHRASE)
    assert m_default.post('/api/auth/login', json={'username': 'admin_b', 'password': PASSWORD}).status_code == 403

    admin_b = enter_team('team-b', TEAM_B_PASS, admin_user='admin_b')
    assert admin_b.get('/api/auth/me').json()['team']['slug'] == 'team-b'

    # Carrying admin_b's review_session cookie into default team must NOT elevate default team access.
    m_default.cookies.set('review_session', admin_b.cookies.get('review_session'))
    assert m_default.get('/api/auth/me').json()['user']['role'] == 'member'
    assert m_default.get('/api/audit').status_code == 403


def test_same_path_entries_releases_and_passphrase_rotation_are_strictly_isolated():
    promote_super_admin('admin')
    admin_a = client()
    team_b = admin_a.post('/api/teams', json={
        'slug': 'team-b', 'name': 'B 组知识库', 'profile': 'legacy-preserve',
        'passphrase': TEAM_B_PASS}).json()
    admin_b = enter_team('team-b', TEAM_B_PASS, admin_user='admin')

    # Both teams can upload the exact same path without colliding.
    batch_a = upload(admin_a, {'common/共享名.md': document('共享名', extra='- 来源：A组专属\n')})
    batch_b = upload(admin_b, {'common/共享名.md': document('共享名', extra='- 来源：B组专属\n')})
    entry_a = latest(admin_a)
    entry_b = latest(admin_b)
    assert entry_a['entry_id'] != entry_b['entry_id']

    # Cross-team object access fails closed with 404.
    assert admin_b.get(f'/api/entries/{entry_a["entry_id"]}').status_code == 404
    assert admin_a.get(f'/api/entries/{entry_b["entry_id"]}').status_code == 404
    assert admin_b.get(f'/api/imports/{batch_a["id"]}').status_code == 404

    # Releases stay completely isolated.
    approve(admin_a, entry_a)
    rel_a = publish(admin_a, [entry_a])
    assert len(admin_a.get('/api/releases').json()) == 1
    assert len(admin_b.get('/api/releases').json()) == 0
    assert admin_b.get(f'/api/releases/{rel_a}/download').status_code == 404

    # Rotating team-b passphrase invalidates team-b sessions only, leaving default team intact.
    member_b = enter_team('team-b', TEAM_B_PASS)
    member_a = enter_team(DEFAULT_TEAM_ID, PASSPHRASE)
    assert member_a.get(f'/api/releases/{rel_a}/download').status_code == 200
    assert member_b.get(f'/api/releases/{rel_a}/download').status_code == 404
    assert member_b.get(f'/api/releases/{rel_a}/download?archive=true').status_code == 403
    assert admin_a.post(f'/api/teams/{team_b["id"]}/passphrase', json={'passphrase': TEAM_B_PASS + '-v2'}).status_code == 200
    assert member_b.get('/api/entries').status_code == 401
    assert member_a.get('/api/entries').status_code == 200


def test_legacy_sqlite_entries_unique_path_migration(tmp_path, monkeypatch):
    """Existing single-team SQLite databases with UNIQUE(path) migrate cleanly to UNIQUE(team_id, path)."""
    import app.db as db_mod

    db_file = tmp_path / 'legacy.db'
    legacy_engine = create_engine(f'sqlite:///{db_file}', connect_args={'check_same_thread': False})
    with legacy_engine.begin() as conn:
        conn.execute(text(
            'CREATE TABLE users (id VARCHAR(32) PRIMARY KEY, username VARCHAR(80) UNIQUE, name VARCHAR(80), '
            'password TEXT, role VARCHAR(16), active BOOLEAN, created_at VARCHAR(40))'))
        conn.execute(text(
            'CREATE TABLE entries (id VARCHAR(32) PRIMARY KEY, path VARCHAR(500) UNIQUE, '
            'current_revision VARCHAR(32), published_revision VARCHAR(32), assignee_id VARCHAR(32), '
            'created_at VARCHAR(40) NOT NULL)'))
        conn.execute(text(
            "INSERT INTO entries (id, path, created_at) VALUES ('e1', 'common/测试.md', '2026-01-01T00:00:00Z')"))

    monkeypatch.setattr(db_mod, 'engine', legacy_engine)
    monkeypatch.setattr(db_mod, 'Session', db_mod.sessionmaker(legacy_engine, expire_on_commit=False))
    init_db()

    with legacy_engine.begin() as conn:
        conn.execute(text(
            "INSERT INTO entries (id, team_id, path, created_at) VALUES ('e2', 'team-b', 'common/测试.md', '2026-01-01T00:00:00Z')"))
        rows = conn.execute(text("SELECT id, team_id, path FROM entries ORDER BY id")).all()
        assert rows == [('e1', 'default', 'common/测试.md'), ('e2', 'team-b', 'common/测试.md')]
    legacy_engine.dispose()


def test_legacy_postgresql_entries_unique_migration_uses_fresh_transaction(tmp_path, monkeypatch):
    """Non-SQLite migration must not call connection.begin() on an inspect()-autobegun connection."""
    import app.db as db_mod
    from sqlalchemy.dialects import postgresql

    db_file = tmp_path / 'pg_sim.db'
    sim_engine = create_engine(f'sqlite:///{db_file}', connect_args={'check_same_thread': False})
    with sim_engine.begin() as conn:
        conn.execute(text(
            'CREATE TABLE entries (id VARCHAR(32) PRIMARY KEY, team_id VARCHAR(32) NOT NULL, '
            'path VARCHAR(500) NOT NULL)'))

    pg_dialect = postgresql.dialect()
    executed_ddls: list[str] = []

    class FakeInspector:
        def get_table_names(self):
            return ['entries']

        def get_unique_constraints(self, table_name):
            assert table_name == 'entries'
            return [{'name': 'entries_path_key', 'column_names': ['path']}]

        def get_indexes(self, table_name):
            assert table_name == 'entries'
            return [{'name': 'ix_entries_path', 'unique': True, 'column_names': ['path']}]

    class EngineProxy:
        dialect = pg_dialect

        def connect(self):
            return sim_engine.connect()

        def begin(self):
            return sim_engine.begin()

    def fake_inspect(connection):
        # Trigger real SQLAlchemy 2.0 autobegin on the inspect connection, matching PostgreSQL behavior.
        connection.execute(text('SELECT 1')).scalar()
        return FakeInspector()

    def record_ddl(connection, ddl, label):
        assert connection.in_transaction()
        executed_ddls.append(ddl)
        return True

    monkeypatch.setattr(db_mod, 'engine', EngineProxy())
    monkeypatch.setattr(db_mod, 'inspect', fake_inspect)
    monkeypatch.setattr(db_mod, '_migrate_tolerantly', record_ddl)

    db_mod._migrate_entries_unique_constraint()

    assert executed_ddls == [
        'ALTER TABLE entries DROP CONSTRAINT IF EXISTS entries_path_key',
        'DROP INDEX IF EXISTS ix_entries_path',
        'CREATE UNIQUE INDEX IF NOT EXISTS uq_entries_team_path ON entries (team_id, path)',
    ]
    sim_engine.dispose()
