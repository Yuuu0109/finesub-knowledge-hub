"""Real account routes and boundaries between device, team and admin sessions."""
import time

import pytest
from fastapi.testclient import TestClient
from sqlalchemy import select

from app import cli
from app.db import (AccountSession, Audit, DEFAULT_TEAM_ID, Notice, Release, Session, Team,
                    TeamAdmin, User, init_db)
from app.main import app
from app.security import account_teams, hash_password, token_hash
from app.services import admins
from app.worker import run_once
from test_teams import promote_super_admin
from test_workflow import PASSWORD, approve, client, isolated_database, latest, publish, upload


CREDENTIALS = {'username': 'reader-1', 'password': PASSWORD}
ADMIN = {'username': 'admin', 'password': PASSWORD}


def auth(browser, route, **data):
    result = browser.post('/api/auth/' + route, json=data)
    assert result.is_success, result.text
    session = result.json()
    browser.headers['X-CSRF-Token'] = session['csrf']
    return session


def copied_session(browser):
    copy = TestClient(app)
    copy.cookies.update(browser.cookies)
    copy.headers['X-CSRF-Token'] = browser.headers['X-CSRF-Token']
    return copy


@pytest.fixture
def existing_reader():
    """An account created before registration required a team invitation."""
    with Session.begin() as db:
        reader = User(username=CREDENTIALS['username'], name='投稿人', password=hash_password(PASSWORD))
        db.add(reader)
        db.flush()
        return reader.id


def test_personal_profile_without_a_team_can_only_manage_own_account(existing_reader):
    browser, second = TestClient(app), TestClient(app)
    before = auth(browser, 'sign-in', **CREDENTIALS)
    assert before['account'] and before['teams'] == [] and before['team'] is None
    assert before['user']['id'] == existing_reader
    assert before['user']['role'] == 'member'
    for path in ('entries', 'users', 'settings', 'notices', 'releases', 'audit', 'team/invites'):
        assert browser.get('/api/' + path).status_code == 403
    assert browser.post('/api/auth/switch', json={'team_id': DEFAULT_TEAM_ID}).status_code == 403
    assert browser.post('/api/auth/login', json=ADMIN).status_code == 403
    second_login = auth(second, 'sign-in', username='Reader-1', password=PASSWORD)
    assert second_login['user']['id'] == before['user']['id']
    assert browser.post('/api/auth/name', json={'name': '新昵称'}, headers={'X-CSRF-Token': 'invalid'}).status_code == 403
    assert browser.post('/api/auth/name', json={'name': '新昵称'}).is_success
    assert second.get('/api/auth/me').json()['user']['name'] == '新昵称'
    change = {'current': PASSWORD, 'password': PASSWORD + '-new'}
    assert browser.post('/api/auth/password', json={**change, 'current': 'bad'}).status_code == 400
    assert browser.post('/api/auth/password', json=change).is_success
    for device in (browser, second):
        assert device.get('/api/auth/me').status_code == 401
    assert browser.post('/api/auth/sign-in', json=CREDENTIALS).status_code == 401
    assert auth(browser, 'sign-in', username='reader-1', password=change['password'])['user']['id'] == before['user']['id']


def test_management_requires_same_device_and_switch_preserves_original_expiry():
    promote_super_admin()
    root = TestClient(app)
    first = auth(root, 'sign-in', **ADMIN)
    assert first['user']['is_super_admin']
    new = root.post('/api/teams', json={'slug': 'other', 'name': '第二组'}).json()
    assert root.get('/api/bootstrap').json() == {'account_auth': True, 'initialized': True}
    saved = copied_session(root)
    with Session.begin() as db:
        expires = int(time.time()) + 3600
        db.get(AccountSession, token_hash(root.cookies['review_access'])).expires = expires
    switched = auth(root, 'switch', team_id=new['id'])
    assert switched['user']['is_super_admin'] and switched['csrf'] != first['csrf']
    assert root.get('/api/audit').is_success
    with Session() as db:
        assert db.get(AccountSession, token_hash(root.cookies['review_access'])).expires == expires
    assert saved.get('/api/auth/me').status_code == 401
    assert root.post('/api/team/invites', json={}, headers=saved.headers).status_code == 403
    current = copied_session(root)
    current.cookies.delete('review_session')
    assert current.get('/api/audit').status_code == 403
    current.cookies.set('review_session', saved.cookies['review_session'])
    assert current.get('/api/audit').status_code == 403
    visitor = client('member')
    visitor.cookies.set('review_session', root.cookies['review_session'])
    assert visitor.get('/api/audit').status_code == 403
    visitor.cookies.set('review_session', client().cookies['review_session'])
    assert visitor.get('/api/audit').status_code == 403
    auth(root, 'logout')
    assert root.get('/api/audit').status_code == 403
    assert auth(root, 'login', **ADMIN)['user']['role'] == 'admin'


