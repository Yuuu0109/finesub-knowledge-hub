// Run against a desktop build with the Playwright options from verify_desktop_ui.mjs.
// All requests, desktop calls and clipboard writes stay inside the test.
import assert from 'node:assert/strict';
import { mkdir, mkdtemp, readFile } from 'node:fs/promises';
import { createRequire } from 'node:module';
import { join, resolve, sep } from 'node:path';

const require = createRequire(import.meta.url);
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || 'playwright');
const root = resolve(import.meta.dirname, '..');
const dist = resolve(root, process.env.FRONTEND_DIST || 'frontend/dist');
const bridge = await readFile(join(root, 'scripts/desktop_test_bridge.js'), 'utf8');
await mkdir(join(root, 'test-results'), { recursive: true });
const evidence = await mkdtemp(join(root, 'test-results/accounts-ui-'));
const origin = 'http://127.0.0.1:5189';
const first = { id: 'team-a', slug: 'default', name: '海岸字幕组' };
const second = { id: 'team-b', slug: 'mountain', name: '山间字幕组' };
const password = 'example-password';
const profile = 'finesub-0.10.0';
const now = new Date().toISOString();
const member = (id, name) => ({
  id, username: id, name, active: true, role: 'member', passcode_member: false,
  is_super_admin: false, joined_at: now, invite_id: null, account_active: true, has_membership: true,
});

