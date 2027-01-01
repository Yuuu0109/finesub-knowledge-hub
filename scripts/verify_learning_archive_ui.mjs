// Run after the frontend build, with the same Playwright options as verify_desktop_ui.mjs.
// All requests are intercepted. No real knowledge base, file picker or team server is used.
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';
import { mkdir, mkdtemp } from 'node:fs/promises';
import { join, resolve, sep } from 'node:path';

const require = createRequire(import.meta.url);
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || 'playwright');
const root = resolve(import.meta.dirname, '..');
const dist = resolve(root, process.env.FRONTEND_DIST || 'frontend/dist');
await mkdir(join(root, 'test-results'), { recursive: true });
const evidence = await mkdtemp(join(root, 'test-results/learning-archive-'));
const browser = await chromium.launch({
  executablePath: process.env.PLAYWRIGHT_EXECUTABLE,
  channel: process.env.PLAYWRIGHT_CHANNEL,
});
const page = await browser.newPage({ viewport: { width: 900, height: 640 } });
page.setDefaultTimeout(5000);
const errors = [];
page.on('pageerror', e => errors.push(e.message));
const origin = 'http://127.0.0.1:5186';
await page.route('**/*', async route => {
  const url = new URL(route.request().url());
  const file = resolve(dist, url.pathname === '/' ? 'index.html' : '.' + decodeURIComponent(url.pathname));
  if (url.origin !== origin || !file.startsWith(dist + sep) || url.pathname.startsWith('/api/')) {
    errors.push('Unexpected request ' + url.pathname);
    return route.abort();
  }
  return route.fulfill({ path: file });
});

await page.addInitScript(() => {
  const status = { active: 'test', activeLabel: '我的知识库', hasLiveDb: true, slots: [], nonokaDir: 'D:\\knowledge' };
  const rows = [
    { id: 'one', source: '第一份.sqlite', createdAt: '2026-12-01T00:00:00Z', archived: 21, duplicates: 3 },
    { id: 'two', source: '第二份.sqlite', createdAt: '2026-12-02T00:00:00Z', archived: 0, duplicates: 1 },
  ];
  const probe = window.archiveProbe = { calls: [], unexpected: [], merged: false };
  window.mygo = {
    locale: 'zh-CN', dir: 'ltr', preferences: {}, on: () => () => {}, once: () => () => {},
    window: { isMaximized: async () => false },
    async call(method, ...args) {
      if (method === 'shell.CheckUpdateStartup' || method === 'shell.RestoreReviewSession') return null;
      if (method === 'shell.Version') return '0.5.0';
      if (method === 'shell.NonokaStatus') return status;
      probe.calls.push([method, ...JSON.parse(JSON.stringify(args))]);
      if (method === 'shell.PreviewLocalKnowledge') return {
        id: 'plan', base: '当前知识库', source: '第一份.sqlite', target: status.nonokaDir,
        subjects: 2, added: 1, identical: 0, merged: 0, conflicts: [], preservesHistory: true,
      };
      if (method === 'shell.ApplyLocalKnowledge') {
        probe.merged = true;
        return { status, learning: { events: 5, evidence: 4, skipped: 8, archived: 21, duplicates: 3 } };
      }
      if (method === 'shell.ListLearningArchives') {
        if (probe.failList) throw new Error('无法读取学习归档');
        return probe.merged ? rows : [];
      }
      if (method === 'shell.ReadLearningArchive') {
        if (probe.failDetails) throw new Error('明细校验失败');
        const [id, offset, limit] = args;
        const total = rows.find(row => row.id === id).archived;
        return { total, items: Array.from({ length: total }, (_, i) => ({
          kind: '人工认可', reason: '个人认可仅保留在来源库', value: '原记录 ' + (i + 1),
        })).slice(offset, offset + limit) };
      }
      if (method === 'shell.SaveLearningArchive') {
        if (probe.cancel) return '';
        return args[1] === 'source' ? 'D:\\source.sqlite' : 'D:\\records.jsonl';
      }
      probe.unexpected.push(method);
      throw new Error('Unexpected call ' + method);
    },
  };
});

