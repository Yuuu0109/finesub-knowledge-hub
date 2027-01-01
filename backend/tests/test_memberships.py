"""Team member and invitation permissions against isolated API and SQL sessions."""
from concurrent.futures import ThreadPoolExecutor
from threading import Barrier
import time

from fastapi import HTTPException
from fastapi.testclient import TestClient
import pytest
from sqlalchemy import select

from app.db import (AccountSession, Audit, DEFAULT_TEAM_ID, Session, Team, TeamAdmin, TeamInvite,
                    TeamMember, User)
from app.main import app
from app.memberships import ensure_member, redeem_invite
from app.security import hash_password, token_hash
from test_teams import enter_team, promote_super_admin
from test_workflow import PASSWORD, client, isolated_database


MEMBERS = '/api/team/members'
INVITES = '/api/team/invites'
REGISTER = '/api/auth/register'


def account(username):
    with Session.begin() as db:
        user = User(username=username, name='账号 ' + username, password=hash_password(PASSWORD))
        db.add(user)
        db.flush()
        return user.id


def redeem(user_id, code):
    with Session.begin() as db:
        return redeem_invite(db, db.get(User, user_id), code).id


def invitation(admin, **body):
    result = admin.post(INVITES, json=body)
    assert result.status_code == 200, result.text
    return result.json()


def test_team_management_requires_admin_and_valid_csrf():
    admin, member = client(), client('member')
    for path in (INVITES, MEMBERS):
        assert TestClient(app).get(path).status_code == 401
        assert member.get(path).status_code == 403
    assert member.post(INVITES, json={}).status_code == 403
    assert member.post(f'{INVITES}/unknown/revoke').status_code == 403
    assert member.patch(f'{MEMBERS}/unknown', json={'active': False}).status_code == 403
    for invalid in ({'max_uses': 0}, {'max_uses': -1}, {'days': -1}, {'days': True}, {'team_id': 'other'},
                    {'max_uses': 1.5}, {'days': 36_501}, {'max_uses': 1_000_001}):
        assert admin.post(INVITES, json=invalid).status_code == 422
    assert admin.post(INVITES, json={}, headers={'X-CSRF-Token': 'wrong'}).status_code == 403
    assert admin.get(INVITES).json() == []


def test_invite_is_disclosed_once_and_retries_preserve_the_original_membership():
    admin = client()
    first, second = account('first'), account('second')
    started = int(time.time())
    record = invitation(admin, max_uses=1, days=7)
    code = record.pop('code')
    assert record['status'] == 'active' and record['uses'] == 0 and record['members'] == []
    assert record['hint'] == code[-4:] and len(code) >= 24
    assert record['created_by'] == admin.get('/api/auth/me').json()['user']['id']
    assert started + 7 * 86400 <= record['expires_at'] <= int(time.time()) + 7 * 86400
    assert admin.get(INVITES).json() == [record]
    assert redeem(first, '  ' + code + ' ') == redeem(first, code) == DEFAULT_TEAM_ID
    with pytest.raises(HTTPException) as failure:
        redeem(second, code)
    assert failure.value.status_code == 409
    exhausted, = admin.get(INVITES).json()
    assert exhausted['uses'] == 1 and exhausted['status'] == 'exhausted'
    assert exhausted['members'] == [{'id': first, 'name': '账号 first'}]
    unlimited = invitation(admin, days=None, max_uses=None)
    assert unlimited['expires_at'] is None and unlimited['max_uses'] is None
    assert redeem(first, unlimited['code']) == DEFAULT_TEAM_ID
    assert redeem(second, unlimited['code']) == DEFAULT_TEAM_ID
    url = f"{INVITES}/{record['id']}/revoke"
    revoked = admin.post(url).json()
    assert revoked['revoked_at'] and revoked['status'] == 'revoked'
    assert revoked['members'] == exhausted['members'] and admin.post(url).json() == revoked
    with pytest.raises(HTTPException) as failure:
        redeem(first, code)
    assert failure.value.status_code == 422
    with Session() as db:
        stored = db.get(TeamInvite, record['id'])
        assert stored.code_hash == token_hash(code)
        assert db.get(TeamInvite, unlimited['id']).uses == 1
        original = db.scalar(select(TeamMember).where(TeamMember.user_id == first))
        assert original.active and original.invite_id == record['id']
        events = db.scalars(select(Audit).where(Audit.target_id == record['id'])).all()
        assert sorted(e.action for e in events) == ['invite.create', 'invite.redeem', 'invite.revoke']
        assert all(code not in str(e.detail) and stored.code_hash not in str(e.detail) for e in events)
    assert code not in admin.get(INVITES).text and code not in admin.get(MEMBERS).text


