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
const registeredName = 'ReAdEr';
const password = 'example-password';
const profile = 'finesub-0.10.0';
const now = new Date().toISOString();
const member = (id, name) => ({
  id, username: id, name, active: true, role: 'member',
  is_super_admin: false, joined_at: now, invite_id: null, account_active: true, has_membership: true,
});

function fixture() {
  const ordinary = member(registeredName.toLowerCase(), registeredName);
  const returning = member('returning', '原有昵称');
  const manager = { ...member('manager', '团队管理者'), role: 'admin', has_membership: false };
  const owner = { ...member('owner', '管理员'), role: 'admin', is_super_admin: true };
  const members = [manager, owner];
  const managed = [first, second].map((item, index) => ({
    ...item, active: true, profile,
    admin_ids: index ? ['other-team-admin'] : ['owner', 'manager'],
  }));
  const invites = [];
  let current, team, teams = [], admin = false, serial = 0;
  let readerPassword = password;
  const calls = [];
  const csrf = () => 'mock-csrf-' + serial;
  const selectable = item => item && { ...item, can_manage: current.role === 'admin' };
  function identity() {
    if (current === owner) {
      teams = managed.filter(row => row.active);
      team = teams.find(row => row.id === team?.id) || null;
    }
    return {
      csrf: csrf(), account: true, team: selectable(team), teams: teams.map(selectable),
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
    if (key === 'GET /bootstrap') return { account_auth: true, initialized: true };
    if (key === 'POST /auth/register') {
      assert.ok(!current && !members.includes(ordinary));
      const invite = input.invite === 'expired' ? 'expired' : 'join-default';
      assert.deepEqual(input, { username: registeredName, password, invite });
      if (invite === 'expired') return { error: 422, detail: '团队口令无效或已失效' };
      members.unshift(ordinary);
      return signIn(ordinary, [first]);
    }
    if (key === 'POST /auth/sign-in') {
      const person = [returning, ...members].find(item => item.username === input.username);
      assert.ok(person);
      if (input.password === 'wrong') return { error: 401, detail: '账号或密码错误，或账号已停用' };
      assert.deepEqual(input, { username: person.username, password: person === ordinary ? readerPassword : password });
      if (person === returning && !members.includes(returning)) return signIn(person, []);
      return signIn(person, person === ordinary ? [first, second] : [first]);
    }
    assert.ok(current, '未登录时请求了 ' + key);
    if (key === 'GET /auth/me') return identity();
    if (request.method() !== 'GET') assert.equal(request.headers()['x-csrf-token'], csrf(), key);
    if (key === 'POST /auth/leave') {
      current = null;
      return { ok: true };
    }
    if (key === 'POST /auth/join') {
      assert.equal(current, teams.length ? ordinary : returning);
      // An already deployed server can still return the original error text.
      if (input.code === 'expired') return { error: 422, detail: '邀请码无效或已失效' };
      const added = teams.length ? second : first;
      assert.deepEqual(input, { code: 'join-' + added.slug });
      if (current === returning) members.push(returning);
      return signIn(current, [added, ...teams]);
    }
    if (key === 'POST /auth/switch') {
      assert.deepEqual(input, { team_id: first.id });
      assert.equal(team, second);
      return signIn(current, [first, second]);
    }
    if (key === 'POST /auth/name') {
      assert.deepEqual(input, { name: current === returning ? '回归成员' : '更改昵称' });
      return Object.assign(current, input);
    }
    if (key === 'POST /auth/password') {
      assert.equal(current, ordinary);
      assert.deepEqual(input, { current: password, password: 'changed-example' });
      readerPassword = input.password;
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
      team_id: team.id, name: team.name, profile, latest_release: null,
      profiles: { [profile]: { name: 'FineSub 0.10.0' }, 'finesub-0.9.0': { name: 'FineSub 0.9.0' } },
    };
    if (key === 'GET /notices') return [];
    if (key === 'GET /users') return admin && current.is_super_admin
      ? members.map(person => person === ordinary ? { ...person, role: 'member', active: person.account_active } : person)
      : members.map(({ id, name, active }) => ({ id, name, active }));
    assert.ok(admin, '普通成员请求了管理接口 ' + key);
    if (path.startsWith('/teams') || path.startsWith('/users')) assert.equal(current, owner);
    if (key === 'GET /teams') return managed.map(item => ({ ...item, current: item.id === team.id }));
    if (key === 'POST /teams') {
      assert.deepEqual(input, { slug: 'team-c', name: '新字幕组', profile: 'finesub-0.9.0' });
      managed.push({ ...input, id: 'new-id', active: true, admin_ids: [] });
      return managed.at(-1);
    }
    if (key === 'PATCH /teams/team-a') {
      assert.deepEqual(input, { name: '海岸校对组', profile, active: true });
      return Object.assign(managed[0], input);
    }
    if (key === 'PATCH /teams/team-b') {
      const other = managed[1];
      assert.deepEqual(Object.keys(input).sort(), ['active', 'name', 'profile']);
      if (input.name !== other.name) assert.equal(input.active, other.active);
      else assert.equal(input.profile, other.profile);
      return Object.assign(other, input);
    }
    if (key === 'PUT /teams/team-b/admins') {
      assert.deepEqual(input, { user_ids: ['other-team-admin', 'late-grant', 'manager'] });
      managed[1].admin_ids = input.user_ids;
      return { team_id: second.id, ...input };
    }
    if (key === 'POST /users') {
      assert.deepEqual(input, { username: 'writer', name: '新编校', password, role: 'member' });
      members.push(member('writer', '新编校'));
      return members.at(-1);
    }
    if (key === 'PATCH /users/reader') {
      assert.equal(ordinary.role, 'admin');
      assert.deepEqual(input, { active: !ordinary.account_active, role: 'member' });
      ordinary.active = ordinary.account_active = input.active;
      return { ...ordinary, role: 'member' };
    }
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
    assert.fail('未声明接口 ' + key);
  }
  return {
    api, calls,
    addGrant() { managed[1].admin_ids.push('late-grant'); },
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
  async function checkAccountLogin(login) {
    await button('账号登录', login).waitFor();
    assert.deepEqual(await login.getByRole('group', { name: '登录方式' }).getByRole('button').allTextContents(),
      ['账号登录', '注册账号']);
    assert.equal(await field('访问口令', login).count(), 0);
    assert.doesNotMatch(await login.innerText(), /口令|升级为个人账号/);
  }
  async function signIn(username, secret = password, hasTeam = true) {
    await click('登录');
    const login = dialog('登录');
    await checkAccountLogin(login);
    await field('账号', login).fill(username);
    if (secret !== password) {
      await field('密码', login).fill('wrong');
      await click('登录', login);
      await login.getByRole('alert').filter({ hasText: '账号或密码错误' }).waitFor();
      assert.equal(await field('密码', login).inputValue(), '');
    }
    await field('密码', login).fill(secret);
    await click('登录', login);
    await button(hasTeam ? '切换团队' : '加入团队').waitFor();
  }
  const identity = page.locator('.user-identity');
  async function updateNickname(previous, nickname) {
    await identity.getByText(previous, { exact: true }).waitFor();
    await identity.click();
    const name = field('昵称');
    assert.equal(await name.inputValue(), previous);
    await absent('升级为个人账号', '管理设置');
    assert.doesNotMatch(await page.locator('body').innerText(), /旧口令|邀请码|访问口令/);
    await name.fill(nickname);
    await click('保存昵称');
    await identity.getByText(nickname, { exact: true }).waitFor();
    await page.getByText('昵称已保存', { exact: true }).waitFor();
    mock.restart();
    await page.reload({ waitUntil: 'networkidle' });
    await identity.getByText(nickname, { exact: true }).waitFor();
    await identity.click();
    assert.equal(await name.inputValue(), nickname);
  }
  async function checkRole(label, username) {
    assert.equal(await identity.locator('small').textContent(), label);
    assert.equal(await page.locator('.role-chip').textContent(), label);
    if (username) {
      await identity.click();
      await page.locator('.settings-form .inline-person .muted')
        .filter({ hasText: username + ' · ' + label }).waitFor();
    }
  }
  async function changeMember(action, confirm, expected) {
    const person = row('reader');
    await click(action, person);
    await click(confirm, dialog(action));
    await button(expected, person).waitFor();
  }
  async function manageGroups() {
    await click('团队隔离');
    const primary = row('default'), other = row('mountain');
    await button('停用', other).waitFor();
    assert.equal(await button('停用', primary).count(), 0);
    await absent('修改旧口令', '关闭旧口令');
    assert.doesNotMatch(await page.locator('body').innerText(), /旧口令|邀请码|访问口令/);
    await click('新建团队');
    const create = dialog('新建隔离团队');
    await field('团队标识', create).fill('team-c');
    await field('团队名称', create).fill('新字幕组');
    assert.equal(await create.locator('input[type=password]').count(), 0);
    await click('创建团队', create);
    await row('team-c').getByText('新字幕组').waitFor();
    await layout('team-management');

    await click('停用', other);
    await click('取消', dialog('停用团队'));
    assert.ok(!mock.calls.includes('PATCH /teams/team-b'));
    await click('停用', other);
    await click('确认停用', dialog('停用团队'));
    await button('启用', other).waitFor();
    await click('我的团队');
    assert.equal(await dialog('我的团队').getByText(second.name).count(), 0);
    await click('取消', dialog('我的团队'));
    await click('编辑', other);
    const edit = dialog('编辑团队');
    await field('团队名称', edit).fill('山间校对组');
    await edit.locator('select').selectOption('finesub-0.9.0');
    await click('保存修改', edit);
    await other.getByText('山间校对组').waitFor();
    await other.getByText('FineSub 0.9.0').waitFor();
    await click('启用', other);
    await click('确认启用', dialog('启用团队'));
    await button('停用', other).waitFor();
    await click('我的团队');
    await dialog('我的团队').getByText('山间校对组').waitFor();
    await click('取消', dialog('我的团队'));

    const grants = dialog('分配管理员');
    await click('分配管理员', other);
    assert.equal(await grants.getByRole('checkbox').count(), 1);
    await grants.getByRole('checkbox', { name: /manager/ }).check();
    mock.addGrant();
    await click('保存授权', grants);
    await grants.getByRole('alert').filter({ hasText: '名单已变化' }).waitFor();
    assert.ok(!mock.calls.includes('PUT /teams/team-b/admins'));
    await click('取消', grants);
    await click('分配管理员', other);
    await grants.getByRole('checkbox', { name: /manager/ }).check();
    await layout('team-admins');
    await click('保存授权', grants);
    await grants.waitFor({ state: 'detached' });
    await click('刷新团队列表');
    await click('分配管理员', other);
    assert.ok(await grants.getByRole('checkbox', { name: /manager/ }).isChecked());
    await click('取消', grants);
    await click('编辑', primary);
    await field('团队名称', edit).fill('海岸校对组');
    await click('保存修改', edit);
    await primary.getByText('海岸校对组').waitFor();
    await button('切换团队').getByText('海岸校对组').waitFor();
    await click('知识库设置');
    assert.equal(await field('知识库名称').inputValue(), '海岸校对组');
    await click('团队隔离');
    await primary.getByText('海岸校对组').waitFor();
    await page.locator('.toast').waitFor({ state: 'hidden' });
    await layout('team-overview');
  }
  async function noPlaintext() {
    const leaked = await page.evaluate(() => [
      document.documentElement.outerHTML, JSON.stringify(localStorage), JSON.stringify(sessionStorage),
      ...Array.from(document.querySelectorAll('input, textarea'), item => item.value),
    ].some(text => /demo-limited-1070|demo-forever-2090/.test(text)));
    assert.equal(leaked, false, '关闭创建弹窗后仍显示或缓存了团队口令明文');
  }
  async function createInvite(unlimited) {
    await click('创建团队口令');
    const create = dialog('创建团队口令');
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
    await click('生成团队口令', create);
    const created = dialog('团队口令已创建');
    const code = field('团队口令', created);
    const expected = unlimited ? 'demo-forever-2090' : 'demo-limited-1070';
    assert.equal(await code.inputValue(), expected);
    assert.ok(!await code.isEditable());
    await click('复制团队口令', created);
    await created.getByText('已复制团队口令', { exact: true }).waitFor();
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
    await checkAccountLogin(login);
    await click('注册账号', login);
    const invite = field('团队口令', login);
    const registrations = () => mock.calls.filter(key => key === 'POST /auth/register').length;
    assert.deepEqual(await login.locator('input').evaluateAll(inputs => inputs.map(input =>
      [input.labels[0].textContent.trim(), input.required])), [['账号', true], ['密码', true], ['团队口令', true]]);
    assert.equal(await field('昵称', login).count(), 0);
    await field('账号', login).fill(registeredName);
    await field('密码', login).fill(password);
    assert.equal(await invite.inputValue(), '');
    await layout('registration');
    await click('注册', login);
    await login.getByRole('alert').filter({ hasText: '请输入团队口令' }).waitFor();
    await invite.fill('   ');
    await invite.press('Enter');
    await login.getByRole('alert').filter({ hasText: '请输入团队口令' }).waitFor();
    assert.equal(registrations(), 0, '缺失或空白团队口令不能发送注册请求');
    await invite.fill('expired');
    await click('注册', login);
    await login.getByRole('alert').filter({ hasText: '团队口令无效或已失效' }).waitFor();
    assert.equal(registrations(), 1);
    assert.equal(await field('密码', login).inputValue(), '');
    assert.equal(await identity.count(), 0);
    await field('密码', login).fill(password);
    await invite.fill('  join-default  ');
    await click('注册', login);
    await page.getByTitle(first.name, { exact: true }).waitFor();
    assert.equal(registrations(), 2);
    assert.ok(!mock.calls.includes('POST /auth/join'), '注册成功应直接加入第一个团队');
    assert.equal(await identity.locator('strong').textContent(), registeredName);
    await checkRole('普通成员', 'reader');
    await updateNickname(registeredName, '更改昵称');
    await layout('nickname');
    await click('切换团队');
    const mine = dialog('我的团队');
    await mine.getByText(first.name, { exact: true }).waitFor();
    assert.equal(await field('团队口令', mine).getAttribute('placeholder'), '输入团队口令');
    await field('团队口令', mine).fill('join-' + second.slug);
    await click('加入团队', mine);
    await mine.waitFor({ state: 'hidden' });
    await page.getByTitle(second.name, { exact: true }).waitFor();
    assert.equal(await identity.locator('strong').textContent(), '更改昵称');
    // The JS bridge may finish a request after the Vue page has moved on.
    await click('团队知识库');
    await button('山间词条').waitFor();
    await field('搜索词条').fill('mountain');
    const staleRequest = page.waitForRequest('**/api/entries?*q=mountain*');
    await click('查询');
    const pending = await staleRequest;
    await click('切换团队');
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
    await absent('管理设置', '成员管理', '团队口令管理', '管理员登录');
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

    await signIn('reader');
    await identity.getByText('更改昵称', { exact: true }).waitFor();
    await identity.click();
    assert.equal(await field('昵称').inputValue(), '更改昵称');
    await field('当前密码').fill(password);
    await field('新密码').fill('changed-example');
    await click('修改密码并重新登录');
    await signIn('reader', 'changed-example');
    await identity.getByText('更改昵称', { exact: true }).waitFor();
    await absent('管理员登录', '管理设置');
    await click('退出账号');

    // Existing accounts may have lost their last team before signing in.
    await signIn('returning', password, false);
    assert.equal(await identity.locator('small').textContent(), '个人账号');
    await absent('团队知识库', '管理设置', '管理员登录');
    await updateNickname('原有昵称', '回归成员');
    await absent('团队知识库', '管理设置', '管理员登录');
    await click('加入团队');
    await mine.getByText('还没有加入团队', { exact: true }).waitFor();
    await field('团队口令', mine).fill('expired');
    await click('加入团队', mine);
    await mine.getByRole('alert').filter({ hasText: '团队口令无效或已失效' }).waitFor();
    await mine.getByText('还没有加入团队', { exact: true }).waitFor();
    await field('团队口令', mine).fill('join-' + first.slug);
    await click('加入团队', mine);
    await mine.waitFor({ state: 'hidden' });
    await page.getByTitle(first.name, { exact: true }).waitFor();
    await checkRole('普通成员');
    assert.equal(await identity.locator('strong').textContent(), '回归成员');
    assert.equal(registrations(), 2, '已有账号重新加入团队不能触发注册');
    await click('退出账号');

    await signIn('manager');
    await button('管理设置').waitFor();
    await checkRole('团队管理员', 'manager');
    mock.restart();
    await page.reload({ waitUntil: 'networkidle' });
    await button('管理员登录').waitFor();
    await checkRole('普通成员');
    await absent('管理设置');
    await click('管理员登录');
    const elevate = dialog('管理员登录');
    assert.equal(await field('管理员账号', elevate).inputValue(), 'manager');
    assert.ok(!await field('管理员账号', elevate).isEditable());
    await field('密码', elevate).fill(password);
    await click('登录', elevate);
    await button('管理设置').waitFor();
    await checkRole('团队管理员');
    await click('管理设置');
    await click('成员管理');
    await button('停用成员', row('reader')).waitFor();
    const searchMember = field('搜索成员');
    assert.equal(await searchMember.getAttribute('placeholder'), '搜索昵称或账号');
    for (const query of ['更改昵称', 'reader']) {
      await searchMember.fill(query);
      await row('reader').getByText('更改昵称', { exact: true }).waitFor();
      assert.equal(await page.locator('tbody tr').count(), 1);
    }
    await searchMember.clear();
    await absent('创建管理员账号', '创建成员账号', '全局停用账号', '设为管理员', '取消管理员', '团队隔离');
    await layout('members');
    await changeMember('停用成员', '确认停用', '恢复成员');
    await changeMember('恢复成员', '确认恢复', '停用成员');
    await click('团队口令管理');
    await absent('关闭旧口令');
    await createInvite(false);
    await createInvite(true);
    assert.deepEqual(await page.evaluate(() => window.copies), ['demo-limited-1070', 'demo-forever-2090']);
    mock.useInvite();
    await click('刷新团队口令');
    const limited = row('1070');
    await limited.getByText('1 / 5', { exact: true }).waitFor();
    await row('2090').getByText('永久有效').waitFor();
    await noPlaintext();
    await click('查看使用者', limited);
    await dialog('团队口令使用者').getByText('更改昵称', { exact: true }).waitFor();
    await click('完成', dialog('团队口令使用者'));
    await click('撤销', limited);
    await click('确认撤销', dialog('撤销团队口令'));
    await limited.getByText('已撤销', { exact: true }).waitFor();
    assert.equal(await button('撤销', limited).count(), 0);
    await layout('invites');
    await click('退出管理员登录');
    await button('管理员登录').waitFor();
    await checkRole('普通成员');
    await absent('管理设置', '成员管理', '团队口令管理');
    await click('退出账号');

    await signIn('owner');
    await checkRole('超级管理员', 'owner');
    assert.equal(await identity.locator('strong').textContent(), '管理员');
    await click('管理设置');
    await click('成员管理');
    await button('创建管理员账号').waitFor();
    await button('设为管理员', row('reader')).waitFor();
    await row('owner').getByText('超级管理员', { exact: true }).waitFor();
    await row('manager').getByText('团队管理员', { exact: true }).waitFor();
    await row('reader').getByText('普通成员', { exact: true }).waitFor();
    await layout('owner-members');
    await changeMember('设为管理员', '确认任命', '取消管理员');
    await row('reader').getByText('团队管理员', { exact: true }).waitFor();
    await changeMember('全局停用账号', '确认全局停用', '全局恢复账号');
    await row('reader').getByText('账号已全局停用').waitFor();
    await changeMember('全局恢复账号', '确认全局恢复', '全局停用账号');
    await changeMember('取消管理员', '确认免职', '设为管理员');
    await row('reader').getByText('普通成员', { exact: true }).waitFor();
    await click('创建成员账号');
    const add = dialog('创建成员账号');
    await field('账号', add).fill('writer');
    await field('昵称', add).fill('新编校');
    await field('初始密码', add).fill(password);
    await click('创建账号', add);
    await row('writer').getByText('普通成员', { exact: true }).waitFor();
    await click('团队口令管理');
    await limited.getByText('已撤销', { exact: true }).waitFor();
    await noPlaintext();
    await absent('关闭旧口令', '修改旧口令');
    assert.doesNotMatch(await page.locator('body').innerText(), /旧口令|邀请码|访问口令/);
    await manageGroups();
    assert.deepEqual(mock.calls.filter(key => /\/auth\/(enter|upgrade)\b|\/legacy-access\b|\/passphrase\b/.test(key)), []);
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
    console.log(viewport.width + '×' + viewport.height + ' 本机、账号、团队、成员权限和团队口令检查通过');
  }
  console.log(evidence);
} finally {
  await browser.close();
}
