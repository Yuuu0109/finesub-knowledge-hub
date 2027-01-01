// Run after the desktop UI build with the Playwright options from verify_desktop_ui.mjs.
// Exercise the actual MyGo fetch plugin and form uploads. Every URL is intercepted.
import assert from 'node:assert/strict';
import { mkdir, mkdtemp, readFile } from 'node:fs/promises';
import { createRequire } from 'node:module';
import { join, resolve, sep } from 'node:path';
import { DEFAULT_SERVER } from '../frontend/src/server.ts';

const require = createRequire(import.meta.url);
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || 'playwright');
const root = resolve(import.meta.dirname, '..');
const dist = resolve(root, process.env.FRONTEND_DIST || 'frontend/dist');
await mkdir(join(root, 'test-results'), { recursive: true });
const evidence = await mkdtemp(join(root, 'test-results/structured-push-'));
const bridge = await readFile(join(root, 'scripts/desktop_test_bridge.js'), 'utf8');
const origin = 'http://127.0.0.1:5187';
const browser = await chromium.launch({
  executablePath: process.env.PLAYWRIGHT_EXECUTABLE,
  channel: process.env.PLAYWRIGHT_CHANNEL,
});
const page = await browser.newPage({ viewport: { width: 1050, height: 850 } });
page.setDefaultTimeout(6500);
const errors = [];
const uploads = [];
const publications = [];
const receipts = [];
let admin = false;
const user = () => ({ id: 'member', username: 'contributor', active: true, name: '投稿人', role: admin ? 'admin' : 'member' });
const settings = {
  team_id: 'team', name: '测试团队', profile: 'finesub-0.10.0', latest_release: 'current',
  profiles: { 'finesub-0.10.0': { name: 'FineSub 0.10.0' } },
};
const team = { id: settings.team_id, name: settings.name, slug: 'team', can_manage: true };
const identity = () => ({ user: user(), csrf: 'fixture', account: true, team, teams: [team] });
const paths = ['common/灯塔.md', 'streamer/晴海.md'];
const stamps = ['a'.repeat(64), 'b'.repeat(64)];
const additions = {
  nodes: 3, items: 2, claims: 1, misheard_count: 1, links_count: 3,
  labels: { 1: '灯塔', 2: '海岸', 3: '海岸' }, misheard: [{ node: 1, value: '登塔' }],
  links: [
    { source: 1, rel: 'see_also', target: 2 },
    { source: 2, rel: 'supersedes', target: 3 },
    { source: 3, rel: 'part_of', target: 1 },
  ],
};
const entry = {
  id: 'rev0', entry_id: 'entry0', current_revision: 'rev0', number: 1, title: '灯塔',
  content: '# 灯塔', category: 'common', status: 'pending', path: paths[0], push_summary: additions,
};
const preview = {
  origin: { profile: settings.profile, format: 'FineSub Push' },
  items: paths.map((path, index) => ({
    path, stamp: stamps[index], action: 'new', warnings: [], errors: [],
    rows: [{ before: '', after: '待分享的内容', section: '简介' }],
    push_summary: index === 0 ? additions : {
      nodes: 2, items: 25, claims: 0, misheard_count: 25, links_count: 1,
      labels: { 1: '晴海', 2: '海岸' }, links: [{ source: 1, rel: 'see_also', target: 2 }],
      misheard: Array.from({ length: 25 }, (_, i) => ({ node: 1, value: '读音' + i })),
    },
  })),
  summary: { new: 2 }, duplicates: 0, notices: [], can_seed: false,
};

