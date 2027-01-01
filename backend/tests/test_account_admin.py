"""Account controls, team grants and device-specific sessions."""
from fastapi.testclient import TestClient
from sqlalchemy import select

from app.db import (AccountSession, Audit, Batch, DEFAULT_TEAM_ID, Entry, LoginSession, Notice, Session,
                    Team, TeamAdmin, TeamMember, User)
from app.main import app
from app.security import hash_password
from test_teams import enter_team, invited_member, promote_super_admin
from test_workflow import PASSWORD, client, isolated_database


def member_account(root, username='worker'):
    response = root.post('/api/users', json={'username': username, 'password': PASSWORD, 'name': username})
    assert response.is_success, response.text
    return response.json()['id']


def test_users_are_team_scoped_including_only_real_past_authors():
    owner = promote_super_admin()
    root, visitor = client(), client('member')
    active = member_account(root)
    with Session.begin() as db:
        other_team = Team(slug='other', name='其他团队')
        other = User(username='other', password=hash_password(PASSWORD), name='其他团队用户')
        former = User(username='former', password=hash_password(PASSWORD), name='历史作者')
        db.add_all([other_team, other, former])
        db.flush()
        outsider, author = other.id, former.id
        db.add_all([
            TeamAdmin(team_id=other_team.id, user_id=outsider),
            TeamMember(team_id=other_team.id, user_id=author),
            Batch(team_id=other_team.id, author_id=outsider, name='其他团队的历史'),
            Batch(team_id=DEFAULT_TEAM_ID, author_id=author, name='旧批次'),
            Entry(team_id=DEFAULT_TEAM_ID, path='common/示例.md', assignee_id=outsider),
            Notice(team_id=DEFAULT_TEAM_ID, user_id=outsider, text='旧通知'),
            Audit(team_id=DEFAULT_TEAM_ID, actor_id=outsider, action='auth.login', target_id=outsider),
        ])
    for browser in (root, visitor):
        rows = {item['id']: item for item in browser.get('/api/users').json()}
        assert {active, owner, author} <= rows.keys()
        assert outsider not in rows
        assert rows[author] == {'id': author, 'name': '历史作者', 'active': False}
        if browser is visitor:
            assert all(set(row) == {'id', 'name', 'active'} for row in rows.values())
        else:
            assert rows[active]['username'] == 'worker' and rows[active]['role'] == 'member'


def test_team_role_changes_only_this_team_and_never_upgrade_a_global_account():
    owner = promote_super_admin()
    root = client()
    ident = member_account(root)
    worker = TestClient(app)
    credentials = {'username': 'worker', 'password': PASSWORD}
    login = worker.post('/api/auth/sign-in', json=credentials)
    assert login.is_success, login.text
    worker.headers['X-CSRF-Token'] = login.json()['csrf']
    assert worker.get('/api/audit').status_code == 403
    with Session.begin() as db:
        other_team = Team(slug='other', name='其他团队')
        db.add(other_team)
        db.flush()
        second = other_team.id
        db.add(TeamMember(team_id=second, user_id=ident))
    role = f'/api/team/members/{ident}/role'
    assert root.patch(f'/api/team/members/{owner}/role', json={'role': 'member'}).status_code == 409
    assert root.patch('/api/users/' + owner, json={'role': 'admin', 'active': False}).status_code == 409
    assert root.patch(role, json={'role': 'admin', 'team_id': second}).status_code == 422
    assert root.patch('/api/users/' + ident, json={'role': 'admin', 'active': True}).status_code == 409
    assert root.put(f'/api/teams/{second}/admins', json={'user_ids': [ident]}).status_code == 422
    assert root.post('/api/teams', json={'slug': 'forbidden', 'name': '越权', 'admin_ids': [ident]}).status_code == 422
    for _ in range(2):
        assert root.patch(role, json={'role': 'admin'}).is_success
    # An already remembered account is not elevated just because it received a grant.
    assert worker.get('/api/audit').status_code == 403
    assert worker.post('/api/auth/login', json=credentials).is_success
    assert worker.get('/api/audit').is_success
    assert next(u for u in root.get('/api/users').json() if u['id'] == ident)['role'] == 'member'
    with Session.begin() as db:
        assert db.get(User, ident).role == 'member'
        assert db.scalars(select(TeamAdmin.team_id).where(TeamAdmin.user_id == ident)).all() == [DEFAULT_TEAM_ID]
        db.add(TeamAdmin(team_id=second, user_id=ident))
    assert root.patch(role, json={'role': 'member'}).is_success
    assert worker.get('/api/audit').status_code == 403
    assert worker.get('/api/auth/me').json()['user']['role'] == 'member'
    with Session() as db:
        assert db.scalars(select(TeamAdmin.team_id).where(TeamAdmin.user_id == ident)).all() == [second]
        assert len(db.scalars(select(TeamMember).where(TeamMember.user_id == ident, TeamMember.active)).all()) == 2
        assert not db.scalar(select(Team.id).where(Team.slug == 'forbidden'))
    assert root.patch(role, json={'role': 'admin'}).is_success
    assert worker.get('/api/audit').status_code == 403
    worker.headers['X-CSRF-Token'] = worker.get('/api/auth/me').json()['csrf']
    assert worker.post('/api/auth/login', json=credentials).is_success
    assert worker.get('/api/audit').is_success