function fixture() {
  const ordinary = member('reader', '新成员');
  const legacy = { ...member('visitor', '旧成员'), passcode_member: true };
  const temporary = { ...member('temporary', '临时成员'), passcode_member: true };
  let nextVisitor = temporary;
  const manager = { ...member('manager', '团队管理者'), role: 'admin', has_membership: false };
  const owner = { ...member('owner', '总管理者'), role: 'admin', is_super_admin: true };
  const members = [ordinary, legacy, manager, owner];
  const invites = [];
  let current, team, teams = [], admin = false, legacyAccess = true, serial = 0;
  let upgradedPassword = password;
  const calls = [];
  const csrf = () => 'mock-csrf-' + serial;
  const selectable = item => item && { ...item, can_manage: current.role === 'admin' };
  function identity() {
    return {
      csrf: csrf(), account: !current.passcode_member, team: selectable(team), teams: teams.map(selectable),
      user: { ...current, role: admin ? 'admin' : 'member', is_super_admin: admin && current.is_super_admin },
    };
  }
  function signIn(person, joined) {
    current = person;
    teams = joined;
    team = joined[0] || null;
    admin = current.role === 'admin';
    serial++;
    return identity();
  }
  function api(request, path) {
    const key = request.method() + ' ' + path;
    calls.push(key);
    const input = request.postDataJSON();
    if (key === 'GET /bootstrap') return {
      account_auth: true, initialized: true, access_configured: legacyAccess,
      teams: [first, second], multi_team: true,
    };
    if (key === 'POST /auth/register') {
      assert.deepEqual(input, { username: ordinary.username, password, name: ordinary.name });
      return signIn(ordinary, []);
    }
    if (key === 'POST /auth/enter') {
      assert.deepEqual(input, { passphrase: 'old-passphrase', team: first.slug });
      const { user, csrf, team } = signIn(nextVisitor, [first]);
      return { user, csrf, team, account: false };
    }
    if (key === 'POST /auth/sign-in') {
      const person = members.find(item => !item.passcode_member && item.username === input.username);
      assert.ok(person);
      if (input.password === 'wrong') return { error: 401, detail: '账号或密码错误，或账号已停用' };
      assert.deepEqual(input, { username: person.username, password: person === legacy ? upgradedPassword : password });
      return signIn(person, person === ordinary ? [first, second] : [first]);
    }
    assert.ok(current, '未登录时请求了 ' + key);
    if (key === 'GET /auth/me') return identity();
    if (request.method() !== 'GET') assert.equal(request.headers()['x-csrf-token'], csrf(), key);
    if (key === 'POST /auth/leave') {
      assert.ok(current !== legacy || !legacy.passcode_member, '取消退出或先升级时不应请求退出');
      if (current === temporary) nextVisitor = legacy;
      current = null;
      return { ok: true };
    }
    if (key === 'POST /auth/upgrade') {
      assert.equal(current, legacy);
      assert.deepEqual(input, { username: 'upgraded', password, name: '新署名' });
      Object.assign(legacy, { username: input.username, name: input.name, passcode_member: false });
      return signIn(legacy, [first]);
    }
    if (key === 'POST /auth/join') {
      assert.equal(current, ordinary);
      if (input.code === 'expired') return { error: 422, detail: '邀请码无效或已失效' };
      const added = teams.length ? second : first;
      assert.deepEqual(input, { code: 'join-' + added.slug });
      return signIn(current, [added, ...teams]);
    }
    if (key === 'POST /auth/switch') {
      assert.deepEqual(input, { team_id: first.id });
      assert.equal(team, second);
      return signIn(current, [first, second]);
    }
    if (key === 'POST /auth/name') {
      assert.deepEqual(input, { name: '更改署名' });
      return Object.assign(current, input);
    }
    if (key === 'POST /auth/password') {
      assert.equal(current, legacy);
      assert.deepEqual(input, { current: password, password: 'changed-example' });
      upgradedPassword = input.password;
      current = null;
      return { ok: true };
    }
    if (key === 'GET /entries' || key === 'GET /entries/' + team?.id) {
      if (!team) return { error: 403, detail: '请先加入或选择团队' };
      const entry = {
        id: team.id, entry_id: team.id, title: team === first ? '海岸词条' : '山间词条',
        category: 'common', status: 'approved', number: 1, created_at: now,
      };
      return key === 'GET /entries' ? { items: [entry], total: 1 }
        : { entry: { ...entry, content: entry.title + '正文', current_revision: entry.id }, diff: [] };
    }
    assert.ok(team, '无团队时请求了 ' + key);
    if (key === 'POST /auth/logout' || key === 'POST /auth/login') {
      assert.equal(current.role, 'admin');
      assert.equal(admin, key === 'POST /auth/logout');
      if (!admin) assert.deepEqual(input, { username: current.username, password });
      admin = !admin;
      serial++;
      return identity();
    }
    if (key === 'GET /settings') return {
      team_id: team.id, name: team.name, profile, latest_release: null, legacy_access: legacyAccess,
      profiles: { [profile]: { name: 'FineSub 0.10.0' } },
    };
    if (key === 'GET /notices') return [];
    if (key === 'GET /users') return admin && current.is_super_admin
      ? members.map(person => person === ordinary ? { ...person, role: 'member', active: true } : person)
      : members.map(({ id, name, active }) => ({ id, name, active }));
    assert.ok(admin, '普通成员请求了管理接口 ' + key);
    if (key === 'GET /team/members') return members;
    if (key === 'PATCH /team/members/reader') {
      assert.deepEqual(input, { active: !ordinary.active });
      return Object.assign(ordinary, input);
    }
    if (key === 'PATCH /team/members/reader/role') {
      assert.equal(current, owner);
      assert.deepEqual(input, { role: ordinary.role === 'member' ? 'admin' : 'member' });
      ordinary.role = input.role;
      return { user_id: ordinary.id, role: ordinary.role };
    }
    if (key === 'GET /team/invites') return invites;
    if (key === 'POST /team/invites') {
      assert.deepEqual(input, invites.length ? { days: null, max_uses: null } : { days: 3, max_uses: 5 });
      const code = invites.length ? 'demo-forever-2090' : 'demo-limited-1070';
      const row = {
        id: 'invite-' + invites.length, hint: code.slice(-4), uses: 0, max_uses: input.max_uses,
        expires_at: input.days && Math.floor(Date.now() / 1000) + input.days * 86400,
        created_at: now, created_by: current.id, revoked_at: null, status: 'active', members: [],
      };
      invites.push(row);
      return { ...row, code };
    }
    if (key === 'POST /team/invites/invite-0/revoke')
      return Object.assign(invites[0], { status: 'revoked', revoked_at: now });
    if (key === 'POST /team/legacy-access') {
      assert.equal(current, owner);
      assert.deepEqual(input, { enabled: false, confirm: true });
      legacyAccess = false;
      return { enabled: false };
    }
    assert.fail('未声明接口 ' + key);
  }
  return {
    api, calls,
    restart() { admin = false; serial++; },
    removeFromFirst() { assert.equal(team, first); team = null; teams = [second]; },
    useInvite() { invites[0].uses = 1; invites[0].members = [{ id: ordinary.id, name: ordinary.name }]; },
  };
}

