from collections import OrderedDict
from concurrent.futures import ThreadPoolExecutor
from copy import deepcopy
from threading import Event
from types import SimpleNamespace

from sqlalchemy import select

from app import delta, native
from app.db import Audit, QuickVote, Revision, Session
from test_workflow import client, document, isolated_database, latest, publish, upload, zip_files
import pytest


def answer(card, choice='ok'):
    return {'revision_id': card['id'], 'part': card['part'], 'choice': choice}


def target(row):
    return {'id': row['id'], 'stamp': row['stamp']}


def test_incremental_cards():
    before = '# 作品\n## 档案\n- [读音] あ\n- [别名] 原名\n'
    after = '# 作品\n<!-- 说明 -->\n## 档案\n[读音] い\n[别名] 原名\n- [外观]\n## 元数据\n最近更新日期: 2026-01-01\n'
    assert delta.changes(before, after) == [
        {'section': '档案', 'kind': 'label', 'before': '[读音] あ', 'after': '[读音] い'}]
    assert not delta.changes(before, after.replace('い', 'あ'))


def test_vote_undo_race_and_revision_isolation():
    a, m, other = client(), client('member'), client('peer')
    upload(a)
    entry = latest(a)
    cards = m.get('/api/quick/cards').json()
    first, second = cards['items'][:2]
    assert not cards['done'] and cards['total'] > 1
    assert a.post('/api/quick/vote', json=answer(first)).status_code == 403
    assert m.get('/api/quick/queue').status_code == 403
    with ThreadPoolExecutor(2) as pool:
        results = list(pool.map(lambda _: m.post('/api/quick/vote', json=answer(first)), range(2)))
    assert sorted(r.status_code for r in results) == [200, 409]
    token = next(r.json() for r in results if r.is_success)
    assert other.post('/api/quick/undo', json=token).status_code == 403
    assert m.get('/api/quick/cards').json()['items'][0] == second
    assert m.post('/api/quick/undo', json=token).is_success
    assert m.get('/api/quick/cards').json()['items'][0] == first
    assert m.post('/api/quick/vote', json={**answer(first, 'issue'), 'reason': '原文有误'}).is_success
    assert m.post('/api/quick/vote', json=answer(second, 'unsure')).is_success
    row = a.get('/api/quick/queue?scope=risk').json()['items'][0]
    assert row['issue'] == 1 and row['unsure'] == 0 and len(row['comments']) == 2
    assert other.post('/api/quick/vote', json=answer(first, 'unsure')).is_success
    assert a.post('/api/quick/final', json={**target(row), 'action': 'approved'}).status_code == 409
    row = a.get('/api/quick/queue').json()['items'][0]
    assert row['unsure'] == 1 and latest(a)['status'] == 'pending'
    assert a.post('/api/quick/bulk', json={'items': [target(row)]}).status_code == 409
    assert m.post('/api/quick/final', json={**target(row), 'action': 'approved'}).status_code == 403
    changed = a.post(f'/api/entries/{entry["entry_id"]}/revisions',
                     json={'base_revision': entry['id'], 'content': document(extra='新说明')})
    assert changed.is_success
    assert other.post('/api/quick/vote', json=answer(second)).status_code == 409
    assert m.get('/api/quick/cards').json()['done'] == 0
    row = a.get('/api/quick/queue').json()['items'][0]
    assert not row['comments'] and not row['issue']
    approved = a.post('/api/quick/final', json={**target(row), 'action': 'approved', 'content': document(extra='已复核')})
    assert approved.is_success and approved.json()['id'] != changed.json()['id']
    assert latest(a)['status'] == 'approved' and a.get('/api/quick/queue').json()['total'] == 0
    with Session() as db:
        assert len(db.scalars(select(QuickVote)).all()) == 3
        assert db.scalar(select(Audit).where(Audit.action == 'quick.undo'))


