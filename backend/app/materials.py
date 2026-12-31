"""Public reference intake. Untrusted HTML never reaches a browser as markup."""
import asyncio
from html.parser import HTMLParser
from ipaddress import ip_address
import os
import re
import socket
import time
from urllib.parse import parse_qsl, urlsplit

from fastapi import APIRouter, Depends, HTTPException, Request as FastAPIRequest
import httpx
from pydantic import BaseModel, ConfigDict, Field
from sqlalchemy import delete

from . import compat, delta
from .db import DEFAULT_TEAM_ID, Material, now
from .security import current_team_id, current_user, db_session

router = APIRouter(prefix='/api/materials')
LIMIT = 512 * 1024
WIKIS = {'zh.wikipedia.org', 'ja.wikipedia.org', 'en.wikipedia.org'}
FIELDS = {
    '角色名': ('角色名', '姓名', '名字', '名称', '名前', '氏名', 'name', 'キャラクター名'),
    '别名': ('别名', '別名', '昵称', '愛称', 'aliases', 'alias'),
    '读音': ('官方读音', '读音', '読み方', '読み', 'ふりがな', 'pronunciation'),
    '关系': ('关系', '関係', '亲属', '家族', 'relatives'),
    '所属': ('所属', '隶属', 'affiliation'),
    '生日': ('生日', '誕生日', 'birthday'),
    '官方译名': ('官方译名', '官方中文名', '公式名称'),
    '配音': ('配音', '声优', '声優', 'voiced by'),
}
INDEX = {v.casefold(): k for k, aliases in FIELDS.items() for v in aliases}


def hosts(key):
    return {h.strip().lower() for h in os.getenv(key, '').split(',') if h.strip()}


def public_url(raw):
    if any(c.isspace() or ord(c) < 32 for c in raw) or '\\' in raw:
        raise ValueError('网址包含空白或非法分隔符')
    url = urlsplit(raw)
    host = url.hostname or ''
    fields = parse_qsl(url.query, keep_blank_values=True, max_num_fields=2)
    if len({k for k, _ in fields}) != len(fields) or any(
            not (k == 'oldid' and re.fullmatch(r'[0-9]{1,20}', v) or k == 'title' and v and len(v) <= 250)
            for k, v in fields):
        raise ValueError('只允许保留有效的 title 和 oldid')
    if (url.scheme != 'https' or url.username is not None or url.password is not None or url.port not in (None, 443)
            or not re.fullmatch(r'(?:[a-z0-9-]+\.)+[a-z]{2,63}', host)
            or host.endswith(('.local', '.internal', '.localhost', '.home', '.arpa'))):
        raise ValueError('仅接受不含凭据的公开 HTTPS 网址，可保留 title 和 oldid')
    return url


def source_identity(raw):
    """A new oldid or fragment alone is not new evidence for unchanged facts."""
    if not raw:
        return None
    url = public_url(raw)
    return url.hostname, url.path, dict(parse_qsl(url.query)).get('title', '')


async def fetch(raw):
    url = public_url(raw)
    host = url.hostname
    if host not in (WIKIS | hosts('REVIEW_PUBLIC_HOSTS') | hosts('REVIEW_OFFICIAL_HOSTS')):
        raise ValueError('该站点尚未开放抓取，请粘贴获准使用的资料')
    # Do not re-resolve the name between policy and connection. Only IPv4 is
    # supported so tunnels, scoped and IPv4-mapped IPv6 cannot bypass filtering.
    addresses = await asyncio.get_running_loop().getaddrinfo(host, 443, family=socket.AF_INET, type=socket.SOCK_STREAM)
    ips = [ip_address(a[4][0]) for a in addresses]
    if not ips or any(ip.version != 4 or not ip.is_global or ip.is_multicast or ip.is_reserved for ip in ips):
        raise ValueError('拒绝访问非公网地址')
    target = httpx.URL(raw).copy_with(host=str(ips[0]), fragment=None)
    headers = {'Host': host, 'Accept-Encoding': 'identity', 'Accept': 'text/html,text/plain',
               'User-Agent': 'FineSubKnowledgeHub/1.0 (+https://github.com/Yuuu0109/finesub-knowledge-hub)'}
    async with httpx.AsyncClient(trust_env=False, timeout=4, follow_redirects=False) as client:
        async with client.stream('GET', target, headers=headers, extensions={'sni_hostname': host}) as response:
            if response.status_code != 200:
                raise ValueError('页面不可用或发生跳转，请手工核对最终公开网址')
            if response.headers.get('content-type', '').split(';')[0].strip().lower() not in ('text/html', 'text/plain'):
                raise ValueError('仅接受 HTML 与 UTF-8 文本，PDF 请先自行转为文本')
            if response.headers.get('content-encoding', 'identity') != 'identity':
                raise ValueError('不接受压缩响应，请粘贴文本')
            data = bytearray()
            async for block in response.aiter_raw():
                if len(data) + len(block) > LIMIT:
                    raise ValueError('页面超过 512 KiB，请粘贴相关表格')
                data.extend(block)
            return data.decode('utf-8-sig')


