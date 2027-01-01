"""Local-only desktop team test on a fresh review DB and pinned FineSub.

Run in a disposable test venv. No option accepts a service URL or a database.
Playwright loads the desktop bundle from disk with a test MyGo bridge. The
optional dev binary loads the same build with a real MyGo bridge and a
separate temporary WebView2 profile. Both use the isolated loopback API.
"""
import argparse
from contextlib import contextmanager
import gzip
from hashlib import sha256
import json
import os
from pathlib import Path
import re
import secrets
import shutil
import socket
import subprocess
import sys
import tempfile
from threading import Event, Thread
from time import monotonic, sleep
from urllib.parse import urlsplit
from zipfile import ZipFile

import uvicorn
from playwright.sync_api import expect, sync_playwright

ROOT = Path(__file__).resolve().parents[1]
DIST = ROOT / (os.getenv('FRONTEND_DIST') or 'frontend/dist')
PROFILE = 'finesub-0.10.0'
GATE = secrets.token_urlsafe(20)
ADMIN = secrets.token_urlsafe(20)
calls = []
DOC = '# 云岸\n合成场景。\n## 档案\n- [本名] 云岸\n## 背景\n- [天气] 晴\n'


def configure(folder, src):
    sys.path.insert(0, str(ROOT / 'backend'))
    os.environ.update(REVIEW_DATA_DIR=str(folder), DATABASE_URL='sqlite:///' + str(folder / 'smoke.db'),
                      REVIEW_FS10_SRC=str(src), COOKIE_SECURE='false', REVIEW_PUBLIC_HOSTS='',
                      REVIEW_OFFICIAL_HOSTS='')
    from app import native
    from app.db import AccessGate, DEFAULT_TEAM_ID, Session, TeamAdmin, User, Workspace, init_db
    from app.security import hash_password

    assert native.identify(src)['profile'] == PROFILE
    init_db()
    with Session.begin() as db:
        db.add(AccessGate(id=1, passphrase_hash=hash_password(GATE)))
        admin = User(username='fixture', name='演示管理员', role='admin', password=hash_password(ADMIN))
        db.add(admin)
        db.flush()
        db.add(TeamAdmin(team_id=DEFAULT_TEAM_ID, user_id=admin.id))
        ws = db.get(Workspace, 1)
        ws.name, ws.profile = '海风字幕组 · 演示', PROFILE


@contextmanager
def server():
    from app.main import app
    from app.worker import run_once

    from app.db import engine

    @app.middleware('http')
    async def observe(request, call_next):
        response = await call_next(request)
        if request.url.path.startswith('/api/'):
            calls.append((request.url.path, response.status_code, monotonic()))
        return response

    stop = Event()

    def worker():
        while not stop.wait(0.15):
            run_once()

    with socket.socket() as sock:
        sock.bind(('127.0.0.1', 0))
        port = sock.getsockname()[1]
        srv = uvicorn.Server(uvicorn.Config(app, host='127.0.0.1', port=port, log_level='error'))
        threads = [Thread(target=srv.run, kwargs={'sockets': [sock]}, daemon=True),
                   Thread(target=worker, daemon=True)]
        for thread in threads:
            thread.start()
        try:
            deadline = monotonic() + 30
            while not srv.started:
                if monotonic() > deadline:
                    raise RuntimeError('Test server failed to start')
                sleep(0.05)
            yield f'http://127.0.0.1:{port}'
        finally:
            stop.set()
            srv.should_exit = True
            for thread in threads:
                thread.join(timeout=8)
            engine.dispose()


def button(page, label):
    return page.get_by_role('button', name=label, exact=True)


def sign_in(page, origin):
    page.goto(origin, wait_until='domcontentloaded')
    button(page.locator('.desktop-connected .topbar'), '登录').click()
    login = page.get_by_role('dialog', name='登录', exact=True)
    button(login, '团队口令').click()
    login.get_by_label('访问口令', exact=True).fill(GATE)
    button(login, '登录').click()
    expect(page.locator('.desktop-bar .server-status')).to_be_visible()
    navigate(page, '团队知识库')
    expect(page.get_by_role('heading', name='知识条目')).to_be_visible()
    expect(page.locator('.question')).to_have_count(0)