def test_invalid_expired_and_inactive_team_invites_never_grant_membership():
    admin, member = client(), client('member')
    visitor = member.get('/api/auth/me').json()['user']['id']
    user_id = account('not-joined')
    expired = invitation(admin, days=1)
    # Already a member. Redeeming the same team's code must not consume a place.
    assert redeem(visitor, expired['code']) == DEFAULT_TEAM_ID
    with Session.begin() as db:
        db.get(TeamInvite, expired['id']).expires_at = int(time.time())
    assert admin.get(INVITES).json()[0]['status'] == 'expired'
    with pytest.raises(HTTPException) as failure:
        redeem(user_id, expired['code'])
    assert failure.value.status_code == 422
    other = invitation(admin)
    with Session.begin() as db:
        db.get(Team, DEFAULT_TEAM_ID).active = False
    for code in ('unknown', other['code']):
        with pytest.raises(HTTPException) as failure:
            redeem(user_id, code)
        assert failure.value.status_code == 422
    with Session() as db:
        assert not db.scalar(select(TeamMember.id).where(TeamMember.user_id == user_id))
        assert sum(db.scalars(select(TeamInvite.uses))) == 0


def registration_state():
    with Session() as db:
        return {
            'users': set(db.scalars(select(User.id))),
            'sessions': set(db.scalars(select(AccountSession.id))),
            'members': set(db.scalars(select(TeamMember.id))),
            'uses': dict(db.execute(select(TeamInvite.id, TeamInvite.uses)).all()),
            'events': set(db.scalars(select(Audit.id).where(
                Audit.action.in_(['account.register', 'invite.redeem'])))),
        }


def test_register_requires_nonblank_username_password_and_invite():
    code = invitation(client(), max_uses=1)['code']
    payload = {'username': 'New.Reader', 'password': PASSWORD, 'invite': code, 'name': '旧客户端昵称'}
    before = registration_state()
    browser = TestClient(app)
    for field in ('username', 'password', 'invite'):
        missing = {k: v for k, v in payload.items() if k != field}
        for invalid in (missing, {**payload, field: ''}, {**payload, field: '  \t '}):
            response = browser.post(REGISTER, json=invalid)
            assert response.status_code == 422
            assert PASSWORD not in response.text and code not in response.text
    assert not browser.cookies.get('review_access')
    assert registration_state() == before


def test_unusable_registration_invites_leave_no_user_session_membership_or_usage():
    admin, browser = client(), TestClient(app)
    expired = invitation(admin, days=1)
    revoked = invitation(admin)
    exhausted = invitation(admin, max_uses=1)
    assert admin.post(f"{INVITES}/{revoked['id']}/revoke").is_success
    assert redeem(account('earlier'), exhausted['code']) == DEFAULT_TEAM_ID
    with Session.begin() as db:
        db.get(TeamInvite, expired['id']).expires_at = int(time.time())
    before = registration_state()
    payload = {'username': 'RetryLater', 'password': PASSWORD}
    for code, status in [('bad-invite', 422), (expired['code'], 422), (revoked['code'], 422),
                         (exhausted['code'], 409)]:
        response = browser.post(REGISTER, json={**payload, 'invite': code})
        assert response.status_code == status, response.text
        assert code not in response.text and PASSWORD not in response.text
        assert not browser.cookies.get('review_access')
        assert registration_state() == before
    valid = invitation(admin, max_uses=1)
    assert browser.post(REGISTER, json={**payload, 'invite': valid['code']}).is_success
    assert registration_state()['uses'][valid['id']] == 1