const button = (name, scope = page) => scope.getByRole('button', { name, exact: true });
const click = (name, scope) => button(name, scope).click();
const dialog = page.getByRole('dialog', { name: '学习归档' });
const calls = () => page.evaluate(() => window.archiveProbe.calls);
const state = values => page.evaluate(data => Object.assign(window.archiveProbe, data), values);
try {
  await page.goto(origin);
  await click('更多知识库操作');
  assert.deepEqual(await calls(), []);
  await click('学习归档');
  await dialog.getByText('暂无学习归档').waitFor();
  await click('关闭弹窗', dialog);
  await click('合并知识库');
  await page.getByLabel('包含仅自己可见的内容').check();
  await page.getByText(/未匹配记录和完整来源库/).waitFor();
  await click('选择并预览');
  await click('合并并应用');
  await page.getByRole('status').filter({ hasText: /学习事件 5 条、证据 4 条，去重 3 条，未匹配 21 条/ }).waitFor();
  assert.deepEqual(await calls(), [
    ['shell.ListLearningArchives'], ['shell.PreviewLocalKnowledge', 'current', 'file', true],
    ['shell.ApplyLocalKnowledge', 'plan', {}],
  ]);
  await state({ failList: true });
  await click('查看学习归档');
  await dialog.getByRole('alert').filter({ hasText: '无法读取学习归档' }).waitFor();
  await state({ failList: false });
  await click('刷新学习归档');
  await dialog.getByText('第一份.sqlite').waitFor();
  assert.doesNotMatch(await dialog.innerText(), /删除|清理|上传/);
  await dialog.screenshot({ path: join(evidence, 'list.png') });
  await state({ failDetails: true });
  await button('查看明细').first().click();
  await dialog.getByRole('alert').filter({ hasText: '明细校验失败' }).waitFor();
  await state({ failDetails: false });
  await click('刷新学习归档');
  await dialog.getByText('原记录 20', { exact: true }).waitFor();
  assert.equal(await dialog.getByRole('listitem').count(), 20);
  assert.ok(await button('上一页').isDisabled());
  await click('下一页');
  await dialog.getByText('原记录 21', { exact: true }).waitFor();
  assert.match(await dialog.innerText(), /人工认可.*个人认可仅保留在来源库/);
  assert.ok(await button('下一页').isDisabled());
  assert.deepEqual((await calls()).at(-1), ['shell.ReadLearningArchive', 'one', 20, 20]);
  await dialog.screenshot({ path: join(evidence, 'details.png') });
  const before = (await calls()).length;
  await click('另存来源 SQLite');
  await page.getByText(/完整来源库，包含私人内容和历史/).waitFor();
  await click('取消');
  assert.equal((await calls()).length, before);
  await state({ cancel: true });
  await click('另存来源 SQLite');
  await click('确认保存');
  assert.doesNotMatch(await dialog.innerText(), /已保存到/);
  await state({ cancel: false });
  await click('另存来源 SQLite');
  await click('确认保存');
  await dialog.getByText('已保存到 D:\\source.sqlite').waitFor();
  await click('另存未匹配明细');
  await page.getByText(/全部未匹配记录和原因（JSONL）/).waitFor();
  await click('确认保存');
  await dialog.getByText('已保存到 D:\\records.jsonl').waitFor();
  assert.deepEqual((await calls()).slice(before), ['source', 'source', 'details'].map(kind => ['shell.SaveLearningArchive', 'one', kind]));
  await click('返回列表');
  await button('查看明细').last().click();
  await dialog.getByText('没有未匹配的记录').waitFor();
  assert.doesNotMatch(await dialog.innerText(), /原记录|已保存到/);
  assert.ok(await button('另存未匹配明细').isDisabled());
  assert.ok(await button('另存来源 SQLite').isEnabled());
  await click('关闭弹窗', dialog);
  assert.deepEqual(await page.evaluate(() => window.archiveProbe.unexpected), []);
  assert.deepEqual(errors, []);
  console.log(JSON.stringify({ status: 'PASS', evidence, mode: 'mocked desktop learning archive' }));
} catch (error) {
  await page.screenshot({ path: join(evidence, 'failure.png') });
  console.error('Evidence:', evidence, errors);
  throw error;
} finally {
  await browser.close();
}
