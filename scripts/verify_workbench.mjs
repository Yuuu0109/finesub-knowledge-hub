// Run against a newly created, loopback-only database; never accepts a service URL.
import { createRequire } from 'node:module';
import { mkdtemp, mkdir, readFile, writeFile } from 'node:fs/promises';
import { join, resolve } from 'node:path';
import { createHash, randomUUID } from 'node:crypto';
import { spawn } from 'node:child_process';
import { createServer } from 'node:net';
import assert from 'node:assert/strict';
import { checkCompactActions, checkNumericFont } from './ui_assertions.mjs';
const require = createRequire(import.meta.url);
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || 'playwright');
const root = resolve(import.meta.dirname, '..'), dist = resolve(root, process.env.FRONTEND_DIST || 'frontend/dist');
await mkdir(join(root, 'test-results'), { recursive: true });
const evidence = await mkdtemp(join(root, 'test-results', 'workbench-'));
const server = createServer();
await new Promise((resolve, reject) => server.once('error', reject).listen(0, '127.0.0.1', resolve));
const port = server.address().port;
await new Promise(resolve => server.close(resolve));
const base = `http://127.0.0.1:${port}`;
const passphrase = randomUUID(), password = randomUUID();
const python = process.env.REVIEW_TEST_PYTHON || join(root, '.venv', process.platform === 'win32' ? 'Scripts/python.exe' : 'bin/python');
const child = spawn(python, [join(root, 'scripts/workbench_fixture.py')], { cwd: root, windowsHide: true,
  env: { ...process.env, PYTHONDONTWRITEBYTECODE: '1', PYTHONUNBUFFERED: '1', COOKIE_SECURE: 'false', REVIEW_DATA_DIR: evidence,
    REVIEW_TEST_PORT: String(port), REVIEW_TEST_PASSPHRASE: passphrase, REVIEW_TEST_PASSWORD: password }, stdio: ['pipe', 'pipe', 'pipe'] });
