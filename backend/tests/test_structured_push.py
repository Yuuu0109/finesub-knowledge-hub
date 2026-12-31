"""Team API boundaries for a FineSub push, from preview to the author's receipt."""
from concurrent.futures import ThreadPoolExecutor
from contextlib import closing
import json
import os
import sqlite3
import subprocess
import sys

from fastapi.testclient import TestClient
import pytest
from sqlalchemy import select

from app import compat, native, structured_push
from app.db import DEFAULT_TEAM_ID, Entry, Release, Revision, Session, Team
from app.main import app
from app.services import compensate, sync_default_workspace
from app.structured_push import StructuredPush
from app.worker import run_once
from test_contributions import PROFILE, send, stamps
from test_teams import TEAM_B_PASS, enter_team, promote_super_admin
from test_workflow import ROOT, approve, client, document, isolated_database, latest


NAME = '分享.finesub.json'
RECEIPTS = '/api/contributions/receipts'


def bundle(title='星', key='local-1', handle='n1'):
    payload = {'category': 'common', 'surface': title, 'intro': '合成资料。', 'entry_type': '游戏'}
    return {'schema': 1, 'base_rev': 1, 'idempotency_key': key,
            'nodes': [{'kind': 'subject', 'handle': handle, 'payload': payload}]}


def push(c, data, selected=None, base='', extra=None):
    return send(c, json.dumps(data), base=base, name=NAME, stamps=selected, extra=extra)


@pytest.fixture
def admin():
    c = client()
    result = c.put('/api/settings', json={'name': '隔离', 'profile': PROFILE})
    assert result.is_success, result.text
    return c


@pytest.fixture
def projection(monkeypatch):
    # Exercise the API without requiring the pinned engine. Native admission
    # and real release jobs are covered separately below.
    def project(bundles):
        records = {}
        for b in bundles:
            payload = b['nodes'][0]['payload']
            path = 'common/' + payload['surface'] + '.md'
            records[path] = {
                'content': '# ' + payload['surface'] + '\n' + payload['intro'] + '\n',
                'kind': payload['entry_type'], 'digest': compat.digest(json.dumps(b['nodes'])),
                'bundle': {**b, 'items': [], 'claim_summaries': [], 'links': [], 'memberships': []}}
        return records
    monkeypatch.setattr(structured_push, 'project_bundles', project)
    monkeypatch.delenv(native.SOURCES[PROFILE], raising=False)


def test_standalone_init_registers_both_tables_for_new_and_existing_databases(tmp_path):
    for existing in (False, True):
        path = tmp_path / f'upgrade-{existing}.db'
        if existing:
            with closing(sqlite3.connect(path)) as conn:
                conn.execute('CREATE TABLE saved (marker INTEGER)')
                conn.execute('INSERT INTO saved VALUES (42)')
                conn.commit()
        env = dict(os.environ, DATABASE_URL=f'sqlite:///{path}', REVIEW_DATA_DIR=str(tmp_path))
        subprocess.run([sys.executable, '-c', 'from app.db import init_db; init_db(); init_db()'],
                       cwd=ROOT / 'backend', env=env, check=True, timeout=60)
        with closing(sqlite3.connect(path)) as conn:
            tables = {r[0] for r in conn.execute("SELECT name FROM sqlite_master WHERE type='table'")}
            assert {'share_corpora', 'structured_pushes', 'revisions', 'teams'} <= tables
            if existing:
                assert conn.execute('SELECT marker FROM saved').fetchall() == [(42,)]


def test_file_limits_and_review_required(monkeypatch):
    admin = client()
    assert push(admin, bundle()).status_code == 422  # legacy-preserve
    assert admin.put('/api/settings', json={'name': '隔离', 'profile': PROFILE}).is_success
    assert TestClient(app).get(RECEIPTS).status_code == 401
    for text in ('[]', '[null]', '{"schema":1,"schema":2}', '[', b'\xff', json.dumps([{}] * 2001)):
        assert send(admin, text, name=NAME).status_code == 422
    assert send(admin, b'SQLite format 3', name='knowledge.sqlite').status_code == 422
    assert admin.post('/api/contributions/baseline', files={'file': (NAME, json.dumps(bundle()))}).status_code == 409
    monkeypatch.setattr(compat, 'MAX_TOTAL', 12)
    assert push(admin, bundle()).status_code == 422
    assert admin.get(RECEIPTS).json()['items'] == []