function installPushCalls() {
  const probe = window.pushProbe = { lists: 0, reads: [], discarded: [], binds: [], changed: 0 };
  window.addEventListener('desktop-local-changed', () => probe.changed++);
  const call = window.mygo.call;
  window.mygo.call = async (method, ...args) => {
    if (method === 'shell.RestoreReviewSession') return { adminUsername: '' };
    if (method === 'shell.ListStructuredPush') {
      return {
        id: 'local-only-' + (++probe.lists),
        entries: [
          { key: 'key-1', title: '灯塔', category: 'common' },
          { key: 'key-2', title: '晴海', category: 'streamer' },
          { key: 'key-3', title: '未勾选词条', category: 'style' },
        ],
        skippedSubjects: 1, skippedNodes: 2, skippedLegacy: 3,
      };
    }
    if (method === 'shell.ReadStructuredPush') {
      probe.reads.push(args);
      if (probe.pauseRead) await new Promise(resolve => { window.completeRead = resolve; });
      return JSON.stringify(args[1].map(key => ({
        idempotency_key: 'attempt-' + probe.reads.length + '-' + key.slice(-1),
        nodes: [{ kind: 'subject', payload: { surface: key === 'key-1' ? '灯塔' : '晴海' } }],
      })));
    }
    if (method === 'shell.DiscardStructuredPush') { probe.discarded.push(args[0]); return; }
    if (method === 'shell.BindStructuredReceipt') {
      probe.binds.push(args);
      if (probe.failBind) throw new Error('没有对应的本机投稿记录');
      return { nodes: 3, items: 2, unchanged: !!probe.unchanged, changed: 1 };
    }
    return call(method, ...args);
  };
}
await page.addInitScript({ content: bridge + '\n(' + installPushCalls.toString() + ')();' });
page.on('pageerror', error => errors.push(error.message));
await page.route('**/*', async route => {
  const request = route.request();
  const url = new URL(request.url());
  const path = url.pathname;
  const send = (json, status = 200) => route.fulfill({ json, status });
  try {
    assert.equal(url.origin, origin);
    if (!path.startsWith('/api/')) {
      const file = resolve(dist, path === '/' ? 'index.html' : '.' + decodeURIComponent(path));
      assert.ok(file.startsWith(dist + sep));
      return route.fulfill({ path: file });
    }
    if (path === '/api/bootstrap') return send({ initialized: true, account_auth: true });
    if (path === '/api/auth/me') return send(identity());
    if (path === '/api/auth/login' && request.method() === 'POST') {
      assert.deepEqual(request.postDataJSON(), { username: user().username, password: 'fixture-password' });
      admin = true;
      return send(identity());
    }
    if (path === '/api/users') return send([user()]);
    if (path === '/api/settings') return send(settings);
    if (path === '/api/notices') return send([]);
    if (path === '/api/quick/queue') return send({
      total: 1, risk: 1, count: 1, items: [{
        ...entry, risks: ['误听词或内部关系待核对'], comments: [], rows: [], errors: [],
        ok: 0, issue: 0, unsure: 0, stamp: stamps[0],
      }],
    });
    if (path === '/api/entries/entry0') return send({
      entry, diff: [], warnings: [], errors: [], comparison: {}, related: [],
      reviews: [], decisions: [], versions: [entry],
    });
    if (path === '/api/releases' && request.method() === 'GET')
      return send(['current', 'old'].map(id => ({
        id, name: id, status: 'ready', current: id === 'current', count: 2, report: {},
        created_at: '2027-01-01T00:00:00Z',
      })));
    if (path === '/api/releases/old/rollback-preview') return send({
      parent_id: 'current', compensating: true, items: [{
        entry_id: 'entry0', path: paths[0], operation: 'changed', native_extras_changed: true,
        before: entry.content, after: entry.content,
      }],
    });
    if (path === '/api/releases/candidates')
      return send(['灯塔', '晴海'].map((title, i) => ({
        id: 'rev' + i, title, path: paths[i], category: 'common', number: 1,
        status: 'approved', blockers: [], related: [], structured_push: i === 0,
        push_summary: i === 0 ? additions : undefined,
      })));
    if (path === '/api/releases' && request.method() === 'POST') {
      publications.push(request.postDataJSON());
      return send({});
    }
    if (path === '/api/contributions/receipts') {
      const number = Number(url.searchParams.get('page') || 1);
      receipts.push(number);
      const items = (number === 1 ? ['pending', 'approved', 'published'] : ['superseded']).map(status => ({
        id: status, status, path: paths[Number(status === 'pending')], created_at: '2027-01-01T00:00:00Z',
        release_id: status === 'published' ? 'current' : null,
      }));
      return send({ items, page: number, has_more: number === 1 });
    }
    if (path === '/api/contributions/preview' || path === '/api/contributions/submit') {
      const data = await new Response(request.postDataBuffer(), { headers: request.headers() }).formData();
      const file = data.get('file');
      const raw = await file.text();
      assert.match(file.name, /\.finesub\.json$/);
      assert.equal(data.get('base'), 'current');
      assert.equal(data.get('source'), '第一场');
      assert.doesNotMatch(raw, /key-|local-only|未勾选/);
      assert.deepEqual(JSON.parse(raw).map(row => row.nodes[0].payload.surface), ['灯塔', '晴海']);
      uploads.push({ path, raw, selection: data.get('selection_json') });
      if (path.endsWith('preview')) return send(preview);
      if (uploads.length === 2) return send({ detail: '暂时无法返回提交结果' }, 503);
      if (uploads.length === 3) return send({ replayed: true, created: 0, pushes: [{ id: 'published' }] });
      return send({ created: 2, pushes: [{ id: 'first' }, { id: 'second' }] });
    }
    throw new Error('Unexpected request: ' + path);
  } catch (error) {
    errors.push(String(error));
    return route.abort();
  }
});