const closed = new Promise(resolve => child.once('close', resolve));
let logs = ''; child.stderr.on('data', d => logs += d); child.stdout.on('data', d => logs += d);
let browser, page;
const checks = [], errors = [], responses = [];
async function capture(name) {
  await page.locator('.toast').waitFor({ state: 'hidden' });
  await page.evaluate(() => scrollTo({ top: 0, behavior: 'instant' }));
  await page.screenshot({ path: join(evidence, name), fullPage: true, animations: 'disabled' });
}
const document = name => `# ${name}\n节目中需要核实的用语。\n\n## 档案\n本名: ${name}\n类型: 梗\n\n## 用法\n- 来源：第 25 期 12:34。\n\n## 元数据\n最近更新日期: 2026-10-22\n`;
try {
  for (let i = 0; i < 100; i++) {
    if (child.exitCode !== null) throw new Error('Fixture failed: ' + logs);
    if (await fetch(base + '/api/health').then(r => r.ok).catch(() => false)) break;
    await new Promise(resolve => setTimeout(resolve, 150));
  }
  browser = await chromium.launch({
    headless: true,
    executablePath: process.env.PLAYWRIGHT_EXECUTABLE,
    channel: process.env.PLAYWRIGHT_CHANNEL,
  });
  const context = await browser.newContext({ viewport: { width: 1440, height: 1000 }, serviceWorkers: 'block' });
  await context.addInitScript({ path: join(root, 'scripts/desktop_test_bridge.js') });
  await context.route('**/*', async route => {
    const { origin, pathname } = new URL(route.request().url());
    if (origin !== base) {
      errors.push('Unexpected request outside fixture: ' + origin);
      return route.abort();
    }
    if (pathname.startsWith('/api/')) return route.continue();
    if (pathname === '/') {
      // RestoreReviewSession discards the administrator cookie on every
      // fresh document, retaining the member cookie and remembered username.
      await context.clearCookies({ name: 'review_session' });
      return route.fulfill({ path: join(dist, 'index.html') });
    }
    if (/^\/(assets\/[\w.-]+\.[\w]+|favicon\.png)$/.test(pathname))
      return route.fulfill({ path: join(dist, pathname) });
    return route.abort();
  });
  page = await context.newPage();
  page.setDefaultTimeout(10000);
  const button = name => page.getByRole('button', { name, exact: true });
  async function signInAdmin(restored = false) {
    await button('管理员登录').click();
    const dialog = page.getByRole('dialog', { name: '管理员登录' });
    const username = dialog.getByLabel('管理员账号', { exact: true });
    if (restored) assert.equal(await username.inputValue(), 'review-test-admin');
    else await username.fill('review-test-admin');
    await dialog.getByLabel('密码', { exact: true }).fill(password);
    await dialog.getByRole('button', { name: '登录', exact: true }).click();
    await button('管理设置').waitFor();
  }
  async function reloadAsAdmin() {
    const url = page.url();
    await page.reload();
    await signInAdmin(true);
    assert.equal(page.url(), url);
  }
  page.on('pageerror', e => errors.push(e.message));
  page.on('response', r => { if (r.url().includes('/api/')) responses.push([r.status(), r.url()]); });
  await page.goto(base);
  await button('登录').click();
  await button('团队口令').click();
  await page.getByLabel('访问口令', { exact: true }).waitFor();
  await capture('login-desktop.png');
  await page.getByLabel('访问口令', { exact: true }).fill(passphrase);
  await page.getByRole('dialog', { name: '登录' }).getByRole('button', { name: '登录', exact: true }).click();
  await button('团队知识库').click();
  await page.getByRole('heading', { name: '知识条目', exact: true }).waitFor();
  await signInAdmin();
  await page.getByRole('heading', { name: '知识条目', exact: true }).waitFor();
  await capture('library-desktop.png');
  checks.push('桌面登录后进入团队知识库，切换管理员后保留当前页面');
  await button('整理与合并').click();
  await button('导入批次').click();
  await button('新建导入').click();
  await capture('import-dialog.png');
  await page.getByLabel('批次名称').fill('连续审核验收');
  await page.locator('input[type=file]:not([webkitdirectory])').setInputFiles(['问候语甲', '问候语乙', '问候语丙'].map(name => ({ name: name + '.md', mimeType: 'text/markdown', buffer: Buffer.from(document(name)) })));
  await page.getByRole('button', { name: '上传并预检', exact: true }).click();
  await button('导入待审').waitFor();
  await checkNumericFont(page.locator('.import-summary strong').first());
  await checkCompactActions(page.locator('.import-table'));
  await capture('import-confirm.png');
  await button('导入待审').click();
  await button('查看词条').click();
  await page.getByText('当前导入批次', { exact: true }).waitFor();
  await button('通用知识').click();
  await page.waitForURL(/category=common/);
  await checkCompactActions(page.locator('.index-panel .filters'));
  await page.locator('.editor-panel .markdown').getByText('节目中需要核实的用语。').waitFor();
  await page.getByRole('button', { name: '开始审核', exact: true }).click();
  await button('通过').waitFor();
  checks.push('真实文件上传、worker 预检、确认导入、按批次进入审核');
  const firstUrl = page.url();
  const firstTitle = await page.locator('.review-heading h1').textContent();
  await button('编辑').click();
  await capture('revision-desktop.png');
  await page.getByLabel('Markdown 正文').fill(document(firstTitle.trim()) + '\n- 草稿来源补充。\n');
  await button('对比').click();
  await page.getByLabel('对比版本', { exact: true }).selectOption('published');
  await button('编辑').click();
  assert.match(await page.getByLabel('Markdown 正文').inputValue(), /草稿来源补充/);
  assert.equal(await page.evaluate(() => window.dispatchEvent(new Event('desktop-before-update', { cancelable: true }))), true);
  // The unchanged draft was already persisted. Exercise a genuinely dirty write.
  assert.equal(await page.getByLabel('Markdown 正文').evaluate(input => {
    const setItem = Storage.prototype.setItem;
    try {
      Storage.prototype.setItem = () => { throw new DOMException('Test quota', 'QuotaExceededError'); };
      input.value += '\n- 写入失败演示。';
      input.dispatchEvent(new Event('input', { bubbles: true }));
      return window.dispatchEvent(new Event('desktop-before-update', { cancelable: true }));
    } finally { Storage.prototype.setItem = setItem; }
  }), false);
  await page.evaluate(() => sessionStorage.clear());
  await reloadAsAdmin();
  await button('编辑').click();
  assert.match(await page.getByLabel('Markdown 正文').inputValue(), /草稿来源补充/);
  assert.equal(await button('通过').isDisabled(), true);
  // Recreate the previous desktop version's draft for this same account.
  const entryId = firstUrl.match(/review\/([^?]+)/)[1];
  const before = await (await context.request.get(base + '/api/auth/me')).json();
  const suffix = `:${before.user.id}:${entryId}`;
  const keys = await page.evaluate(({ team, suffix }) => {
    const scoped = Object.keys(localStorage).find(key => key.endsWith(`:finesub-edit:${team}${suffix}`));
    if (!scoped) throw new Error('未找到团队草稿');
    const legacy = scoped.replace(`:finesub-edit:${team}${suffix}`, `:finesub-edit${suffix}`);
    localStorage.setItem(legacy, localStorage.getItem(scoped));
    localStorage.removeItem(scoped);
    return { scoped, legacy };
  }, { team: before.team.id, suffix });
  await reloadAsAdmin();
  await button('编辑').click();
  assert.match(await page.getByLabel('Markdown 正文').inputValue(), /草稿来源补充/);
  assert.ok(await page.evaluate(({ scoped, legacy }) => !!localStorage.getItem(scoped) && !localStorage.getItem(legacy), keys));
  checks.push('旧版草稿恢复并迁移至对应团队、账号和词条');
  // Simulate another administrator revising while this editor holds an older draft.
  const me = await (await context.request.get(base + '/api/auth/me')).json();
  const detail = await (await context.request.get(base + '/api/entries/' + entryId)).json();
  const concurrent = await context.request.post(base + '/api/entries/' + entryId + '/revisions', { headers: { 'X-CSRF-Token': me.csrf }, data: { base_revision: detail.entry.id, content: document(firstTitle.trim()) + '\n- 并行修订。\n', source: '并行管理员' } });
  assert.equal(concurrent.status(), 200);
  await button('保存新版本').click();
  await page.getByText('内容已被其他管理员修改，请刷新后合并', { exact: true }).waitFor();
  assert.match(await page.getByLabel('Markdown 正文').inputValue(), /草稿来源补充/);
  await reloadAsAdmin();
  await button('编辑').click();
  await button('覆盖继续').waitFor();
  assert.equal(await button('保存新版本').isDisabled(), true);
  const discard = page.getByRole('dialog', { name: '丢弃未保存的修改？' });
  await button('丢弃').click();
  await discard.waitFor();
  assert.ok(await discard.getByRole('button', { name: '取消' }).evaluate(el => el === document.activeElement));
  await discard.screenshot({ path: join(evidence, 'discard-confirm.png') });
  await page.keyboard.press('Enter');
  await discard.waitFor({ state: 'hidden' });
  assert.match(await page.getByLabel('Markdown 正文').inputValue(), /草稿来源补充/);
  await button('丢弃').click();
  await discard.getByRole('button', { name: '确认丢弃' }).click();
  assert.match(await page.getByLabel('Markdown 正文').inputValue(), /并行修订/);
  await reloadAsAdmin();
  await button('编辑').click();
  assert.doesNotMatch(await page.getByLabel('Markdown 正文').inputValue(), /草稿来源补充/);
  checks.push('丢弃修改默认聚焦取消，回车保留草稿，明确确认后恢复当前版本且刷新不再载入原草稿');
  await button('对比').click();
  await checkNumericFont(page.locator('.diff-totals b').first());
  await checkNumericFont(page.locator('.line-number').first());
  checks.push('导入统计、增删行数和行号使用界面字体并按位对齐');
  await capture('review-desktop.png');
  checks.push('持久草稿、对比不覆盖编辑、409 冲突保护、旧基线提示');
  await page.getByLabel('审核备注').fill('已核对节目原句与对应时间码。');
  await capture('decision-panel.png');
  await button('通过').click();
  await page.waitForURL(url => url.href !== firstUrl);
  assert.match(page.url(), /batch_id=/);
  assert.match(page.url(), /category=common/);
  await page.getByLabel('备注', { exact: true }).fill('需要核对正式字幕的写法。');
  const secondUrl = page.url();
  await button('提交备注').click();
  await page.getByText('需要核对正式字幕的写法。').waitFor();
  await button('下一条').click();
  await page.waitForURL(url => url.href !== secondUrl);
  await button('通过').waitFor();
  checks.push('管理员裁决与成员记录后继续同一筛选队列');
  const lastTitle = await page.locator('.review-heading h1').innerText();
  await button('返回').click();
  assert.match(page.url(), /batch_id=/);
  assert.equal(await button('通用知识').getAttribute('aria-pressed'), 'true');
  assert.equal(await button(lastTitle).getAttribute('aria-current'), 'true');
  await Promise.all([page.waitForResponse(r => r.url().includes('reviewed=no') && r.status() === 200), page.getByLabel('我的审核记录').selectOption('no')]);
  await page.waitForURL(/reviewed=no/);
  await page.locator('.editor-panel .markdown').waitFor();
  await capture('queue-desktop.png');
  await button('共享与同步').click();
  await page.getByLabel(/选择全部可发布变更/).check();
  await page.getByRole('button', { name: /创建发布 ·/ }).click();
  await page.getByLabel('版本名称').fill('审核流程验收发布');
  await capture('publish-dialog.png');
  await page.getByRole('button', { name: '确认并生成发布包' }).click();
  const packageLink = page.getByRole('link', { name: '知识库包', exact: true });
  await packageLink.waitFor({ timeout: 15000 });
  assert.match(await packageLink.getAttribute('href'), /^\/api\/releases\/[^/]+\/download$/);
  const download = page.waitForEvent('download');
  await packageLink.click();
  const zip = join(evidence, 'review-release.zip');
  await (await download).saveAs(zip);
  const digest = createHash('sha256').update(await readFile(zip)).digest('hex');
  assert.equal(digest, await page.locator('.package-info code').first().textContent());
  checks.push('发布条件检查、worker 生成正式包，桌面保存桥收到的文件与发布校验值一致');
  await page.goto(base + '/#/dashboard');
  await page.getByRole('heading', { name: '待审核', exact: true }).waitFor();
  await page.locator('.filters').waitFor();
  await page.locator('.toast').waitFor({ state: 'hidden' });
  await capture('dashboard-desktop.png');
  await page.setViewportSize({ width: 900, height: 640 });
  await page.goto(firstUrl);
  await page.locator('.review-heading h1').waitFor();
  await checkCompactActions(page.locator('.review-top'));
  await capture('review-900.png');
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true, 'overflow at 900px');
  await page.locator('.decision-panel').waitFor();
  await page.getByLabel('切换版本').waitFor();
  await button('对比').click();
  await page.getByLabel('对比版本').selectOption('published');
  await capture('review-900-versions.png');
  checks.push('旧工作台链接、1440 × 1000 和 900 × 640 桌面布局、紧凑按钮及对比版本');
  await page.setViewportSize({ width: 1440, height: 1000 });
  await page.goto(base + '/#/settings');
  await page.getByLabel('导出兼容规则').waitFor();
  const profile = page.getByLabel('导出兼容规则');
  assert.match(await profile.textContent(), /FineSub 0\.6\.0 · schema 6/);
  assert.match(await profile.textContent(), /FineSub 0\.5\.1 · schema 5/);
  await profile.selectOption('finesub-0.6.0');
  await Promise.all([page.waitForResponse(r => r.url().endsWith('/api/settings') && r.request().method() === 'PUT' && r.status() === 200), page.getByRole('button', { name: '保存设置', exact: true }).click()]);
  await reloadAsAdmin();
  await page.getByLabel('导出兼容规则').waitFor();
  assert.equal(await page.getByLabel('导出兼容规则').inputValue(), 'finesub-0.6.0');
  await capture('schema6-settings.png');
  await page.goto(base + '/#/imports');
  await button('新建导入').click();
  await page.getByLabel('批次名称').fill('schema 6 页面验收');
  const modern = '# 新版知识验收\n新版事实短句验收。\n\n## 档案\n- [本名] 新版知识验收\n- [别名] 新版验收\n\n## 背景\n<!-- 人改版历史仅作提示 -->\n- [说明] 乐队成员来自同一所学校。\n\n## 元数据\n最近更新日期: 2026-10-22\n';
  await page.locator('input[type=file]:not([webkitdirectory])').setInputFiles({ name: '新版知识验收.md', mimeType: 'text/markdown', buffer: Buffer.from(modern) });
  await page.getByRole('button', { name: '上传并预检', exact: true }).click();
  await button('导入待审').waitFor();
  await capture('schema6-import-confirm.png');
  await button('导入待审').click();
  await button('查看词条').click();
  await page.getByRole('button', { name: '开始审核', exact: true }).click();
  await page.locator('.review-heading h1').filter({ hasText: '新版知识验收' }).waitFor();
  await button('编辑').click();
  assert.match(await page.getByLabel('Markdown 正文').inputValue(), /来自同一所学校/);
  await page.getByLabel('Markdown 正文').fill(modern.replace('同一所学校', '同一所高中'));
  await button('保存新版本').click();
  await page.getByText('新版本已保存', { exact: true }).waitFor();
  await page.getByLabel('审核备注').fill('已核对新版事实短句。');
  const [decision] = await Promise.all([
    page.waitForResponse(r => r.url().includes('/api/entries/') && r.url().endsWith('/decision') && r.request().method() === 'POST'),
    button('通过').click(),
  ]);
  assert.equal(decision.status(), 200);
  await page.locator('.decision-status .approved').waitFor();
  await capture('schema6-review.png');
  checks.push('schema 5/6 设置、刷新持久化、新版事实短句上传/修订/裁决');
  assert.deepEqual(errors, []);
} catch (error) {
  await page?.screenshot({ path: join(evidence, 'failure.png'), fullPage: true }).catch(() => {});
  await writeFile(join(evidence, 'failure.txt'), String(error) + '\n' + JSON.stringify({ errors, responses }, null, 2) + '\n' + logs);
  console.error('Evidence:', evidence);
  throw error;
} finally {
  try {
    await browser?.close();
  } finally {
    child.stdin.end();
    assert.equal(await closed, 0, 'Fixture failed: ' + logs);
  }
}
await writeFile(join(evidence, 'result.json'), JSON.stringify({ checks, pageErrors: errors }, null, 2));
console.log(JSON.stringify({ status: 'PASS', evidence, checks }, null, 2));