def test_bulk_risks_and_recheck():
    profile = 'finesub-0.10.0'
    if not native.configured(profile):
        pytest.skip('Requires pinned FineSub 0.10.0')
    a, m = client(), client('member')
    a.put('/api/settings', json={'name': '测试', 'profile': profile})
    upload(a, {f'common/{name}.md': f'# {name}\n合成地点。\n## 背景\n- [场所] 学校\n' for name in ['合成甲', '合成乙', '合成丙']})
    with Session.begin() as db:
        for r in db.scalars(select(Revision)):
            r.origin = {'profile': profile}
    rows = a.get('/api/quick/queue?scope=normal').json()['items']
    assert len(rows) == 3
    payload = {'items': [target(i) for i in rows]}
    assert m.post('/api/quick/bulk', json=payload).status_code == 403
    card = m.get('/api/quick/cards').json()['items'][0]
    token = m.post('/api/quick/vote', json=answer(card, 'unsure')).json()
    assert a.post('/api/quick/bulk', json=payload).status_code == 409
    assert a.get('/api/entries?status=pending').json()['total'] == 3
    assert m.post('/api/quick/undo', json=token).is_success
    confirmed = a.post('/api/quick/bulk', json=payload)
    assert confirmed.is_success, confirmed.text
    assert confirmed.json()['approved'] == 3
    assert a.post('/api/quick/bulk', json=payload).status_code == 409
    publish(a, rows)
    assert a.get('/api/releases').json()[0]['current']
    e = latest(a)
    assert a.post(f'/api/entries/{e["entry_id"]}/revisions', json={
        'base_revision': e['id'], 'operation': 'delete', 'content': ''}).is_success
    deletion = a.get('/api/quick/queue').json()['items'][0]
    assert '删除' in deletion['risks']
    assert a.post('/api/quick/bulk', json={'items': [target(deletion)]}).status_code == 409
    assert a.post('/api/quick/final', json={**target(deletion), 'action': 'needs_changes'}).is_success


def test_same_access_admin_switch_and_distinct_signals():
    a, m = client(), client('member')
    upload(a)
    row = latest(a)
    card = m.get('/api/quick/cards').json()['items'][0]
    result = a.post('/api/auth/logout').json()
    a.headers['X-CSRF-Token'] = result['csrf']
    assert a.get('/api/quick/cards').json()['total'] == 0
    assert a.post('/api/quick/vote', json=answer(card)).status_code == 403
    url = '/api/entries/' + row['entry_id'] + '/reviews'
    record = {'revision_id': row['id'], 'verdict': 'approve', 'body': '合成说明'}
    assert a.post(url, json=record).is_success  # legacy commentary, never independent
    assert latest(m)['review_count'] == 0
    token = m.post('/api/quick/vote', json=answer(card)).json()
    assert m.get('/api/quick/cards').json()['previous'] == {**token, 'card': card}
    assert m.post(url, json=record).is_success
    assert latest(m)['review_count'] == 1
    assert m.get('/api/quick/cards').json()['previous'] is None
    assert a.get('/api/quick/queue').status_code == 403


def test_late_objection_rechecks_even_a_queued_release():
    from app.worker import run_once
    from test_workflow import approve

    a, m = client(), client('member')
    upload(a)
    entry = latest(a)
    approve(a, entry)
    publish(a, [entry], run=False)
    result = m.post('/api/entries/' + entry['entry_id'] + '/reviews',
                    json={'revision_id': entry['id'], 'verdict': 'changes', 'body': '新增异议'})
    assert result.json()['status'] == 'pending'
    assert run_once() and a.get('/api/releases').json()[0]['status'] == 'failed'
    row = a.get('/api/quick/queue').json()['items'][0]
    assert row['issue'] == 1
    assert a.post('/api/quick/final', json={**target(row), 'action': 'approved'}).is_success