def capture(page, folder, name):
    if folder:
        page.screenshot(path=folder / f'{name}.png', full_page=True)
    assert page.evaluate('document.documentElement.scrollWidth <= innerWidth'), name
    assert not page.locator('.form-error:visible').count(), name


def choose_file(page, filename='云岸.md', data=DOC.encode()):
    page.locator('.contribute input[type=file]').set_input_files(
        {'name': filename, 'mimeType': 'application/octet-stream', 'buffer': data})
    page.get_by_placeholder('例如第 3 期 02:18，或公开资料链接').fill('合成演示 · 场景设定表')
    button(page, '预览差异').click()


def submit(page):
    page.get_by_text('全选可提交项').wait_for()
    if not button(page, '提交审核 · 1').count():
        page.get_by_text('全选可提交项').click()
    button(page, '提交审核 · 1').click()
    page.get_by_text('已提交 1 项改动').wait_for()


def navigate(page, label):
    page.locator('#app-navigation').get_by_text(label, exact=True).click()
    if label == '团队知识库':
        expect(button(page, '刷新知识条目')).to_be_enabled()


def open_review(page):
    navigate(page, '团队知识库')
    button(page, '改动审核').click()


def verify_merge(page, captures):
    navigate(page, '整理与合并')
    button(page, '多源汇总').click()
    page.get_by_label('任务名称').fill('同名词条整理')
    button(page, '新建').click()
    split = button(page, '按来源拆分')
    for label, subject in [('来源甲', '城市'), ('来源乙', '角色')]:
        doc = f'# 山海\n{subject}。\n## 背景\n- [类型] {subject}\n'
        page.get_by_label('选择来源文件').set_input_files(
            {'name': '山海.md', 'mimeType': 'text/markdown', 'buffer': doc.encode()})
        page.get_by_label('来源名称').fill(label)
        button(page, '上传到团队').click()
        expect(page.locator('.source-tags')).to_contain_text(label)
        if label == '来源甲':
            expect(split).to_have_count(0)
    expect(page.get_by_role('button', name=re.compile('全部确认|直接入库'))).to_have_count(0)
    expect(button(page, '人工核对')).to_be_visible()
    expect(button(page, '待模型处理 1')).to_be_enabled()
    # One independent entry can proceed while the two earlier sources disagree.
    page.get_by_label('选择来源文件').set_input_files({
        'name': '灯塔.md', 'mimeType': 'text/markdown', 'buffer': '# 灯塔\n海岸地标。\n## 档案\n- [颜色] 白色\n'.encode()})
    with page.expect_response(re.compile(r'/merge-sessions/[^/]+/units$')) as refresh:
        button(page, '上传到团队').click()
    units = refresh.value.json()['items']
    disputed, = [u for u in units if u['status'] == 'open']
    clean, = [u for u in units if u['can_auto_approve']]
    button(page, '待模型处理 1').click()
    expect(button(page, '直接入库（1）')).to_have_count(0)
    # Simulate a runner that cannot resolve the identity, without calling a model.
    base = refresh.value.url
    csrf = page.request.get(page.url.split('#')[0].rstrip('/') + '/api/auth/me').json()['csrf']
    result = page.request.post(f'{base}/{disputed["id"]}/proposal', headers={'X-CSRF-Token': csrf}, data={
        'unit_stamp': disputed['unit_stamp'], 'proposal': {'operations': [], 'entity_decision': {'verdict': 'uncertain'}}})
    assert result.ok and result.json()['unit']['needs_manual_review']
    button(page, '刷新').click()
    expect(button(page, '待确认 1')).to_be_enabled()
    expect(page.locator('.unit-head strong').first).to_have_text('山海')
    expect(page.locator('.unit-card').first).to_contain_text('待人工确认')
    capture(page, captures, 'desktop-mixed-merge')
    with page.expect_request(re.compile(r'/merge-sessions/[^/]+/commit$')) as commit:
        button(page, '直接入库（1）').click()
    assert commit.value.post_data_json == {'unit_ids': [clean['id']], 'auto_approve': True}
    expect(page.locator('.unit-card .tag').filter(has_text='已提交')).to_have_count(1)
    button(page, '待确认 1').click()
    expect(page.locator('.unit-card')).to_have_count(1)
    expect(page.get_by_role('button', name=re.compile('提交审核|直接入库'))).to_have_count(0)
    button(page, '人工核对').click()
    expect(page.get_by_role('dialog')).to_contain_text('是否为同一词条')
    button(page, '取消').click()
    split.click()
    dialog = page.get_by_role('dialog')
    expect(dialog).to_contain_text('不会保留手动编辑的内容')
    submit_split = button(page, '确认拆分')
    expect(submit_split).to_be_disabled()
    second = dialog.get_by_label(re.compile('来源乙'))
    second.fill('  ')
    expect(submit_split).to_be_disabled()
    second.fill('云岸')
    submit_split.click()
    expect(dialog.get_by_role('alert')).to_contain_text('不能覆盖')
    second.fill('山海角色')
    capture(page, captures, 'desktop-split')
    submit_split.click()
    expect(dialog).to_have_count(0)
    button(page, '已就绪 2').click()
    expect(page.locator('.unit-card')).to_have_count(2)
    assert sorted(page.locator('.unit-head strong').all_text_contents()) == ['山海', '山海角色']
    expect(split).to_have_count(0)
    expect(button(page, '提交审核（2）')).to_be_visible()
    button(page, '直接入库（2）').click()
    expect(page.locator('.unit-card .tag').filter(has_text='已提交')).to_have_count(3)
    navigate(page, '共享与同步')
    expect(page.get_by_label('选择全部可发布变更（3）')).to_be_checked()
    expect(page.locator('.package-info')).to_have_count(3)


