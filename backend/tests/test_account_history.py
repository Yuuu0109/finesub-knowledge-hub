"""A legacy passphrase identity owns its history, even after account upgrade."""
from fastapi.testclient import TestClient
import pytest
from sqlalchemy import select

from app import native
from app.db import Audit, DEFAULT_TEAM_ID, Entry, Release, Revision, Session, Team, TeamMember, User, init_db, uid
from app.main import app
from app.services import sync_default_workspace
from app.share_receipts import ShareCorpus
from app.structured_push import StructuredPush
from test_contributions import DOC, send, stamps
from test_quick import answer
from test_share_receipts import PROFILE, bundle, publish_one, receipt, submit
from test_structured_push import RECEIPTS, bundle as simple_bundle, projection
from test_teams import TEAM_B_PASS, enter_team, promote_super_admin
from test_workflow import PASSWORD, approve, client, isolated_database, latest, upload


NAME = '海边的投稿人'
LOGIN = {'username': 'coast_author', 'password': PASSWORD}


def auth(browser, action, **body):
    response = browser.post('/api/auth/' + action, json=body)
    assert response.is_success, response.text
    session = response.json()
    browser.headers['X-CSRF-Token'] = session['csrf']
    return session


def invite(admin):
    result = admin.post('/api/team/invites', json={'max_uses': 1, 'days': 1})
    assert result.is_success, result.text
    return result.json()['code']


def assert_inaccessible(browser, push):
    assert browser.get(RECEIPTS + '/' + push['id']).status_code == 404
    assert not browser.get(RECEIPTS).json()['items']


def original_member(admin):
    assert admin.put('/api/settings', json={'name': '旧团队', 'profile': PROFILE}).is_success
    browser = client('member')
    assert browser.post('/api/auth/name', json={'name': NAME}).is_success
    return browser


def upgrade_and_return(browser, push, before):
    owner = push['user_id']
    assert browser.get('/api/auth/me').json()['user']['id'] == owner
    # The old admin overlay may link review votes for deduplication. It
    # must neither grant access to the visitor's receipts nor change owner.
    admin = auth(browser, 'login', username='admin', password=PASSWORD)
    assert admin['user']['id'] != owner
    assert_inaccessible(browser, push)
    assert auth(browser, 'logout')['user']['id'] == owner
    assert receipt(browser, push) == before

    stale = TestClient(app)
    stale.cookies.update(browser.cookies)
    upgraded = auth(browser, 'upgrade', name=NAME, **LOGIN)
    assert upgraded['account'] and upgraded['user']['id'] == owner
    assert upgraded['team']['id'] == DEFAULT_TEAM_ID
    assert receipt(browser, push) == before
    assert stale.get(RECEIPTS + '/' + push['id']).status_code == 401
    assert browser.post('/api/auth/leave').is_success
    assert browser.get(RECEIPTS).status_code == 401

    fresh = TestClient(app)
    signed_in = auth(fresh, 'sign-in', **LOGIN)
    assert signed_in['account'] and signed_in['user']['id'] == owner
    assert signed_in['team']['id'] == DEFAULT_TEAM_ID
    assert receipt(fresh, push) == before
    return fresh


def historical_release(admin, push):
    """Model a previously published database with no installed engine."""
    publisher = admin.get('/api/auth/me').json()['user']['id']
    with Session.begin() as db:
        team = db.get(Team, DEFAULT_TEAM_ID)
        record = db.get(StructuredPush, push['id'])
        revision = db.get(Revision, record.revision_id)
        release = Release(name='历史版本', profile=team.profile, team_id=team.id, author_id=publisher, status='ready',
                          snapshot={revision.entry_id: revision.id}, changes=[revision.id])
        corpus = ShareCorpus(team_id=team.id, corpus_id=uid(), server_rev=1, chain_hash='1' * 64,
                             anchors={}, state_digest='2' * 64, store=b'opaque historical bytes')
        db.add_all([release, corpus])
        db.flush()
        db.get(Entry, revision.entry_id).published_revision = revision.id
        team.latest_release = record.release_id = release.id
        sync_default_workspace(db, team)
        record.receipt = {'status': 'published', 'team_id': team.id, 'corpus_id': corpus.corpus_id,
                          'release_id': release.id, 'revision_id': revision.id, 'digest': record.digest,
                          'idempotency_key': record.idempotency_key, 'base_rev': record.bundle['base_rev'],
                          'assigned': {'n1': uid()}, 'queue_id': uid(), 'server_rev': corpus.server_rev}