@pytest.mark.parametrize('username,legacy_fields', [
    ('New.Reader-7', {}),
    ('Coast' + 'a' * 59, {'name': '旧客户端昵称'}),
])
def test_register_preserves_username_case_as_initial_nickname_and_ignores_legacy_name(username, legacy_fields):
    admin, browser = client(), TestClient(app)
    record = invitation(admin, max_uses=2)
    credentials = {'username': username, 'password': PASSWORD}
    response = browser.post(REGISTER, json={**credentials, **legacy_fields, 'invite': ' ' + record['code'] + ' '})
    assert response.is_success, response.text
    state = response.json()
    user = state['user']
    assert user['username'] == username.lower() and user['name'] == username
    assert state['account'] and user['role'] == 'member' and not user['is_super_admin']
    assert state['teams'] == [state['team']] and state['team']['id'] == DEFAULT_TEAM_ID
    assert not state['team']['can_manage'] and not browser.cookies.get('review_session')
    assert browser.get('/api/entries').is_success and browser.get('/api/audit').status_code == 403
    with Session() as db:
        stored = db.get(User, user['id'])
        assert (stored.username, stored.name) == (username.lower(), username)
        member = db.scalars(select(TeamMember).where(TeamMember.user_id == user['id'])).one()
        assert member.team_id == DEFAULT_TEAM_ID and member.active and member.invite_id == record['id']
        assert db.get(TeamInvite, record['id']).uses == 1
    before = registration_state()
    duplicate = {**credentials, 'username': username.upper(), 'invite': record['code']}
    assert TestClient(app).post(REGISTER, json=duplicate).status_code == 409
    assert registration_state() == before
    browser.headers['X-CSRF-Token'] = state['csrf']
    assert browser.post('/api/auth/name', json={'name': '新昵称'}).is_success
    assert admin.get(INVITES).json()[0]['members'] == [{'id': user['id'], 'name': '新昵称'}]
    login = TestClient(app).post('/api/auth/sign-in', json=credentials).json()['user']
    assert (login['id'], login['username'], login['name']) == (user['id'], username.lower(), '新昵称')


def test_registration_and_rejoining_use_the_same_membership_without_leaving_partial_accounts():
    promote_super_admin()
    admin, browser = client(), TestClient(app)
    profile = {'username': 'personal', 'password': PASSWORD}
    code = invitation(admin, max_uses=1)['code']
    registration = browser.post(REGISTER, json={**profile, 'invite': code})
    assert registration.is_success, registration.text
    person = registration.json()['user']['id']
    assert registration.json()['team']['id'] == DEFAULT_TEAM_ID
    browser.headers['X-CSRF-Token'] = registration.json()['csrf']
    again = browser.post('/api/auth/join', json={'code': code})
    assert again.is_success, again.text
    browser.headers['X-CSRF-Token'] = again.json()['csrf']
    assert admin.get(INVITES).json()[0]['uses'] == 1
    assert admin.patch(f'{MEMBERS}/{person}', json={'active': False}).is_success
    session = browser.get('/api/auth/me').json()
    assert session['team'] is None and session['teams'] == [] and session['user']['id'] == person
    assert browser.get('/api/settings').status_code == 403
    browser = TestClient(app)
    login = browser.post('/api/auth/sign-in', json=profile).json()
    assert login['user']['id'] == person and login['teams'] == [] and login['team'] is None
    browser.headers['X-CSRF-Token'] = login['csrf']
    new = invitation(admin)
    assert browser.post('/api/auth/join', json={'code': new['code']}).status_code == 403
    second = admin.post('/api/teams', json={'name': '第二组', 'slug': 'second'}).json()
    other = enter_team('second', 'admin')
    joined = browser.post('/api/auth/join', json={'code': invitation(other)['code']}).json()
    assert joined['user']['id'] == person and joined['team']['id'] == second['id']
    assert joined['teams'] == [joined['team']]
    browser.headers['X-CSRF-Token'] = joined['csrf']
    assert admin.patch(f'{MEMBERS}/{person}', json={'active': True}).is_success
    session = browser.get('/api/auth/me').json()
    assert session['team']['id'] == second['id']
    assert {t['id'] for t in session['teams']} == {DEFAULT_TEAM_ID, second['id']}
    switched = browser.post('/api/auth/switch', json={'team_id': DEFAULT_TEAM_ID})
    assert switched.is_success and switched.json()['team']['id'] == DEFAULT_TEAM_ID
    assert browser.get('/api/settings').is_success
    with Session() as db:
        assert db.get(TeamInvite, new['id']).uses == 0


