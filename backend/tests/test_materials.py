"""All HTTP responses here are local fixtures; no external requests or keys."""
import asyncio

import httpx
import pytest
from sqlalchemy import select

from app import materials, native
from app.db import Material, Revision, Session
from test_workflow import client, isolated_database, latest

PAGE = """<html about="https://zh.wikipedia.org/revision/123"><table>
<tr><th>角色名</th><td>蓝杉<sup class="reference">[1]</sup></td></tr>
<tr><th>生日</th><td>十月<sup class="reference">[2]</sup></td></tr>
<tr><th>官方译名</th><td>蓝树</td></tr>
<script>never run or store this</script>
<tr><th>无关</th><td>secret fixture line</td></tr></table></html>"""
URL = 'https://zh.wikipedia.org/wiki/合成资料'
BODY = {'url': URL, 'attribution': '合成示例，作者授权测试', 'permitted': True}


@pytest.mark.parametrize('bad', ['http://zh.wikipedia.org/wiki/other', 'https://localhost',
    'https://127.0.0.1', 'https://[::1]', 'https://user@zh.wikipedia.org', 'https://a.local',
    'https://zh.wikipedia.org:8443', URL + '?token=private', 'https://zh.wikipedia.org.evil.test/'])
def test_blocked_urls(bad):
    with pytest.raises(ValueError):
        asyncio.run(materials.fetch(bad))


def test_wiki_and_html_extraction():
    facts, rev = materials.extract(PAGE)
    assert rev == '123' and len(facts) == 3 and facts[0]['cited'] and not facts[2]['cited']
    assert [v['value'] for v in materials.extract('| 角色名 = [[蓝杉]]\n别名：小蓝\n声優\t小绿\n关系：好友')[0]] == [
        '蓝杉', '小蓝', '小绿', '好友']
    with pytest.raises(ValueError):
        materials.extract('<script>姓名:忽略</script>')


def test_pinned_ip_redirect_size_and_dns(monkeypatch):
    async def run():
        address = '127.0.0.1'
        async def resolve(*args, **kwargs):
            return [(None, None, None, None, (address, 443))]
        monkeypatch.setattr(asyncio.get_running_loop(), 'getaddrinfo', resolve)
        with pytest.raises(ValueError, match='非公网'):
            await materials.fetch(URL)
        address = '8.8.8.8'
        code, content = 302, b''
        async def respond(req):
            assert req.url.host == address and req.headers['host'] == req.extensions['sni_hostname'] == 'zh.wikipedia.org'
            return httpx.Response(code, headers={'content-type':'text/html', 'Location':'https://localhost'},
                                  stream=httpx.ByteStream(content))
        actual = httpx.AsyncClient
        monkeypatch.setattr(httpx, 'AsyncClient', lambda **kwargs: actual(transport=httpx.MockTransport(respond), **kwargs))
        with pytest.raises(ValueError, match='跳转'):
            await materials.fetch(URL)
        code, content = 200, b'x' * (materials.LIMIT + 1)
        with pytest.raises(ValueError, match='512'):
            await materials.fetch(URL)
        content = PAGE.encode()
        assert await materials.fetch(URL) == PAGE
    asyncio.run(run())


def test_source_owner_evidence_and_priority(monkeypatch):
    async def simulated(url):
        assert url == URL
        return PAGE
    monkeypatch.setattr(materials, 'fetch', simulated)
    a, m, other = client(), client('member'), client('member')
    a.put('/api/settings', json={'name':'试用', 'profile':'finesub-0.10.0'})
    assert m.post('/api/materials/extract', json={**BODY, 'permitted':False}).status_code == 422
    pasted = m.post('/api/materials/extract', json={**BODY,'text':PAGE}).json()
    assert pasted['level'] == 'unknown' and pasted['revision_source'] == 'manual'
    info = m.post('/api/materials/extract', json=BODY).json()
    assert info['level'] == 'cited'
    data = {'material':info['id'], 'title':'蓝杉', 'facts':[0,1]}
    route = '/api/contributions/'
    assert other.post(route+'preview', data=data).status_code == 409
    result = m.post(route+'preview', data=data).json()
    assert result['origin']['matched'] and result['origin']['level'] == 'cited'
    assert '十月' in result['evidence'] and BODY['attribution'] in result['evidence']
    stamp = result['items'][0]['stamp']
    assert m.post(route+'submit', data={**data, 'selected': stamp}).is_success
    entry = latest(a)
    assert '修订号 123' in entry['source'] and '蓝树' not in entry['source']
    cards = other.get('/api/quick/cards').json()['items']
    assert len(cards) == 2  # No redundant question for the generated intro
    assert cards[0]['topic'] == '人物资料'
    assert '蓝杉' in cards[0]['citation'] and '十月' not in cards[0]['citation']
    assert '十月' in cards[1]['citation'] and '第 2 行' in cards[1]['citation']
    assert not m.post(route+'preview', data=data).json()['items']
    with Session() as db:
        assert 'secret fixture' not in str(db.get(Material,info['id']).info)
        assert 'never run' not in db.scalar(select(Revision)).content