def test_upgrade_preserves_old_receipt_versions_reviews_and_author_without_engine(projection):
    admin = client()
    member = original_member(admin)
    for content in (DOC, DOC.replace('车站', '街道')):
        result = send(member, content, stamps=stamps(send(member, content)))
        assert result.is_success, result.text
    row = latest(admin)
    url = '/api/entries/' + row['entry_id']
    comment = member.post(url + '/reviews', json={
        'revision_id': row['id'], 'verdict': 'evidence', 'body': '附上原始出处。'})
    assert comment.is_success, comment.text
    history = member.get(url).json()
    assert len(history['versions']) == 2 and history['reviews'][0]['id'] == comment.json()['id']
    push = submit(admin, member, simple_bundle())
    historical_release(admin, push)
    previous = receipt(member, push)
    # Before account support this visitor had only an access session. Keep
    # that session, the published corpus and all author references intact.
    membership = select(TeamMember).where(TeamMember.team_id == DEFAULT_TEAM_ID,
                                          TeamMember.user_id == push['user_id'])
    with Session.begin() as db:
        if existing := db.scalar(membership):
            db.delete(existing)
    init_db()
    with Session.begin() as db:
        assert db.scalars(membership).one().active
    fresh = upgrade_and_return(member, push, previous)
    init_db()
    assert receipt(fresh, push) == previous
    after = fresh.get(url).json()
    assert after['versions'] == history['versions'] and after['reviews'] == history['reviews']
    assert {version['author_id'] for version in after['versions']} == {push['user_id']}
    assert after['reviews'][0]['author_id'] == push['user_id']
    with Session.begin() as db:
        assert db.scalars(membership).one().active
        record = db.get(StructuredPush, push['id'])
        assert record.author_id == db.get(Revision, record.revision_id).author_id == push['user_id']
        assert record.receipt == previous
        assert db.get(ShareCorpus, DEFAULT_TEAM_ID).store == b'opaque historical bytes'
        assert db.scalar(select(Audit.actor_id).where(
            Audit.action == 'contribution.submit', Audit.target_id == record.revision_id)) == push['user_id']

    # The same access passphrase and display name identify a different
    # visitor. Even an invited account using the same password is unrelated.
    other = client('member')
    assert other.post('/api/auth/name', json={'name': NAME}).is_success
    assert_inaccessible(other, push)
    account = TestClient(app)
    joined = auth(account, 'register', username='other_author', name=NAME, password=PASSWORD, invite=invite(admin))
    assert joined['user']['id'] != push['user_id'] and joined['team']['id'] == DEFAULT_TEAM_ID
    assert_inaccessible(account, push)
    assert receipt(fresh, push) == previous


