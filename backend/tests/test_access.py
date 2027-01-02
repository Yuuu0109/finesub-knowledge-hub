"""Account-only login, admin confirmation and retired credentials."""
import time

import pytest
from fastapi.testclient import TestClient
from sqlalchemy import Column, Integer, MetaData, String, Table, select

from app.db import AccountSession, DEFAULT_TEAM_ID, LoginSession, Session, Team, User, engine
from app.main import app
from app.security import login_key, token_hash
from test_teams import promote_super_admin
from test_workflow import PASSWORD, client, isolated_database, latest, upload


ADMIN = {'username': 'admin', 'password': PASSWORD}


def test_bootstrap_reports_only_account_support_and_initialization():
    anonymous = TestClient(app)
    assert anonymous.get('/api/bootstrap').json() == {'account_auth': True, 'initialized': True}
    with Session.begin() as db:
        db.scalar(select(User).where(User.username == 'admin')).active = False
    assert anonymous.get('/api/bootstrap').json() == {'account_auth': True, 'initialized': False}
    with Session.begin() as db:
        user = db.scalar(select(User).where(User.username == 'admin'))
        user.active, user.password = True, ''
    assert anonymous.get('/api/bootstrap').json() == {'account_auth': True, 'initialized': False}
    assert anonymous.post('/api/auth/sign-in', json=ADMIN).status_code == 401


def test_retired_gate_routes_and_team_fields_are_unavailable_even_to_super_admin():
    promote_super_admin()
    root = client()
    retired = {
        '/api/auth/enter': {'team': 'default', 'passphrase': PASSWORD},
        '/api/auth/upgrade': {**ADMIN, 'name': '升级'},
        '/api/team/legacy-access': {'enabled': True, 'confirm': True},
        '/api/teams/default/passphrase': {'passphrase': PASSWORD},
    }
    for path, body in retired.items():
        assert root.post(path, json=body).status_code in (404, 405)
    paths = app.openapi()['paths']
    assert '/api/auth/sign-in' in paths
    assert not set(retired).intersection(paths)
    assert not any(path.endswith('/passphrase') for path in paths)
    for extra in ({'passphrase': PASSWORD}, {'legacy_access': True}):
        result = root.post('/api/teams', json={'slug': 'obsolete', 'name': '未创建', **extra})
        assert result.status_code == 422 and PASSWORD not in result.text
    with Session() as db:
        assert not db.scalar(select(Team.id).where(Team.slug == 'obsolete'))
    state = root.get('/api/auth/me').json()
    assert state['account'] and state['team']['id'] == DEFAULT_TEAM_ID
    for team in [state['team'], *state['teams'], *root.get('/api/teams').json()]:
        assert not {'legacy_access', 'access_configured', 'passphrase_hash'}.intersection(team)


def test_admin_cookie_alone_cannot_be_used_as_a_personal_login():
    anonymous = TestClient(app)
    assert anonymous.get('/api/entries').status_code == 401
    assert anonymous.post('/api/auth/login', json=ADMIN).status_code == 401
    anonymous.cookies.set('review_session', client().cookies['review_session'])
    assert anonymous.get('/api/audit').status_code == 401


def test_unexpired_legacy_access_and_admin_cookies_are_ignored():
    # A migrated database may still physically contain the old table and login rows.
    legacy = Table('access_sessions', MetaData(), Column('id', String(64), primary_key=True),
                   Column('user_id', String(32)), Column('team_id', String(32)),
                   Column('csrf', String(64)), Column('expires', Integer))
    legacy.create(engine)
    try:
        with Session.begin() as db:
            owner = db.scalar(select(User.id).where(User.username == 'admin'))
            expires = int(time.time()) + 3600
            db.execute(legacy.insert().values(id=token_hash('old-access'), user_id=owner,
                                              team_id=DEFAULT_TEAM_ID, csrf='old-csrf', expires=expires))
            db.add(LoginSession(id=token_hash('old-admin'), user_id=owner, team_id=DEFAULT_TEAM_ID,
                                access_id=token_hash('old-access'), csrf='old-csrf', expires=expires))
        browser = TestClient(app)
        browser.cookies.set('review_access', 'old-access')
        browser.cookies.set('review_session', 'old-admin')
        browser.headers['X-CSRF-Token'] = 'old-csrf'
        for path in ('auth/me', 'entries', 'audit'):
            assert browser.get('/api/' + path).status_code == 401
        assert browser.post('/api/auth/login', json=ADMIN).status_code == 401
        with Session() as db:
            assert not db.scalar(select(AccountSession.id))
    finally:
        legacy.drop(engine)


