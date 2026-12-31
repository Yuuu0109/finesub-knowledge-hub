"""Exercise FineSub's actual push, lease, verdict, status and history chain."""
from contextlib import closing
import io
import json
import sqlite3
import zipfile

import pytest
from sqlalchemy import select

from app import compat, native
from app.db import Audit, DEFAULT_TEAM_ID, Release, Session, Team
from app.share_receipts import ShareCorpus
from app.structured_push import StructuredPush
from app.worker import run_once
from test_contributions import send, stamps
from test_push_native import fixture_bundle
from test_teams import TEAM_B_PASS, enter_team, promote_super_admin
from test_workflow import approve, client, isolated_database, latest

PROFILE = 'finesub-0.10.0'
NOTES = '已核对本次提交\n共享例外：对应原文由管理员逐行核对，节目源未公开'
pytestmark = pytest.mark.skipif(not native.configured(PROFILE), reason='Requires pinned FineSub 0.10.0')


def bundle(*, extra=False, key='provided-by-two-independent-members'):
    nodes = [{'handle': 'n1', 'kind': 'subject', 'payload': {
        'surface': '海岸', 'category': 'common', 'intro': '合成地点。', 'entry_type': '其他'}},
        {'handle': 'n2', 'kind': 'note', 'payload': {'text': '晴天'}}]
    if extra:
        nodes.append({'handle': 'n3', 'kind': 'note', 'payload': {'text': '在这里散步'}})
    return {'schema': 1, 'base_rev': 12, 'idempotency_key': key, 'nodes': nodes,
            'items': [{'field': 'aliases', 'node': 'n1', 'value': '沙滩', 'handle': 'i1'}],
            'memberships': [{'parent': 'n1', 'child': node['handle'], 'section': '背景', 'order_key': i}
                            for i, node in enumerate(nodes[1:], 1)]}


def submit(admin, member, graph, base=''):
    wire = json.dumps(graph).encode()
    preview = send(member, wire, base, name='coast.finesub.json')
    result = send(member, wire, base, stamps(preview), name='coast.finesub.json')
    assert result.is_success, result.text
    push, = result.json()['pushes']
    entry = latest(admin)
    assert entry['id'] == push['revision_id']
    approve(admin, entry)
    return push


def publish_one(admin, push, notes=NOTES, *, failed=False):
    response = admin.post('/api/releases', json={
        'name': '隔离发布', 'revision_ids': [push['revision_id']], 'notes': notes})
    assert response.is_success, response.text
    assert run_once()
    row = admin.get('/api/releases').json()[0]
    assert row['id'] == response.json()['id']
    assert row['status'] == ('failed' if failed else 'ready'), row['report']
    return row


def receipt(member, push):
    response = member.get('/api/contributions/receipts/' + push['id'])
    assert response.is_success, response.text
    return response.json()['receipt']


def test_two_authors_approved_on_same_subject_get_stable_official_assignments(tmp_path):
    admin, first, second = client(), client('member'), client('member')
    assert admin.put('/api/settings', json={'name': '隔离', 'profile': PROFILE}).is_success
    a = submit(admin, first, bundle())
    endpoint = '/api/contributions/receipts/' + a['id']
    assert first.get(endpoint).status_code == 409
    assert second.get(endpoint).status_code == 404
    failed = publish_one(admin, a, '已审批，但没有明确共享例外', failed=True)
    assert '共享例外' in str(failed['report'])
    with Session.begin() as db:
        assert db.get(Team, DEFAULT_TEAM_ID).latest_release is None
        assert db.get(ShareCorpus, DEFAULT_TEAM_ID) is None
        assert db.get(StructuredPush, a['id']).receipt is None
        assert db.get(Release, failed['id']).nonoka_bundle is None
    one = publish_one(admin, a)
    old = receipt(first, a)
    assert old['status'] == 'published' and old['server_rev'] == 1 and old['base_rev'] == 12
    assert old['digest'] == a['digest'] and old['release_id'] == one['id']
    assert set(old['assigned']) == {'n1', 'n2', 'i1'}

    b = submit(admin, second, bundle(extra=True), one['id'])
    assert b['user_id'] != a['user_id']
    two = publish_one(admin, b)
    updated = receipt(second, b)
    assert updated['corpus_id'] == old['corpus_id'] and updated['server_rev'] == 2
    assert updated['assigned'].items() >= old['assigned'].items()
    assert updated['assigned']['n3'] not in old['assigned'].values()
    assert first.get(endpoint).json()['receipt'] == old
    assert second.get(endpoint).status_code == 404
    # A different member's identical submission is still reviewed and
    # published under a separate queue identity.
    c = submit(admin, first, bundle(extra=True, key='third-submission'), two['id'])
    publish_one(admin, c)
    identical = receipt(first, c)
    assert identical['assigned'] == updated['assigned'] and identical['server_rev'] == 3
    with Session.begin() as db:
        state = db.get(ShareCorpus, DEFAULT_TEAM_ID)
        path = tmp_path / 'private.sqlite'
        path.write_bytes(state.store)
        with closing(sqlite3.connect(path)) as conn:
            assert conn.execute("SELECT count(*) FROM nodes WHERE kind='subject'").fetchone()[0] == 1
            assert conn.execute('SELECT count(*) FROM contributors').fetchone()[0] == 2
            assert conn.execute('SELECT count(*) FROM share_chain').fetchone()[0] == 4
            assert conn.execute("SELECT count(*) FROM share_queue WHERE status='approved'").fetchone()[0] == 3
        audit = db.scalar(select(Audit).where(Audit.action == 'share.approve', Audit.target_id == b['id']))
        assert audit.actor_id and audit.detail['override'] in NOTES
        with zipfile.ZipFile(io.BytesIO(db.get(Release, two['id']).nonoka_bundle)) as z:
            assert 'share-server.sqlite' not in z.namelist()
            public = z.read('knowledge.sqlite')
            assert b'share_queue' not in public and b'contributors' not in public
            assert state.corpus_id.encode() not in public and b['user_id'].encode() not in public