def test_quick_edit_cannot_silently_rebase_after_rollback():
    from app.worker import run_once
    from test_workflow import approve

    a = client()
    upload(a)
    first = latest(a)
    approve(a, first)
    rid = publish(a, [first])
    for extra in ('第二次修改', '第三次修改'):
        result = a.post('/api/entries/' + first['entry_id'] + '/revisions',
                        json={'base_revision': latest(a)['id'], 'content': document(extra=extra)})
        assert result.is_success
        if extra == '第二次修改':
            second = latest(a)
            approve(a, second)
            publish(a, [second])
    head = latest(a)
    assert a.post('/api/releases', json={'name': '合成回退', 'rollback_id': rid}).is_success
    assert run_once()
    row = a.get('/api/quick/queue').json()['items'][0]
    assert '发布基线冲突' in row['risks']
    assert a.post('/api/quick/final', json={**target(row), 'action': 'approved',
                                            'content': document(extra='改后确认')}).status_code == 409
    assert latest(a)['id'] == head['id']


def test_streamlined_bulk_allow_risks_and_publish():
    from app.worker import run_once

    a = client()
    # 1. Direct import auto_approve bypasses pending queue cleanly.
    batch = a.post('/api/imports', data={'name': '直通批次', 'source': '团队整理', 'category': 'common'},
                   files=[('files', ('直通词条.md', document('直通词条').encode(), 'text/markdown'))]).json()
    assert run_once()
    detail = a.get('/api/imports/' + batch['id']).json()
    res = a.post(f"/api/imports/{batch['id']}/confirm", json={
        'item_ids': [detail['items'][0]['id']],
        'auto_approve': True,
    })
    assert res.status_code == 200, res.text
    assert res.json()['approved'] == 1
    assert a.get('/api/quick/queue').json()['total'] == 0
    assert len(a.get('/api/releases/candidates').json()) == 1

    # 2. Streamlined bulk with allow_risks=True & publish=True works without native engine configured.
    upload(a, {
        'common/词条甲.md': document('词条甲', extra='- [别名] 甲甲\n'),
        'common/词条乙.md': document('词条乙', extra='- [别名] 乙乙\n'),
    })
    rows = a.get('/api/quick/queue').json()['items']
    assert len(rows) == 2
    assert all(r['risks'] for r in rows)  # advisory risk tags exist (e.g. legacy profile / identity field)
    # Default strict mode still blocks risk items.
    assert a.post('/api/quick/bulk', json={'items': [target(r) for r in rows]}).status_code == 409
    # Streamlined mode approves + queues release in one call.
    ok = a.post('/api/quick/bulk', json={
        'items': [target(r) for r in rows],
        'allow_risks': True,
        'publish': True,
    })
    assert ok.status_code == 200, ok.text
    body = ok.json()
    assert body['approved'] == 2 and body['release_id']
    assert run_once()
    releases = a.get('/api/releases').json()
    assert releases[0]['id'] == body['release_id'] and releases[0]['status'] == 'ready'
    package = zip_files(a, body['release_id'])
    assert 'common/词条甲.md' in package and 'common/词条乙.md' in package
    assert 'common/直通词条.md' not in package
    assert [c['path'] for c in a.get('/api/releases/candidates').json()] == ['common/直通词条.md']

    # 3. Optional empty reason on single decision endpoint works cleanly.
    upload(a, {'common/词条丙.md': document('词条丙')})
    entry = next(e for e in a.get('/api/entries?status=pending').json()['items'] if e['title'] == '词条丙')
    dec = a.post(f'/api/entries/{entry["entry_id"]}/decision', json={
        'revision_id': entry['id'],
        'status': 'approved',
        'reason': '',
    })
    assert dec.status_code == 200, dec.text
    assert dec.json()['status'] == 'approved'


def test_bulk_publish_rejects_partial_groups_without_approving_or_publishing_other_items():
    from app.worker import run_once

    a = client()
    upload(a, {f'common/{t}.md': document(t) for t in ('联动甲', '联动乙', '独立丙')})
    with Session.begin() as db:
        for rev in db.scalars(select(Revision).where(Revision.title.in_(['联动甲', '联动乙']))):
            rev.group_id = 'atomic'
    rows = {row['title']: target(row) for row in a.get('/api/quick/queue').json()['items']}
    payload = {'allow_risks': True, 'publish': True}
    partial = a.post('/api/quick/bulk', json={**payload, 'items': [rows['联动甲'], rows['独立丙']]})
    assert partial.status_code == 409 and '关联变更组' in partial.text
    assert a.get('/api/quick/queue').json()['total'] == 3
    assert a.get('/api/releases').json() == []
    complete = a.post('/api/quick/bulk', json={**payload, 'items': [rows['联动甲'], rows['联动乙']]})
    assert complete.is_success, complete.text
    assert run_once()
    package = zip_files(a, complete.json()['release_id'])
    assert 'common/联动甲.md' in package and 'common/联动乙.md' in package
    assert 'common/独立丙.md' not in package