def test_batch_selection_digest_and_idempotency(admin, projection):
    member, other = client('member'), client('member')
    data = [bundle(), bundle('海', 'local-2')]
    response = push(member, data)
    choices = stamps(response)
    assert len(choices) == 2 and not response.json()['can_seed']
    counts = {'nodes': 1, 'claims': 0, 'items': 0, 'misheard_count': 0, 'links_count': 0}
    assert response.json()['items'][0]['push_summary'] == {**counts, 'misheard': [], 'links': [], 'labels': {}}
    assert not member.get(RECEIPTS).json()['items']
    assert not admin.get('/api/entries').json()['items']
    assert push(other, data, choices[:1]).status_code == 409
    assert push(member, data, choices[:1], extra={'source': '其他说明'}).status_code == 409
    assert push(member, bundle(handle='n2'), choices[:1]).status_code == 409
    assert push(member, bundle(key='other'), choices[:1]).status_code == 409
    assert push(member, [bundle(), bundle('海')]).status_code == 422
    assert push(member, [bundle(), bundle(key='other')]).status_code == 422

    result = member.post('/api/contributions/submit', files={'file': (NAME, json.dumps(data))},
                         data={'source': '测试资料', 'selection_json': json.dumps(choices[:1])})
    assert result.is_success, result.text
    submission, = result.json()['pushes']
    assert submission['id'] == submission['push_id']
    assert submission['digest'] == submission['bundle_digest']
    assert submission['user_id'] == member.get('/api/auth/me').json()['user']['id']
    assert submission['team_id'] == DEFAULT_TEAM_ID
    with Session() as db:
        record, = db.scalars(select(StructuredPush))
        rev, = db.scalars(select(Revision))
        assert rev.id == submission['revision_id'] == record.revision_id
        assert record.author_id == rev.author_id and record.source == '测试资料'
        assert record.bundle['nodes'] == data[0]['nodes'] and record.digest == submission['digest']
        assert rev.origin == {'format': 'FineSub Push', 'profile': PROFILE, 'base': None,
                              'push_id': record.id, 'summary': counts}
        assert rev.status == 'pending' and rev.kind == '游戏'
    replay = push(member, [dict(data[0], base_rev=2), data[1]], choices[:1])
    assert replay.json() == {**result.json(), 'created': 0, 'replayed': True}
    assert push(member, data, choices[:1], extra={'source': '其他说明'}).status_code == 409
    assert push(member, bundle(handle='n2')).status_code == 409
    assert push(member, bundle('海')).status_code == 409
    remainder = push(member, data)
    assert remainder.json()['duplicates'] == 1 and stamps(remainder) == choices[1:]
    assert push(member, data, choices[1:]).json()['created'] == 1
    assert len(member.get(RECEIPTS).json()['items']) == 2
    assert member.get(RECEIPTS + '?page=2').json() == {'page': 2, 'items': [], 'has_more': False}


def test_review_never_confirms_a_superseded_push(admin, projection):
    member, other = client('member'), client('member')
    data = bundle()
    selected = stamps(push(member, data))
    with ThreadPoolExecutor(max_workers=2) as pool:
        results = list(pool.map(lambda _: push(member, data, selected).json(), range(2)))
    assert sorted(r['created'] for r in results) == [0, 1]
    assert results[0]['pushes'] == results[1]['pushes']
    url = RECEIPTS + '/' + results[0]['pushes'][0]['id']
    assert member.get(url).status_code == 409
    assert admin.get(url).status_code == other.get(url).status_code == 404
    assert other.get(RECEIPTS).json()['items'] == []
    assert push(other, data).json()['items'][0]['errors']
    row = latest(admin)
    approve(admin, row)
    assert admin.get('/api/releases/candidates').json()[0]['structured_push']
    assert member.get(RECEIPTS).json()['items'][0]['status'] == 'approved'
    assert member.get(url).status_code == 409
    assert push(member, bundle(key='other')).json()['items'][0]['errors']
    edited = admin.post(f"/api/entries/{row['entry_id']}/revisions",
                        json={'base_revision': row['id'], 'content': '# 星\n管理员现场核实。\n'})
    assert edited.is_success, edited.text
    approve(admin, edited.json())
    assert not admin.get('/api/releases/candidates').json()[0]['structured_push']
    assert member.get(RECEIPTS).json()['items'][0]['status'] == 'superseded'
    assert member.get(url).status_code == 409