def test_source_changed_after_approval_cannot_mint_an_assignment():
    admin, member = client(), client('member')
    assert admin.put('/api/settings', json={'name': '隔离', 'profile': PROFILE}).is_success
    push = submit(admin, member, bundle())
    with Session.begin() as db:
        row = db.get(StructuredPush, push['id'])
        row.bundle = bundle(extra=True)
    outcome = publish_one(admin, push, failed=True)
    assert '原始结构化投稿不一致' in str(outcome['report'])
    with Session.begin() as db:
        assert db.get(StructuredPush, push['id']).release_id is None
        assert db.get(ShareCorpus, DEFAULT_TEAM_ID) is None


def _inspect_release(admin, release, tmp_path):
    raw = admin.get(f'/api/releases/{release["id"]}/nonoka-bundle').content
    assert compat.digest(raw) == release['report']['nonoka_bundle_sha256']
    with zipfile.ZipFile(io.BytesIO(raw)) as archive:
        manifest = json.loads(archive.read(native.BUNDLE_MANIFEST))
        assert {name: compat.digest(archive.read(name)) for name in archive.namelist()
                if name != native.BUNDLE_MANIFEST} == manifest['files']
        expected_rev = release['report']['native']['native_rev']
        assert expected_rev == manifest['native_rev']
        assert json.loads(archive.read('rendered/.manifest.json'))['store_rev'] == expected_rev
        path = tmp_path / (release['id'] + '.sqlite')
        path.write_bytes(archive.read('knowledge.sqlite'))
    with closing(sqlite3.connect(path)) as conn:
        assert conn.execute('SELECT MAX(rev) FROM revisions').fetchone()[0] == expected_rev
        assert not conn.execute('SELECT 1 FROM evidence').fetchone()
        assert not conn.execute('SELECT 1 FROM events').fetchone()
        words = conn.execute("""
            SELECT kind, value, exact_enabled, fuzzy_enabled FROM item_versions
            JOIN items USING(item_id) JOIN nodes USING(local_id)
            WHERE field='misheard' AND valid_to_rev IS NULL ORDER BY kind""").fetchall()
        links = conn.execute("""
            SELECT src.kind, rel, dst.kind FROM link_versions
            JOIN nodes src ON src.local_id=source_id JOIN nodes dst ON dst.local_id=target_id
            WHERE valid_to_rev IS NULL ORDER BY src.kind""").fetchall()
        history = conn.execute('SELECT * FROM revisions ORDER BY rev').fetchall()
    return words, links, history


def _rollback(admin, target, parent):
    result = admin.post('/api/releases', json={
        'name': '恢复结构化数据', 'rollback_id': target['id'], 'expected_parent': parent['id']})
    assert result.is_success, result.text
    assert run_once()
    row = admin.get('/api/releases').json()[0]
    assert row['id'] == result.json()['id'] and row['status'] == 'ready', row['report']
    return row