def test_member_disable_is_local_to_team_and_never_revives_revoked_sessions():
    admin = client()
    target = account('shared')
    initial = invitation(admin)
    assert redeem(target, initial['code']) == DEFAULT_TEAM_ID
    second = invitation(admin)
    with Session.begin() as db:
        other = Team(slug='second', name='另一团队')
        db.add(other)
        db.flush()
        ensure_member(db, other.id, target)
        for team_id in (DEFAULT_TEAM_ID, other.id):
            db.add(AccountSession(id=token_hash(team_id), user_id=target, team_id=team_id,
                                  csrf='test', expires=int(time.time()) + 86400))
    url = f'{MEMBERS}/{target}'
    assert admin.patch(url, json={'active': False, 'role': 'admin'}).status_code == 422
    disabled = admin.patch(url, json={'active': False}).json()
    assert not disabled['active'] and disabled['invite_id'] == initial['id']
    assert disabled['account_active'] and disabled['has_membership']
    with Session() as db:
        assert db.get(User, target).active
        assert db.get(AccountSession, token_hash(DEFAULT_TEAM_ID)).team_id is None
        assert db.get(AccountSession, token_hash(other.id)).team_id == other.id
        assert db.scalar(select(TeamMember.active).where(
            TeamMember.user_id == target, TeamMember.team_id == other.id))
    with pytest.raises(HTTPException) as failure, Session.begin() as db:
        ensure_member(db, DEFAULT_TEAM_ID, target)
    assert failure.value.status_code == 403
    for code in (initial['code'], second['code']):
        with pytest.raises(HTTPException) as failure:
            redeem(target, code)
        assert failure.value.status_code == 403
    assert admin.patch(url, json={'active': True}).json()['active']
    assert redeem(target, second['code']) == DEFAULT_TEAM_ID
    with Session() as db:
        assert db.get(AccountSession, token_hash(DEFAULT_TEAM_ID)).team_id is None
        assert db.get(TeamInvite, second['id']).uses == 0
        assert db.get(TeamInvite, initial['id']).uses == 1
    with Session.begin() as db:
        db.get(User, target).active = False
    assert admin.patch(url, json={'active': True}).status_code == 409
    with pytest.raises(HTTPException) as failure:
        redeem(target, second['code'])
    assert failure.value.status_code == 403


def test_disabled_members_stay_signed_in_but_must_reselect_the_team_after_reactivation():
    admin, member = client(), client('member')
    target = member.get('/api/auth/me').json()['user']['id']
    row = next(r for r in admin.get(MEMBERS).json() if r['id'] == target)
    assert row['role'] == 'member' and row['joined_at'] and 'passcode_member' not in row
    url = f'{MEMBERS}/{target}'
    for active in (False, True):
        assert admin.patch(url, json={'active': active}).is_success
        state = member.get('/api/auth/me').json()
        assert state['user']['id'] == target and state['team'] is None
        assert member.get('/api/entries').status_code == 403
        selected = member.post('/api/auth/switch', json={'team_id': DEFAULT_TEAM_ID})
        assert selected.status_code == (200 if active else 403)
    assert member.get('/api/entries').is_success


