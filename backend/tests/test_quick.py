from concurrent.futures import ThreadPoolExecutor

from sqlalchemy import select

from app import delta, native
from app.db import Audit, QuickVote, Revision, Session
from test_workflow import client, document, isolated_database, latest, publish, upload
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
    a, m, other = client(), client('member'), client('member')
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