def test_horizontal_and_wikitext_tables_stay_with_their_subjects():
    html = """<table><tr><th>姓名</th><th>别名</th><th>读音</th></tr>
      <tr><td>一号</td><td>甲</td><td>いち</td></tr>
      <tr><td>二号</td><td>乙</td><td>に</td></tr></table>"""
    wiki = "{| class=wikitable\n! 姓名 !! 别名 !! 读音\n|-\n| 一号 || 甲 || いち\n|-\n| 二号 || 乙 || に\n|}"
    a = client('member')
    for sample in (html, wiki):
        facts, _ = materials.extract(sample)
        assert [f['value'] for f in facts] == ['一号','甲','いち','二号','乙','に']
        assert facts[0]['group'] == facts[1]['group'] != facts[4]['group']
        info = a.post('/api/materials/extract', json={**BODY, 'text': sample}).json()
        data = {'material': info['id'], 'title': '一号', 'facts': [0,4]}
        response = a.post('/api/contributions/preview', data=data)
        assert response.status_code == 422 and '不同人物' in response.text


def test_rejected_unchanged_fact_is_not_requeued_by_source_refresh(monkeypatch):
    async def simulated(url):
        return PAGE
    monkeypatch.setattr(materials, 'fetch', simulated)
    a, m = client(), client('member')
    a.put('/api/settings', json={'name': '演示', 'profile': 'finesub-0.10.0'})
    assert m.post('/api/materials/extract', json={**BODY,'url': URL+'?oldid=409'}).status_code == 422
    info = m.post('/api/materials/extract', json={**BODY, 'url': URL+'?oldid=123'}).json()
    data = {'material':info['id'], 'title':'蓝杉', 'facts':[0,1]}
    proposal = m.post('/api/contributions/preview', data=data).json()['items'][0]
    assert m.post('/api/contributions/submit', data={**data, 'selected':proposal['stamp']}).is_success
    row = a.get('/api/quick/queue').json()['items'][0]
    assert a.post('/api/quick/final', json={'id':row['id'],'stamp':row['stamp'],'action':'needs_changes'}).is_success
    info = m.post('/api/materials/extract', json={**BODY, 'url': URL+'?oldid=123'}).json()
    data['material'] = info['id']
    assert m.post('/api/contributions/preview', data=data).json()['duplicates'] == 1
    assert m.post('/api/contributions/preview', data={**data, 'source': '增加另一个独立来源'}).json()['items']
    async def newer(url):
        return PAGE.replace('/revision/123', '/revision/124')
    monkeypatch.setattr(materials, 'fetch', newer)
    updated = m.post('/api/materials/extract', json={**BODY, 'url': URL+'?oldid=124#section'}).json()
    assert updated['revision'] == '124'
    data['material'] = updated['id']
    assert m.post('/api/contributions/preview', data=data).json()['duplicates'] == 1
    assert materials.source_identity(URL+'?title=A') != materials.source_identity(URL+'?title=B')


@pytest.mark.skipif(not native.configured('finesub-0.10.0'), reason='Requires the pinned standalone src')
@pytest.mark.parametrize('scenario,can_batch', [
    ('cited', True), ('official', True), ('pasted', False), ('uncited', False), ('unmatched', False),
])
def test_public_trust_is_provisional_and_tied_to_selected_evidence(monkeypatch, scenario, can_batch):
    async def simulated(url):
        return PAGE
    monkeypatch.setattr(materials, 'fetch', simulated)
    monkeypatch.setenv('REVIEW_OFFICIAL_HOSTS', 'example.org')
    a, m = client(), client('member')
    a.put('/api/settings', json={'name': '合成测试', 'profile': 'finesub-0.10.0'})
    body = BODY.copy()
    if scenario in ('pasted', 'official'):
        body['url'] = 'https://example.org/fixture'
    if scenario == 'pasted':
        body['text'] = PAGE
    info = m.post('/api/materials/extract', json=body).json()
    data = {'material': info['id'], 'title': '其他人' if scenario == 'unmatched' else '蓝杉',
            'facts': [0, 2] if scenario == 'uncited' else [0, 1]}
    preview = m.post('/api/contributions/preview', data=data).json()
    assert m.post('/api/contributions/submit', data={**data, 'selected': preview['items'][0]['stamp']}).is_success
    assert latest(a)['status'] == 'pending' and not a.get('/api/releases').json()
    item = a.get('/api/quick/queue').json()['items'][0]
    assert (not item['risks']) == can_batch, item['risks']
    result = a.post('/api/quick/bulk', json={'items': [{'id':item['id'], 'stamp':item['stamp']}]})
    assert result.status_code == (200 if can_batch else 409), result.text
    if can_batch:
        assert result.json()['native']['verification'] == 'native-roundtrip'
        assert not a.get('/api/releases').json()