def test_only_current_team_members_and_grants_are_visible_even_to_super_admin():
    actor = promote_super_admin()
    admin = client()
    other_member, delegate = account('other-member'), account('delegate')
    with Session.begin() as db:
        team = Team(slug='another', name='另一团队')
        db.add(team)
        db.flush()
        db.get(User, delegate).role = 'admin'
        db.add(TeamAdmin(team_id=DEFAULT_TEAM_ID, user_id=delegate))
        ensure_member(db, team.id, other_member)
    other = enter_team('another', 'admin')
    private = invitation(other)
    assert admin.get(INVITES).json() == []
    assert admin.post(f"{INVITES}/{private['id']}/revoke").status_code == 404
    assert other.get(INVITES).json()[0]['status'] == 'active'
    rows = {row['id']: row for row in admin.get(MEMBERS).json()}
    assert other_member not in rows
    assert rows[delegate]['role'] == 'admin' and not rows[delegate]['has_membership']
    assert rows[actor]['role'] == 'admin' and rows[actor]['is_super_admin']
    assert admin.patch(f'{MEMBERS}/{other_member}', json={'active': False}).status_code == 404
    for protected in (actor, delegate):
        assert admin.patch(f'{MEMBERS}/{protected}', json={'active': False}).status_code == 403
    with Session() as db:
        assert db.scalar(select(TeamMember.active).where(TeamMember.user_id == other_member))


def test_two_accounts_racing_for_final_place_create_exactly_one_membership():
    admin = client()
    invite = invitation(admin, max_uses=1)
    users = (account('a-member'), account('b-member'))
    start = Barrier(2)

    def join(user_id):
        start.wait(timeout=15)
        try:
            return redeem(user_id, invite['code'])
        except HTTPException as exc:
            return exc.status_code

    with ThreadPoolExecutor(max_workers=2) as executor:
        assert set(executor.map(join, users)) == {DEFAULT_TEAM_ID, 409}
    result, = admin.get(INVITES).json()
    assert result['uses'] == len(result['members']) == 1
    with Session() as db:
        assert db.scalars(select(TeamMember.user_id).where(TeamMember.user_id.in_(users))).all() == [
            result['members'][0]['id']]


def test_two_registrations_for_last_place_in_nondefault_team_only_create_the_winner():
    promote_super_admin()
    team = client().post('/api/teams', json={'slug': 'second', 'name': '第二组'}).json()
    other = enter_team('second', 'admin')
    record = invitation(other, max_uses=1)
    start = Barrier(2)

    def register(username):
        browser = TestClient(app)
        start.wait(timeout=15)
        result = browser.post(REGISTER, json={'username': username, 'password': PASSWORD, 'invite': record['code']})
        if not result.is_success:
            assert not browser.cookies.get('review_access')
        return result

    usernames = ('first-new', 'second-new')
    with ThreadPoolExecutor(max_workers=2) as executor:
        results = list(executor.map(register, usernames))
    assert sorted(r.status_code for r in results) == [200, 409]
    winner, = (r.json() for r in results if r.is_success)
    assert winner['team']['id'] == team['id'] and winner['teams'] == [winner['team']]
    with Session() as db:
        assert db.scalars(select(User.id).where(User.username.in_(usernames))).all() == [winner['user']['id']]
        membership = db.scalars(select(TeamMember).where(TeamMember.invite_id == record['id'])).one()
        assert membership.user_id == winner['user']['id'] and membership.team_id == team['id']
        assert db.get(TeamInvite, record['id']).uses == 1