const button = (name, scope = page) => scope.getByRole('button', { name, exact: true });
const click = (name, scope) => button(name, scope).click();
const checkbox = name => page.getByRole('checkbox', { name });
const probe = () => page.evaluate(() => window.pushProbe);
const screenshot = name => page.screenshot({ path: join(evidence, name + '.png'), animations: 'disabled' });
async function checkAdditions(scope) {
  await scope.getByText(/新增误听词默认关闭模糊匹配/).waitFor();
  const text = await scope.innerText();
  assert.match(text, /#1 灯塔\s+误听词\s+登塔/);
  assert.match(text, /#1 灯塔\s+另见\s+#2 海岸/);
  assert.match(text, /#2 海岸\s+取代\s+#3 海岸/);
  assert.match(text, /#3 海岸\s+属于\s+#1 灯塔/);
}
try {
  await page.goto(origin + '/#/contribute');
  await button('本机词条').waitFor();
  assert.equal((await probe()).lists, 0);
  await click('本机词条');
  await checkbox('灯塔').waitFor();
  assert.ok(await button('发送至团队预览 · 0').isDisabled());
  await checkbox('灯塔').check();
  await click('刷新本机词条');
  await button('发送至团队预览 · 0').waitFor();
  assert.deepEqual((await probe()).discarded, ['local-only-1']);
  await checkbox('灯塔').check();
  const filter = page.getByLabel('搜索可分享词条');
  await filter.fill('主播');
  assert.equal(await checkbox('灯塔').count(), 0);
  await checkbox('晴海').check();
  await filter.clear();
  await page.getByLabel('说明或来源').fill('第一场');
  assert.equal((await probe()).reads.length + uploads.length + receipts.length, 0);
  await screenshot('selection');
  await click('发送至团队预览 · 2');
  await page.getByText('3 个节点 · 2 项内容 · 1 条证据摘要').first().waitFor();
  await checkAdditions(page.locator('.contribute article').first());
  const large = page.locator('.contribute article').last();
  await large.getByText('误听词 25 条 · 内部关系 1 条').click();
  await click('下一页', large);
  await large.getByText(/#1 晴海.*另见.*#2 海岸/).waitFor();
  assert.equal(await large.locator('.additions p').count(), 1);
  assert.deepEqual((await probe()).reads, [['local-only-2', ['key-1', 'key-2'], DEFAULT_SERVER, 'team', 'member']]);
  await checkbox('streamer/晴海.md').uncheck();
  await click('提交审核 · 1');
  await page.getByText('暂时无法返回提交结果').waitFor();
  await click('提交审核 · 1');
  await page.getByText('团队已收到 1 项改动，无需重复提交').waitFor();
  assert.equal((await probe()).reads.length, 1);
  assert.equal(new Set(uploads.map(row => row.raw)).size, 1);
  assert.deepEqual(uploads.map(row => row.selection), [null, JSON.stringify([stamps[0]]), JSON.stringify([stamps[0]])]);
  assert.deepEqual((await probe()).discarded, ['local-only-1', 'local-only-2']);

  const dialog = page.getByRole('dialog', { name: '发布回执' });
  await click('发布回执');
  await dialog.getByText(/已通过，待发布/).waitFor();
  assert.equal(await button('绑定到本机').count(), 1);
  await click('下一页');
  await dialog.getByText(/已被新修订替代/).waitFor();
  assert.equal(await button('绑定到本机').count(), 0);
  await click('上一页');
  await click('绑定到本机');
  await page.getByText(/请先退出 Nonoka/).waitFor();
  await click('取消');
  assert.deepEqual((await probe()).binds, []);
  await page.evaluate(() => { window.pushProbe.failBind = true; });
  await click('绑定到本机');
  await click('确认绑定');
  await dialog.getByText(/没有对应的本机投稿记录/).waitFor();
  await page.evaluate(() => { window.pushProbe.failBind = false; });
  await click('绑定到本机');
  await click('确认绑定');
  await dialog.getByText(/已绑定 3 个节点.*保留了 1 处本机改动/).waitFor();
  assert.deepEqual((await probe()).binds, Array(2).fill([DEFAULT_SERVER, 'published']));
  assert.deepEqual(receipts, [1, 2, 1]);
  await screenshot('published');
  await click('关闭弹窗', dialog);
  await page.evaluate(() => { window.pushProbe.unchanged = true; });
  await click('发布回执');
  await click('绑定到本机');
  await click('确认绑定');
  await dialog.getByText(/当前库未切换/).waitFor();
  assert.equal((await probe()).changed, 1);
  await click('关闭弹窗', dialog);

  await click('继续提交');
  await checkbox('灯塔').check();
  await page.evaluate(() => window.dispatchEvent(new Event('desktop-local-changed')));
  await page.getByText('本机知识库已切换，请刷新后重新选择。').waitFor();
  assert.ok(await button('发送至团队预览 · 0').isDisabled());
  await click('刷新本机词条');
  await checkbox('灯塔').check();
  await checkbox('晴海').check();
  await page.getByLabel('说明或来源').fill('第一场');
  await click('发送至团队预览 · 2');
  await click('提交审核 · 2');
  await page.getByText('已提交 2 项改动').waitFor();
  await page.getByText(/团队正式发布后，可在「发布回执」中绑定到本机词条/).waitFor();
  assert.equal(uploads[3].raw, uploads[4].raw);
  assert.equal(uploads[4].selection, JSON.stringify(stamps));

  // Returning from a slow local read after leaving the page must not upload.
  await click('继续提交');
  await checkbox('灯塔').check();
  await checkbox('晴海').check();
  await page.getByLabel('说明或来源').fill('第一场');
  await page.evaluate(() => { window.pushProbe.pauseRead = true; });
  await click('发送至团队预览 · 2');
  await page.waitForFunction(() => window.completeRead !== undefined);
  await click('共享与同步');
  await page.getByRole('heading', { name: '历史发布' }).waitFor();
  await page.evaluate(() => window.completeRead());
  await click('整理与合并');
  await button('本机词条').waitFor();
  assert.equal(uploads.length, 5);
  assert.equal((await probe()).discarded.length, 5);

  await click('管理员登录');
  const confirm = page.getByRole('dialog', { name: '管理员登录' });
  await confirm.getByLabel('密码', { exact: true }).fill('fixture-password');
  await click('登录', confirm);
  await button('管理设置').waitFor();
  await button('本机词条').waitFor();
  await page.goto(origin + '/#/quick');
  await checkAdditions(page.locator('.triage .task'));
  assert.equal(await checkbox('选择 灯塔').count(), 0);
  await screenshot('queue');
  await click('编辑');
  await page.getByText(/修改正文会生成新修订/).waitFor();
  await click('取消');
  await click('详情');
  await checkAdditions(page.locator('.document-panel'));
  await screenshot('detail');
  await click('编辑');
  await page.getByText(/新修订不继承原投稿/).waitFor();
  await click('共享与同步');
  await page.locator('.candidate-item .push-summary summary').click();
  await checkAdditions(page.locator('.candidate-grid'));
  await click('创建发布 · 2');
  await checkAdditions(page.locator('.confirmation-list'));
  const exception = checkbox('共享例外');
  assert.ok(!await exception.isChecked());
  await page.getByLabel('发布说明', { exact: true }).fill('首版');
  await exception.check();
  const publish = button('确认并生成发布包');
  assert.ok(await publish.isDisabled());
  const reason = page.getByLabel(/共享例外理由/);
  await reason.fill('具体理由');
  assert.ok(await publish.isDisabled());
  await reason.fill(' 已和节目原片核对 ');
  await screenshot('exception');
  await publish.click();
  await button('创建发布 · 2').waitFor();
  await page.getByRole('dialog').waitFor({ state: 'hidden' });
  assert.equal(publications[0].notes, '首版\n共享例外：已和节目原片核对');
  await click('创建发布 · 2');
  assert.ok(!await exception.isChecked());
  await click('取消');
  await checkbox('选择 灯塔').uncheck();
  await click('创建发布 · 1');
  assert.equal(await exception.count(), 0);
  await publish.click();
  await page.getByRole('dialog').waitFor({ state: 'hidden' });
  assert.equal(publications[1].notes, '');
  await click('回退到此版本');
  await page.getByText(/正文未变，按历史版本恢复误听词和内部关系/).waitFor();
  assert.equal(await exception.count(), 0);
  await click('取消');
  assert.equal(publications.length, 2);
  assert.deepEqual(errors, []);
  console.log('Structured push UI passed', evidence);
} catch (error) {
  await screenshot('failure').catch(() => {});
  console.error(evidence, errors);
  throw error;
} finally {
  await browser.close();
}
