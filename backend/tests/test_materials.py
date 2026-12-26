"""All HTTP responses here are local fixtures; no external requests or keys."""
import asyncio

import httpx
import pytest
from sqlalchemy import select

from app import materials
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
    assert pasted['level'] == 'unknown'
    info = m.post('/api/materials/extract', json=BODY).json()
    assert info['level'] == 'cited'
    data = {'material':info['id'], 'title':'蓝杉', 'facts':[0,1]}
    route = '/api/contributions/'
    assert other.post(route+'preview', data=data).status_code == 409
    result = m.post(route+'preview', data=data).json()
    assert result['origin']['matched'] and result['origin']['level'] == 'cited'
    stamp = result['items'][0]['stamp']
    assert m.post(route+'submit', data={**data, 'selected': stamp}).is_success
    entry = latest(a)
    assert '修订号 123' in entry['source'] and '蓝树' not in entry['source']
    assert not m.post(route+'preview', data=data).json()['items']
    with Session() as db:
        assert 'secret fixture' not in str(db.get(Material,info['id']).info)
        assert 'never run' not in db.scalar(select(Revision)).content