def test_old_demoted_admin_is_not_reauthorized_by_migration_or_join():
    root = client()
    with Session.begin() as db:
        user = User(username='demoted', name='旧管理员', role='member', password=hash_password(PASSWORD))
        db.add(user)
        db.flush()
        user_id = user.id
        db.add(TeamAdmin(user_id=user_id, team_id=DEFAULT_TEAM_ID))
    init_db()
    init_db()
    with Session() as db:
        assert not account_teams(db, db.get(User, user_id))
        assert user_id not in admins(db)
        assert db.scalars(select(Audit).where(Audit.action == 'team.legacy_grant.archive')).one().target_id == user_id
    reader = TestClient(app)
    auth(reader, 'sign-in', username='demoted', password=PASSWORD)
    code = root.post('/api/team/invites', json={}).json()['code']
    assert auth(reader, 'join', code=code)['user']['role'] == 'member'
    assert reader.get('/api/audit').status_code == 403
    promote_super_admin()
    assert root.patch('/api/team/members/' + user_id + '/role', json={'role': 'admin'}).is_success
    init_db()
    with Session() as db:
        assert user_id in admins(db)


def test_mentions_assignments_and_worker_use_the_current_team_grant(existing_reader):
    root, reader = client(), TestClient(app)
    outsider = auth(reader, 'sign-in', **CREDENTIALS)['user']['id']
    assert outsider == existing_reader
    upload(root)
    item = latest(root)
    path = '/api/entries/' + item['entry_id']
    assert root.put(path + '/assignee', json={'user_id': outsider}).status_code == 422
    assert root.post(path + '/reviews', json={'revision_id': item['id'], 'verdict': 'approve',
                                             'body': '@reader-1'}).is_success
    with Session() as db:
        assert not db.scalar(select(Notice).where(Notice.user_id == outsider))
    code = root.post('/api/team/invites', json={}).json()['code']
    joined = auth(reader, 'join', code=code)
    assert joined['user']['id'] == outsider and joined['team']['id'] == DEFAULT_TEAM_ID
    assert root.put(path + '/assignee', json={'user_id': outsider}).is_success
    with Session.begin() as db:
        assert db.scalar(select(Notice).where(Notice.user_id == outsider))
        db.add(TeamAdmin(team_id=DEFAULT_TEAM_ID, user_id=outsider))
    auth(reader, 'login', **CREDENTIALS)
    approve(reader, item)
    release = publish(reader, [item], run=False)
    with Session.begin() as db:
        db.delete(db.scalar(select(TeamAdmin).where(TeamAdmin.user_id == outsider)))
    assert run_once()
    with Session() as db:
        assert db.get(Release, release).status == 'failed'
        assert not db.get(Team, DEFAULT_TEAM_ID).latest_release


def test_validation_never_echoes_credentials_or_invites():
    browser = TestClient(app)
    result = browser.post('/api/auth/register', json={**CREDENTIALS, 'password': 'smallkey', 'invite': 'H' * 129})
    assert result.status_code == 422
    assert 'smallkey' not in result.text and 'HHHHHH' not in result.text
    assert not any('input' in item for item in result.json()['detail'])


@pytest.mark.parametrize('args', [
    ['set-passphrase', '--generate'],
    ['create-team', 'old-team', '--name', '兼容组', '--legacy-passphrase'],
])
def test_cli_rejects_retired_access_commands(monkeypatch, args):
    monkeypatch.setattr('sys.argv', ['cli', *args])
    with pytest.raises(SystemExit) as stopped:
        cli.main()
    assert stopped.value.code == 2


def test_first_super_admin_on_legacy_database_preserves_existing_admin_and_credentials(monkeypatch, tmp_path):
    monkeypatch.setattr(cli, 'DATA', tmp_path)
    old = tmp_path / 'initial-account.txt'
    old.write_text('original', encoding='utf-8')
    monkeypatch.setattr('sys.argv', ['cli', 'init-admin', '--generate'])
    with pytest.raises(SystemExit, match='已存在'):
        cli.main()
    monkeypatch.setattr('sys.argv', ['cli', 'init-admin', '--username', 'new-owner', '--generate'])
    with pytest.raises(SystemExit, match='未覆盖'):
        cli.main()
    assert old.read_text(encoding='utf-8') == 'original'
    monkeypatch.setattr('sys.argv', ['cli', 'init-admin', '--username', 'new-owner'])
    monkeypatch.setattr(cli.getpass, 'getpass', lambda _: PASSWORD)
    cli.main()
    with pytest.raises(SystemExit, match='已有超级管理员'):
        cli.main()
    assert not auth(TestClient(app), 'sign-in', **ADMIN)['user']['is_super_admin']
    assert auth(TestClient(app), 'sign-in', username='new-owner', password=PASSWORD)['user']['is_super_admin']


def test_cli_team_requires_grant_or_invitation_and_stays_private(monkeypatch):
    monkeypatch.setattr('sys.argv', ['cli', 'create-team', 'new-team', '--name', '邀请组'])
    cli.main()
    with Session() as db:
        team_id = db.scalar(select(Team.id).where(Team.slug == 'new-team'))
    assert team_id
    browser = client('member')
    assert browser.post('/api/auth/switch', json={'team_id': team_id}).status_code == 403
    assert client().post('/api/auth/switch', json={'team_id': team_id}).status_code == 403
    monkeypatch.setattr('sys.argv', ['cli', 'grant-team-admin', 'admin', '--team', 'new-team'])
    cli.main()
    admin = client()
    assert auth(admin, 'switch', team_id=team_id)['user']['role'] == 'admin'
    code = admin.post('/api/team/invites', json={}).json()['code']
    assert auth(browser, 'join', code=code)['team']['id'] == team_id
    assert browser.get('/api/audit').status_code == 403
    assert TestClient(app).get('/api/bootstrap').json() == {'account_auth': True, 'initialized': True}