def desktop_team(browser, origin, captures, metrics):
    from app import compat
    errors = []
    pages = []
    api = urlsplit(origin)

    def serve(ctx, route):
        url = urlsplit(route.request.url)
        if (url.scheme, url.netloc) != (api.scheme, api.netloc):
            errors.append('Unexpected request outside fixture: ' + url.netloc)
            return route.abort()
        if url.path.startswith('/api/'):
            return route.continue_()
        if url.path == '/':
            # Mirror the desktop session restore: only the member cookie survives reload.
            ctx.clear_cookies(name='review_session')
            return route.fulfill(path=DIST / 'index.html')
        if re.fullmatch(r'/(assets/[\w.-]+\.\w+|favicon\.png)', url.path):
            return route.fulfill(path=DIST / url.path[1:])
        return route.abort()

    def new(w=1280, h=860):
        ctx = browser.new_context(viewport={'width': w, 'height': h}, locale='zh-CN', service_workers='block')
        ctx.add_init_script(path=ROOT / 'scripts' / 'desktop_test_bridge.js')
        ctx.route('**/*', lambda route: serve(ctx, route))
        page = ctx.new_page()
        pages.append(page)
        page.on('pageerror', lambda e: errors.append(str(e)))
        page.set_default_timeout(10000)
        sign_in(page, origin)
        return page

    try:
        author = new()
        metrics['desktop_ui_load_ms'] = author.evaluate(
            'Math.round(performance.getEntriesByType("navigation")[0].loadEventEnd)')
        resources = author.evaluate('performance.getEntriesByType("resource").map(item => new URL(item.name).pathname)')
        paths = {DIST / 'index.html'} | {
            DIST / 'assets' / Path(path).name for path in resources if path.startswith('/assets/')}
        for label, assets in [('review', paths), ('dist', {p for p in DIST.rglob('*') if p.is_file()})]:
            metrics[label + '_bytes'] = sum(p.stat().st_size for p in assets)
            metrics[label + '_gzip_bytes'] = sum(len(gzip.compress(p.read_bytes(), 6)) for p in assets)
        capture(author, captures, 'desktop-empty')
        button(author, '提交改动').click()
        choose_file(author)
        author.get_by_text('全选可提交项').wait_for()
        capture(author, captures, 'desktop-preview')
        submit(author)
        open_review(author)
        expect(author.locator('.finish h2')).to_contain_text('暂无')
        member = new()
        button(member, '翻译风格').click()
        expect(member).to_have_url(re.compile('category=style'))
        button(member, '通用知识').click()
        expect(member).to_have_url(re.compile('category=common'))
        index = member.locator('aside.index-panel')
        reader = member.locator('section.editor-panel')
        expect(button(index, '云岸')).to_have_attribute('aria-current', 'true')
        expect(reader.locator('.markdown')).to_contain_text('[天气] 晴')
        for panel in (index, reader):
            assert panel.evaluate('el => el.scrollWidth <= el.clientWidth')
        capture(member, captures, 'desktop-library')
        button(reader, '原文').click()
        expect(reader.locator('.raw-document')).to_contain_text('## 背景')
        button(reader, '对比').click()
        expect(reader.locator('.diff')).to_contain_text('[天气] 晴')
        button(reader, '正文').click()
        expect(reader.locator('.markdown')).to_contain_text('合成场景')
        button(reader, '查看详情').click()
        expect(member.locator('.review-heading h1')).to_have_text('云岸')
        button(member, '返回').click()
        expect(button(index, '通用知识')).to_have_attribute('aria-pressed', 'true')
        expect(reader.locator('.markdown')).to_contain_text('[天气] 晴')
        button(member, '改动审核').click()
        expect(member.locator('.sheet h2')).to_have_text('云岸')
        capture(member, captures, 'desktop-card')
        for option in ('ok', 'issue', 'unsure'):
            expect(member.locator('.answers .' + option)).to_be_in_viewport(ratio=1)
        member.keyboard.press('s')
        expect(member.locator('.comparison')).to_contain_text('[本名]')
        expect(member.locator('.pace span')).to_contain_text('已答 0')
        member.locator('button[aria-keyshortcuts="S"]').click()
        expect(member.locator('.comparison')).to_contain_text('[天气]')
        member.keyboard.press('s')
        expect(member.locator('.comparison')).to_contain_text('合成场景')
        start = monotonic()
        member.locator('.answers .ok').click()
        expect(member.locator('.pace span')).to_contain_text('已答 1')
        metrics['answer_ms'] = round((monotonic() - start) * 1000)
        member.reload()
        expect(member.locator('.pace span')).to_contain_text('已答 1')
        member.keyboard.press('z')
        expect(member.locator('.pace span')).to_contain_text('已答 0')
        button(member, '有疑问？选填原因或建议').click()
        button(member, '需要出处').click()
        member.locator('.answers .issue').click()
        expect(member.locator('.pace span')).to_contain_text('已答 1')
        member.keyboard.press('3')
        expect(member.locator('.pace span')).to_contain_text('已答 2')
        if member.locator('.answers .ok').count():
            member.keyboard.press('1')
        expect(member.locator('.finish h2')).to_have_text('本轮已审完')
        admin = new(1366, 900)
        button(admin, '管理员登录').click()
        admin.get_by_placeholder('输入管理员账号').fill('fixture')
        admin.get_by_placeholder('输入管理员密码').fill(ADMIN)
        button(admin, '登录').click()
        expect(button(admin, '管理设置')).to_be_visible()
        expect(admin.get_by_role('heading', name='知识条目')).to_be_visible()
        expect(button(admin, '刷新知识条目')).to_be_enabled()
        button(admin, '改动审核').click()
        expect(admin.locator('.task')).to_contain_text('需要出处')
        expect(admin.locator('.task')).to_contain_text('不确定')
        expect(admin.locator('.task input[type=checkbox]')).to_have_count(0)
        expect(button(admin, '需逐项确认 1')).to_be_enabled()
        capture(admin, captures, 'desktop-triage')
        button(admin, '通过').click()
        admin.get_by_text('暂无待审核内容').wait_for()
        # No votes are required to bulk-confirm an ordinary new entry.
        navigate(admin, '整理与合并')
        docs = {'common/校车.md': '# 校车\n合成简介。\n## 场景\n- [地点] 校园\n'}
        bundle = compat.make_zip(compat.build_files(docs, PROFILE)[0])
        choose_file(admin, 'team.zip', bundle)
        submit(admin)
        open_review(admin)
        admin.get_by_text('全选本页（0/1）').click()
        button(admin, '批量通过 · 1').click()
        admin.get_by_text('暂无待审核内容').wait_for()
        navigate(admin, '团队知识库')
        expect(admin.locator('.entries .badge').filter(has_text='待发布')).to_have_count(2)
        for name, text in [('校车', '[地点] 校园'), ('云岸', '[天气] 晴')]:
            row = button(admin.locator('.entries'), name)
            row.click()
            expect(row).to_have_attribute('aria-current', 'true')
            expect(admin.locator('.editor-panel .panel-heading h1')).to_have_text(name)
            expect(admin.locator('.editor-panel .markdown')).to_contain_text(text)
        navigate(admin, '共享与同步')
        expect(admin.get_by_label('选择全部可发布变更（2）')).to_be_checked()
        button(admin, '创建发布 · 2').click()
        start = monotonic()
        button(admin, '确认并生成发布包').click()
        admin.get_by_text('校验并下载独立包').wait_for(timeout=30000)
        metrics['publish_to_visible_ms'] = round((monotonic() - start) * 1000)
        navigate(member, '共享与同步')
        expect(member.locator('.release-actions a')).to_have_count(1)
        expect(member.locator('a[href*="archive=true"]')).to_have_count(0)
        expect(member.locator('.release-candidates')).to_have_count(0)
        expect(button(member, '一键替换到本机 Nonoka')).to_be_enabled()
        expect(button(member, '替换到本机 Nonoka')).to_be_enabled()
        expect(member.locator('.nonoka-bar')).to_contain_text('未找到知识库')
        expect(button(member, '合并到本机')).to_have_count(0)
        member.locator('.package-info summary').first.click()
        capture(member, captures, 'desktop-release')
        checksum = member.locator('.package-info code').first.inner_text().split()[-1]
        latest_link = member.get_by_role('link', name='校验并下载独立包', exact=True)
        history_link = member.locator('.release-actions').get_by_role('link', name='知识库包', exact=True)
        expect(latest_link).to_have_attribute('href', re.compile(r'^/api/releases/[^/]+/package$'))
        expect(history_link).to_have_attribute('href', latest_link.get_attribute('href'))
        with member.expect_download() as info:
            latest_link.click()
        package = info.value.path()
        assert sha256(package.read_bytes()).hexdigest() == checksum
        with member.expect_download() as history:
            history_link.click()
        assert history.value.path().read_bytes() == package.read_bytes()
        with ZipFile(package) as z:
            assert {'common/云岸.md', 'common/校车.md'} <= set(z.namelist())
            assert 'quick_votes.json' not in z.namelist()
        member.get_by_text('核对手上的团队包').click()
        picker = member.get_by_label('选择本机团队包')
        picker.set_input_files({'name': 'team.zip', 'mimeType': 'application/zip', 'buffer': package.read_bytes()})
        expect(member.locator('.check-result')).to_contain_text('与当前版本一致')
        picker.set_input_files({'name': 'bad.zip', 'mimeType': 'application/zip', 'buffer': b'invalid'})
        expect(member.locator('.check-result')).to_contain_text('未匹配')
        # An explicit self-review by one administrator and compensating publication.
        navigate(admin, '整理与合并')
        choose_file(admin, '云岸.md', DOC.replace('晴', '雪').encode())
        submit(admin)
        open_review(admin)
        button(admin, '通过').click()
        admin.get_by_text('暂无待审核内容').wait_for()
        navigate(admin, '共享与同步')
        expect(admin.get_by_label('选择全部可发布变更（1）')).to_be_checked()
        button(admin, '创建发布 · 1').click()
        button(admin, '确认并生成发布包').click()
        expect(admin.locator('.package-info')).to_have_count(2, timeout=30000)
        button(admin, '回退到此版本').click()
        admin.locator('.rollback-items summary').click()
        expect(admin.locator('.rollback-items pre').first).to_contain_text('[天气] 雪')
        expect(admin.locator('.rollback-items pre').last).to_contain_text('[天气] 晴')
        capture(admin, captures, 'desktop-compensation')
        admin.get_by_placeholder('回退原因').fill('隔离演示，确认还原合成场景')
        button(admin, '确认回退并生成版本').click()
        expect(admin.locator('.package-info')).to_have_count(3, timeout=30000)
        expect(admin.locator('.team-version h2')).to_contain_text('回退至')
        metrics['compensation'] = 'ok'
        navigate(author, '整理与合并')
        choose_file(author)
        author.get_by_text('没有新变化，无需提交。').wait_for()
        button(author, '调整提交').click()
        with tempfile.TemporaryDirectory() as export:
            rendered = Path(export) / 'rendered'
            (rendered / 'common').mkdir(parents=True)
            (rendered / 'common/云岸.md').write_text(DOC, encoding='utf-8')
            (rendered / 'other.txt').write_text('excluded fixture', encoding='utf-8')
            button(author, '直接选择 rendered 文件夹').click()
            author.locator('input[webkitdirectory]').set_input_files(rendered)
            author.get_by_text('选中的 1 个文件', exact=False).wait_for()
            button(author, '预览差异').click()
            author.get_by_text('没有新变化，无需提交。').wait_for()
            button(author, '调整提交').click()
        button(author, '公开资料').click()
        author.locator('.materials textarea').fill('角色名：海松\n别名：松松\n读音：うみまつ')
        author.get_by_placeholder('来源名称、作者和授权或许可说明').fill('自制合成资料，许可演示')
        author.get_by_text('我已确认资料公开且允许本次使用').click()
        button(author, '从文本提取').click()
        author.locator('.materials label').filter(has_text='松松').last.locator('input').check()
        button(author, '预览差异').click()
        author.get_by_text('全选可提交项').wait_for()
        expect(author.locator('.evidence')).to_contain_text('自制合成资料')
        capture(author, captures, 'desktop-reference')
        submit(author)
        open_review(member)
        expect(member.locator('.source')).to_contain_text('第 2 行')
        expect(member.locator('.pace span')).to_contain_text('已答 0 / 1')
        capture(member, captures, 'desktop-evidence')
        verify_merge(admin, captures)
        assert not errors, errors
        metrics['desktop_team'] = 'ok'
    except Exception:
        for i, page in enumerate(pages):
            print('page', i, page.locator('body').inner_text()[-600:])
            if captures:
                page.screenshot(path=captures / f'error-{i}.png', full_page=True)
        raise


