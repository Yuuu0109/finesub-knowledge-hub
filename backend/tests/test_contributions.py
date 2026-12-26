import json
import pytest

from app import compat, native, node_markdown
from test_workflow import client, isolated_database, latest, publish
from test_quick import target

PROFILE = 'finesub-0.10.0'
DOC = '# 彩舟\n合成演示作品\n## 档案\n- [本名] 彩舟\n## 场景\n- [地点] 车站\n'


def send(c, text=DOC, base='', stamps=None, name='彩舟.md', extra=None):
    data = {'base': base, 'source': '测试资料', **(extra or {})}
    if stamps:
        data['selected'] = stamps
    files = {'file': (name, text.encode() if isinstance(text, str) else text)} if text is not None else {}
    return c.post('/api/contributions/' + ('submit' if stamps else 'preview'), data=data, files=files)


def stamps(preview):
    assert preview.is_success, preview.text
    return [r['stamp'] for r in preview.json()['items'] if not r['errors']]


def test_member_submission_base_races_and_resubmit():
    a, c, other = client(), client('member'), client('member')
    initial = stamps(send(c))
    competing = stamps(send(other, DOC.replace('车站', '学校')))
    assert send(c, stamps=initial).json()['created'] == 1
    assert send(c, stamps=initial).status_code == 409
    assert send(other, DOC.replace('车站', '学校'), stamps=competing).status_code == 409
    assert send(c).json()['duplicates'] == 1
    assert c.get('/api/quick/cards').json()['total'] == 0
    card = other.get('/api/quick/cards').json()['items'][0]
    assert other.post('/api/quick/vote', json={'revision_id': card['id'], 'part': card['part'], 'choice': 'issue'}).is_success
    row = a.get('/api/quick/queue').json()['items'][0]
    assert a.post('/api/quick/final', json={**target(row), 'action': 'needs_changes'}).is_success
    revised = DOC.replace('车站', '公园')
    assert send(c, revised, stamps=stamps(send(c, revised))).is_success
    row = a.get('/api/quick/queue').json()['items'][0]
    assert row['issue'] == 0
    assert a.post('/api/quick/final', json={**target(row), 'action': 'approved'}).is_success
    rid = publish(a, [row])
    assert send(c).status_code == 409
    noop = send(c, revised.replace('## 档案', '<!-- 提示 -->\n## 档案'), rid)
    assert noop.json()['duplicates'] == 1 and not noop.json()['items']
    assert latest(a)['number'] == 2
    opts = {'delete_path': 'common/彩舟.md'}
    deletion = send(c, None, rid, extra=opts)
    assert deletion.json()['items'][0]['action'] == 'deleted'
    assert send(c, None, rid, stamps(deletion), extra=opts).is_success
    assert latest(a)['operation'] == 'delete'


def test_rendered_zip_and_actual_native_proposals():
    if not native.configured(PROFILE):
        pytest.skip('Requires pinned FineSub')
    a, c = client(), client('member')
    a.put('/api/settings', json={'name': '隔离', 'profile': PROFILE})
    def package(profile):
        return compat.make_zip({'rendered/common/彩舟.md': DOC, 'common/彩舟.md': '过期历史',
                                'finesub-review-profile.json': json.dumps(node_markdown.release_profile(profile))})
    assert send(c, package('finesub-0.9.0'), name='export.zip').status_code == 422
    raw = package(PROFILE)
    preview = send(c, raw, name='export.zip')
    assert preview.json()['origin']['format'] == 'rendered'
    assert send(c, raw, name='export.zip', stamps=stamps(preview)).is_success
    row = a.get('/api/quick/queue').json()['items'][0]
    assert a.post('/api/quick/final', json={**target(row), 'action': 'approved'}).is_success
    rid = publish(a, [row])
    proposal = json.dumps({'op': 'append_lines', 'category': 'common', 'entry': '彩舟', 'section': '场景',
                           'content': '[日期] 周日', 'reason': '合成场景说明'})
    preview = send(c, proposal, rid, name='ingest.jsonl')
    assert stamps(preview)
    assert any(r['after'] == '[日期] 周日' for r in preview.json()['items'][0]['rows'])
    assert send(c, proposal, rid, stamps(preview), 'ingest.jsonl').is_success
    assert latest(a)['status'] == 'pending'
    assert send(c, '{"op":"update","id":"@missing"}', rid, name='bad.jsonl').status_code == 422
