"""Multi-team isolation, super-admin / team-admin authorization, and legacy schema migration."""
from fastapi.testclient import TestClient
from sqlalchemy import create_engine, select, text

from app.db import DEFAULT_TEAM_ID, Release, Session, Team, TeamAdmin, User, init_db
from app.main import app
from app.security import can_manage_team, hash_password
from app.services import admins
from test_workflow import PASSWORD, approve, client, document, isolated_database, latest, publish, upload


def promote_super_admin(username='admin'):
    with Session.begin() as db:
        user = db.scalar(select(User).where(User.username == username))
        user.is_super_admin = True
        return user.id


def enter_team(slug, username):
    browser = client(username)
    state = browser.get('/api/auth/me').json()
    team, = (row for row in state['teams'] if row['slug'] == slug)
    if state['team'] != team:
        response = browser.post('/api/auth/switch', json={'team_id': team['id']})
        assert response.is_success, response.text
        state = response.json()
        browser.headers['X-CSRF-Token'] = state['csrf']
    if team['can_manage'] and state['user']['role'] != 'admin':
        response = browser.post('/api/auth/login', json={'username': username, 'password': PASSWORD})
        assert response.is_success, response.text
        browser.headers['X-CSRF-Token'] = response.json()['csrf']
    return browser


def invited_member(admin, username='member'):
    code = admin.post('/api/team/invites', json={'max_uses': 1}).json()['code']
    browser = client(username)
    response = browser.post('/api/auth/join', json={'code': code})
    assert response.is_success, response.text
    browser.headers['X-CSRF-Token'] = response.json()['csrf']
    return browser


def test_profile_change_respects_the_published_bundle_in_both_settings_routes():
    user_id = promote_super_admin()
    root = client()
    original, newer = 'finesub-0.9.0', 'finesub-0.10.0'
    team_id = root.post('/api/teams', json={
        'slug': 'team-b', 'name': 'B 组', 'profile': original}).json()['id']
    admin = enter_team('team-b', 'admin')
    with Session.begin() as db:
        release = Release(team_id=team_id, name='初版', author_id=user_id, status='ready', profile=original,
                          nonoka_bundle=b'bundle', report={'nonoka_ready': True})
        db.add(release)
        db.flush()
        db.get(Team, team_id).latest_release = release.id

    change = {'name': '未保存', 'profile': newer}
    assert admin.put('/api/settings', json=change).status_code == 409
    assert root.patch(f'/api/teams/{team_id}', json={**change, 'active': False}).status_code == 409
    current = admin.get('/api/settings').json()
    assert (current['name'], current['profile'], current['latest_release']) == ('B 组', original, release.id)
    assert root.put('/api/settings', json=change).is_success  # The default team has no published bundle.
    assert admin.put('/api/settings', json={'name': '新名称', 'profile': original}).is_success

    with Session.begin() as db:
        db.get(Team, team_id).profile = newer  # Previously accepted incompatible setting.
        db.get(Release, release.id).nonoka_bundle = None
    assert root.patch(f'/api/teams/{team_id}', json={'name': 'B 组', 'profile': original}).is_success
    assert admin.put('/api/settings', json=change).status_code == 409  # A declared bundle is missing.
    with Session.begin() as db:
        db.get(Release, release.id).report = {}  # Older Markdown-only releases have no native history.
    assert admin.put('/api/settings', json=change).is_success