def test_one_author_cannot_reuse_another_teams_preview_or_receipt(admin, projection):
    promote_super_admin()
    result = admin.post('/api/teams', json={'slug': 'team-b', 'name': '第二组',
                                           'profile': PROFILE, 'passphrase': TEAM_B_PASS})
    assert result.is_success, result.text
    second = enter_team('team-b', TEAM_B_PASS, 'admin')
    data = bundle()
    first_preview = stamps(push(admin, data))
    assert push(second, data, first_preview).status_code == 409
    one, = push(admin, data, first_preview).json()['pushes']
    two, = push(second, data, stamps(push(second, data))).json()['pushes']
    assert one['user_id'] == two['user_id'] and one['team_id'] != two['team_id']
    assert one['push_id'] != two['push_id'] and one['idempotency_key'] == two['idempotency_key']
    assert second.get(RECEIPTS + '/' + one['id']).status_code == 404
    assert admin.get(RECEIPTS + '/' + two['id']).status_code == 404
    assert [r['id'] for r in second.get(RECEIPTS).json()['items']] == [two['id']]


def test_profile_change_blocks_only_incompatible_pushes(admin, projection):
    member = client('member')
    assert push(member, bundle(), stamps(push(member, bundle()))).is_success
    submitted = latest(admin)
    approve(admin, submitted)
    assert admin.put('/api/settings', json={'name': '旧版', 'profile': 'legacy-preserve'}).is_success
    markdown = document('彩舟')
    assert send(member, markdown, stamps=stamps(send(member, markdown))).is_success
    other = latest(admin)
    approve(admin, other)
    candidates = {r['id']: r for r in admin.get('/api/releases/candidates').json()}
    assert PROFILE in candidates[submitted['id']]['blockers'][0]
    assert not candidates[other['id']]['blockers']
    blocked = admin.post('/api/releases', json={'name': '误选旧版', 'revision_ids': [submitted['id']]})
    assert blocked.status_code == 409 and PROFILE in blocked.text
    assert admin.post('/api/releases', json={'name': '独立发布', 'revision_ids': [other['id']]}).is_success
    assert run_once()
    assert admin.get('/api/releases').json()[0]['status'] == 'ready'


def test_rollback_compares_released_native_state_instead_of_push_identity(admin, projection):
    member = client('member')
    author = admin.get('/api/auth/me').json()['user']['id']

    def version(row, extra=None):
        # Emulate immutable, worker-generated reports. No native IO here.
        with Session.begin() as db:
            team = db.get(Team, DEFAULT_TEAM_ID)
            native_report = {'extra_digests': {row['path']: compat.digest(extra)}} if extra else {}
            release = Release(name='已发布版本', team_id=team.id, profile=team.profile, status='ready',
                              parent_id=team.latest_release, author_id=author, report={'native': native_report},
                              snapshot={row['entry_id']: row['id']})
            db.add(release)
            db.flush()
            db.get(Entry, row['entry_id']).published_revision = row['id']
            team.latest_release = release.id
            sync_default_workspace(db, team)
            return release.id

    assert push(member, bundle(), stamps(push(member, bundle()))).is_success
    first_row = latest(admin)
    approve(admin, first_row)
    first = version(first_row)
    again = bundle(key='second')
    assert push(member, again, stamps(push(member, again, base=first)), first).is_success
    second_row = latest(admin)
    approve(admin, second_row)
    second = version(second_row, '误听词')
    url = f'/api/releases/{first}/rollback-preview'
    assert member.get(url).status_code == 403
    changed, = admin.get(url).json()['items']
    assert changed['native_extras_changed'] and changed['before'] == changed['after']
    assert changed['prior'] != changed['desired']

    # Same revision, different native graph. A difference must still be
    # reviewable. Conversely a new source alone does not change the graph.
    current = version(second_row)
    assert admin.get(url).status_code == 409
    url = f'/api/releases/{second}/rollback-preview'
    changed, = admin.get(url).json()['items']
    assert changed['native_extras_changed'] and changed['prior'] == changed['desired']
    request = admin.post('/api/releases', json={'name': '恢复误听词', 'rollback_id': second,
                                                'expected_parent': current})
    assert request.is_success, request.text
    with Session.begin() as db:
        release = db.get(Release, request.json()['id'])
        compensate(db, db.get(Team, DEFAULT_TEAM_ID), release)
        restored, = release.changes
        assert restored != second_row['id'] and release.snapshot[second_row['entry_id']] == restored
        assert db.get(Revision, restored).origin['restored_from'] == second_row['id']
    # The compensation has not yet been activated. Never overwrite this
    # pending change on a second request to restore the same metadata.
    assert admin.get(url).status_code == 409