class Table(HTMLParser):
    """Keep infobox facts together and each horizontal character row separate."""
    def __init__(self):
        super().__init__()
        self.rows, self.row, self.cell = [], [], None
        self.skip, self.rev = '', ''
        self.group = self.position = self.table = 0
        self.headers = []
        self.named = self.ambiguous = False

    def start_table(self):
        self.group += 1
        self.table += 1
        self.position, self.headers, self.named = 0, [], False

    def add(self, key, value, cited=False):
        key = key.strip().rstrip(':：')
        label = INDEX.get(key.casefold())
        if not label:
            return
        if label == '角色名':
            if self.named:
                self.group += 1
            self.named = True
        self.rows.append((key, value, cited, self.group, self.table, self.position))

    def cells(self, row):
        labels = [INDEX.get(value.strip().rstrip(':：').casefold()) for value, _ in row]
        if '角色名' in labels and sum(bool(label) for label in labels) >= 2:
            self.headers = [value for value, _ in row]
        elif self.headers:
            if len(row) != len(self.headers):
                return  # ambiguous spanning or absent columns
            self.group += 1
            self.named = False
            for key, (value, cited) in zip(self.headers, row):
                self.add(key, value, cited)
        elif len(row) == 2:
            self.add(row[0][0], *row[1])

    def handle_starttag(self, tag, attrs):
        if self.skip:
            return
        attr = dict(attrs)
        if tag in ('script', 'style', 'template', 'noscript', 'iframe', 'object'):
            self.skip = tag
        elif tag == 'meta' and attr.get('property') == 'mw:revisionId':
            self.rev = attr.get('content') or ''
        elif tag == 'html':
            match = re.search(r'/revision/(\d+)$', attr.get('about') or '', re.I)
            if match:
                self.rev = match[1]
        elif tag == 'table':
            self.start_table()
        elif tag == 'tr':
            self.row, self.ambiguous = [], False
            self.position += 1
        elif tag in ('td', 'th'):
            self.cell, self.cited = [], False
            if attr.get('rowspan', '1') != '1' or attr.get('colspan', '1') != '1':
                self.cell, self.ambiguous = None, True
        elif tag == 'sup':
            if self.cell is not None and 'reference' in (attr.get('class') or '').split():
                self.cited = True
            self.skip = tag
        elif tag == 'br' and self.cell is not None:
            self.cell.append(' ')

    def handle_endtag(self, tag):
        if self.skip:
            if tag == self.skip:
                self.skip = ''
        elif tag in ('td', 'th') and self.cell is not None:
            self.row.append((''.join(self.cell), self.cited))
            self.cell = None
        elif tag == 'tr':
            if not self.ambiguous:
                self.cells(self.row)
            self.row = []

    def handle_data(self, data):
        if not self.skip and self.cell is not None:
            self.cell.append(data)


def extract(text):
    table = Table()
    if re.search(r'<(?:html|table|tr|script|style|iframe)\b', text, re.I):
        table.feed(text)
        table.close()
    else:
        for pos, line in enumerate(text.splitlines(), 1):
            line = line.strip()
            if line.startswith('{|'):
                table.start_table()
                continue
            table.position = pos
            delimiter = ('!!' if line.startswith('!') and '!!' in line else
                         '||' if line.startswith('|') and '||' in line else
                         '\t' if '\t' in line else '')
            if delimiter:
                table.cells([(v.strip(), False) for v in line.lstrip('!|').split(delimiter)])
                continue
            match = re.match(r'^\|?\s*([^:=：\t|]{1,20}?)\s*[:=：\t]\s*(.+)$', line)
            if match:
                table.add(match[1], match[2])
    facts = []
    for key, value, cited, group, number, pos in table.rows:
        field = INDEX[key.casefold()]
        if len(value) > 1024:
            continue
        value = re.sub(r'\[\[(?:[^\[|\]]+\|)?([^\[|\]]+)\]\]', r'\1', ' '.join(value.split()))
        if not 1 <= len(value) <= 90 or re.search(r'[<>\[\]{}|\\\x00-\x1f]', value):
            continue
        if not any(f['group'] == group and f['label'] == field and f['value'] == value for f in facts):
            facts.append({'label': field, 'value': value, 'evidence': f'{key} · {value}',
                          'group': group, 'table': number, 'position': pos, 'cited': cited})
        if len(facts) == 20:
            break
    if not facts:
        raise ValueError('没有找到可使用的短字段。请粘贴“角色名：示例”等键值行，或使用 FineSub ingest 生成提案')
    return facts, table.rev if re.fullmatch(r'\d{1,20}', table.rev) else ''


class Request(BaseModel):
    model_config = ConfigDict(extra='forbid', str_strip_whitespace=True)
    url: str = Field(default='', max_length=1000)
    text: str = Field(default='', max_length=100000)
    attribution: str = Field(min_length=1, max_length=180)
    revision: str = Field(default='', max_length=60)
    permitted: bool