def test_single_team_default_and_super_admin_creates_isolated_team():
    anonymous = TestClient(app)
    boot = anonymous.get('/api/bootstrap').json()
    assert boot == {'account_auth': True, 'initialized': True}

    # A team administrator cannot create new teams.
    admin = client()
    denied = admin.post('/api/teams', json={
        'slug': 'team-b', 'name': 'B 组知识库', 'profile': 'legacy-preserve'})
    assert denied.status_code == 403

    # Promote to super admin and create team-b with dedicated team admin.
    promote_super_admin('admin')
    res_user = admin.post('/api/users', json={
        'username': 'admin_b', 'name': 'B 组管理员', 'password': PASSWORD, 'role': 'admin'})
    assert res_user.status_code == 200
    admin_b_id = res_user.json()['id']

    created = admin.post('/api/teams', json={
        'slug': 'team-b', 'name': 'B 组知识库', 'profile': 'legacy-preserve',
        'admin_ids': [admin_b_id]})
    assert created.status_code == 200, created.text
    team_b = created.json()
    assert team_b['slug'] == 'team-b'

    # Restrict admin_b to team-b only.
    with Session.begin() as db:
        default_grants = db.scalars(select(TeamAdmin).where(
            TeamAdmin.team_id == DEFAULT_TEAM_ID, TeamAdmin.user_id == admin_b_id)).all()
        for g in default_grants:
            db.delete(g)

    assert anonymous.get('/api/bootstrap').json() == boot
    m_default = client('member')
    assert m_default.post('/api/auth/switch', json={'team_id': team_b['id']}).status_code == 403
    assert m_default.post('/api/auth/login', json={'username': 'admin_b', 'password': PASSWORD}).status_code == 403

    admin_b = enter_team('team-b', 'admin_b')
    assert admin_b.get('/api/auth/me').json()['team']['slug'] == 'team-b'

    assert admin_b.post('/api/auth/switch', json={'team_id': DEFAULT_TEAM_ID}).status_code == 403
    assert admin_b.get('/api/audit').is_success
    # Carrying admin_b's review_session cookie into default team must NOT elevate default team access.
    m_default.cookies.set('review_session', admin_b.cookies.get('review_session'))
    assert m_default.get('/api/auth/me').json()['user']['role'] == 'member'
    assert m_default.get('/api/audit').status_code == 403


def test_account_changes_cannot_cross_team_boundaries_or_revoke_other_logins():
    admin_a = client()
    with Session.begin() as db:
        team_b = Team(slug='team-b', name='B 组')
        root = User(username='root', name='总管理员', role='admin', password=hash_password(PASSWORD), is_super_admin=True)
        manager = User(username='admin_b', name='B 管理员', role='admin', password=hash_password(PASSWORD))
        db.add_all([team_b, root, manager])
        db.flush()
        db.add(TeamAdmin(team_id=team_b.id, user_id=manager.id))
    admin_b = enter_team('team-b', 'admin_b')
    member_a = client('member')
    a_id = admin_a.get('/api/auth/me').json()['user']['id']
    member_id = member_a.get('/api/auth/me').json()['user']['id']
    disable = {'active': False, 'role': 'admin'}
    demote = {'active': True, 'role': 'member'}
    assert admin_b.patch(f'/api/users/{a_id}', json=disable).status_code == 403
    assert admin_b.patch(f'/api/users/{a_id}', json=demote).status_code == 403
    assert admin_a.get('/api/audit').status_code == 200
    assert admin_b.patch(f'/api/users/{member_id}', json={'active': False, 'role': 'member'}).status_code == 403
    assert member_a.get('/api/auth/me').status_code == 200

    account = {'username': 'another', 'name': '副管理员', 'password': PASSWORD, 'role': 'admin'}
    assert admin_b.post('/api/users', json=account).status_code == 403
    super_b = enter_team('team-b', 'root')
    other = super_b.post('/api/users', json=account).json()['id']
    assert admin_a.patch(f'/api/users/{other}', json=disable).status_code == 403
    assert admin_b.patch(f'/api/users/{other}', json=disable).status_code == 403
    assert super_b.patch(f'/api/users/{other}', json=disable).status_code == 200
    with Session.begin() as db:
        db.add(TeamAdmin(team_id=DEFAULT_TEAM_ID, user_id=other))
    # A shared administrator's role and active flag apply to both teams.
    assert admin_b.patch(f'/api/users/{other}', json=demote).status_code == 403
    super_admin = enter_team(DEFAULT_TEAM_ID, 'root')
    assert super_admin.patch(f'/api/users/{other}', json=demote).status_code == 200
    with Session() as db:
        assert not db.scalar(select(TeamAdmin.id).where(TeamAdmin.user_id == other))