async function verify(browser, viewport) {
  const page = await browser.newPage({ viewport, serviceWorkers: 'block' });
  const mock = fixture();
  const delayed = Promise.withResolvers();
  const errors = [];
  page.setDefaultTimeout(6500);
  page.on('pageerror', error => errors.push(error.message));
  await page.addInitScript({ content: bridge + '\n' + [
    'window.copies = [];',
    'Object.defineProperty(navigator, "clipboard", { value: { writeText: async text => window.copies.push(text) } });',
  ].join('\n') });
  await page.route('**/*', async route => {
    const request = route.request();
    const url = new URL(request.url());
    try {
      assert.equal(url.origin, origin);
      if (url.pathname.startsWith('/api/')) {
        const json = mock.api(request, url.pathname.slice(4));
        if (url.pathname === '/api/entries' && url.searchParams.get('q') === 'mountain') {
          assert.equal(json.items[0].id, second.id, '切换团队后不应自动发送旧团队的搜索内容');
          await delayed.promise;
        }
        if (json.error) return await route.fulfill({ status: json.error, json: { detail: json.detail } });
        return await route.fulfill({ json });
      }
      const file = resolve(dist, url.pathname === '/' ? 'index.html' : '.' + decodeURIComponent(url.pathname));
      assert.ok(file.startsWith(dist + sep));
      await route.fulfill({ path: file });
    } catch (error) {
      errors.push(error.message);
      await route.abort();
    }
  });
  const button = (name, scope = page) => scope.getByRole('button', { name, exact: true });
  const click = (name, scope) => button(name, scope).click();
  const field = (name, scope = page) => scope.getByLabel(name, { exact: true });
  const dialog = name => page.getByRole('dialog', { name, exact: true });
  const row = hasText => page.getByRole('row').filter({ hasText });
  const absent = async (...labels) => {
    for (const label of labels) assert.equal(await button(label).count(), 0, label + ' 不应可见');
  };
  const screenshot = name => page.screenshot({ path: join(evidence, viewport.width + '-' + name + '.png') });
  async function layout(name) {
    const overflow = await page.evaluate(() => {
      const invalid = [];
      const targets = 'html, .main-shell, .topbar, dialog[open], dialog[open] .modal-body, .settings-tabs, .settings-tabs ~ .panel .table-scroll';
      for (const el of document.querySelectorAll(targets)) {
        const box = el.getBoundingClientRect();
        if (box.left < -1 || box.right > innerWidth + 1 || el.scrollWidth > el.clientWidth + 1 ||
            (el.matches('dialog') && (box.top < -1 || box.bottom > innerHeight + 1)))
          invalid.push([el.tagName, el.className, el.scrollWidth, el.clientWidth]);
      }
      return invalid;
    });
    assert.deepEqual(overflow, [], name + ' 页面溢出 ' + JSON.stringify(overflow));
    await screenshot(name);
  }
  async function enterLegacy() {
    await click('登录');
    const login = dialog('登录');
    await click('团队口令', login);
    await field('访问口令', login).fill('old-passphrase');
    await click('登录', login);
    await button('退出知识库').waitFor();
  }
  async function signIn(username, secret = password) {
    await click('登录');
    const login = dialog('登录');
    await field('账号', login).fill(username);
    if (secret !== password) {
      await field('密码', login).fill('wrong');
      await click('登录', login);
      await login.getByRole('alert').filter({ hasText: '账号或密码错误' }).waitFor();
      assert.equal(await field('密码', login).inputValue(), '');
    }
    await field('密码', login).fill(secret);
    await click('登录', login);
    await button('切换团队').waitFor();
  }
  async function changeMember(action, confirm, expected) {
    const person = row('reader');
    await click(action, person);
    await click(confirm, dialog(action));
    await button(expected, person).waitFor();
  }
  async function noPlaintext() {
    const leaked = await page.evaluate(() => [
      document.documentElement.outerHTML, JSON.stringify(localStorage), JSON.stringify(sessionStorage),
      ...Array.from(document.querySelectorAll('input, textarea'), item => item.value),
    ].some(text => /demo-limited-1070|demo-forever-2090/.test(text)));
    assert.equal(leaked, false, '关闭创建弹窗后仍显示或缓存了邀请码明文');
  }
  async function createInvite(unlimited) {
    await click('创建邀请码');
    const create = dialog('创建邀请码');
    if (unlimited) {
      await field('不限天数', create).check();
      await field('不限次数', create).check();
      assert.ok(await field('有效天数', create).isDisabled());
      assert.ok(await field('使用次数', create).isDisabled());
    } else {
      await field('有效天数', create).fill('3');
      await field('使用次数', create).fill('5');
      await layout('create');
    }
    await click('生成邀请码', create);
    const created = dialog('邀请码已创建');
    const code = field('邀请码', created);
    const expected = unlimited ? 'demo-forever-2090' : 'demo-limited-1070';
    assert.equal(await code.inputValue(), expected);
    assert.ok(!await code.isEditable());
    await click('复制邀请码', created);
    await created.getByText('已复制邀请码', { exact: true }).waitFor();
    assert.equal(await page.evaluate(() => window.copies.at(-1)), expected);
    await click('完成', created);
    await noPlaintext();
  }

  try {
    await page.goto(origin, { waitUntil: 'networkidle' });
    await page.getByText('未找到本机知识库', { exact: true }).waitFor();
    assert.deepEqual(await page.getByRole('navigation', { name: '主导航' }).getByRole('button').allTextContents(),
      ['我的知识库', '编辑知识库']);
    await click('合并知识库');
    await click('关闭弹窗', dialog('合并知识库'));
    assert.deepEqual(mock.calls, [], '本机功能不应依赖登录或访问服务端');

    await click('登录');
    const login = dialog('登录');
    await click('注册账号', login);
    await field('账号', login).fill('reader');
    await field('署名', login).fill('新成员');
    await field('密码', login).fill(password);
    assert.equal(await field('邀请码（选填）', login).inputValue(), '');
    await layout('registration');
    await click('注册', login);
    await button('加入团队').waitFor();
    await absent('团队知识库', '管理设置', '管理员登录');
    for (const team of [first, second]) {
      await click(team === first ? '加入团队' : '切换团队');
      const mine = dialog('我的团队');
      if (team === first) {
        await field('邀请码', mine).fill('expired');
        await click('加入团队', mine);
        await mine.getByRole('alert').filter({ hasText: '邀请码无效或已失效' }).waitFor();
        await mine.getByText('还没有加入团队', { exact: true }).waitFor();
      }
      await field('邀请码', mine).fill('join-' + team.slug);
      await click('加入团队', mine);
      await mine.waitFor({ state: 'hidden' });
      await page.getByTitle(team.name, { exact: true }).waitFor();
    }
    // The JS bridge may finish a request after the Vue page has moved on.
    await click('团队知识库');
    await button('山间词条').waitFor();
    await field('搜索词条').fill('mountain');
    const staleRequest = page.waitForRequest('**/api/entries?*q=mountain*');
    await click('查询');
    const pending = await staleRequest;
    await click('切换团队');
    const mine = dialog('我的团队');
    await mine.getByText(first.name, { exact: true }).waitFor();
    await layout('teams');
    await click('切换', mine);
    await page.getByTitle(first.name, { exact: true }).waitFor();
    await button('海岸词条').waitFor();
    delayed.resolve();
    await pending.response();
    await page.waitForLoadState('networkidle');
    await absent('山间词条');
    assert.equal(await field('搜索词条').inputValue(), '');
    assert.equal(await page.locator('.toast.error').count(), 0);
    await page.evaluate(() => { location.hash = '/settings'; });
    await page.getByText('页面不存在', { exact: true }).waitFor();
    await absent('管理设置', '成员管理', '邀请码管理', '管理员登录');
    await click('团队知识库');
    await button('海岸词条').waitFor();
    mock.removeFromFirst();
    await click('刷新知识条目');
    await button('加入团队').waitFor();
    await absent('团队知识库', '海岸词条', '管理员登录');
    await click('加入团队');
    await mine.getByText(second.name, { exact: true }).waitFor();
    assert.equal(await mine.getByText(first.name, { exact: true }).count(), 0);
    await click('取消', mine);
    await click('退出账号');

    const identity = page.locator('.user-identity');
    const warning = dialog('退出知识库？');
    const upgrade = dialog('升级为个人账号');
    await enterLegacy();
    await identity.getByText('临时成员', { exact: true }).waitFor();
    await identity.click();
    await click('升级为个人账号');
    await click('取消', upgrade);
    await click('退出知识库');
    await warning.getByText(/投稿和回执/).waitFor();
    await layout('legacy-leave');
    await click('仍然退出', warning);
    await button('登录').waitFor();
    await absent('团队知识库', '退出知识库');

    // Another passphrase login receives a new identity. Only an explicit
    // upgrade should preserve it across later account logins.
    await enterLegacy();
    await click('退出知识库');
    await click('取消', warning);
    await identity.getByText('旧成员', { exact: true }).waitFor();
    await click('退出知识库');
    await click('先升级', warning);
    assert.equal(await field('显示名称', upgrade).inputValue(), '旧成员');
    await field('账号', upgrade).fill('upgraded');
    await field('显示名称', upgrade).fill('新署名');
    await field('密码', upgrade).fill(password);
    await layout('upgrade');
    await click('确认升级', upgrade);
    await identity.getByText('新署名', { exact: true }).waitFor();
    await absent('升级为个人账号', '管理设置');
    await field('成员署名').fill('更改署名');
    await click('保存署名');
    await identity.getByText('更改署名', { exact: true }).waitFor();
    await field('当前密码').fill(password);
    await field('新密码').fill('changed-example');
    await click('修改密码并重新登录');
    await signIn('upgraded', 'changed-example');
    await identity.getByText('更改署名', { exact: true }).waitFor();
    await absent('管理员登录', '管理设置');
    await click('退出账号');

    await signIn('manager');
    await button('管理设置').waitFor();
    mock.restart();
    await page.reload({ waitUntil: 'networkidle' });
    await button('管理员登录').waitFor();
    await absent('管理设置');
    await click('管理员登录');
    const elevate = dialog('管理员登录');
    assert.equal(await field('管理员账号', elevate).inputValue(), 'manager');
    assert.ok(!await field('管理员账号', elevate).isEditable());
    await field('密码', elevate).fill(password);
    await click('登录', elevate);
    await click('管理设置');
    await click('成员管理');
    await button('停用成员', row('reader')).waitFor();
    await absent('创建管理员账号', '设为管理员', '取消管理员', '团队隔离');
    await layout('members');
    await changeMember('停用成员', '确认停用', '恢复成员');
    await changeMember('恢复成员', '确认恢复', '停用成员');
    await click('邀请码管理');
    await absent('关闭旧口令');
    await createInvite(false);
    await createInvite(true);
    assert.deepEqual(await page.evaluate(() => window.copies), ['demo-limited-1070', 'demo-forever-2090']);
    mock.useInvite();
    await click('刷新邀请码');
    const limited = row('1070');
    await limited.getByText('1 / 5', { exact: true }).waitFor();
    await row('2090').getByText('永久有效').waitFor();
    await noPlaintext();
    await click('查看使用者', limited);
    await dialog('邀请码使用者').getByText('新成员', { exact: true }).waitFor();
    await click('完成', dialog('邀请码使用者'));
    await click('撤销', limited);
    await click('确认撤销', dialog('撤销邀请码'));
    await limited.getByText('已撤销', { exact: true }).waitFor();
    assert.equal(await button('撤销', limited).count(), 0);
    await layout('invites');
    await click('退出管理员登录');
    await button('管理员登录').waitFor();
    await absent('管理设置', '成员管理', '邀请码管理');
    await click('退出账号');

    await signIn('owner');
    await click('管理设置');
    await click('成员管理');
    await button('创建管理员账号').waitFor();
    await button('设为管理员', row('reader')).waitFor();
    await layout('owner-members');
    await changeMember('设为管理员', '确认任命', '取消管理员');
    await changeMember('取消管理员', '确认免职', '设为管理员');
    await click('邀请码管理');
    await limited.getByText('已撤销', { exact: true }).waitFor();
    await noPlaintext();
    await click('关闭旧口令');
    await click('确认关闭', dialog('关闭旧口令'));
    await button('关闭旧口令').waitFor({ state: 'detached' });
    assert.ok(mock.calls.includes('POST /team/legacy-access'));
    assert.deepEqual(errors, []);
  } catch (error) {
    await screenshot('failure').catch(() => {});
    console.error({ evidence, viewport, errors, calls: mock.calls.slice(-10) });
    throw error;
  } finally {
    delayed.resolve();
    await page.close();
  }
}

const browser = await chromium.launch({
  executablePath: process.env.PLAYWRIGHT_EXECUTABLE, channel: process.env.PLAYWRIGHT_CHANNEL,
});
try {
  for (const viewport of [{ width: 1280, height: 860 }, { width: 900, height: 640 }]) {
    await verify(browser, viewport);
    console.log(viewport.width + '×' + viewport.height + ' 本机、账号、团队、成员权限和邀请码检查通过');
  }
  console.log(evidence);
} finally {
  await browser.close();
}