@router.post('/extract')
async def preview(body: Request, request: FastAPIRequest, user=Depends(current_user, scope='function'), db=Depends(db_session, scope='function')):
    team_id = current_team_id(request)
    if not body.permitted:
        raise HTTPException(422, '请先确认公开使用许可及归属')
    try:
        host = public_url(body.url).hostname if body.url else ''
        if not body.text and not host:
            raise ValueError('请提供网址或复制的资料')
        text = body.text or await asyncio.wait_for(fetch(body.url), timeout=8)
        facts, revision = extract(text)
        requested = dict(parse_qsl(public_url(body.url).query)).get('oldid') if body.url else None
        if not body.text and requested and requested != revision:
            raise ValueError('页面修订号无法与指定的 oldid 核对，请复制资料并人工标明出处')
    except (httpx.HTTPError, httpx.InvalidURL, OSError, UnicodeError, TimeoutError) as exc:
        raise HTTPException(422, '读取网页失败，请改用 UTF-8 文本') from exc
    except ValueError as exc:
        raise HTTPException(422, str(exc)) from exc
    mode = 'paste' if body.text else 'fetch'
    level = 'unknown'
    if mode == 'fetch':
        if host in hosts('REVIEW_OFFICIAL_HOSTS'):
            level = 'official'
        elif host in WIKIS and any(f['cited'] for f in facts):
            level = 'cited'
    stamp = now()
    info = {'url': body.url, 'date': stamp, 'revision': revision or body.revision,
            'revision_source': 'page' if mode == 'fetch' and revision else 'manual', 'attribution': body.attribution,
            'level': level, 'method': mode, 'facts': facts}
    db.execute(delete(Material).where(Material.expires <= int(time.time())))
    ticket = Material(team_id=team_id, author_id=user.id, expires=int(time.time()) + 1800, info=info)
    db.add(ticket)
    db.flush()
    return {'id': ticket.id, **info}


def material_documents(db, user, token, indices, title, baseline, profile, team_id=DEFAULT_TEAM_ID):
    ticket = db.get(Material, token)
    if not ticket or ticket.author_id != user.id or ticket.team_id != team_id or ticket.expires <= time.time():
        raise HTTPException(409, '资料预览已过期，请重新提取')
    title = title.strip()
    if not title or len(title) > 100 or any(c in title for c in '/\\|[]#\r\n'):
        raise ValueError('请填写单个有效的通用条目名')
    path = compat.safe_path('common/' + title + '.md')
    info = ticket.info
    facts = [fact for i, fact in enumerate(info['facts']) if i in indices]
    if not facts or len(facts) != len(set(indices)):
        raise ValueError('请选择有效的资料字段')
    if len({f.get('group') for f in facts}) != 1:
        raise ValueError('请分别核对不同条目，不能合并不同人物或表格')
    labels = [f['label'] for f in facts]
    if len(labels) != len(set(labels)):
        raise ValueError('同一字段有多个值，请先核实并只选一条')
    old = baseline.get(path)
    existing = {value for _, value in delta.rows(old.content)} if old else set()
    additions = []
    for f in facts:
        label = '[' + f['label'] + ']'
        line = label + ' ' + f['value']
        if line in existing:
            continue
        if any(v.startswith(label) for v in existing):
            raise ValueError(f'{label} 与正式内容冲突，请在导出的 Markdown 中手工合并后提交')
        additions.append('- ' + line)
    if not old:
        content = f'# {title}\n{title} · 公开资料\n\n## 公开资料\n'
    else:
        content = old.content
    if additions:
        match = re.search(r'^## 公开资料[ \t]*$', content, re.M)
        if match:
            location = match.end()
            content = content[:location] + '\n' + '\n'.join(additions) + content[location:]
        else:
            location = content.find('## 元数据')
            location = location if location >= 0 else len(content)
            content = content[:location].rstrip() + '\n\n## 公开资料\n' + '\n'.join(additions) + '\n\n' + content[location:]
    level = info['level']
    if level == 'cited' and not all(f['cited'] for f in facts):
        level = 'unknown'
    matched = any(f['label'] == '角色名' and f['value'] == title for f in facts)
    origin = {**info, 'external': True, 'format': '公开资料', 'profile': profile,
              'level': level, 'matched': matched, 'facts': facts}
    rank = {'official': '官方资料候选', 'cited': '带引用百科候选', 'unknown': '来源待核实'}[level]
    source = '\n'.join(filter(None, [
        rank + ' · ' + ('粘贴' if info['method'] == 'paste' else '抓取') + ' ' + info['date'][:10],
        info['url'], ('修订号' if info['revision_source'] == 'page' else '自报修订号') + ' ' + info['revision'] if info['revision'] else '',
        info['attribution'], *((f'表 {f["table"]} · ' if f.get('table') else '') +
            f'第 {f["position"]} 行 · {f["evidence"]}' for f in facts)]))
    return {path: content}, {}, origin, ['只生成候选事实，官方译名不会替换团队定名。'], source