def create_desktop_profile(profile):
    # Windows file dialogs resolve known folders under the temporary USERPROFILE.
    profile.mkdir()
    for folder in ('Desktop', 'Documents', 'Downloads'):
        (profile / folder).mkdir()


def desktop(exe, tmp, origin, metrics):
    if os.name != 'nt' or not exe.is_file():
        raise RuntimeError('Use a plain Windows go build with -dist support')
    # Do not contact the default server, reuse cached sessions, or open a user profile.
    copy = tmp / 'dist'
    shutil.copytree(DIST, copy)
    source = (ROOT / 'frontend/src/server.ts').read_text(encoding='utf-8')
    default = re.search(r'export const DEFAULT_SERVER = "([^"]+)"', source).group(1)
    replaced = 0
    for asset in copy.rglob('*.js'):
        content = asset.read_text(encoding='utf-8')
        if default in content:
            replaced += content.count(default)
            asset.write_text(content.replace(default, origin), encoding='utf-8')
    assert replaced and not any(default in f.read_text(encoding='utf-8') for f in copy.rglob('*.js'))
    fixture = Path(__file__).with_name('team_desktop_fixture.mjs').read_text(encoding='utf-8')
    config = json.dumps({'origin': origin, 'gate': GATE, 'doc': DOC})
    (copy / 'fixture.js').write_text(fixture + f'\ncheckDesktop({config}).catch(e => console.error("UI fixture:", e.message));',
                                     encoding='utf-8')
    index = copy / 'index.html'
    index.write_text(index.read_text(encoding='utf-8').replace(
        '</body>', '<script type="module" src="/fixture.js"></script></body>'), encoding='utf-8')
    profile = tmp / 'webview'
    create_desktop_profile(profile)
    env = {k: v for k, v in os.environ.items()
           if k.upper() in ('WINDIR', 'SYSTEMROOT', 'PATH', 'PROGRAMFILES', 'PROGRAMFILES(X86)', 'TEMP', 'TMP',
                            'PROGRAMDATA', 'SYSTEMDRIVE', 'ALLUSERSPROFILE', 'COMMONPROGRAMFILES', 'NUMBER_OF_PROCESSORS',
                            'PROCESSOR_ARCHITECTURE', 'COMSPEC', 'PATHEXT', 'PROGRAMW6432', 'OS')}
    logfile = tmp / 'test-webview.log'
    env.update(USERPROFILE=str(profile), LOCALAPPDATA=str(profile), APPDATA=str(profile),
               WEBVIEW2_USER_DATA_FOLDER=str(profile / 'data'),
               WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS='--disable-background-networking --no-first-run '
                                                     f'--enable-logging --log-file="{logfile}"')
    startup = subprocess.STARTUPINFO()
    startup.dwFlags |= subprocess.STARTF_USESHOWWINDOW
    startup.wShowWindow = subprocess.SW_HIDE
    calls.clear()
    start = monotonic()
    proc = subprocess.Popen([str(exe), '-dist', str(copy)], cwd=tmp, env=env,
                            creationflags=subprocess.CREATE_NO_WINDOW, startupinfo=startup)
    try:
        expected = iter(['auth/enter', 'quick/cards', 'quick/vote', 'quick/undo', 'releases',
                         'contributions/preview', 'contributions/preview', 'contributions/submit',
                         'releases', 'quick/cards'])
        next_call = next(expected)
        checked = 0
        while monotonic() < start + 40 and proc.poll() is None and next_call:
            for route, status, ts in calls[checked:]:
                checked += 1
                if route == '/api/' + next_call and status == 200:
                    if next_call == 'auth/enter':
                        metrics['desktop_start_to_enter_ms'] = round((ts - start) * 1000)
                    next_call = next(expected, None)
                    if not next_call:
                        break
            sleep(0.1)
        if next_call:
            print('API:', [(route, status) for route, status, ts in calls])
            if logfile.is_file():
                print([line[:240] for line in logfile.read_text(errors='replace').splitlines()
                       if 'UI fixture:' in line or 'Uncaught' in line][:5])
            raise RuntimeError('Desktop test did not reach ' + next_call)
        from app.db import Audit, Revision, Session
        from sqlalchemy import select
        with Session() as db:
            assert db.scalar(select(Audit).where(Audit.action == 'quick.undo'))
            assert db.scalar(select(Revision).where(Revision.path == 'common/云岸.md',
                                                    Revision.status == 'pending', Revision.content.contains('[天气] 雨')))
        metrics['desktop'] = 'ok'
    finally:
        if proc.poll() is None:
            proc.terminate()
        proc.wait(timeout=10)



