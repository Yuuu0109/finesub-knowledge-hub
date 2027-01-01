// Browser checks of the desktop update dialog, driven through a mocked
// `window.mygo` runtime: the page code runs for real, no native code does.
//
// What this can prove: the dialog states, the wording, which calls the page makes
// and in what order, and that the page never installs or restarts on its own.
// What it cannot prove: that Go verifies the signature or replaces the files —
// that lives in desktop/main.go and desktop/main_test.go.
//
// Needs the built frontend (frontend/dist) and Playwright:
//   PLAYWRIGHT_MODULE=<path to playwright or playwright-core> [PLAYWRIGHT_EXECUTABLE=<chromium>] \
//     node scripts/verify_desktop_ui.mjs
import { createRequire } from 'node:module';
import { createServer } from 'node:http';
import { readFile, mkdir, mkdtemp, writeFile } from 'node:fs/promises';
import { resolve, join, extname, sep } from 'node:path';
import assert from 'node:assert/strict';
import { DEFAULT_SERVER as serverAddress } from '../frontend/src/server.ts';
import { checkCompactActions, checkFieldSizes, checkNumericFont, controlStyle } from './ui_assertions.mjs';
import { verifyStorageUI } from './verify_storage_ui.mjs';
import { rawFont, verifyEditorUI, workspaceFonts } from './verify_editor_ui.mjs';
const require = createRequire(import.meta.url);
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || 'playwright');
const root = resolve(import.meta.dirname, '..'), dist = join(root, 'frontend/dist');
// The version comes from the desktop manifest, which is what the page reads
// through shell.Version; the update the mock offers is the next patch. Keeping it
// out of this file means a release bump needs no edit here, and there is no
// fourth copy of the number to forget.
const { version } = JSON.parse(await readFile(join(root, 'desktop/mygo.json'), 'utf8'));
const [major, minor, patch] = version.split('.');
const newer = `${major}.${minor}.${Number(patch) + 1}`;
const oldAddress = 'https://retired.example.test';
const routeKey = `${serverAddress}:finesub-update-route`;
await mkdir(join(root, 'test-results'), { recursive: true });
const evidence = await mkdtemp(join(root, 'test-results/desktop-ui-'));
const server = createServer(async (request, response) => {
  const pathname = new URL(request.url, 'http://localhost').pathname;
  const path = resolve(dist, '.' + (pathname === '/' ? '/index.html' : decodeURIComponent(pathname)));
  if (!path.startsWith(dist + sep)) { response.writeHead(403).end(); return; }
  try {
    response.setHeader('Content-Type', ({ '.html': 'text/html', '.js': 'text/javascript', '.css': 'text/css', '.png': 'image/png' })[extname(path)] || 'application/octet-stream');
    response.end(await readFile(path));
  } catch { response.writeHead(404).end(); }
});
await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
let browser, page;
const errors = [], checks = [], notes = [];
async function checkEditMenu(target, expected) {
  await page.evaluate(() => {
    window.editMenu = null;
    window.contextPrevented = false;
    window.addEventListener('contextmenu', event => { window.contextPrevented = event.defaultPrevented; }, { once: true });
  });
  await target.click({ button: 'right', position: { x: 18, y: 12 } });
  assert.ok(await page.evaluate(() => window.contextPrevented), '不能弹出浏览器菜单');
  assert.deepEqual(await page.evaluate(() => window.editMenu), expected);
}
try {
  browser = await chromium.launch({
    headless: true,
    ...(process.env.PLAYWRIGHT_EXECUTABLE ? { executablePath: process.env.PLAYWRIGHT_EXECUTABLE } : {}),
    ...(process.env.PLAYWRIGHT_CHANNEL ? { channel: process.env.PLAYWRIGHT_CHANNEL } : {})
  });
  // Loading the embedded assets outside MyGo must not start a second client.
  const plain = await browser.newPage();
  const plainCalls = [];
  plain.on('request', req => { if (new URL(req.url()).pathname.startsWith('/api/')) plainCalls.push(req.url()); });
  await plain.goto(`http://127.0.0.1:${server.address().port}/`, { waitUntil: 'networkidle' });
  assert.match(await plain.locator('#app').innerText(), /请使用 FineSub Knowledge Hub 桌面客户端/);
  assert.equal(await plain.locator('form, #app-navigation, .desktop-bar').count(), 0);
  assert.deepEqual(plainCalls, []);
  await plain.close();
  checks.push('没有 MyGo 运行环境时不挂载应用，也不请求团队接口');
  page = await browser.newPage({ viewport: { width: 1200, height: 900 } });
  page.on('pageerror', e => errors.push(e.message));
  await page.addInitScript(({ version, newer, serverAddress, oldAddress }) => {
    // Simulate upgrading with a custom server and a pending settings redirect.
    if (localStorage.getItem('finesub-review.server') === null)
      localStorage.setItem('finesub-review.server', oldAddress);
    sessionStorage.setItem('finesub-review.server-setup', 'true');
    // The scenario the mock answers with, and what the page was seen asking for.
    window.scenario = { check: 'new', install: 'ok' };
    window.counts = { startup: 0, check: 0, install: 0, apply: 0, minimize: 0, close: 0, nonoka: 0 };
    let maximized = false;
    window.requests = [];
    window.savedDownloads = [];
    window.replacements = [];
    window.modelQueries = [];
    window.extractCalls = [];
    window.localCalls = [];
    window.sessionCalls = [];
    const team = { id: 'default', slug: 'default', name: '美香字幕组知识库' };
    const sessions = ['1', '2'].map(id => ({
      id, team_id: team.id, name: '汇总测试' + id, sources: [], status: 'collecting', updated_at: '2026-12-29T00:00:00Z',
      profile: 'finesub-0.9.0', stats: { total_units: 0, buckets: {} },
    }));
    window.invalidEvents = [];
    document.addEventListener('invalid', event => window.invalidEvents.push(event), true);
    const release = {
      id: 'legacy-1', name: '知识库 · 2026-12-29 02:30', count: 20, current: true, status: 'ready',
      profile: 'legacy-preserve', created_at: '2026-12-29T02:30:00Z',
      report: { distribution: 'admin-export', files: 22,
        delta: Array.from({ length: 20 }, (_, index) => ({
          revision_id: 'r' + index, operation: index < 3 ? 'changed' : 'new',
          path: 'common/场景用语' + (index + 1) + '.md',
        })),
        sha256: '5dd042bc1317e19e9473d32caad73bc2bb5702017493924b0007892442590089' },
    };
    window.releases = [release, {
      ...release, id: 'native-2', name: '原生版本', current: false, profile: 'finesub-0.9.0',
      report: { ...release.report, delta: release.report.delta.slice(0, 3), distribution: 'independent-package',
        native: { engine: 'nonoka/finesub-knowledge', schema: 6, subjects: 20, style_migrations: [] },
        nonoka_ready: true, nonoka_bundle_sha256: 'b'.repeat(64) },
    }];
    const listeners = new Map();
    window.emitGo = (name, payload) => listeners.get(name)?.(payload);

    const toBase64 = text => btoa(String.fromCharCode(...new TextEncoder().encode(text)));

    // A channel as the bridge hands it to Go: values arrive in order, the reader
    // takes them one at a time, and the end of the queue ends the iteration.
    // @mygo-plugins/fetch passes one to plugin:fetch.Fetch for the response body.
    function channel() {
      const queued = [], waiting = [];
      let ended = false;
      const end = () => {
        if (ended) return;
        ended = true;
        for (const resolve of waiting.splice(0)) resolve({ value: undefined, done: true });
      };
      return {
        close: end,
        push(value) {
          if (ended) return;
          if (waiting.length > 0) waiting.shift()({ value, done: false });
          else queued.push({ value, done: false });
        },
        end,
        [Symbol.asyncIterator]: () => ({
          next() {
            if (queued.length > 0) return Promise.resolve(queued.shift());
            if (ended) return Promise.resolve({ value: undefined, done: true });
            return new Promise(resolve => waiting.push(resolve));
          }
        })
      };
    }

    // The reply CheckUpdate/CheckUpdateStartup resolve with. Up to date is null,
    // because Go returns a nil *UpdateInfo and the bridge marshals that as JSON
    // null; a zero struct would arrive as a truthy object with an empty version
    // number, which the dialog would show as "新版本" with a download button.
    // That Go side is pinned by TestCheckUpdateReturnsNilWhenUpToDate.
    function checkAnswer() {
      if (window.scenario.check === 'rate-limit')
        throw new Error('更新源暂时拒绝访问：GitHub 接口对同一地址每小时限 60 次，本次请求已用尽。请约一小时后重试；当前版本可正常使用: mygo: checking for updates: GET https://api.github.com/repos/x/y/releases: 403 Forbidden');
      if (window.scenario.check === 'network')
        throw new Error('无法连接更新源，请检查网络后重试；如使用代理或企业网络，可能无法访问 api.github.com: mygo: checking for updates: Get "https://api.github.com/repos/x/y/releases": dial tcp 20.205.243.168:443: i/o timeout');
      if (window.scenario.check === 'latest') return null;
      return { version: newer, notes: '本版说明仅用于验收。', prepared: false };
    }
    const gate = name => new Promise(resolve => { window[name] = resolve; });

    window.mygo = {
      locale: 'zh-CN',
      dir: 'ltr',
      preferences: {},
      channel,
      on: (name, fn) => { listeners.set(name, fn); return () => listeners.delete(name); },
      window: {
        minimize: async () => { window.counts.minimize++; },
        toggleMaximize: async () => { maximized = !maximized; },
        isMaximized: async () => maximized,
        close: async () => { window.counts.close++; },
      },
      once: () => () => {},
      async call(method, ...args) {
        if (method === 'plugin:fetch.Fetch') {
          const [request, parts] = args;
          const { origin, pathname: path, search } = new URL(request.url);
          if (origin !== serverAddress) throw new Error('请求未使用内置团队服务器');
          window.requests.push(path + search);
          const answer = (status, statusText, body) => {
            parts.push({ status, statusText, url: request.url, headers: [['Content-Type', 'application/json']] });
            parts.push({ chunk: toBase64(JSON.stringify(body)) });
            parts.end();
          };
          if (/\/auth\/(enter|upgrade)\b|\/legacy-access\b|\/passphrase\b/.test(path)) {
            sessionStorage.setItem('obsolete-auth-request', path);
            throw new Error('不应请求旧登录接口');
          }
          if (window.scenario.offline) {
            answer(503, 'Offline', { detail: '团队服务暂时不可用' });
            return;
          }
          if (path === '/api/bootstrap') {
            // Held until the test releases it, so the update check is observed
            // while the shell is still connecting.
            if (!window.connectionFinished)
              await new Promise(resolve => { window.finishConnect = () => { window.connectionFinished = true; resolve(); }; });
            answer(200, 'OK', { initialized: true, account_auth: true });
            return;
          }
          const identity = () => {
            const manager = window.accountName === 'mika';
            const elevated = manager && !!window.adminActive;
            const user = {
              id: manager ? 'test-admin' : 'test-member', username: window.accountName, active: true,
              name: manager ? '测试昵称' : '普通昵称', role: elevated ? 'admin' : 'member', is_super_admin: elevated,
            };
            const selected = { ...team, can_manage: manager };
            return { account: true, user, team: selected, teams: [selected], csrf: elevated ? 'fixture' : 'member' };
          };
          if (path === '/api/auth/sign-in' || (window.signedIn && path === '/api/auth/login')) {
            const credentials = JSON.parse(atob(request.body));
            const username = credentials.username.toLowerCase();
            if (Object.keys(credentials).sort().join(',') !== 'password,username' ||
                !['mika', 'reader'].includes(username) ||
                (path === '/api/auth/login' && (window.accountName !== username || username !== 'mika')))
              throw new Error('账号登录或管理员身份不符');
            if (credentials.password !== 'test-password') {
              answer(401, 'Unauthorized', { detail: '账号或密码错误，或账号已停用' });
              return;
            }
            window.signedIn = true;
            window.accountName = username;
            window.adminActive = username === 'mika';
            answer(200, 'OK', identity());
            return;
          }
          if (window.signedIn) {
            if (path === '/api/auth/logout') window.adminActive = false;
            if (path === '/api/auth/leave') {
              window.signedIn = false;
              answer(200, 'OK', { ok: true });
              return;
            }
            if (path === '/api/releases/legacy-1/download') {
              const name = request.url.endsWith('?archive=true') ? 'audit.zip' : 'knowledge.zip';
              parts.push({ status: 200, statusText: 'OK', url: request.url,
                headers: [['Content-Disposition', 'attachment; filename="' + name + '"']] });
              parts.push({ chunk: window.corruptDownload ? 'UEsA/g==' : 'UEsA/w==' }); // 50 4b 00 ff
              parts.end();
              return;
            }
            const entry = { id: 'revision-1', entry_id: 'entry-1', title: '木漏れ日', summary: '树叶间洒落的阳光', category: 'common', kind: '用语', number: 1, status: 'pending', review_count: 2, created_at: '2026-11-06T10:00:00Z', updated_at: '2026-11-06T10:00:00Z' };
            if (path === '/api/merge-sessions/1/sources') {
              window.sourceBody = atob(request.body);
              sessions[0].sources = [{ id: 'one', code: 'S1', label: '测试成员', source_kind: 'nonoka_sqlite_extract' }];
              sessions[0].status = 'ready';
              sessions[0].stats = { total_units: 1, buckets: { pure_new: 1 } };
              answer(200, 'OK', { code: 'S1', docs: 3 });
              return;
            }
            const { user } = identity();
            const data = {
              '/api/users': [user], '/api/notices': [], '/api/settings': { name: team.name, team_id: team.id }, '/api/teams': [],
              '/api/team/members': [{ ...user, account_active: true, has_membership: true }],
              '/api/auth/me': identity(), '/api/auth/logout': identity(),
              '/api/quick/cards': { items: [], done: 0, total: 0 },
              '/api/releases': window.releases, '/api/releases/candidates': [],
              '/api/releases/native-2/rollback-preview': { parent_id: 'legacy-1', compensating: true, items: [] },
              '/api/merge-sessions': sessions, '/api/imports': [],
              '/api/merge-sessions/1/units': { session: sessions[0], items: sessions[0].sources.length ? [
                { id: 'one', target_path: 'common/山海.md', bucket: 'pure_new', status: 'ready',
                  ai_status: 'not_needed', conflicts: [], candidates: [{ reasons: ['测试归类原因'] }] },
                { id: 'two', target_path: 'common/星河.md', bucket: 'unstructured_note', status: 'open',
                  ai_status: 'pending', conflicts: [], candidates: [] },
              ] : [] },
              '/api/merge-sessions/2/units': { session: sessions[1], items: [] },
              '/api/merge-sessions/1/index': {},
              '/api/quick/queue': { total: 0, risk: 0, count: 0, items: [] },
              '/api/dashboard': { total: 128, counts: { pending: 24, needs_changes: 6 }, pending_publish: 12, reviews: 86, recent_batches: [] },
              '/api/entries': { items: [entry], total: 1 },
              '/api/entries/entry-1': {
                entry: { ...entry, current_revision: entry.id, content: '# 木漏れ日\n\n树叶间洒落的阳光。' },
                diff: ['+树叶间洒落的阳光。'],
              },
            };
            if (path === '/api/entries' && window.scenario.holdEntries) await gate('finishEntries');
            if (path in data) { answer(200, 'OK', data[path]); return; }
          }
          answer(401, 'Unauthorized', { detail: '请先登录个人账号' });
          return;
        }
        if (['shell.RestoreReviewSession', 'shell.SaveReviewSession', 'shell.ForgetReviewSession'].includes(method)) {
          window.sessionCalls.push([method, ...args]);
          if (args[0] !== serverAddress) throw new Error('登录记录未使用内置团队服务器');
          // Retain the account identity across reloads, never its elevated session.
          if (method === 'shell.RestoreReviewSession') {
            const state = sessionStorage.getItem('mock-member');
            window.signedIn = ['mika', 'reader'].includes(state);
            window.accountName = state;
            window.adminActive = false;
            if (state) window.connectionFinished = true;
            return state ? { adminUsername: sessionStorage.getItem('mock-admin-name') || '' } : null;
          }
          if (method === 'shell.SaveReviewSession') {
            sessionStorage.setItem('mock-member', window.accountName);
            sessionStorage.setItem('mock-admin-name', args[1]);
          } else {
            window.adminActive = false;
            if (args[1]) return;
            window.signedIn = false;
            sessionStorage.removeItem('mock-member');
            sessionStorage.removeItem('mock-admin-name');
          }
          return;
        }
        if (method.includes('LocalKnowledge') || method.endsWith('LocalMerge') ||
            method === 'shell.PreviewTeamMerge' || method === 'shell.SaveLocalMergeBackup') {
          window.localCalls.push([method, ...JSON.parse(JSON.stringify(args))]);
          if (method === 'shell.PreviewTeamMerge') {
            window.localPlan = { id: 'team-' + args[1].releaseId, base: '当前知识库', source: args[1].releaseName,
              target: 'D:\\knowledge', subjects: 24, added: 4, identical: 15, merged: 1, skippedPrivate: 0,
              preservesHistory: true, modelResolved: 0, modelEligible: 0, conflicts: [] };
            return window.localPlan;
          }
          if (method === 'shell.PreviewLocalKnowledge') {
            if (window.scenario.cancelPick) return null;
            const merge = !!args[0], withModel = merge && !args[2];
            window.localPlan = { id: 'plan', base: merge ? '基础库' : '', source: args[2] ? '补充.sqlite' : '补充.zip', target: 'D:\\knowledge',
              subjects: 6, added: 1, identical: 1, merged: 2, skippedPrivate: 0,
              preservesHistory: args[0] === 'current',
              history: args[0] === 'current' ? { revisions: 12, events: 7, evidence: 4, acks: 2 } : undefined,
              modelResolved: 0, modelEligible: withModel ? 2 : 0,
              conflicts: withModel ? ['common/山海.md', 'common/草原.md'] : merge ? ['common/山海.md'] : [] };
            return window.localPlan;
          }
          if (method === 'shell.ResolveLocalMerge') {
            if (window.scenario.modelFailure) throw new Error('模型暂时不可用，请手动选择或重试');
            return { ...window.localPlan, id: 'resolved', modelResolved: 1, modelEligible: 0, conflicts: ['common/山海.md'] };
          }
          if (method === 'shell.AppendLocalMerge') {
            if (window.scenario.cancelPick) return null;
            window.localPlan = { ...window.localPlan, id: 'appended', source: '补充.sqlite ＋ 第三份',
              subjects: 8, added: 3, merged: 3, conflicts: ['common/山海.md'],
              warnings: ['山海与已有别名同名，请核对。', '草原与已有别名同名，请核对。'] };
            return window.localPlan;
          }
          if (method === 'shell.LocalKnowledgeConflict') return {
            base: { path: args[1], body: '原始正文', kind: '作品' },
            incoming: { path: args[1], body: args[0] === 'appended' ? '第三份正文' : '新正文', kind: '用语' },
            ...(args[0] === 'resolved' ? {
              suggested: { path: args[1], body: '建议正文', kind: '作品' },
              reason: '同名词条分类不同，请确认。',
            } : {}),
          };
          if (method === 'shell.ApplyLocalKnowledge') return {
            status: await window.mygo.call('shell.NonokaStatus'),
            learning: window.localPlan.source.includes('.sqlite') ? { events: 4, evidence: 3, skipped: 2 } : undefined,
          };
          if (method === 'shell.SaveLocalMerge') return 'D:\\merged.zip';
          if (method === 'shell.SaveLocalMergeBackup') return window.scenario.cancelPick ? '' : 'D:\\backup.zip';
          return;
        }
        if (method === 'shell.ShowEditMenu') {
          const [kind, selected, x, y] = args;
          if (!Number.isInteger(x) || !Number.isInteger(y) || args.length !== 4) throw new Error('菜单参数错误');
          window.editMenu = [kind, selected];
          return;
        }
        if (method === 'shell.Version') return version;
        if (method === 'shell.CheckUpdateStartup') { window.counts.startup++; await gate('finishStartupCheck'); return checkAnswer(); }
        if (method === 'shell.CheckUpdate') { window.counts.check++; return checkAnswer(); }
        if (method === 'shell.DownloadUpdate') {
          window.counts.install++;
          await gate('finishInstall');
          if (window.scenario.install === 'signature')
            throw new Error(`更新包签名校验未通过，未安装任何内容，当前版本未改变。请重试；若反复失败请到发布页手动下载: mygo: installing the update: the update is not signed with the app's key`);
          return;
        }
        if (method === 'shell.ApplyUpdate') { window.counts.apply++; throw new Error('重启失败：无法启动新版本（模拟）'); }
        if (method === 'shell.SaveDownload') {
          window.savedDownloads.push(JSON.parse(JSON.stringify(args)));
          if (typeof args[1] !== 'string') throw Error('invalid argument 2: json: cannot unmarshal JSON object into Go []uint8');
          return 'C:\\Downloads\\saved.zip';
        }
        if (method === 'shell.ApplyNonokaRelease' || method === 'shell.ApplyNonokaPackage') {
          window.replacements.push([method, ...args]);
          return { status: await window.mygo.call('shell.NonokaStatus'), subjects: 20 };
        }
        if (method === 'shell.OpenExternal') {
          if (window.scenario.linkFailure) throw new Error('模拟打开外链失败');
          return;
        }
        if (method === 'shell.ListLLMModels') {
          const { provider, apiKey, baseUrl } = args[0];
          window.modelQueries.push({ provider, hasKey: !!apiKey, baseUrl });
          if (window.scenario.holdModels === provider) await gate('finishModels');
          if (window.scenario.failModels) throw new Error('获取模型失败（HTTP 403）');
          if (window.scenario.emptyModels) return [];
          if (!['codex', 'agy'].includes(provider) && !apiKey && !window.localLLM?.hasApiKey)
            throw new Error('填写 API Key 后可获取模型');
          return [
            { id: provider + '-a', name: 'Alpha' }, { id: provider + '-b', name: 'Beta' },
            { id: provider + '-c' }, { id: provider + '-d' }, { id: provider + '-e' },
          ];
        }
        if (method === 'shell.GetLocalConfig') return {
          nonokaDir: '', defaultNonokaDir: 'C:\\Users\\Test\\AppData\\Roaming\\Nonoka X\\engines\\finesub-knowledge\\knowledge',
          effectiveNonokaDir: 'C:\\Users\\Test\\AppData\\Roaming\\Nonoka X\\engines\\finesub-knowledge\\knowledge',
          llm: window.localLLM || { provider: 'codex', model: '', baseUrl: '', hasApiKey: false, apiKeyMask: '', cliPath: '', codexHome: '', timeout: 180 },
        };
        if (method === 'shell.SaveLocalConfig') {
          const input = args[0] || {};
          if ('nonokaDir' in input) throw new Error('保存模型配置不应覆盖知识库位置');
          window.localLLM = {
            provider: input.provider, model: input.model, baseUrl: input.baseUrl,
            hasApiKey: !!input.apiKey, apiKeyMask: input.apiKey ? 'sk-••••1234' : '',
            cliPath: input.cliPath, codexHome: input.codexHome, timeout: input.timeout,
          };
          return {
            nonokaDir: input.nonokaDir || '', defaultNonokaDir: 'C:\\Users\\Test\\AppData\\Roaming\\Nonoka X\\engines\\finesub-knowledge\\knowledge',
            effectiveNonokaDir: input.nonokaDir || 'C:\\Users\\Test\\AppData\\Roaming\\Nonoka X\\engines\\finesub-knowledge\\knowledge',
            llm: window.localLLM,
          };
        }
        if (method === 'shell.TestLLMConfig') return { ok: true, detail: '已检测到 Codex 登录信息，汇总时会另行检查隔离配置', cliPath: 'C:\\nvm4w\\nodejs\\codex.cmd' };
        if (method.endsWith('NonokaSource')) window.extractCalls.push([method, ...args]);
        if (method === 'shell.ExtractNonokaSource') {
          if (window.scenario.holdExtract) await gate('finishExtract');
          if (window.scenario.cancelPick) return null;
          if (window.scenario.sourceError) throw new Error('没有可分享的词条。如需提取私人内容，请勾选上方选项。');
          const rendered = args[0] === 'folder';
          return {
            id: 'preview', method: rendered ? 'rendered-fallback' : 'native-sqlite-backup',
            exported: 3, schema: rendered ? 0 : 6, skippedNodes: rendered || args[1] ? 0 : 1,
            skippedSubjects: rendered || args[1] ? 0 : 2,
            skippedPrivateLines: 4, bytes: 4,
          };
        }
        if (method === 'shell.SaveNonokaSource') return window.scenario.cancelSave ? '' : 'C:\\Downloads\\source.zip';
        if (method === 'shell.ReadNonokaSource') return 'UEsA/w==';
        if (method === 'shell.DiscardNonokaSource') return;
        if (method === 'shell.PickNonokaDir') {
          if (window.scenario.picker === 'cancel') return null;
          if (window.scenario.picker === 'invalid') throw new Error('未找到有效的 knowledge.sqlite，请选择包含该文件的知识库文件夹');
          window.scenario.missingLibrary = false;
          window.scenario.manualLibrary = true;
          return window.mygo.call('shell.NonokaStatus');
        }
        if (method === 'shell.NonokaStatus') window.counts.nonoka++;
        if (method === 'shell.NonokaStatus' && window.scenario.failNonoka) throw new Error('知识库状态读取失败');
        if (method === 'shell.NonokaStatus' && window.scenario.missingLibrary) return {
          nonokaDir: 'C:\\Test\\knowledge', slotsDir: '', dirExists: false, hasLiveDb: false,
          active: '', activeLabel: '', previous: '', hasUnsavedEdits: false, glossaryFiles: 0, slots: [],
        };
        if (method === 'shell.NonokaStatus') return {
          nonokaDir: window.scenario.manualLibrary ? 'D:\\Library\\knowledge' : 'C:\\Users\\Test\\AppData\\Roaming\\Nonoka X\\engines\\finesub-knowledge\\knowledge',
          slotsDir: 'C:\\Users\\Test\\AppData\\Roaming\\FineSub Knowledge Hub\\nonoka-slots',
          dirExists: true, hasLiveDb: true, active: 'team-default', activeLabel: '美香字幕组', previous: 'personal',
          hasUnsavedEdits: false, glossaryFiles: 2,
          slots: [
            { name: 'team-default', kind: 'team', label: '美香字幕组', releaseName: 'v1.0', profile: 'finesub-0.9.0', subjects: 12, bundleSha256: 'a'.repeat(64), updatedAt: '2026-12-29T00:00:00Z', active: true },
            { name: 'personal', kind: 'personal', label: '个人知识库', releaseName: '', profile: '', subjects: 0, bundleSha256: '', updatedAt: '2026-12-28T00:00:00Z', active: false },
          ],
        };
        if (method === 'shell.StartMergeRunner') {
          window.mergeArgs = args;
          return window.mygo.call('shell.GetMergeRunnerState', args[0], args[2], args[3]);
        }
        if (method === 'shell.GetMergeRunnerState') return { running: false, sessionId: '', teamId: args[1], userId: args[2], provider: '', model: '', currentPath: '', completed: 0, repaired: 0, failed: 0, message: '' };
        throw new Error('Unexpected call: ' + method);
      }
    };
  }, { version, newer, serverAddress, oldAddress });

  const dialog = () => page.locator('.desktop-update-body').innerText();
  async function see(text) {
    try { await page.getByText(text, { exact: true }).first().waitFor({ timeout: 5000 }); }
    catch { throw new Error(`expected ${JSON.stringify(text)}; the dialog reads:\n${await dialog().catch(() => '(no dialog)')}`); }
  }
  async function alert(text) {
    try { await page.getByRole('alert').filter({ hasText: text }).first().waitFor({ timeout: 5000 }); }
    catch { throw new Error(`expected an alert with ${JSON.stringify(text)}; the dialog reads:\n${await dialog().catch(() => '(no dialog)')}`); }
  }
  const gated = name => page.waitForFunction(n => typeof window[n] === 'function', name).then(() => page.evaluate(n => window[n](), name));
  const click = name => (name === '关闭' ? page.locator('dialog[open]') : page).getByRole('button', { name, exact: true }).click();
  async function validation(field, expected) {
    const hint = field.locator('xpath=ancestor::form').locator('.form-validation:visible');
    await hint.waitFor({ timeout: 3000 });
    assert.equal(await hint.innerText(), expected);
    assert.equal(await field.getAttribute('aria-invalid'), 'true');
    assert.equal(await field.getAttribute('aria-errormessage'), await hint.getAttribute('id'));
    assert.ok(await field.evaluate(el => document.activeElement === el));
    const inView = await field.evaluate(el => {
      const viewport = el.closest('.modal-body')?.getBoundingClientRect();
      if (!viewport) return true;
      const message = document.getElementById(el.getAttribute('aria-errormessage')).getBoundingClientRect();
      const control = el.getBoundingClientRect();
      return Math.min(control.top, message.top) >= viewport.top - 1 &&
        Math.max(control.bottom, message.bottom) <= viewport.bottom + 1;
    });
    assert.ok(inView, '弹窗内应能同时看到输入框与提示 ' + expected);
    assert.ok(await page.evaluate(() => window.invalidEvents.length > 0 &&
      window.invalidEvents.every(event => event.defaultPrevented)), 'each native validation bubble must be suppressed');
    await page.evaluate(() => { window.invalidEvents.length = 0; });
  }

  await page.goto(`http://127.0.0.1:${server.address().port}`);
  const nav = page.getByRole('navigation', { name: '主导航' });
  const sidebar = page.locator('#app-navigation');
  const bar = page.locator('.desktop-bar');
  const updateButton = bar.locator('.desktop-update-button');
  const windowButton = name => bar.locator('.window-controls').getByRole('button', { name, exact: true });
  const brand = sidebar.getByRole('button', { name: '返回我的知识库' });
  async function checkIcon(button, icon, size = 20) {
    const svg = button.locator(':scope > svg');
    assert.equal(await svg.count(), 1, icon);
    assert.ok(await svg.evaluate((el, name) => el.classList.contains('lucide-' + name), icon), icon);
    assert.deepEqual(await svg.evaluate(el =>
      ['width', 'height', 'stroke-width', 'stroke', 'aria-hidden'].map(key => el.getAttribute(key))
    ), [String(size), String(size), '1.7', 'currentColor', 'true'], icon);
  }
  async function checkDesktopBrand() {
    assert.doesNotMatch(await bar.innerText(), /FineSub|Knowledge Hub/);
    assert.equal((await brand.innerText()).replace(/\s+/g, ' '), 'FineSub Knowledge Hub');
    const side = await sidebar.boundingBox();
    assert.equal(side.y, 0, '侧栏应从窗口顶部开始');
    assert.equal((await bar.boundingBox()).x, side.x + side.width, '桌面顶栏应从侧栏右边开始');
    // The mock does not handle native dragging, which would otherwise swallow the home click.
    const region = el => getComputedStyle(el).getPropertyValue('--app-region').trim();
    assert.equal(await sidebar.locator('.sidebar-header').evaluate(region), 'drag');
    assert.equal(await brand.locator('img').evaluate(region), 'no-drag');
    for (const [name, icon] of [['最小化', 'minus'], ['最大化', 'square'], ['关闭', 'x']]) {
      const button = windowButton(name);
      await button.waitFor();
      await checkIcon(button, icon, 16);
      const { width, height } = await button.boundingBox();
      assert.equal(width, 46, name);
      assert.ok(height >= 41 && height <= 42, name);
      const svg = button.locator('svg');
      assert.equal(await svg.evaluate(region), 'no-drag', name);
      assert.deepEqual(await svg.evaluate(el => {
        const style = getComputedStyle(el);
        return [style.width, style.height, parseFloat(style.strokeWidth)];
      }), ['16px', '16px', 1.7], name);
    }
  }
  await page.getByRole('heading', { name: '知识库配置' }).waitFor();
  assert.equal(await page.title(), 'FineSub Knowledge Hub · 知识库中心');
  await checkDesktopBrand();
  const checkFixedServer = async () => {
    assert.equal(await page.locator('.server-switch, #server-address, .entry-server, .desktop-connect').count(), 0);
    assert.equal(await page.getByRole('button', { name: '更换服务器' }).count(), 0);
    assert.ok(await page.evaluate(hosts => hosts.every(host =>
      !document.body.innerHTML.includes(host) && ![...document.querySelectorAll('input')].some(el => el.value.includes(host))
    ), [new URL(serverAddress).hostname, new URL(oldAddress).hostname]));
  };
  await checkFixedServer();
  await checkIcon(bar.locator('.desktop-tool-button'), 'sliders-horizontal', 16);
  await windowButton('最小化').click();
  assert.equal(await page.evaluate(() => window.counts.minimize), 1);
  await windowButton('最大化').click();
  await windowButton('还原').waitFor();
  await checkIcon(windowButton('还原'), 'copy', 16);
  await windowButton('还原').click();
  await windowButton('最大化').waitFor();
  await checkIcon(windowButton('最大化'), 'square', 16);
  await page.evaluate(() => window.addEventListener('desktop-before-update', e => e.preventDefault(), { once: true }));
  const blocked = page.getByRole('dialog', { name: '暂时无法离开' });
  await windowButton('关闭').click();
  await blocked.getByText('操作未完成或草稿未能保存，请稍后重试。').waitFor();
  assert.equal(await page.evaluate(() => window.counts.close), 0);
  await blocked.getByRole('button', { name: '知道了' }).click();
  await windowButton('关闭').click();
  assert.equal(await page.evaluate(() => window.counts.close), 1);
  checks.push('窗口按钮保留点击区，模拟最小化、最大化与还原，草稿拦截关闭后可重试');
  assert.deepEqual(await nav.getByRole('button').allTextContents(), ['我的知识库', '编辑知识库']);
  await checkIcon(nav.getByRole('button', { name: '编辑知识库' }), 'pencil');
  await checkIcon(nav.getByRole('button', { name: '我的知识库' }), 'monitor');
  await checkIcon(page.getByRole('button', { name: '刷新本地知识库' }), 'rotate-cw', 17);
  assert.doesNotMatch(await sidebar.innerText(), /本地模式|知识库中心/);
  await page.evaluate(() => { window.scenario.failNonoka = true; });
  await click('刷新本地知识库');
  await alert('知识库状态读取失败');
  await page.evaluate(() => { window.scenario.failNonoka = false; });
  await click('刷新本地知识库');
  await page.getByRole('heading', { name: '美香字幕组', exact: true }).waitFor();
  await checkNumericFont(page.locator('.slot-meta span').filter({ hasText: '词条' }));
  assert.equal(await page.getByRole('alert').count(), 0);
  checks.push('侧栏不显示模式说明，刷新本地知识库失败后可重试并恢复显示');
  assert.equal(await page.locator('dialog[open], .global-search, .user-card').count(), 0);
  await page.evaluate(() => { location.hash = '#/entries'; });
  await page.keyboard.press('Control+k');
  assert.equal(await page.getByRole('textbox', { name: '搜索知识库' }).count(), 0);
  await click('我的知识库');
  await page.screenshot({ path: join(evidence, 'local-home.png') });
  const home = page.locator('.library-home');
  const pickFolder = scope => scope.getByRole('button', { name: '选择文件夹', exact: true });
  assert.equal(await pickFolder(home).count(), 0);
  assert.doesNotMatch(await home.innerText(), /存放位置|更换文件夹/);
  await page.evaluate(() => { window.scenario.missingLibrary = true; window.scenario.picker = 'cancel'; });
  await click('刷新本地知识库');
  await pickFolder(home).waitFor();
  await checkIcon(pickFolder(home), 'folder-open', 16);
  await page.screenshot({ path: join(evidence, 'local-home-missing.png') });
  await pickFolder(home).click();
  assert.equal(await home.getByRole('status').count(), 0);
  await page.evaluate(() => { window.scenario.picker = 'invalid'; });
  await pickFolder(home).click();
  await alert('未找到有效的 knowledge.sqlite');
  assert.ok(await pickFolder(home).isVisible());
  await page.evaluate(() => { window.scenario.picker = 'valid'; });
  await pickFolder(home).click();
  await home.getByText('D:\\Library\\knowledge', { exact: true }).waitFor();
  assert.equal(await pickFolder(home).count(), 0);
  await page.evaluate(() => { window.scenario.manualLibrary = false; });
  await click('刷新本地知识库');
  await home.locator('.library-name code').filter({ hasText: 'AppData' }).waitFor();
  assert.equal(await pickFolder(home).count(), 0);
  checks.push('我的知识库仅在未识别知识库时显示选择文件夹，取消、错误重试、手选与刷新回显正确');
  assert.equal(await home.getByRole('button', { name: '编辑知识库' }).count(), 0);
  assert.equal(await home.getByRole('button', { name: '提取知识库' }).count(), 0);
  await click('更多知识库操作');
  await click('提取知识库');
  await page.getByRole('dialog', { name: '提取知识库' }).getByRole('button', { name: '取消' }).click();
  await click('更多知识库操作');
  await click('替换知识库');
  await page.evaluate(() => { window.scenario.cancelPick = true; });
  await click('选择并预览');
  assert.equal(await page.getByRole('button', { name: '确认替换' }).count(), 0);
  await page.evaluate(() => { window.scenario.cancelPick = false; });
  await click('选择并预览');
  assert.doesNotMatch(await page.getByRole('dialog').innerText(), /用模型处理|基础库历史|另存正文 ZIP|另存完整库|继续合入/);
  await click('确认替换');
  assert.deepEqual(await page.evaluate(() => window.localCalls.at(-1)), ['shell.ApplyLocalKnowledge', 'plan', {}]);
  await click('合并知识库');
  await page.getByLabel('包含仅自己可见的内容').check();
  await see('应用时会尝试导入匹配的学习记录，本次不使用模型。');
  await click('选择并预览');
  assert.deepEqual(await page.evaluate(() => window.localCalls.find(c => c[0] === 'shell.PreviewLocalKnowledge' && c[1])), [
    'shell.PreviewLocalKnowledge', 'current', 'file', true,
  ]);
  await see('原始正文');
  await see('新正文');
  const mergeDialog = page.getByRole('dialog', { name: '合并知识库' });
  assert.match(await mergeDialog.innerText(), /自动整理 2.*待选择 1/);
  assert.match(await mergeDialog.innerText(), /保留基础库历史（修订 12 · 学习事件 7 · 证据 4 · 人工认可 2）/);
  assert.match(await mergeDialog.innerText(), /正文 ZIP 不含历史/);
  assert.match(await mergeDialog.innerText(), /ZIP 可能包含私人内容/);
  assert.doesNotMatch(await mergeDialog.innerText(), /用模型处理|采用建议/);
  assert.ok(await page.getByRole('button', { name: '合并并应用' }).isDisabled());
  assert.ok(await mergeDialog.getByRole('button', { name: '另存正文 ZIP' }).isDisabled());
  const backup = mergeDialog.getByRole('button', { name: '另存完整库' });
  assert.ok(await backup.isDisabled());
  const append = mergeDialog.getByRole('button', { name: '继续合入' });
  assert.ok(await append.isDisabled());
  await page.setViewportSize({ width: 900, height: 640 });
  await click('采用导入库');
  await page.screenshot({ path: join(evidence, 'local-merge.png') });
  await click('另存正文 ZIP');
  await see('已保存到 D:\\merged.zip');
  assert.deepEqual(await page.evaluate(() => window.localCalls.at(-1)), ['shell.SaveLocalMerge', 'plan', { 'common/山海.md': 'incoming' }]);
  await click('完成');
  assert.deepEqual(await page.evaluate(() => window.localCalls.at(-1)), ['shell.DiscardLocalKnowledge', 'plan']);
  await click('合并知识库');
  await mergeDialog.getByRole('combobox', { name: '基础知识库' }).selectOption('file');
  await click('选择并预览');
  await see('原始正文');
  assert.match(await mergeDialog.innerText(), /基础库没有可保留的历史/);
  assert.equal(await backup.count(), 0);
  assert.match(await mergeDialog.innerText(), /2 项冲突的正文.*外部服务.*确认没有私人信息/);
  await click('保留基础库');
  assert.doesNotMatch(await mergeDialog.innerText(), /用模型处理/);
  assert.ok(await mergeDialog.getByRole('button', { name: '合并并应用' }).isDisabled());
  await click('取消选择');
  assert.ok(await page.evaluate(() => !window.localCalls.some(([name]) => name === 'shell.ResolveLocalMerge')));
  await page.evaluate(() => { window.scenario.modelFailure = true; });
  await click('用模型处理');
  await alert('模型暂时不可用');
  await see('原始正文');
  assert.ok(await mergeDialog.getByRole('button', { name: '采用导入库' }).isEnabled());
  await page.evaluate(() => { window.scenario.modelFailure = false; });
  await click('用模型处理');
  await see('建议正文');
  await see('同名词条分类不同，请确认。');
  assert.match(await mergeDialog.innerText(), /模型处理 1.*待选择 1/);
  assert.doesNotMatch(await mergeDialog.innerText(), /用模型处理|模型暂时不可用/);
  assert.deepEqual(await page.evaluate(() => window.localCalls.slice(-2)), [
    ['shell.ResolveLocalMerge', 'plan'], ['shell.LocalKnowledgeConflict', 'resolved', 'common/山海.md'],
  ]);
  assert.ok(await mergeDialog.getByRole('button', { name: '合并并应用' }).isDisabled());
  await page.screenshot({ path: join(evidence, 'local-merge-suggestion.png') });
  for (const [width, height] of [[1280, 860], [900, 640]]) {
    await page.setViewportSize({ width, height });
    const overflow = await mergeDialog.locator('.modal-body, .comparison, .panel-heading, .modal-actions').evaluateAll(
      boxes => boxes.filter(box => box.scrollWidth > box.clientWidth + 1).map(box => box.className));
    assert.deepEqual(overflow, [], '合并预览横向溢出 ' + width);
  }
  await page.setViewportSize({ width: 900, height: 640 });
  await click('采用建议');
  await click('合并并应用');
  assert.deepEqual(await page.evaluate(() => window.localCalls.at(-1)), ['shell.ApplyLocalKnowledge', 'resolved', { 'common/山海.md': 'suggested' }]);
  await click('合并知识库');
  await page.getByLabel('包含仅自己可见的内容').check();
  await click('选择并预览');
  await click('保留基础库');
  await page.evaluate(() => { window.scenario.cancelPick = true; });
  await append.click();
  assert.deepEqual(await page.evaluate(() => window.localCalls.at(-1)), ['shell.AppendLocalMerge', 'plan', { 'common/山海.md': 'base' }, 'file']);
  assert.ok(await mergeDialog.getByRole('button', { name: '合并并应用' }).isEnabled());
  await page.evaluate(() => { window.scenario.cancelPick = false; });
  await mergeDialog.getByRole('combobox', { name: '继续合入的来源' }).selectOption('folder');
  await append.click();
  await see('第三份正文');
  await see('山海与已有别名同名，请核对。');
  await see('草原与已有别名同名，请核对。');
  assert.deepEqual(await page.evaluate(() => window.localCalls.slice(-2)), [
    ['shell.AppendLocalMerge', 'plan', { 'common/山海.md': 'base' }, 'folder'],
    ['shell.LocalKnowledgeConflict', 'appended', 'common/山海.md'],
  ]);
  assert.match(await mergeDialog.innerText(), /基础库 ＋ 补充.sqlite ＋ 第三份/);
  assert.match(await mergeDialog.innerText(), /共 8 个词条.*自动整理 3.*待选择 1/);
  assert.ok(await append.isDisabled());
  assert.ok(await mergeDialog.getByRole('button', { name: '合并并应用' }).isDisabled());
  await click('采用导入库');
  await click('合并并应用');
  await see('已切换至 美香字幕组，导入学习事件 4 条、证据 3 条，跳过 2 条');
  assert.deepEqual(await page.evaluate(() => window.localCalls.at(-1)), ['shell.ApplyLocalKnowledge', 'appended', { 'common/山海.md': 'incoming' }]);
  await click('合并知识库');
  assert.ok(!await mergeDialog.getByLabel('包含仅自己可见的内容').isChecked());
  await click('选择并预览');
  await click('保留基础库');
  await click('下一个待选');
  await click('采用导入库');
  const confirmation = page.getByRole('dialog', { name: '另存完整库' });
  const beforeBackup = await page.evaluate(() => window.localCalls.length);
  await backup.click();
  assert.match(await confirmation.innerText(), /即使未勾选.*全部历史和私人内容.*勿上传/);
  await confirmation.getByRole('button', { name: '取消' }).click();
  assert.equal(await page.evaluate(() => window.localCalls.length), beforeBackup);
  await page.evaluate(() => { window.scenario.cancelPick = true; });
  await backup.click();
  await click('确认保存');
  assert.doesNotMatch(await mergeDialog.innerText(), /已保存到/);
  await page.evaluate(() => { window.scenario.cancelPick = false; });
  await backup.click();
  await confirmation.screenshot({ path: join(evidence, 'local-merge-backup.png') });
  await click('确认保存');
  await see('已保存到 D:\\backup.zip');
  const backupCall = ['shell.SaveLocalMergeBackup', 'plan', { 'common/山海.md': 'base', 'common/草原.md': 'incoming' }];
  assert.deepEqual(await page.evaluate(start => window.localCalls.slice(start), beforeBackup), [backupCall, backupCall]);
  await click('完成');
  checks.push('仅保留历史的预览可另存完整库，未勾选私人内容也须确认，取消无副作用，备份不切换知识库');
  assert.deepEqual(await page.evaluate(() => window.requests), []);
  assert.deepEqual(await page.evaluate(() => window.sessionCalls), []);
  checks.push('默认本地首页，云端路由和搜索受限，提取、替换与合并另存均无需团队服务，冲突须明确选择');
  checks.push('本地合并区分应用与 ZIP 的历史范围，仅手动启动模型，失败可重试，更新预览后可选择合并建议');
  checks.push('继续合入仅在上轮选择完成后可用，取消保留原预览，追加来源后同名冲突单独处理并显示学习记录统计');
  await page.setViewportSize({ width: 1200, height: 900 });
  const queriesBeforeModelTest = await page.evaluate(() => window.modelQueries.length);
  const statusReads = await page.evaluate(() => window.counts.nonoka);
  await click('本机配置');
  const local = page.getByRole('dialog', { name: '本机配置' });
  await checkFixedServer();
  await checkIcon(local.getByRole('button', { name: '检查更新', exact: true }), 'download', 16);
  assert.equal(await local.getByRole('tab').count(), 0, '本机配置直接显示模型设置');
  assert.doesNotMatch(await local.innerText(), /知识库|选择文件夹/);
  const model = local.getByRole('combobox', { name: '模型名称' });
  const modelList = local.getByRole('listbox', { name: '可选模型' });
  const provider = local.getByRole('combobox', { name: '模型提供方' });
  const key = local.getByLabel('API Key', { exact: true });
  await see('5 个模型');
  const heading = local.getByRole('heading', { name: '本机模型' });
  await checkEditMenu(heading, null);
  await heading.selectText();
  await checkEditMenu(heading, ['selection', false]);
  await page.evaluate(() => window.getSelection().removeAllRanges());
  await page.mouse.move(0, 0);
  await checkCompactActions(local);
  const fieldProps = ['width', 'height', 'padding', 'fontFamily', 'fontSize', 'fontWeight', 'lineHeight',
    'border', 'borderRadius', 'backgroundColor', 'backgroundImage', 'backgroundSize', 'backgroundPosition', 'boxShadow'];
  const menuProps = ['width', 'padding', 'border', 'borderRadius', 'backgroundColor', 'boxShadow', 'scrollbarWidth'];
  const rowProps = ['height', 'padding', 'fontFamily', 'fontSize', 'fontWeight', 'lineHeight', 'color', 'borderRadius'];
  const closed = await controlStyle(provider, fieldProps);
  assert.notEqual(closed.backgroundImage, 'none');
  assert.deepEqual(await controlStyle(model, fieldProps), closed);
  await local.screenshot({ path: join(evidence, 'llm-fields.png'), animations: 'disabled' });
  const customPicker = await page.evaluate(() =>
    CSS.supports('appearance: base-select') && CSS.supports('selector(::picker(select))'));
  let opened, menu, selected;
  if (customPicker) {
    assert.equal(await provider.evaluate(el => getComputedStyle(el).appearance), 'base-select');
    assert.equal(await provider.evaluate(el => getComputedStyle(el).alignItems), 'center');
    await provider.click();
    await provider.locator('option:checked').waitFor();
    opened = await controlStyle(provider, fieldProps);
    assert.notEqual(opened.border, closed.border);
    menu = await controlStyle(provider, menuProps, '::picker(select)');
    selected = await controlStyle(provider.locator('option:checked'), rowProps);
    await local.screenshot({ path: join(evidence, 'llm-provider.png') });
    await page.keyboard.press('ArrowDown');
    await page.keyboard.press('Escape');
    assert.equal(await provider.inputValue(), 'codex');
  }
  await model.click();
  await local.getByRole('option', { name: /codex-a/ }).waitFor();
  if (customPicker) {
    assert.deepEqual(await controlStyle(model, fieldProps), opened);
    assert.deepEqual(await controlStyle(modelList, menuProps), menu);
    assert.deepEqual(await controlStyle(modelList.locator('[aria-selected=true]'), rowProps), selected);
  }
  checks.push('本机模型的两种下拉框共用外观，支持自定义菜单时比对展开样式并检查 Esc 取消选择');
  await local.screenshot({ path: join(evidence, 'llm-codex.png') });
  await model.fill('BeTa');
  await model.press('Control+a');
  await checkEditMenu(model, ['text', true]);
  await model.press('End');
  await checkEditMenu(model, ['text', false]);
  assert.equal(await modelList.getByRole('option').count(), 1);
  await model.press('ArrowDown');
  await model.press('Enter');
  assert.equal(await model.inputValue(), 'codex-b');
  await click('展开模型列表');
  await local.getByRole('option', { name: '默认模型' }).click();
  assert.equal(await model.inputValue(), '');
  await click('检测连接');
  await local.getByRole('status').filter({ hasText: '已检测到 Codex 登录信息' }).waitFor();
  await local.getByText('程序位置').click();
  await local.getByText('C:\\nvm4w\\nodejs\\codex.cmd', { exact: true }).waitFor();
  checks.push('Codex 检测显示登录状态和程序位置，汇总时另行检查隔离配置');
  assert.equal(await page.evaluate(() => window.modelQueries.length), queriesBeforeModelTest + 1);
  await page.evaluate(() => { window.scenario.holdModels = 'agy'; });
  if (customPicker) {
    await provider.click();
    await provider.locator('option[value=agy]').click();
  } else {
    await provider.selectOption('agy');
  }
  assert.equal(await provider.inputValue(), 'agy', '查看检测结果后应能直接切换提供方');
  await page.waitForFunction(() => !!window.finishModels);
  await model.fill('manual-agy');
  await provider.selectOption('openai_compat');
  await page.setViewportSize({ width: 900, height: 640 });
  const base = local.getByLabel('接口地址');
  await base.fill('incomplete');
  await click('保存配置');
  await validation(base, '请输入完整的网址，例如 https://example.com');
  await click('检测连接');
  await validation(base, '请输入完整的网址，例如 https://example.com');
  await provider.selectOption('codex');
  assert.equal(await local.locator('.form-validation:visible').count(), 0);
  await provider.selectOption('openai_compat');
  await base.fill('');
  await local.locator('summary').click();
  const timeout = local.getByLabel('单次超时（秒）');
  await timeout.fill('10');
  await checkNumericFont(timeout);
  await local.locator('summary').click();
  await click('保存配置');
  await validation(timeout, '单次超时（秒）应在 15 到 900 之间');
  await local.screenshot({ path: join(evidence, 'timeout-validation.png') });
  await timeout.fill('30.5');
  await click('保存配置');
  await validation(timeout, '请输入整数');
  assert.equal(await page.evaluate(() => window.localLLM), undefined);
  await timeout.fill('180');
  assert.equal(await local.locator('.form-validation:visible').count(), 0);
  await page.setViewportSize({ width: 1200, height: 900 });
  await local.locator('summary').click();
  await local.getByLabel('接口地址').fill('https://provider.example.test/v1/');
  await key.fill('test-only');
  await see('5 个模型');
  await gated('finishModels');
  await model.click();
  await local.getByRole('option', { name: /openai_compat-b/ }).click();
  assert.equal(await model.inputValue(), 'openai_compat-b');
  await page.evaluate(() => { window.scenario.holdModels = ''; });
  await provider.selectOption('agy');
  await see('5 个模型');
  assert.equal(await model.inputValue(), 'manual-agy');
  await model.click();
  await model.press('Escape');
  assert.equal(await model.getAttribute('aria-expanded'), 'false');
  for (const id of ['gemini', 'anthropic']) {
    await provider.selectOption(id);
    assert.equal(await key.inputValue(), '');
    assert.equal(await local.getByLabel('接口地址').inputValue(), '');
    await key.fill('test-only');
    await see('5 个模型');
    await model.fill(id + '-c');
    await local.getByRole('option', { name: id + '-c' }).click();
    assert.equal(await model.inputValue(), id + '-c');
  }
  await local.getByLabel('接口地址').fill('https://another.example.test/v1');
  assert.equal(await key.inputValue(), '');
  await page.evaluate(() => { window.scenario.failModels = true; });
  await key.fill('replacement-test-key');
  await see('获取模型失败（HTTP 403），可手动输入');
  await model.fill('manual-custom');
  await page.evaluate(() => { window.scenario.failModels = false; window.scenario.emptyModels = true; });
  await click('刷新模型列表');
  await see('未获取到模型，可手动输入');
  await page.evaluate(() => { window.scenario.emptyModels = false; });
  await click('刷新模型列表');
  await see('5 个模型');
  assert.equal(await model.inputValue(), 'manual-custom');
  await click('保存配置');
  await see('已保存到本机');
  await click('关闭弹窗');
  await click('本机配置');
  await see('5 个模型');
  assert.equal(await model.inputValue(), 'manual-custom');
  assert.equal(await key.inputValue(), '');
  assert.equal(await page.evaluate(() => window.modelQueries.at(-1).hasKey), false);
  await model.click();
  await local.screenshot({ path: join(evidence, 'llm-api.png') });
  await page.setViewportSize({ width: 900, height: 640 });
  await page.waitForFunction(() => {
    const menu = document.querySelector('.model-field [role=listbox]').getBoundingClientRect();
    const viewport = document.querySelector('.modal-body').getBoundingClientRect();
    return menu.height > 0 && menu.top >= viewport.top && menu.bottom <= viewport.bottom;
  }, null, { timeout: 3000 });
  await model.press('ArrowUp');
  await model.press('Enter');
  assert.equal(await model.inputValue(), 'anthropic-e');
  await page.setViewportSize({ width: 1200, height: 900 });
  await local.getByLabel('清除已保存的 API Key').check();
  assert.equal(await local.getByRole('button', { name: '刷新模型列表' }).isDisabled(), true);
  await provider.selectOption('gemini');
  assert.equal(await local.getByLabel('清除已保存的 API Key').count(), 0);
  assert.equal(await key.getAttribute('placeholder'), '输入本机密钥');
  await click('关闭弹窗');
  assert.equal(await page.evaluate(() => window.counts.nonoka), statusReads, '打开和保存模型配置无需读取知识库状态');
  checks.push('五种模型列表、搜索和键盘选择、CLI 默认模型、切换时忽略旧结果、换地址清空密钥、失败和空列表手填、刷新与保存回显');
  assert.doesNotMatch(await home.locator('.saved-libraries').innerText(), /glossary|team-default|personal|槽位|纳管|AppData/);
  const extract = page.getByRole('dialog', { name: '提取知识库' });
  const origin = extract.getByLabel('从哪里提取');
  const localOnly = extract.getByLabel('包含仅自己可见的内容');
  const beforeExtract = await page.evaluate(() => window.requests.length);
  await click('更多知识库操作');
  await home.getByRole('button', { name: '提取知识库' }).click();
  assert.equal(await origin.inputValue(), 'current');
  assert.equal(await localOnly.isChecked(), false);
  assert.doesNotMatch(await extract.innerText(), /SQLite|knowledge\.sqlite|rendered|字段/);
  await extract.screenshot({ path: join(evidence, 'source-start.png') });
  await page.evaluate(() => { window.scenario.sourceError = true; });
  await click('开始提取');
  await alert('没有可分享的词条。如需提取私人内容，请勾选上方选项。');
  await localOnly.check();
  assert.equal(await extract.getByRole('alert').count(), 0);
  await page.evaluate(() => { window.scenario.sourceError = false; window.scenario.holdExtract = true; });
  await click('开始提取');
  await page.waitForFunction(() => !!window.finishExtract);
  await page.keyboard.press('Escape');
  assert.ok(await extract.isVisible() && await origin.isDisabled());
  await gated('finishExtract');
  await see('已提取 3 个词条');
  assert.equal(await extract.getByRole('button', { name: '用于汇总' }).count(), 0);
  assert.deepEqual(await page.evaluate(() => window.extractCalls.at(-1)), ['shell.ExtractNonokaSource', 'current', true]);
  await page.evaluate(() => { window.scenario.holdExtract = false; window.scenario.cancelSave = true; });
  await click('保存到电脑');
  assert.equal(await extract.getByText(/已保存到/).count(), 0);
  await page.evaluate(() => { window.scenario.cancelSave = false; });
  await click('保存到电脑');
  await see('已保存到电脑');
  assert.doesNotMatch(await extract.innerText(), /SQLite|Downloads|跳过了/);
  await extract.screenshot({ path: join(evidence, 'source-saved.png') });
  await extract.getByText('查看详情').click();
  assert.ok((await extract.innerText()).includes('C:\\Downloads\\source.zip'));
  assert.doesNotMatch(await extract.innerText(), /跳过了/);
  await click('重新提取');
  assert.equal(await localOnly.isChecked(), false);
  await origin.selectOption('folder');
  await page.evaluate(() => { window.scenario.cancelPick = true; });
  await click('选择文件夹');
  assert.equal(await extract.getByRole('button', { name: '保存到电脑' }).count(), 0);
  await page.evaluate(() => { window.scenario.cancelPick = false; });
  await click('选择文件夹');
  await see('Markdown 缺少节点可见性信息，无法区分私人内容，分享前请逐条确认。');
  await extract.getByRole('button', { name: '关闭弹窗' }).click();
  assert.deepEqual(await page.evaluate(() => window.extractCalls.at(-1)), ['shell.DiscardNonokaSource', 'preview']);
  assert.equal(await page.evaluate(() => window.requests.length), beforeExtract);
  assert.ok(await page.evaluate(() => !window.extractCalls.some(([method]) => method === 'shell.ReadNonokaSource')));
  checks.push('连接前可提取当前库和目录，取消、隐私选择、保存及关闭均不发出上传请求');
  checks.push(await verifyStorageUI(page, evidence));
  const editor = await verifyEditorUI(page, evidence);
  checks.push(editor.check);
  // Opening the settings entry during the startup check must reuse the pending request.
  assert.equal(await updateButton.count(), 0);
  await click('本机配置');
  await local.getByRole('button', { name: '检查更新' }).click();
  await see('正在检查更新');
  assert.equal(await page.evaluate(() => window.counts.check), 0);
  assert.equal(await page.locator('.update-version strong').textContent(), 'FineSub Knowledge Hub');
  assert.equal(await page.locator('.update-footer a').getAttribute('href'), 'https://github.com/Yuuu0109/finesub-knowledge-hub/releases');
  await click('关闭');
  await local.getByRole('button', { name: '关闭弹窗' }).click();
  assert.equal(await page.locator('dialog[open]').count(), 0);
  await gated('finishStartupCheck');
  await click(`v${version} · 有新版本`);
  assert.equal(await page.evaluate(() => window.counts.install), 0, 'the page must not download on its own');
  await click('关闭');
  assert.equal(await page.locator('dialog[open]').count(), 0);

  await click('登录');
  const switchServer = page.getByRole('dialog', { name: '切换团队服务器？' });
  assert.ok((await switchServer.innerText()).includes(serverAddress));
  assert.equal(await page.locator('input[type=password]').count(), 0);
  await switchServer.getByRole('button', { name: '取消' }).click();
  await checkFixedServer();
  assert.equal(await page.evaluate(() => localStorage.getItem('finesub-review.server')), oldAddress);
  assert.deepEqual(await page.evaluate(() => [window.requests, window.sessionCalls]), [[], []]);
  await click('登录');
  await switchServer.getByRole('button', { name: '确认切换' }).click();
  assert.equal(await page.evaluate(() => localStorage.getItem('finesub-review.server')), serverAddress);
  assert.deepEqual(await page.evaluate(() => window.sessionCalls), [['shell.RestoreReviewSession', serverAddress]]);
  checks.push('升级后先确认新的团队服务器地址，取消保留原设置，确认前不恢复会话或发送请求');
  const login = page.getByRole('dialog', { name: '登录', exact: true });
  const submitLogin = login.getByRole('button', { name: '登录', exact: true });
  const accountName = login.getByLabel('账号', { exact: true });
  const accountPassword = login.getByLabel('密码', { exact: true });
  const adminLogin = page.getByRole('dialog', { name: '管理员登录', exact: true });
  const adminName = adminLogin.getByLabel('管理员账号', { exact: true });
  const adminPassword = adminLogin.getByLabel('密码', { exact: true });
  const submitAdmin = adminLogin.getByRole('button', { name: '登录', exact: true });
  const savedSessions = () => page.evaluate(() => window.sessionCalls.filter(([method]) => method === 'shell.SaveReviewSession'));
  async function checkAdminLogin(expectedUsername) {
    await click('管理员登录');
    assert.equal(await adminName.inputValue(), expectedUsername);
    assert.ok(!await adminName.isEditable());
    assert.equal(await adminPassword.inputValue(), '');
    assert.equal(await adminPassword.getAttribute('autocomplete'), 'off');
    assert.equal(await adminLogin.getByLabel('访问口令', { exact: true }).count(), 0);
    assert.equal(await adminLogin.getByRole('checkbox').count(), 0);
  }
  async function checkSessionCleared() {
    assert.deepEqual(await page.evaluate(() => window.sessionCalls.at(-1)), ['shell.ForgetReviewSession', serverAddress, false]);
    assert.deepEqual(await page.evaluate(() => [sessionStorage.getItem('mock-member'), sessionStorage.getItem('mock-admin-name')]), [null, null]);
  }
  await gated('finishConnect');
  await accountName.waitFor();
  await checkFixedServer();
  assert.deepEqual(await login.getByRole('group', { name: '登录方式' }).getByRole('button').allTextContents(),
    ['账号登录', '注册账号']);
  assert.equal(await login.getByRole('checkbox').count(), 0);
  assert.doesNotMatch(await login.innerText(), /记住此设备|口令|升级为个人账号/);
  await submitLogin.click();
  await validation(accountName, '请输入账号');
  await accountName.fill('mika');
  await accountName.press('Enter');
  await validation(accountPassword, '请输入密码');
  assert.ok(!await page.evaluate(() => window.requests.some(p => p.startsWith('/api/auth/'))));
  await login.screenshot({ path: join(evidence, 'login-validation.png') });
  await accountPassword.fill('test-password');
  await accountPassword.press('Control+a');
  await checkEditMenu(accountPassword, ['password', false]);
  checks.push('右键屏蔽浏览器菜单，区分普通区域、选中文字、输入框和密码框，保留全选快捷键');
  assert.equal(await accountPassword.getAttribute('aria-invalid'), null);
  assert.equal(await page.locator('.form-validation:visible').count(), 0);
  await accountPassword.fill('');
  await login.getByRole('button', { name: '注册账号', exact: true }).click();
  const register = login.getByRole('button', { name: '注册', exact: true });
  const registrationCode = login.getByLabel('团队口令', { exact: true });
  assert.equal(await login.locator('input').count(), 3);
  assert.equal(await login.getByLabel('昵称', { exact: true }).count(), 0);
  await register.click();
  await validation(accountName, '请输入账号');
  await accountName.fill('NewEditor');
  await register.click();
  await validation(accountPassword, '请输入密码');
  await accountPassword.fill('test-password');
  await register.click();
  await validation(registrationCode, '请输入团队口令');
  await registrationCode.fill('   ');
  await registrationCode.press('Enter');
  await validation(registrationCode, '请输入团队口令');
  assert.ok(!await page.evaluate(() => window.requests.some(p => p.startsWith('/api/auth/'))));
  await registrationCode.fill('join-default');
  await login.getByRole('button', { name: '账号登录', exact: true }).click();
  assert.equal(await registrationCode.count(), 0);
  assert.equal(await accountName.inputValue(), '');
  assert.equal(await accountPassword.inputValue(), '');
  checks.push('注册仅要求账号、密码和团队口令，缺少必填项或口令全空白时不发送请求');
  await click('取消');
  checks.push('登录必填提示使用中文且不重复，修正后清空，错误输入不提交，LLM 地址和折叠超时项共用提示');
  // Connecting mounts the app; it must not re-run the check or forget its result.
  assert.equal(await page.evaluate(() => window.counts.startup), 1, 'the launch check must run once');
  await click(`v${version} · 有新版本`);
  await checkIcon(updateButton, 'download', 16);
  checks.push('启动时后台检查、连接前后保留同一更新状态、不自动下载');

  await page.locator('.update-version b').filter({ hasText: `v${newer}` }).waitFor();
  await page.evaluate(() => { window.scenario.linkFailure = true; });
  await page.getByRole('link', { name: '发布页' }).click();
  const linkFailure = page.getByRole('dialog', { name: '无法打开链接' });
  await linkFailure.getByRole('button', { name: '知道了' }).click();
  await page.evaluate(() => { window.scenario.linkFailure = false; });
  checks.push('外链打开失败使用应用内提示，关闭提示后保留原更新弹窗');
  await click('下载并安装');
  await page.waitForFunction(() => typeof window.finishInstall === 'function');
  await see('正在下载');
  await page.evaluate(() => window.emitGo('desktop-update-progress', { downloaded: 5242880, total: 10485760 }));
  assert.equal(await page.locator('progress').getAttribute('value'), '50');
  await see('5.0 MB / 10.0 MB');
  await checkNumericFont(page.locator('.update-version p'));
  await checkNumericFont(page.locator('.update-version b'));
  await checkNumericFont(page.locator('.update-download small'));
  await checkNumericFont(page.getByText('50%', { exact: true }));
  checks.push('词条数、超时秒数、版本号、下载量和百分比使用界面字体并按位对齐');
  // Delta fallback resets both the byte counter and the new total.
  await page.evaluate(() => window.emitGo('desktop-update-progress', { downloaded: 0, total: 20971520 }));
  assert.equal(await page.locator('progress').getAttribute('value'), '0');
  await page.evaluate(() => window.emitGo('desktop-update-progress', { downloaded: 20971520, total: 20971520 }));
  await see('正在校验并安装');
  assert.equal(await page.getByRole('button', { name: '关闭弹窗', exact: true }).isDisabled(), true);
  assert.equal(await bar.locator('.window-close').isDisabled(), true);
  assert.equal(await page.getByRole('button', { name: '关闭', exact: true }).last().isDisabled(), true);
  checks.push('真实事件订阅更新进度、增量回退归零、100%进入验签状态');
  assert.equal(await page.locator('progress').count(), 1);
  assert.equal(await page.getByRole('button', { name: '下载并安装', exact: true }).isDisabled(), true);
  await page.keyboard.press('Escape');
  assert.equal(await page.locator('dialog[open]').count(), 1, 'closing must be refused while installing');
  checks.push('下载中按钮禁用、Esc 不能关闭弹窗');

  await page.evaluate(() => window.scenario.install = 'signature');
  await gated('finishInstall');
  await alert('签名校验未通过');
  await alert('未安装任何内容，当前版本未改变');
  assert.match(await page.locator('.update-version p').innerText(), new RegExp(`v${version}`), 'the version shown must stay the installed one');
  checks.push('安装失败提示「未安装任何内容，当前版本未改变」，版本号不变');

  await page.evaluate(() => window.scenario.check = 'rate-limit');
  await click('重新检查');
  await alert('更新源暂时拒绝访问');
  await page.evaluate(() => window.scenario.check = 'network');
  await click('重新检查');
  await alert('无法连接更新源');
  assert.equal(await updateButton.count(), 0);
  await page.evaluate(() => window.scenario.check = 'latest');
  await click('重新检查');
  // Go answers "up to date" with the zero value; the page must read that as no
  // update at all, and offer nothing to install.
  await see('已是最新版本');
  assert.equal(await updateButton.count(), 0);
  assert.equal(await page.getByRole('button', { name: '下载并安装', exact: true }).count(), 0);
  checks.push('限流、网络错误各自可读，重试后回到已是最新');

  await page.evaluate(() => { window.scenario.check = 'new'; window.scenario.install = 'ok'; });
  await click('重新检查');
  await page.locator('.update-version b').filter({ hasText: `v${newer}` }).waitFor();
  await click('下载并安装');
  await page.waitForFunction(() => typeof window.finishInstall === 'function');
  await gated('finishInstall');
  await see('已安装 · 重启生效');
  await checkIcon(updateButton, 'check', 16);
  checks.push('导航和按钮使用 Lucide，保留各自尺寸与线宽，更新安装后下载图标切换为勾选');
  assert.equal(await page.evaluate(() => window.counts.apply), 0, 'installing must not restart by itself');
  assert.equal(await page.getByRole('button', { name: '稍后重启', exact: true }).count(), 1);
  checks.push('已安装状态保留，用户选择稍后重启或立即重启');

  const styles = await page.evaluate(() => {
    const pane = document.querySelector('.desktop-update-body');
    const button = document.querySelector('.desktop-update-body .button.primary');
    return { pane: pane.outerHTML.slice(0, 180), display: getComputedStyle(pane).display,
      font: getComputedStyle(pane).fontSize, buttonPadding: getComputedStyle(button).padding,
      sheets: Array.from(document.styleSheets).map(s => s.href) };
  });
  await writeFile(join(evidence, 'styles.json'), JSON.stringify(styles, null, 2));
  assert.equal(styles.display, 'grid', 'Desktop CSS must load with the desktop entry');
  assert.ok(parseFloat(styles.font) >= 13, 'Dialog must not inherit the compact title bar font');
  assert.ok(parseFloat(styles.buttonPadding.split(' ')[1]) >= 12, 'Dialog buttons need normal padding');
  await page.screenshot({ path: join(evidence, 'update-installed.png'), fullPage: true });

  // A pending draft cancels the restart: the event is cancelable and the page
  // must not go on to call ApplyUpdate when it was cancelled.
  await page.evaluate(() => {
    window.blockUpdate = event => event.preventDefault();
    window.addEventListener('desktop-before-update', window.blockUpdate);
  });
  await click('立即重启');
  await alert('操作未完成或草稿未能保存');
  assert.equal(await page.evaluate(() => window.counts.apply), 0);
  await page.evaluate(() => {
    window.removeEventListener('desktop-before-update', window.blockUpdate);
    location.hash = '#/review/test-entry?status=pending';
  });
  await click('立即重启');
  await alert('重启失败');
  assert.equal(await page.evaluate(() => window.counts.apply), 1);
  assert.equal(await page.evaluate(key => localStorage.getItem(key), routeKey), '#/review/test-entry?status=pending');
  await page.screenshot({ path: join(evidence, 'restart-failed.png'), fullPage: true });
  checks.push('草稿未保存时阻止重启、重启前记住路由并在失败后可恢复');

  await click('稍后重启');
  await click(`v${version} · 重启更新`);
  await see('已安装 · 重启生效');
  assert.equal(await page.evaluate(() => window.counts.install), 2, 'reopening must not install again');
  await click('稍后重启');
  await click('我的知识库');
  await click('登录');
  await accountName.waitFor();
  assert.equal(await login.getByRole('checkbox').count(), 0);
  assert.doesNotMatch(await login.innerText(), /记住此设备|口令/);
  await checkFieldSizes(login.locator('label > input'));
  await login.screenshot({ path: join(evidence, 'account-login.png') });
  await accountName.fill('MIKA');
  await accountPassword.fill('invalid');
  await submitLogin.click();
  await alert('账号或密码错误');
  assert.equal(await accountName.inputValue(), 'MIKA');
  assert.equal(await accountPassword.inputValue(), '');
  assert.deepEqual(await savedSessions(), []);
  await accountPassword.fill('test-password');
  await submitLogin.click();
  await page.getByRole('button', { name: '管理设置' }).waitFor();
  assert.deepEqual(await page.evaluate(() => window.requests.filter(p => p.startsWith('/api/auth/'))),
    ['/api/auth/sign-in', '/api/auth/sign-in']);
  assert.deepEqual(await savedSessions(), [['shell.SaveReviewSession', serverAddress, '']]);
  assert.doesNotMatch(await page.evaluate(() => JSON.stringify([localStorage, sessionStorage])), /test-password/);
  assert.deepEqual(await nav.getByRole('button').allTextContents(), ['我的知识库', '编辑知识库', '团队知识库', '整理与合并', '共享与同步']);
  assert.doesNotMatch(await sidebar.innerText(), /本地模式|知识库中心|升级为个人账号/);
  assert.equal(await sidebar.getByRole('button', { name: '切换团队' }).innerText(), '美香字幕组知识库');
  assert.equal(await nav.getByRole('button', { name: '团队知识库' }).getAttribute('title'), '美香字幕组知识库');
  await page.evaluate(() => { window.scenario.holdEntries = true; });
  await nav.getByRole('button', { name: '团队知识库' }).click();
  await page.getByRole('heading', { name: '知识条目', exact: true }).waitFor();
  await page.waitForFunction(() => typeof window.finishEntries === 'function');
  // Resolve the old list request between setting the hash and the hashchange event.
  await page.getByRole('button', { name: '改动审核', exact: true }).evaluate(button => {
    button.click();
    window.scenario.holdEntries = false;
    window.finishEntries();
  });
  await page.getByRole('heading', { name: '待审核', exact: true }).waitFor({ timeout: 5000 });
  assert.equal(new URL(page.url()).hash, '#/quick');
  assert.equal(await nav.getByRole('button', { name: '团队知识库' }).getAttribute('aria-current'), 'page');
  checks.push('账号登录失败时不保存会话，重试成功后按当前团队权限进入改动审核');
  await page.screenshot({ path: join(evidence, 'dashboard.png'), fullPage: true });
  await page.keyboard.press('Control+k');
  assert.equal(await page.getByRole('textbox', { name: '搜索知识库', exact: true }).evaluate(el => el === document.activeElement), true);
  const before = await page.evaluate(() => window.requests.length);
  await page.getByRole('textbox', { name: '搜索知识库', exact: true }).fill('木漏れ日');
  assert.equal(await page.evaluate(() => window.requests.length), before, 'typing should not send requests');
  await page.keyboard.press('Enter');
  await page.getByRole('heading', { name: '知识条目', exact: true }).waitFor();
  await page.waitForFunction(() => window.requests.some(p => p.includes('/api/entries?') && new URLSearchParams(p.split('?')[1]).get('q') === '木漏れ日'));
  const selectedEntry = page.getByRole('button', { name: '木漏れ日', exact: true });
  await selectedEntry.waitFor();
  await page.locator('.editor-panel .markdown').getByText('树叶间洒落的阳光。').waitFor();
  assert.equal(await selectedEntry.getAttribute('aria-current'), 'true');
  assert.deepEqual(await workspaceFonts(page), editor.fonts);
  await checkNumericFont(page.locator('.document-footer span').last());
  await click('原文');
  assert.deepEqual(await rawFont(page), editor.originalFont);
  await click('正文');
  checks.push('团队库和编辑页的搜索、分类、词条、标题、页签、正文、原文及底栏排版一致');
  for (const [width, height] of [[1280, 860], [900, 640]]) {
    await page.setViewportSize({ width, height });
    await checkFieldSizes(page.locator('.index-panel :is(.search-field, select)'));
    await checkDesktopBrand();
    assert.equal(await nav.getByRole('button', { name: '团队知识库' }).getAttribute('aria-current'), 'page');
    await page.keyboard.press('Control+k');
    assert.equal(await page.getByLabel('搜索词条', { exact: true }).evaluate(el => el === document.activeElement), true);
    for (const panel of ['.index-panel', '.editor-panel']) {
      assert.ok(await page.locator(panel).evaluate(el =>
        el.scrollWidth <= el.clientWidth && el.getBoundingClientRect().bottom <= innerHeight));
    }
    const overflow = await page.evaluate(() => ({ width: innerWidth, scrollWidth: document.documentElement.scrollWidth,
      elements: [...document.querySelectorAll('body *')].filter(el => el.getBoundingClientRect().right > innerWidth + 1)
        .map(el => ({ tag: el.tagName, className: String(el.className), right: el.getBoundingClientRect().right })).slice(0, 25) }));
    assert.ok(overflow.scrollWidth <= width, `overflow at ${width}: ${JSON.stringify(overflow)}`);
    await page.screenshot({ path: join(evidence, `entries-${width}.png`), fullPage: true });
  }
  checks.push('Ctrl+K聚焦、提交搜索、1280/900布局无页面横向溢出');
  await page.setViewportSize({ width: 1280, height: 860 });
  await click('管理设置');
  await page.getByLabel('知识库名称', { exact: true }).waitFor();
  await click('成员管理');
  await click('创建管理员账号');
  const modal = page.getByRole('dialog');
  const account = modal.getByLabel('账号', { exact: true });
  await click('创建账号');
  await validation(account, '请输入账号');
  await account.fill('a!');
  await click('创建账号');
  await validation(account, '账号需为 3–80 位，仅可使用字母、数字、点、下划线或连字符');
  await account.fill('test-admin');
  await modal.getByLabel('昵称').fill('测试管理员');
  const password = modal.getByLabel('初始密码');
  await password.fill('short');
  await click('创建账号');
  await validation(password, '初始密码至少需要 10 个字符');
  await modal.screenshot({ path: join(evidence, 'account-validation.png') });
  await click('取消');
  await click('团队隔离');
  await click('新建团队');
  assert.equal(await modal.locator('input[type=password]').count(), 0);
  const slug = modal.getByLabel('团队标识');
  await slug.fill('Bad!');
  await click('创建团队');
  await validation(slug, '团队标识需为 2–49 位，以小写字母或数字开头，可包含下划线和连字符');
  await slug.fill('team-b');
  await click('创建团队');
  await validation(modal.getByLabel('团队名称'), '请输入团队名称');
  await click('取消');
  checks.push('账号与团队格式、密码最短长度和多字段聚焦均通过，带连字符的有效标识可继续');
  await click('知识库设置');
  const libraryName = page.getByLabel('知识库名称', { exact: true });
  await libraryName.fill('');
  await click('保存设置');
  await validation(libraryName, '请输入知识库名称');
  await click('整理与合并');
  await click('多源汇总');
  const sessionName = page.getByLabel('任务名称');
  await sessionName.press('Enter');
  await validation(sessionName, '请输入任务名称');
  const inlineForm = page.locator('.inline-form');
  for (const width of [1280, 900]) {
    await page.setViewportSize({ width, height: 820 });
    assert.ok(await inlineForm.evaluate(form => {
      const field = form.querySelector('input').getBoundingClientRect();
      const create = form.querySelector('button').getBoundingClientRect();
      const message = form.querySelector('.form-validation').getBoundingClientRect();
      return form.scrollWidth <= form.clientWidth && field.bottom > create.top && message.top >= Math.max(field.bottom, create.bottom);
    }), '汇总任务提示应另起一行且不挤压操作按钮');
  }
  await page.setViewportSize({ width: 900, height: 640 });
  await click('提取知识库');
  assert.equal(await origin.inputValue(), 'file');
  assert.equal(await localOnly.isChecked(), false);
  await click('选择文件');
  assert.deepEqual(await page.evaluate(() => window.extractCalls.at(-1)), ['shell.ExtractNonokaSource', 'file', false]);
  await see('已提取 3 个词条');
  await extract.screenshot({ path: join(evidence, 'source-merge.png') });
  assert.doesNotMatch(await extract.innerText(), /SQLite|跳过了|隐私信息/);
  assert.ok(await extract.evaluate(el => el.scrollWidth <= el.clientWidth));
  await extract.getByText('查看详情').click();
  await see('跳过了 2 个私人词条');
  await see('跳过了 1 条私人内容');
  await see('已移除 4 行隐私信息');
  await click('用于汇总');
  await see('知识库提取.zip');
  assert.equal(await page.getByLabel('来源名称').inputValue(), '本机知识库');
  await checkFieldSizes(page.locator('.source-form > :is(input, select, .button), .source-form .file-picker'));
  await click('移除文件');
  assert.equal(await page.getByLabel('来源名称').count(), 0);
  assert.ok(await page.getByRole('button', { name: '上传到团队' }).isDisabled());
  await page.getByLabel('选择来源文件').setInputFiles({
    name: '第二份资料.md', mimeType: 'text/markdown', buffer: Buffer.from('# 临时测试'),
  });
  assert.equal(await page.getByLabel('来源名称').inputValue(), '第二份资料');
  await click('提取知识库');
  await click('选择文件');
  await click('用于汇总');
  assert.equal(await page.getByLabel('来源名称').inputValue(), '本机知识库');
  assert.equal(await page.evaluate(() => window.sourceBody), undefined);
  await page.locator('.session-item').filter({ hasText: '汇总测试2' }).click();
  await page.getByRole('heading', { name: '汇总测试2' }).waitFor();
  assert.ok(await page.getByRole('button', { name: '上传到团队' }).isDisabled());
  await page.locator('.session-item').filter({ hasText: '汇总测试1' }).click();
  await page.getByRole('heading', { name: '汇总测试1' }).waitFor();
  await click('提取知识库');
  await click('选择文件');
  await click('用于汇总');
  await page.getByLabel('来源名称').fill('测试成员');
  await click('上传到团队');
  await see('测试成员');
  await see('山海');
  const mergeView = page.locator('.merge-workbench');
  assert.doesNotMatch(await mergeView.innerText(), /nonoka_sqlite_extract|finesub-0\.9\.0|分桶|已发布|测试归类原因|无需模型|common\//);
  assert.match(await mergeView.innerText(), /待提交/);
  assert.equal(await mergeView.locator('.cli-fallback').count(), 0);
  await click('模型设置');
  await model.fill('codex-b');
  await click('保存配置');
  await see('已保存到本机');
  await local.getByRole('button', { name: '关闭弹窗' }).click();
  await mergeView.locator('.runner-title').filter({ hasText: 'codex-b' }).waitFor();
  checks.push('本机配置仅保留模型设置和检查更新，保存后汇总页回显模型，不读取知识库状态');
  await click('开始本机汇总');
  assert.deepEqual(await page.evaluate(() => window.mergeArgs), [serverAddress, '1', 'default', 'test-admin']);
  await mergeView.screenshot({ path: join(evidence, 'source-uploaded.png') });
  const posted = await page.evaluate(() => window.sourceBody);
  assert.ok(posted.includes('PK\x00\xff') && posted.includes('member_library'));
  assert.equal(await page.evaluate(() => window.requests.filter(p => p.endsWith('/sources')).length), 1);
  checks.push('提取后可移除和更换文件，切换任务自动清空，点击上传到团队才上传且文件完整');
  await click('导入批次');
  await click('新建导入');
  await modal.locator('input[type=file]:not([webkitdirectory])').setInputFiles({
    name: 'sample.md', mimeType: 'text/markdown', buffer: Buffer.from('sample'),
  });
  const batchName = modal.getByLabel('批次名称');
  await batchName.fill('');
  await click('上传并预检');
  await validation(batchName, '请输入批次名称');
  await modal.screenshot({ path: join(evidence, 'import-validation.png') });
  await click('取消');
  await page.setViewportSize({ width: 1280, height: 860 });
  await page.getByRole('navigation', { name: '主导航' }).getByRole('button', { name: '共享与同步' }).click();
  const legacy = page.locator('.release-card').filter({ hasText: '知识库 · 2026-12-29 02:30' });
  const native = page.locator('.release-card').filter({ hasText: '原生版本' });
  await native.getByRole('button', { name: '回退到此版本' }).click();
  await checkCompactActions(native.locator('.release-management'));
  await click('确认回退并生成版本');
  await validation(modal.getByLabel('回退原因'), '请输入回退原因');
  await click('取消');
  checks.push('知识库名称、汇总任务、导入批次和回退原因均显示中文校验，汇总行在窄屏下布局完整');
  await legacy.getByRole('link', { name: '知识库包', exact: true }).click();
  await page.waitForFunction(() => window.savedDownloads.length === 1);
  await legacy.getByRole('link', { name: '审核归档' }).click();
  await page.waitForFunction(() => window.savedDownloads.length === 2);
  assert.deepEqual(await page.evaluate(() => window.savedDownloads), [
    ['knowledge.zip', 'UEsA/w=='], ['audit.zip', 'UEsA/w=='],
  ]);
  await see('文件已保存');
  checks.push('知识库包与审核归档均以 Go []byte 所需的 Base64 字符串保存');
  await page.locator('.toast').waitFor({ state: 'hidden' });
  await page.screenshot({ path: join(evidence, 'releases.png'), fullPage: true });
  for (const [i, card] of [legacy, native].entries()) {
    const button = card.getByRole('button', { name: '替换到本机 Nonoka', exact: true });
    assert.ok(await button.isVisible(), '替换入口应直接展示在发布卡片上');
    await button.click();
    await page.waitForFunction(count => window.replacements.length === count, i + 1);
    await page.locator('.toast').filter({ hasText: '已替换到本机 Nonoka' }).waitFor();
  }
  const replacements = await page.evaluate(() => window.replacements);
  assert.equal(replacements[0][0], 'shell.ApplyNonokaPackage');
  assert.equal(replacements[0][1], serverAddress);
  assert.equal(replacements[0][2].releaseId, 'legacy-1');
  assert.equal(replacements[0][2].profile, 'legacy-preserve');
  assert.equal(replacements[0][2].sha256, await page.evaluate(() => window.releases[0].report.sha256));
  assert.deepEqual(replacements[1], ['shell.ApplyNonokaRelease', serverAddress, 'native-2', 'b'.repeat(64), '']);
  checks.push('兼容导出与预编译包分别走本机导入和原生替换入口');
  await page.evaluate(() => { window.corruptDownload = true; });
  await legacy.getByRole('link', { name: '知识库包', exact: true }).click();
  await see('下载包校验不一致，已停止保存');
  assert.equal(await page.evaluate(() => window.savedDownloads.length), 2);
  await page.evaluate(() => {
    window.releases[0].report.native_import_requires_compat_tool = true;
    delete window.releases[1].report.nonoka_bundle_sha256;
  });
  await page.locator('.page-heading').getByRole('button', { name: '刷新' }).click();
  await see('此版本需要专用兼容工具');
  await see('缺少有效的发布包校验值');
  for (const card of [legacy, native])
    assert.ok(await card.getByRole('button', { name: '替换到本机 Nonoka', exact: true }).isDisabled());
  assert.equal(await legacy.getByRole('button', { name: '合并到本机' }).count(), 0);
  assert.ok(await native.getByRole('button', { name: '合并到本机' }).isEnabled());
  checks.push('校验不符时不保存，缺少预编译包校验值及需要专用工具时禁止替换');
  await page.evaluate(() => {
    window.corruptDownload = false;
    window.releases[0].report.native_import_requires_compat_tool = false;
    window.releases[1].report.nonoka_bundle_sha256 = 'b'.repeat(64);
  });
  await click('退出管理员登录');
  await see('管理员登录');
  await checkAdminLogin('mika');
  await submitAdmin.click();
  await validation(adminPassword, '请输入密码');
  await adminPassword.fill('unsaved-password');
  await click('取消');
  await checkAdminLogin('mika');
  await adminPassword.fill('invalid');
  const beforeFailedLogin = await savedSessions();
  await submitAdmin.click();
  await alert('账号或密码错误');
  assert.equal(await adminName.inputValue(), 'mika');
  assert.equal(await adminPassword.inputValue(), '');
  assert.deepEqual(await page.evaluate(() => window.requests.filter(p => p.startsWith('/api/auth/')).slice(-2)),
    ['/api/auth/login', '/api/auth/me']);
  assert.deepEqual(await savedSessions(), beforeFailedLogin);
  await click('取消');
  await checkAdminLogin('mika');
  await click('取消');
  checks.push('退出管理权限后保留本人账号，确认管理权限时账号只读，密码每次重新输入');
  await page.getByRole('navigation', { name: '主导航' }).getByRole('button', { name: '共享与同步' }).click();
  const current = page.locator('.team-version');
  await current.getByRole('link', { name: '下载知识库包', exact: true }).waitFor();
  assert.equal(await page.getByText('审核归档', { exact: true }).count(), 0);
  assert.equal(await page.getByRole('button', { name: '回退到此版本' }).count(), 0);
  assert.equal(await page.locator('.release-candidates').count(), 0);
  assert.equal(await legacy.locator('.release-actions a').count(), 1);
  assert.equal(await native.locator('.release-actions a').getAttribute('href'), '/api/releases/native-2/package');
  assert.ok(await native.getByRole('button', { name: '替换到本机 Nonoka' }).isEnabled());
  await page.locator('.toast').waitFor({ state: 'hidden' });
  await page.screenshot({ path: join(evidence, 'member-releases.png'), fullPage: true });
  await legacy.screenshot({ path: join(evidence, 'history-card.png') });
  assert.equal(await legacy.locator('.release-title .current').count(), 1);
  assert.equal(await legacy.getByText('已发布', { exact: true }).count(), 0);
  assert.equal(await native.getByText('已发布', { exact: true }).count(), 1);
  const summary = legacy.locator('.package-info summary');
  for (const text of ['20 条知识', '22 个文件', '20 项变更', '版本详情'])
    assert.ok(await summary.getByText(text, { exact: true }).isVisible(), text);
  const details = legacy.locator('.release-detail');
  assert.ok(await details.isHidden());
  await summary.press('Enter');
  await details.waitFor();
  assert.equal(await details.locator('time').getAttribute('datetime'), '2026-12-29T02:30:00Z');
  assert.ok((await details.innerText()).includes('legacy-1'));
  assert.equal(await details.locator('code').first().innerText(), await page.evaluate(() => window.releases[0].report.sha256));
  assert.equal(await details.locator('.release-changes li').count(), 20);
  await legacy.screenshot({ path: join(evidence, 'history-detail.png') });
  await summary.press('Space');
  await details.waitFor({ state: 'hidden' });
  const row = await legacy.locator('.release-actions > .button').evaluateAll(buttons =>
    buttons.map(button => button.getBoundingClientRect().top));
  assert.equal(row.length, 2);
  assert.equal(row[0], row[1], '桌面端主操作应并排显示');
  checks.push('历史卡片合并重复状态，版本详情可通过键盘展开和收起，保留时间、版本号、校验值及所有变更');
  for (const [i, scope] of [current, legacy].entries()) {
    const link = scope.getByRole('link', { name: i ? '知识库包' : '下载知识库包', exact: true });
    assert.equal(await link.getAttribute('href'), '/api/releases/legacy-1/download');
    await link.click();
    await page.waitForFunction(n => window.savedDownloads.length === n, i + 3);
    const replace = scope.getByRole('button', { name: i ? '替换到本机 Nonoka' : '一键替换到本机 Nonoka', exact: true });
    assert.ok(await replace.isEnabled());
    await replace.click();
    await page.waitForFunction(n => window.replacements.length === n, i + 3);
  }
  assert.deepEqual(await page.evaluate(() => window.savedDownloads.slice(2)), [
    ['knowledge.zip', 'UEsA/w=='], ['knowledge.zip', 'UEsA/w=='],
  ]);
  assert.deepEqual(await page.evaluate(() => window.replacements.slice(2)), [replacements[0], replacements[0]]);
  await page.locator('.toast').waitFor({ state: 'hidden' });
  for (const [i, scope] of [current, native].entries()) {
    const row = await page.evaluate(index => window.releases[index], i);
    await scope.getByRole('button', { name: '合并到本机', exact: true }).click();
    await see('当前知识库 ＋ ' + row.name);
    assert.equal(await mergeDialog.getByRole('combobox').count(), 0);
    const privateContent = mergeDialog.getByLabel('包含仅自己可见的内容');
    assert.ok(await privateContent.isChecked());
    if (i) await privateContent.uncheck();
    await click('预览合并');
    await mergeDialog.getByRole('button', { name: '合并并应用' }).waitFor();
    assert.deepEqual(await page.evaluate(() => window.localCalls.at(-1)), [
      'shell.PreviewTeamMerge', serverAddress, {
        releaseId: row.id, releaseName: row.name, profile: row.profile, subjects: row.count,
        sha256: row.report.sha256, independent: row.report.distribution === 'independent-package',
      }, !i,
    ]);
    assert.match(await mergeDialog.innerText(), /保留基础库历史/);
    assert.doesNotMatch(await mergeDialog.innerText(), /继续合入|用模型处理/);
    if (i) await mergeDialog.getByRole('button', { name: '关闭弹窗' }).click();
    else await click('合并并应用');
    await mergeDialog.waitFor({ state: 'hidden' });
    assert.deepEqual(await page.evaluate(() => window.localCalls.at(-1)), i
      ? ['shell.DiscardLocalKnowledge', 'team-' + row.id] : ['shell.ApplyLocalKnowledge', 'team-' + row.id, {}]);
  }
  assert.equal(await page.evaluate(() => window.replacements.length), 4);
  checks.push('普通成员可合并当前与历史团队版本，使用正文包校验值并默认保留个人内容，不触发替换');
  await native.locator('.package-info summary').click();
  for (const width of [1024, 900]) {
    await page.setViewportSize({ width, height: 840 });
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), '发布页溢出 ' + width);
    const overflow = await page.locator('.release-card, .release-body, .release-detail, .release-actions').evaluateAll(
      boxes => boxes.filter(box => box.scrollWidth > box.clientWidth + 1).map(box => box.className));
    assert.deepEqual(overflow, [], '历史卡片内容被裁切 ' + width);
    if (width === 900) {
      await legacy.screenshot({ path: join(evidence, 'history-card-' + width + '.png') });
      await native.screenshot({ path: join(evidence, 'history-detail-' + width + '.png') });
    }
  }
  checks.push('普通成员可在当前版本和历史发布下载及替换，审核归档、发布和回退仍隐藏，窄屏无横向溢出');
  await page.setViewportSize({ width: 1280, height: 860 });
  await click('管理知识库');
  await home.getByRole('button', { name: '管理本地知识库', exact: true }).waitFor();
  assert.equal(new URL(page.url()).hash, '#/local');
  assert.equal(await local.count(), 0);
  checks.push('共享与同步的管理知识库按钮直接进入我的知识库');
  await nav.getByRole('button', { name: '共享与同步' }).click();
  await current.getByRole('button', { name: '管理知识库' }).waitFor();
  await brand.click();
  await page.getByRole('heading', { name: '知识库配置' }).waitFor();
  checks.push('桌面端应用名合入侧栏，点击品牌返回我的知识库，导航当前项高亮');
  await page.evaluate(key => localStorage.setItem(key, '#/entries?category=style'), routeKey);
  await page.reload();
  await see('测试昵称');
  await page.getByRole('heading', { name: '知识条目', exact: true }).waitFor();
  assert.equal(await page.getByRole('button', { name: '翻译风格', exact: true }).getAttribute('aria-pressed'), 'true');
  assert.equal(await page.evaluate(key => localStorage.getItem(key), routeKey), null);
  checks.push('旧版重启路由按服务器隔离，恢复知识库和分类筛选后清除');
  assert.ok(await page.evaluate(() => window.requests.includes('/api/auth/me') && !window.requests.includes('/api/auth/enter')));
  await checkAdminLogin('mika');
  await click('取消');
  await click('退出账号');
  await page.getByRole('button', { name: '登录', exact: true }).waitFor();
  await checkSessionCleared();
  async function loginAs(username) {
    await click('登录');
    assert.equal(await accountName.inputValue(), '');
    assert.equal(await accountPassword.inputValue(), '');
    await accountName.fill(username);
    await accountPassword.fill('test-password');
    await submitLogin.click();
    await login.waitFor({ state: 'hidden' });
  }
  await loginAs('reader');
  await see('普通昵称');
  assert.deepEqual(await savedSessions(), [['shell.SaveReviewSession', serverAddress, '']]);
  await page.reload();
  await see('普通昵称');
  assert.deepEqual(await page.evaluate(() => window.requests.filter(p => p.startsWith('/api/auth/'))), ['/api/auth/me']);
  for (const name of ['管理员登录', '管理设置', '升级为个人账号']) {
    assert.equal(await page.getByRole('button', { name, exact: true }).count(), 0);
  }
  await click('退出账号');
  await page.getByRole('button', { name: '登录', exact: true }).waitFor();
  await checkSessionCleared();
  await loginAs('mika');
  await page.getByRole('button', { name: '管理设置' }).waitFor();
  assert.deepEqual(await savedSessions(), [['shell.SaveReviewSession', serverAddress, '']]);
  await click('退出管理员登录');
  await checkAdminLogin('mika');
  await adminPassword.fill('test-password');
  await submitAdmin.click();
  await page.getByRole('button', { name: '管理设置' }).waitFor();
  assert.deepEqual(await savedSessions(), Array(2).fill(['shell.SaveReviewSession', serverAddress, '']));
  // Restart while still signed in as admin, without signing out first.
  await page.reload();
  await see('测试昵称');
  assert.equal(await page.getByRole('button', { name: '管理设置' }).count(), 0);
  await checkAdminLogin('mika');
  await submitAdmin.click();
  await validation(adminPassword, '请输入密码');
  assert.deepEqual(await page.evaluate(() => window.requests.filter(p => p.startsWith('/api/auth/'))), ['/api/auth/me']);
  checks.push('普通成员自动恢复原昵称，管理员直接重启也只恢复成员，账号预填且密码必填');

  await page.evaluate(() => { window.signedIn = false; });
  await adminPassword.fill('test-password');
  await submitAdmin.click();
  await see('登录已失效，请重新登录');
  assert.equal(await page.locator('dialog[open], .user-card').count(), 0);
  assert.deepEqual(await page.evaluate(() => window.requests.filter(p => p.startsWith('/api/auth/')).slice(-2)),
    ['/api/auth/login', '/api/auth/me']);
  await checkSessionCleared();
  await page.evaluate(() => sessionStorage.setItem('mock-member', 'revoked'));
  await page.reload();
  await see('登录已失效，请重新登录');
  assert.equal(await page.locator('dialog[open], .user-card').count(), 0);
  assert.deepEqual(await page.evaluate(() => window.requests), ['/api/bootstrap', '/api/auth/me']);
  await checkSessionCleared();
  checks.push('退出账号、启动时会话被撤销、确认管理权限时账号已失效均清除登录记录');
  await loginAs('mika');
  await page.getByRole('button', { name: '管理设置' }).waitFor();
  await page.evaluate(() => { window.scenario.offline = true; });
  await click('退出管理员登录');
  await see('已在本机退出管理员，联网后可恢复成员身份');
  assert.deepEqual(await page.evaluate(() => window.sessionCalls.at(-1)), ['shell.ForgetReviewSession', serverAddress, true]);
  assert.equal(await page.locator('.user-card, .global-search').count(), 0);
  await page.reload();
  await see('测试昵称');
  assert.equal(await page.getByRole('button', { name: '管理设置' }).count(), 0);
  await checkAdminLogin('mika');
  await click('取消');
  await page.evaluate(() => { window.scenario.offline = true; });
  await click('退出账号');
  await see('已在本机退出，服务器暂时无法确认退出状态');
  await checkSessionCleared();
  await page.reload();
  await page.getByRole('heading', { name: '知识库配置' }).waitFor();
  assert.deepEqual(await page.evaluate(() => window.requests), []);
  checks.push('离线退出管理权限后只恢复本人账号，离线退出账号后重启不再请求团队服务器');
  await page.evaluate(() => { window.scenario.offline = true; });
  await click('登录');
  await alert('团队服务暂时不可用');
  await click('取消');
  await page.getByRole('heading', { name: '知识库配置' }).waitFor();
  assert.equal(await page.locator('.global-search, dialog[open]').count(), 0);
  await page.setViewportSize({ width: 900, height: 640 });
  await page.evaluate(() => window.scenario.check = 'latest');
  await gated('finishStartupCheck');
  assert.equal(await updateButton.count(), 0);
  await click('本机配置');
  await checkFixedServer();
  await local.getByRole('button', { name: '检查更新' }).click();
  await see('已是最新版本');
  assert.equal(await page.evaluate(() => window.counts.check), 1);
  await click('关闭');
  assert.equal(await updateButton.count(), 0);
  checks.push('团队服务离线仍可手动检查更新，无新版时标题栏隐藏更新入口');
  for (const [width, height] of [[1280, 860], [900, 640]]) {
    await page.setViewportSize({ width, height });
    await checkCompactActions(local);
    const toolbar = local.locator('.local-toolbar');
    assert.ok(await toolbar.evaluate(el => el.scrollWidth <= el.clientWidth));
    await checkFixedServer();
    await local.screenshot({ path: join(evidence, 'local-tools-' + width + '.png') });
  }
  await local.getByRole('button', { name: '关闭弹窗' }).click();
  assert.equal(await page.evaluate(() => sessionStorage.getItem('obsolete-auth-request')), null);
  checks.push('账号登录、重启和管理权限切换全程未请求旧口令接口');
  checks.push('确认后重启沿用内置服务器，登录、会话恢复、汇总和知识库替换均使用已确认的地址');
  assert.deepEqual(errors, []);
  await writeFile(join(evidence, 'result.json'), JSON.stringify({
    mode: 'mocked window.mygo, no native execution', version, offered: newer, checks, notes, pageErrors: errors
  }, null, 2));
  console.log(JSON.stringify({ status: 'PASS', version, offered: newer, evidence, checks, notes, nativeReplacement: 'NOT TESTED' }, null, 2));
} catch (error) {
  await page?.screenshot({ path: join(evidence, 'failure.png'), fullPage: true }).catch(() => {});
  await writeFile(join(evidence, 'failure.txt'), String(error) + '\n' + JSON.stringify(errors));
  console.error('Evidence:', evidence); throw error;
} finally {
  await browser?.close();
  await new Promise(resolve => server.close(resolve));
}