@pytest.mark.skipif(not native.configured(PROFILE), reason='Requires pinned FineSub 0.10')
def test_non_markdown_additions_visible_in_preview_and_only_to_team_review_admins(admin):
    member, other = client('member'), client('member')
    data = bundle()
    data['nodes'].append({'handle': 'n2', 'kind': 'note', 'payload': {'text': '夏季出现'}})
    data['memberships'] = [{'parent': 'n1', 'child': 'n2', 'section': '背景', 'order_key': 1}]
    data['items'] = [{'handle': 'i1', 'node': 'n1', 'field': 'misheard', 'value': '心'}]
    data['links'] = [{'source': 'n2', 'rel': 'part_of', 'target': 'n1'}]
    # part_of requires two subjects, while one bundle has exactly one.
    assert push(member, data).status_code == 422
    data['links'][0]['rel'] = 'see_also'
    preview = push(member, data)
    selected = stamps(preview)
    summary = preview.json()['items'][0]['push_summary']
    assert summary == {'nodes': 2, 'items': 1, 'claims': 0, 'misheard_count': 1, 'links_count': 1,
                       'labels': {'1': '星', '2': '背景 · 夏季出现'},
                       'misheard': [{'node': 1, 'value': '心'}],
                       'links': [{'source': 2, 'rel': 'see_also', 'target': 1}]}
    assert push(member, data, selected).is_success
    row = latest(admin)
    url = '/api/entries/' + row['entry_id']
    assert admin.get(url).json()['entry']['push_summary'] == summary
    for c in (other, member):
        entry = c.get(url).json()['entry']
        assert 'push_summary' not in entry
        assert entry['origin']['summary'] == {'nodes': 2, 'items': 1, 'claims': 0,
                                              'misheard_count': 1, 'links_count': 1}
        assert c.get('/api/quick/queue').status_code == 403
    queued, = admin.get('/api/quick/queue').json()['items']
    assert queued['push_summary'] == summary and '误听词或内部关系待核对' in queued['risks']
    approve(admin, row)
    candidate, = admin.get('/api/releases/candidates').json()
    assert candidate['structured_push'] and candidate['push_summary'] == summary


@pytest.mark.skipif(not native.configured(PROFILE), reason='Requires pinned FineSub 0.10')
@pytest.mark.parametrize('team_profile', [PROFILE, 'finesub-0.9.0'])
def test_author_receives_verified_assignment_only_after_worker_publication(admin, team_profile):
    if not native.configured(team_profile):
        pytest.skip('Requires the selected team engine')
    assert admin.put('/api/settings', json={'name': '隔离', 'profile': team_profile}).is_success
    member, other = client('member'), client('member')
    data = bundle()
    assert push(member, dict(data, handle_map={'n1': 123})).status_code == 422
    selected = stamps(push(member, data))
    response = push(member, data, selected)
    assert response.is_success, response.text
    descriptor, = response.json()['pushes']
    assert descriptor['profile'] == team_profile
    url = RECEIPTS + '/' + descriptor['id']
    row = latest(admin)
    approve(admin, row)
    release = admin.post('/api/releases', json={'name': '隔离正式版本', 'revision_ids': [row['id']],
                                                'notes': '共享例外：现场已核实合成资料'})
    assert release.is_success, release.text
    assert member.get(url).status_code == 409
    assert run_once()
    published, = admin.get('/api/releases').json()
    assert published['status'] == 'ready', published
    listing, = member.get(RECEIPTS).json()['items']
    assert listing['status'] == 'published' and listing['release_id'] == release.json()['id']
    assert 'receipt' not in listing and 'assigned' not in listing and 'bundle' not in listing
    details = member.get(url).json()
    receipt = details.pop('receipt')
    assert details == listing
    assert receipt['assigned']['n1'] and receipt['digest'] == descriptor['bundle_digest']
    assert receipt['corpus_id'] == listing['corpus_id'] and receipt['status'] == 'published'
    assert other.get(url).status_code == admin.get(url).status_code == 404
    assert push(member, data, selected).json()['replayed']
    assert push(other, data).status_code == 409  # missing current baseline
    preview = push(other, data, base=published['id'])
    assert preview.json()['items'][0]['rows'][0]['section'] == '核对投稿来源'
    next_record, = push(other, data, stamps(preview), published['id']).json()['pushes']
    assert next_record['id'] != descriptor['id']
    assert other.get(RECEIPTS + '/' + next_record['id']).status_code == 409
    assert member.get(url).json()['receipt'] == receipt