def test_misheard_and_links_are_published_once_and_reversible_without_new_receipts(tmp_path):
    admin, first, second = client(), client('member'), client('member')
    assert admin.put('/api/settings', json={'name': '隔离', 'profile': PROFILE}).is_success
    baseline = fixture_bundle()
    baseline['items'] = [item for item in baseline['items'] if item['field'] != 'misheard']
    a = submit(admin, first, baseline)
    one = publish_one(admin, a)
    assert not one['report']['native'].get('extra_digests')
    graph = fixture_bundle()
    graph['links'] = [{'source': 'n3', 'target': 'n2', 'rel': 'see_also'}]
    b = submit(admin, second, graph, one['id'])
    two = publish_one(admin, b)
    mapped = receipt(second, b)
    assert set(mapped['assigned']) == {'n1', 'n2', 'n3', 'i1', 'i2', 'i3'}
    assert two['report']['native']['structured_changes'] == {'misheard': 1, 'links': 1}
    extra = two['report']['native']['extra_digests']
    assert list(extra) == ['common/月湾.md']
    expected = ([('term', '路那', 1, 0)], [('term', 'see_also', 'note')])
    current = _inspect_release(admin, two, tmp_path)
    assert current[:2] == expected

    c = submit(admin, first, dict(graph, idempotency_key='retry-as-other-member'), two['id'])
    three = publish_one(admin, c)
    assert receipt(first, c)['assigned'] == mapped['assigned']
    assert three['report']['native']['structured_changes'] == {'misheard': 0, 'links': 0}
    assert _inspect_release(admin, three, tmp_path) == current
    # Omitting a field in the next push must not implicitly withdraw it.
    d = submit(admin, second, dict(baseline, idempotency_key='omit'), three['id'])
    four = publish_one(admin, d)
    assert four['report']['native']['extra_digests'] == extra
    assert _inspect_release(admin, four, tmp_path) == current
    with Session.begin() as db:
        digest = db.get(ShareCorpus, DEFAULT_TEAM_ID).state_digest
    withdrawn = _rollback(admin, one, four)
    assert not withdrawn['report']['native'].get('extra_digests')
    removed = _inspect_release(admin, withdrawn, tmp_path)
    assert removed[:2] == ([], [])
    assert removed[2][:-1] == current[2]
    restored = _rollback(admin, two, withdrawn)
    assert restored['report']['native']['extra_digests'] == extra
    after = _inspect_release(admin, restored, tmp_path)
    assert after[:2] == expected
    assert after[2][:-1] == removed[2]
    assert receipt(second, b) == mapped
    with Session.begin() as db:
        assert db.get(ShareCorpus, DEFAULT_TEAM_ID).state_digest == digest
        assert len(db.scalars(select(StructuredPush)).all()) == 4


def test_private_corpus_is_scoped_to_team_and_committed_only_after_archive(monkeypatch):
    admin, member = client(), client('member')
    assert admin.put('/api/settings', json={'name': '隔离', 'profile': PROFILE}).is_success
    a = submit(admin, member, bundle())
    make_zip = compat.make_zip

    def fail_archive(files):
        if 'manifest.json' in files and 'reviews.json' in files:
            raise ValueError('模拟归档失败')
        return make_zip(files)

    with monkeypatch.context() as env:
        env.setattr(compat, 'make_zip', fail_archive)
        failed = publish_one(admin, a, failed=True)
        assert '模拟归档失败' in str(failed['report'])
    with Session.begin() as db:
        assert db.get(ShareCorpus, DEFAULT_TEAM_ID) is None
        assert db.get(Release, failed['id']).nonoka_bundle is None
        assert db.get(Team, DEFAULT_TEAM_ID).latest_release is None
        assert db.get(StructuredPush, a['id']).receipt is None
        assert not db.scalar(select(Audit).where(Audit.action == 'share.approve'))
    publish_one(admin, a)
    one = receipt(member, a)

    promote_super_admin()
    created = admin.post('/api/teams', json={'slug': 'team-b', 'name': '第二组',
                                            'profile': PROFILE, 'passphrase': TEAM_B_PASS})
    assert created.is_success, created.text
    other_admin, other = enter_team('team-b', TEAM_B_PASS, 'admin'), enter_team('team-b', TEAM_B_PASS)
    b = submit(other_admin, other, bundle())
    publish_one(other_admin, b)
    two = receipt(other, b)
    assert one['team_id'] != two['team_id']
    assert one['corpus_id'] != two['corpus_id']
    assert one['server_rev'] == two['server_rev'] == 1
    assert set(one['assigned'].values()).isdisjoint(two['assigned'].values())
    assert other.get('/api/contributions/receipts/' + a['id']).status_code == 404
    with Session.begin() as db:
        assert db.get(ShareCorpus, DEFAULT_TEAM_ID).corpus_id == one['corpus_id']
        assert db.get(ShareCorpus, two['team_id']).corpus_id == two['corpus_id']