def test_revoking_last_grant_removes_existing_and_future_admin_access():
    promote_super_admin()
    root = client()
    account = {'username': 'delegate', 'name': '团队管理员', 'password': PASSWORD, 'role': 'admin'}
    user_id = root.post('/api/users', json=account).json()['id']
    current = enter_team(DEFAULT_TEAM_ID, 'delegate')
    assert current.get('/api/audit').status_code == 200

    url = f'/api/teams/{DEFAULT_TEAM_ID}/admins'
    assert root.put(url, json={'user_ids': []}).is_success
    assert current.get('/api/audit').status_code == 403
    assert current.get('/api/auth/me').json()['user']['role'] == 'member'
    init_db()
    login = {'username': 'delegate', 'password': PASSWORD}
    signed_in = client('delegate')
    assert signed_in.get('/api/auth/me').json()['teams'] == []
    assert signed_in.post('/api/auth/login', json=login).status_code == 403
    with Session() as db:
        assert user_id not in admins(db)

    # Revoking the last grant on another team must not grant access to the default team either.
    team = root.post('/api/teams', json={'slug': 'team-b', 'name': 'B 组', 'profile': 'legacy-preserve',
                                         'admin_ids': [user_id]}).json()
    other = enter_team('team-b', 'delegate')
    assert root.put(f'/api/teams/{team["id"]}/admins', json={'user_ids': []}).is_success
    assert other.get('/api/audit').status_code == 403
    assert current.get('/api/audit').status_code == 403
    assert root.put(url, json={'user_ids': [user_id]}).is_success
    assert enter_team(DEFAULT_TEAM_ID, 'delegate').get('/api/audit').is_success


def test_same_path_entries_releases_and_memberships_are_strictly_isolated():
    promote_super_admin('admin')
    admin_a = client()
    assert admin_a.post('/api/teams', json={
        'slug': 'team-b', 'name': 'B 组知识库', 'profile': 'legacy-preserve'}).is_success
    admin_b = enter_team('team-b', 'admin')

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

    # The same account on two devices sees independent team data and permissions.
    member_b = invited_member(admin_b)
    member_a = client('member')
    assert member_a.get(f'/api/releases/{rel_a}/download').status_code == 200
    assert member_b.get(f'/api/releases/{rel_a}/download').status_code == 404
    assert member_b.get(f'/api/releases/{rel_a}/download?archive=true').status_code == 403
    member_id = member_b.get('/api/auth/me').json()['user']['id']
    assert admin_b.patch('/api/team/members/' + member_id, json={'active': False}).is_success
    assert member_b.get('/api/entries').status_code == 403
    assert member_b.get('/api/auth/me').json()['team'] is None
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
            "INSERT INTO users (id, username, password, role, active) VALUES "
            "('a', 'legacy', 'hash', 'admin', TRUE), ('m', 'member', 'hash', 'member', TRUE)"))
        conn.execute(text(
            'CREATE TABLE entries (id VARCHAR(32) PRIMARY KEY, path VARCHAR(500) UNIQUE, '
            'current_revision VARCHAR(32), published_revision VARCHAR(32), assignee_id VARCHAR(32), '
            'created_at VARCHAR(40) NOT NULL)'))
        conn.execute(text(
            "INSERT INTO entries (id, path, created_at) VALUES ('e1', 'common/测试.md', '2026-01-01T00:00:00Z')"))

    monkeypatch.setattr(db_mod, 'engine', legacy_engine)
    monkeypatch.setattr(db_mod, 'Session', db_mod.sessionmaker(legacy_engine, expire_on_commit=False))
    init_db()
    with db_mod.Session.begin() as db:
        grant = db.scalars(select(TeamAdmin)).one()
        assert (grant.team_id, grant.user_id) == (DEFAULT_TEAM_ID, 'a')
        assert can_manage_team(db, db.get(User, 'a'), DEFAULT_TEAM_ID)
        db.delete(grant)
    init_db()
    with db_mod.Session() as db:
        assert not can_manage_team(db, db.get(User, 'a'), DEFAULT_TEAM_ID)
        assert db.scalar(select(TeamAdmin.id)) is None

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