@pytest.mark.parametrize('action', ['sign-in', 'login'])
def test_login_throttle_blocks_same_ip_before_password_check_without_locking_other_ips(action):
    browser = TestClient(app)
    other_ip = TestClient(app, client=('203.0.113.10', 50000))
    if action == 'login':
        browser = client()
        browser.headers['X-CSRF-Token'] = browser.post('/api/auth/logout').json()['csrf']
        other_ip = TestClient(app, client=('203.0.113.10', 50000))
        res = other_ip.post('/api/auth/sign-in', json=ADMIN)
        assert res.is_success
        other_ip.headers['X-CSRF-Token'] = res.json()['csrf']
        other_ip.headers['X-CSRF-Token'] = other_ip.post('/api/auth/logout').json()['csrf']
    path = '/api/auth/' + action
    for _ in range(10):
        assert browser.post(path, json={**ADMIN, 'password': 'incorrect'}).status_code == 401
    assert browser.post(path, json={**ADMIN, 'password': 'incorrect'}).status_code == 429
    # Even the right password from the throttled IP must be blocked before password verification.
    assert browser.post(path, json=ADMIN).status_code == 429
    if action == 'sign-in':
        assert not browser.cookies.get('review_access')
    # Another IP is not locked out and can still authenticate normally.
    result = other_ip.post(path, json=ADMIN)
    assert result.is_success and result.json()['user']['role'] == 'admin'


def test_admin_confirmation_preserves_account_and_review_authorship():
    promote_super_admin()
    root, member = client(), client('member')
    member_id = member.get('/api/auth/me').json()['user']['id']
    assert member.post('/api/auth/name', json={'name': '校对小林'}).json()['name'] == '校对小林'
    upload(root)
    entry = latest(root)
    url = '/api/entries/' + entry['entry_id']
    assert member.post(url + '/reviews', json={
        'revision_id': entry['id'], 'verdict': 'approve', 'body': '核对意见'}).is_success
    assert root.patch('/api/team/members/' + member_id + '/role', json={'role': 'admin'}).is_success
    assert member.get('/api/audit').status_code == 403
    assert member.post('/api/auth/login', json=ADMIN).status_code == 403
    confirmed = member.post('/api/auth/login', json={'username': 'member', 'password': PASSWORD}).json()
    assert confirmed['user']['id'] == member_id and confirmed['user']['role'] == 'admin'
    member.headers['X-CSRF-Token'] = confirmed['csrf']
    assert member.get('/api/audit').is_success
    with Session() as db:
        account = db.get(AccountSession, token_hash(member.cookies['review_access']))
        key = login_key(account, member.cookies['review_session'])
        assert db.get(LoginSession, key).user_id == member_id
    state = member.post('/api/auth/logout').json()
    assert state['user']['id'] == member_id and state['user']['name'] == '校对小林'
    assert state['user']['role'] == 'member' and state['account']
    member.headers['X-CSRF-Token'] = state['csrf']
    assert member.get('/api/audit').status_code == 403
    assert member.get(url).json()['reviews'][0]['author_id'] == member_id
    with Session() as db:
        assert db.get(LoginSession, key) is None
    assert member.post('/api/auth/leave').is_success
    assert member.get('/api/entries').status_code == 401


def test_login_requires_csrf_and_rejects_member_accounts():
    m = client('member')
    csrf = m.headers.pop('X-CSRF-Token')
    assert m.post('/api/auth/login', json=ADMIN).status_code == 403
    m.headers['X-CSRF-Token'] = csrf
    assert m.post('/api/auth/login', json={'username': 'member', 'password': PASSWORD}).status_code == 401
    assert m.get('/api/auth/me').json()['user']['role'] == 'member'
    assert m.post('/api/auth/password', json={'current': '', 'password': PASSWORD}).status_code == 400
    code = client().post('/api/team/invites', json={}).json()['code']
    data = {'username': 'untrusted', 'invite': code, 'password': PASSWORD, 'role': 'admin'}
    assert TestClient(app).post('/api/auth/register', json=data).status_code == 422


def test_admin_expiry_restores_member_access_and_password_change_revokes_both_sessions():
    browser = client()
    with Session.begin() as db:
        account = db.get(AccountSession, token_hash(browser.cookies['review_access']))
        db.get(LoginSession, login_key(account, browser.cookies['review_session'])).expires = int(time.time()) - 1
    result = browser.get('/api/auth/me').json()
    assert result['user']['role'] == 'member'
    browser.headers['X-CSRF-Token'] = result['csrf']
    result = browser.post('/api/auth/login', json=ADMIN)
    browser.headers['X-CSRF-Token'] = result.json()['csrf']
    assert browser.get('/api/audit').is_success
    assert browser.post('/api/auth/password', json={'current': PASSWORD, 'password': PASSWORD + '-new'}).is_success
    assert browser.get('/api/auth/me').status_code == 401


def test_account_expiry_invalidates_admin_access():
    browser = client()
    with Session.begin() as db:
        account = db.get(AccountSession, token_hash(browser.cookies['review_access']))
        account.expires = int(time.time()) - 1
    assert browser.get('/api/audit').status_code == 401


def test_account_cookie_flags_and_sign_in_rotate_session_without_changing_identity():
    browser = TestClient(app)
    first = browser.post('/api/auth/sign-in', json=ADMIN)
    cookie = first.headers['set-cookie'].lower()
    assert 'httponly' in cookie and 'samesite=strict' in cookie and 'max-age=2592000' in cookie
    previous = TestClient(app)
    previous.cookies.update(browser.cookies)
    second = browser.post('/api/auth/sign-in', json=ADMIN)
    assert second.json()['user']['id'] == first.json()['user']['id']
    assert second.json()['csrf'] != first.json()['csrf']
    assert previous.get('/api/auth/me').status_code == 401