def test_ordinary_note_does_not_reopen_approved_entry_or_block_quick_review():
    from test_workflow import approve

    a, m = client(), client('member')
    upload(a)
    entry = latest(a)
    path = f'/api/entries/{entry["entry_id"]}/reviews'
    # Before approval: ordinary note does not count as formal review or block quick voting.
    res = m.post(path, json={'revision_id': entry['id'], 'verdict': 'note', 'body': '普通记录'})
    assert res.status_code == 200 and res.json()['status'] == 'pending'
    assert m.get('/api/entries?reviewed=no').json()['total'] == 1
    card = m.get('/api/quick/cards').json()['items'][0]
    assert m.post('/api/quick/vote', json=answer(card)).is_success
    # After approval (before publish): ordinary note keeps status approved.
    approve(a, entry)
    res2 = m.post(path, json={'revision_id': entry['id'], 'verdict': 'note', 'body': '补充说明'})
    assert res2.status_code == 200 and res2.json()['status'] == 'approved'
    assert latest(a)['status'] == 'approved'
    # Formal evidence/changes objection still reopens approved revision.
    res3 = m.post(path, json={'revision_id': entry['id'], 'verdict': 'evidence', 'body': '发现问题'})
    assert res3.status_code == 200 and res3.json()['status'] == 'pending'
    assert latest(a)['status'] == 'pending'


def test_quick_queue_cache_and_vote_projection_outside_lock(monkeypatch):
    from app import compat, quick

    a, m = client(), client('member')
    upload(a, {f'common/词条{i}.md': document(f'词条{i}') for i in range(3)})
    calls = 0
    real_validate = compat.validate

    def counted_validate(*args, **kwargs):
        nonlocal calls
        calls += 1
        return real_validate(*args, **kwargs)

    monkeypatch.setattr(compat, 'validate', counted_validate)
    first = a.get('/api/quick/queue?scope=all&page=1')
    assert first.is_success and first.json()['total'] == 3
    first_calls = calls
    assert first_calls == 3
    # Switching scope or paging reuses cached assessment without re-validating.
    assert a.get('/api/quick/queue?scope=risk&page=1').is_success
    assert a.get('/api/quick/queue?scope=normal&page=1').is_success
    assert a.get('/api/quick/queue?scope=all&page=2').is_success
    assert calls == first_calls

    # Voting runs projection before acquiring workspace_lock, and invalidates queue cache.
    order = []
    real_proj = quick._projections
    real_lock = quick.workspace_lock

    def tracked_proj(*args, **kwargs):
        order.append('project')
        return real_proj(*args, **kwargs)

    def tracked_lock(*args, **kwargs):
        order.append('lock')
        return real_lock(*args, **kwargs)

    card = m.get('/api/quick/cards').json()['items'][0]
    monkeypatch.setattr(quick, '_projections', tracked_proj)
    monkeypatch.setattr(quick, 'workspace_lock', tracked_lock)
    assert m.post('/api/quick/vote', json=answer(card, 'issue')).is_success
    assert order == ['project', 'lock']
    # After the vote, queue cache invalidates and sees the new objection.
    refreshed = a.get('/api/quick/queue?scope=risk&page=1').json()
    assert refreshed['items'][0]['issue'] == 1
    assert calls > first_calls