def test_independent_admin_revocation_drops_only_this_team_and_regrant_requires_login():
    promote_super_admin()
    root = client()
    credentials = {'username': 'delegate', 'password': PASSWORD}
    ident = root.post('/api/users', json={**credentials, 'name': '旧管理员', 'role': 'admin'}).json()['id']
    personal = TestClient(app)
    assert personal.post('/api/auth/sign-in', json=credentials).is_success
    assert personal.get('/api/audit').is_success
    first = enter_team(DEFAULT_TEAM_ID, 'delegate')
    assert root.post('/api/teams', json={'slug': 'team-b', 'name': 'B 组',
                                          'admin_ids': [ident]}).is_success
    second = enter_team('team-b', 'delegate')
    grants = f'/api/teams/{DEFAULT_TEAM_ID}/admins'
    assert root.put(grants, json={'user_ids': []}).is_success
    assert personal.get('/api/auth/me').json()['team'] is None
    assert personal.get('/api/entries').status_code == 403
    assert root.put(grants, json={'user_ids': [ident]}).is_success
    assert first.get('/api/audit').status_code == 403
    assert personal.get('/api/audit').status_code == 403
    assert second.get('/api/audit').is_success
    assert root.patch(f'/api/team/members/{ident}/role', json={'role': 'member'}).is_success
    assert personal.get('/api/auth/me').json()['team'] is None
    assert second.get('/api/audit').is_success


def test_team_admin_cannot_manage_global_accounts_or_escalate_through_another_route():
    manager = client()
    with Session.begin() as db:
        row = db.scalar(select(User).where(User.username == 'member'))
        ident = row.id
        db.scalar(select(TeamMember).where(TeamMember.user_id == ident)).active = False
    role = f'/api/team/members/{ident}/role'
    grants = f'/api/teams/{DEFAULT_TEAM_ID}/admins'
    assert manager.patch(role, json={'role': 'admin'}).status_code == 403
    assert manager.put(grants, json={'user_ids': [ident]}).status_code == 403
    assert manager.post('/api/users', json={'username': 'other', 'password': PASSWORD, 'name': '成员'}).status_code == 403
    promote_super_admin()
    assert manager.patch(role, json={'role': 'admin'}).status_code == 409
    with Session.begin() as db:
        db.get(User, ident).role = 'admin'
    assert manager.put(grants, json={'user_ids': [ident]}).status_code == 409
    with Session.begin() as db:
        db.delete(db.scalar(select(TeamMember).where(TeamMember.user_id == ident)))
    assert manager.patch(role, json={'role': 'admin'}).status_code == 404


def test_global_disable_revokes_stale_sessions():
    promote_super_admin()
    root = client()
    ident = member_account(root)
    login = TestClient(app)
    assert login.post('/api/auth/sign-in', json={'username': 'worker', 'password': PASSWORD}).is_success
    with Session() as db:
        assert db.scalar(select(AccountSession.id).where(AccountSession.user_id == ident))
    for active in (False, True):
        result = root.patch('/api/users/' + ident, json={'active': active, 'role': 'member'})
        assert result.is_success and result.json()['active'] is active
        assert login.get('/api/entries').status_code == 401
    with Session() as db:
        assert not db.scalar(select(AccountSession.id).where(AccountSession.user_id == ident))


def test_disabling_one_team_clears_only_its_selected_sessions_until_a_new_switch():
    promote_super_admin()
    root, first, second = client(), TestClient(app), TestClient(app)
    team = root.post('/api/teams', json={'slug': 'team-b', 'name': 'B 组'}).json()
    visitor = invited_member(enter_team('team-b', 'admin'))
    for browser, selected in ((first, DEFAULT_TEAM_ID), (second, team['id'])):
        login = browser.post('/api/auth/sign-in', json={'username': 'admin', 'password': PASSWORD}).json()
        browser.headers['X-CSRF-Token'] = login['csrf']
        assert browser.post('/api/auth/switch', json={'team_id': selected}).is_success
        assert browser.get('/api/audit').is_success
    for active in (False, True):
        payload = {'active': active, 'name': team['name'], 'profile': team['profile']}
        assert root.patch('/api/teams/' + team['id'], json=payload).is_success
        assert first.get('/api/audit').is_success
        assert first.get('/api/auth/me').json()['team']['id'] == DEFAULT_TEAM_ID
        assert visitor.get('/api/entries').status_code == 403
        assert visitor.get('/api/auth/me').json()['team'] is None
        assert second.get('/api/entries').status_code == 403
        state = second.get('/api/auth/me').json()
        assert state['team'] is None
        with Session() as db:
            assert not db.scalar(select(LoginSession.id).where(LoginSession.team_id == team['id']))
    second.headers['X-CSRF-Token'] = state['csrf']
    assert second.post('/api/auth/switch', json={'team_id': team['id']}).is_success
    assert second.get('/api/entries').is_success
    assert second.get('/api/audit').status_code == 403


def test_remembered_super_admin_access_without_elevation_sees_only_names():
    promote_super_admin()
    browser = TestClient(app)
    response = browser.post('/api/auth/sign-in', json={'username': 'admin', 'password': PASSWORD})
    assert response.is_success, response.text
    assert any('username' in row for row in browser.get('/api/users').json())
    browser.cookies.delete('review_session')
    response = browser.get('/api/users')
    assert response.is_success and response.json()
    assert all(set(row) == {'id', 'name', 'active'} for row in response.json())
    assert browser.get('/api/teams').status_code == 403