@pytest.mark.skipif(not native.configured(PROFILE), reason='Requires pinned FineSub 0.10.0')
def test_same_author_isolated_across_teams_after_real_publication_upgrade_and_relogin():
    admin = client()
    member = original_member(admin)
    original = submit(admin, member, bundle())
    publish_one(admin, original)
    first = receipt(member, original)
    author = upgrade_and_return(member, original, first)

    promote_super_admin()
    response = admin.post('/api/teams', json={'slug': 'team-b', 'name': '第二组',
                                              'profile': PROFILE, 'passphrase': TEAM_B_PASS})
    assert response.is_success, response.text
    other_admin = enter_team('team-b', TEAM_B_PASS, 'admin')
    joined = auth(author, 'join', code=invite(other_admin))
    team_b = response.json()['id']
    assert {t['id'] for t in joined['teams']} == {DEFAULT_TEAM_ID, team_b}
    assert joined['team']['id'] == team_b
    assert_inaccessible(author, original)
    # Same author, same bundle and same client key, but a separate team.
    other = submit(other_admin, author, bundle())
    publish_one(other_admin, other)
    second = receipt(author, other)
    assert other['user_id'] == original['user_id'] and other['idempotency_key'] == original['idempotency_key']
    assert first['corpus_id'] != second['corpus_id'] and first['assigned'] != second['assigned']
    assert author.post('/api/auth/leave').is_success
    author = TestClient(app)
    assert auth(author, 'sign-in', **LOGIN)['user']['id'] == original['user_id']
    for visible, hidden, expected in [(original, other, first), (other, original, second)] * 2:
        switched = auth(author, 'switch', team_id=visible['team_id'])
        assert switched['user']['id'] == original['user_id']
        assert author.get('/api/auth/me').json()['team']['id'] == visible['team_id']
        row, = author.get(RECEIPTS).json()['items']
        assert row['id'] == visible['id'] and row['release_id'] == expected['release_id']
        assert receipt(author, visible) == expected
        assert author.get(RECEIPTS + '/' + hidden['id']).status_code == 404


@pytest.mark.parametrize('legacy_binding', [False, True])
def test_upgrade_scopes_review_deduplication_to_the_original_team(legacy_binding):
    manager_id = promote_super_admin()
    admin, browser = client(), client()
    visitor = auth(browser, 'logout')['user']['id']
    with Session.begin() as db:
        old = db.get(User, visitor)
        assert old.review_as_id == manager_id and old.review_as_team_id == DEFAULT_TEAM_ID
        if legacy_binding:
            old.review_as_team_id = None  # Old rows predate the team column.
    upload(admin)
    original = latest(admin)
    card = client('member').get('/api/quick/cards').json()['items'][0]
    assert browser.get('/api/quick/cards').json()['total'] == 0
    assert browser.post('/api/quick/vote', json=answer(card)).status_code == 403
    assert auth(browser, 'upgrade', name=NAME, **LOGIN)['user']['id'] == visitor
    with Session() as db:
        assert db.get(User, visitor).review_as_team_id == DEFAULT_TEAM_ID
    assert browser.post('/api/quick/vote', json=answer(card)).status_code == 403
    comment = {'revision_id': original['id'], 'verdict': 'changes', 'body': '请复核。'}
    assert browser.post(f"/api/entries/{original['entry_id']}/reviews", json=comment).is_success
    assert latest(admin)['review_count'] == admin.get('/api/quick/queue').json()['items'][0]['issue'] == 0

    # The same two users in another team are independent reviewers. An
    # objection must reopen an approved draft and count exactly once.
    team = admin.post('/api/teams', json={'slug': 'team-b', 'name': '第二组',
                                          'profile': 'legacy-preserve', 'passphrase': TEAM_B_PASS})
    assert team.is_success, team.text
    second = enter_team('team-b', TEAM_B_PASS, 'admin')
    auth(browser, 'join', code=invite(second))
    upload(second)
    entry = latest(second)
    card = browser.get('/api/quick/cards').json()['items'][0]
    assert browser.post('/api/quick/vote', json=answer(card)).is_success
    assert second.get('/api/quick/queue').json()['items'][0]['ok'] == 1
    approve(second, entry)
    comment['revision_id'] = entry['id']
    changed = browser.post(f"/api/entries/{entry['entry_id']}/reviews", json=comment)
    assert changed.is_success and changed.json()['status'] == 'pending'
    assert latest(second)['review_count'] == second.get('/api/quick/queue').json()['items'][0]['issue'] == 1
    auth(browser, 'switch', team_id=DEFAULT_TEAM_ID)
    assert browser.get('/api/quick/cards').json()['total'] == 0