def test_queue_replaces_previous_team_generation_and_releases_empty_queue(monkeypatch):
    from app import quick
    from test_workflow import approve

    monkeypatch.setattr(quick, '_ASSESS_CACHE', OrderedDict())
    a, m = client(), client('member')
    upload(a)
    entry = latest(a)
    path = f'/api/entries/{entry["entry_id"]}/reviews'
    for i in range(4):
        assert m.post(path, json={'revision_id': entry['id'], 'verdict': 'note', 'body': str(i)}).is_success
        assert a.get('/api/quick/queue').json()['total'] == 1
        assert len(quick._ASSESS_CACHE) == 1
    approve(a, entry)
    assert a.get('/api/quick/queue').json()['total'] == 0
    assert not any(snapshot.items for snapshot in quick._ASSESS_CACHE.values())


def test_queue_cache_cannot_mask_an_unavailable_engine(monkeypatch):
    from app import quick

    profile = 'finesub-0.10.0'
    if not native.configured(profile):
        pytest.skip('Requires pinned FineSub 0.10.0')
    a = client()
    assert a.put('/api/settings', json={'name': '测试', 'profile': profile}).is_success
    upload(a, {'common/合成甲.md': '# 合成甲\n合成地点。\n## 背景\n- [场所] 学校\n'})
    url = '/api/quick/queue'
    first = a.get(url).json()
    assert first['total'] == 1
    monkeypatch.setattr(quick, '_projections', lambda *_: pytest.fail('未变化的队列应复用评估'))
    with monkeypatch.context() as missing:
        def offline(src):
            raise FileNotFoundError

        missing.setattr(native, 'identify', offline)
        result = a.get(url)
        assert result.status_code == 422 and '原生引擎目录缺失' in result.text
    assert a.get(url).json() == first


def test_queue_copies_only_visible_rows_and_isolates_page_mutations(monkeypatch):
    from app import quick

    monkeypatch.setattr(quick, '_ASSESS_CACHE', OrderedDict())
    a = client()
    upload(a, {f'common/词条{i}.md': document(f'词条{i}') for i in range(21)})
    copied = []
    original_parts = quick.parts

    class TrackedRow(dict):
        def __deepcopy__(self, memo):
            copied.append(self['part'])
            return deepcopy(dict(self), memo)

    def tracked_parts(*args, **kwargs):
        return [TrackedRow(row) for row in original_parts(*args, **kwargs)]

    monkeypatch.setattr(quick, 'parts', tracked_parts)
    request = SimpleNamespace(state=SimpleNamespace(team_id='default'))
    with Session() as db:
        page = quick.queue(request, page=2, db=db)
        assert page['total'] == page['count'] == 21
        item, = page['items']
        assert copied == [row['part'] for row in item['rows']]
        item['rows'][0]['after'] = '临时改动'
        item['origin']['temporary'] = True
        item['push_summary'] = {'temporary': True}
        copied.clear()
        again, = quick.queue(request, page=2, db=db)['items']
        assert copied == [row['part'] for row in again['rows']]
        assert again['rows'][0]['after'] != '临时改动'
        assert 'temporary' not in again['origin'] and 'push_summary' not in again


def test_older_queue_request_cannot_evict_newer_assessment(monkeypatch):
    from app import quick

    monkeypatch.setattr(quick, '_ASSESS_CACHE', OrderedDict())
    a, m = client(), client('member')
    upload(a)
    entry = latest(a)
    started, resume = Event(), Event()
    original = quick._projections

    def delay_first(*args, **kwargs):
        if not started.is_set():
            started.set()
            assert resume.wait(15)
        return original(*args, **kwargs)

    def fetch():
        with Session() as db:
            return quick.assess(db)[0]['issue']

    monkeypatch.setattr(quick, '_projections', delay_first)
    with ThreadPoolExecutor(1) as pool:
        older = pool.submit(fetch)
        try:
            assert started.wait(10)
            response = m.post(f'/api/entries/{entry["entry_id"]}/reviews',
                              json={'revision_id': entry['id'], 'verdict': 'changes', 'body': '新的异议'})
            assert response.is_success
            assert fetch() == 1
        finally:
            resume.set()
        assert older.result() == 0
    assert len(quick._ASSESS_CACHE) == 1
    monkeypatch.setattr(quick, '_projections', lambda *_: pytest.fail('最新队列应仍在缓存中'))
    assert fetch() == 1