def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--finesub-src', type=Path, required=True)
    parser.add_argument('--executable', type=Path, help='Optional local Chromium executable')
    parser.add_argument('--channel', default='msedge', help='Playwright browser channel, e.g. chromium or msedge')
    parser.add_argument('--desktop', type=Path, help='Unsigned unbundled test binary built with go build')
    parser.add_argument('--screenshots', action='store_true')
    args = parser.parse_args()
    if not (DIST / 'index.html').is_file():
        parser.error(f'Build {DIST} first')
    captures = None
    if args.screenshots:
        output = ROOT / 'test-results'
        output.mkdir(exist_ok=True)
        captures = Path(tempfile.mkdtemp(prefix='team-ui-', dir=output))
        print('Captures:', captures, flush=True)
    metrics = {}
    with tempfile.TemporaryDirectory(prefix='team-ui-', ignore_cleanup_errors=True) as folder:
        tmp = Path(folder)
        configure(tmp, args.finesub_src.resolve())
        with server() as origin, sync_playwright() as pw:
            browser = pw.chromium.launch(executable_path=args.executable,
                                         channel=None if args.executable else args.channel, headless=True,
                                         args=['--disable-background-networking'])
            try:
                desktop_team(browser, origin, captures, metrics)
                print('Desktop team UI passed', metrics, flush=True)
            finally:
                browser.close()
            if args.desktop:
                desktop(args.desktop.resolve(), tmp, origin, metrics)

    print(json.dumps(metrics, ensure_ascii=False))


if __name__ == '__main__':
    main()
