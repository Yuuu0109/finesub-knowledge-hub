import assert from 'node:assert/strict';
import { join } from 'node:path';
import { controlStyle } from './ui_assertions.mjs';

// A separate context keeps reloads, drafts and library selection independent
// of the existing checks in verify_desktop_ui.mjs.
function installEditorBridge({ version, original, alternate }) {
  const labels = { a: '活动资料库', b: '翻译资料库' };
  const initial = [
    { id: 'person', category: 'streamer', name: '晴海', intro: '夜场主持', content: original },
    { id: 'term', category: 'common', name: '潮汐', intro: '节目中的海岸意象',
      content: '# 潮汐\n\n## 释义\n\n海面的周期涨落。\n\n## 使用记录\n\n' +
        Array.from({ length: 90 }, (_, i) => '第 ' + (i + 1) + ' 场的沿海镜头。').join('\n') + '\n\n## 备注\n\n见节目片尾。' },
    { id: 'style', category: 'style', name: '标点规范', intro: '中日标点转换', content: '# 标点规范\n\n## 句尾\n\n省略句号。' },
  ].map(entry => ({ ...entry, version: 'v1' }));
  // Same ID and version in both libraries. Only the library key separates drafts.
  const probe = window.editorProbe = JSON.parse(sessionStorage.getItem('fixture') || 'null') || {
    active: 'a', slots: ['a', 'b'], hasLiveDb: true, saves: [], switches: [], lists: 0, unexpected: [],
    a: initial, b: [{ ...initial[0], content: alternate }],
  };
  const persist = () => sessionStorage.setItem('fixture', JSON.stringify(probe));
  const status = () => ({
    nonokaDir: 'C:\\Test\\knowledge', slotsDir: 'C:\\Test\\nonoka-slots', dirExists: true, hasLiveDb: probe.hasLiveDb,
    active: probe.active, activeLabel: labels[probe.active] || '', previous: '', hasUnsavedEdits: false, glossaryFiles: 0,
    slots: probe.slots.map(name => ({
      name, label: labels[name], kind: name === 'a' ? 'local' : 'team', releaseName: name === 'a' ? '' : '团队发布版 12 月',
      active: name === probe.active, subjects: probe[name].length, updatedAt: '2026-12-31T00:00:00Z',
    })),
  });
  window.mygo = {
    locale: 'zh-CN', dir: 'ltr', preferences: {}, on: () => () => {}, once: () => () => {},
    window: { isMaximized: async () => false },
    async call(method, ...args) {
      if (method === 'shell.Version') return version;
      if (method === 'shell.RestoreReviewSession' || method === 'shell.CheckUpdateStartup') return null;
      if (method === 'shell.NonokaStatus') return status();
      if (method === 'shell.SwitchNonokaSlot') {
        probe.switches.push(args[0]);
        persist();
        throw new Error('编辑器不应切换 Nonoka X 使用的知识库');
      }
      const slotName = method === 'shell.SaveLocalEntry' ? args[0].slotName : args[0];
      const entries = probe[slotName];
      const libraryKey = 'library-' + slotName;
      if (method === probe.failRead) {
        probe.failRead = null;
        throw new Error('无法读取所选知识库');
      }
      if (method === 'shell.ListLocalEntries') {
        probe.lists++;
        persist();
        return { libraryKey, label: labels[slotName] || '当前知识库',
          entries: entries.map(({ id, name, category, intro }) => ({ id, name, category, intro })) };
      }
      if (method === 'shell.ReadLocalEntry') {
        const [, key, id] = args;
        if (key !== libraryKey) throw new Error('知识库已切换');
        return { ...entries.find(entry => entry.id === id) };
      }
      if (method === 'shell.SaveLocalEntry') {
        const [input] = args;
        probe.saves.push({ ...input });
        const entry = entries.find(item => item.id === input.id);
        if (input.libraryKey !== libraryKey || !entry) throw new Error('知识库或词条已切换');
        if (probe.failSave) {
          probe.failSave = false;
          persist();
          throw new Error('本机知识库正在使用中');
        }
        if (input.version !== entry.version) {
          persist();
          return { state: 'conflict', entry: { ...entry } };
        }
        const name = input.content.split('\n')[0].slice(2);
        if (!input.confirmed && name !== entry.name) {
          persist();
          return { state: 'confirm', entry: { ...entry }, changes: ['名称改为' + name, '删除章节「出场记录」'] };
        }
        Object.assign(entry, { name, content: input.content, version: 'v' + (probe.saves.length + 1) });
        persist();
        return { state: 'saved', entry: { ...entry } };
      }
      probe.unexpected.push(method);
      persist();
      throw new Error('Unexpected editor call: ' + method);
    },
  };
}

const typography = ['fontFamily', 'fontSize', 'fontWeight', 'lineHeight', 'letterSpacing'];
export async function workspaceFonts(page) {
  const selectors = [
    '.filters input', '.queue-tabs [aria-pressed=true]', '.entries [aria-current=true]',
    '.index-footer', '.panel-heading h1', '.tabs .active', '.markdown h1', '.markdown p', '.document-footer',
  ];
  const fonts = {};
  for (const selector of selectors)
    fonts[selector] = await controlStyle(page.locator('.knowledge-workspace ' + selector).first(), typography);
  return fonts;
}
export const rawFont = page => controlStyle(page.locator('.editor-panel .editor-body'), typography);

export async function verifyEditorUI(host, evidence) {
  let fonts, originalFont;
  const origin = new URL(host.url()).origin;
  const context = await host.context().browser().newContext({ viewport: { width: 1200, height: 900 } });
  const page = await context.newPage();
  const errors = [];
  const original = '# 晴海\n\n<!-- 引擎提示\n## 隐藏标题\n-->\n\n## 常用称呼\n\n晴海老师。\n\n## 出场记录\n\n第一场在演播室主持。';
  const alternate = '# 晴海\n\n## 常用称呼\n\n备用库的独立正文。';
  const alternateDraft = alternate + '\n\n翻译库草稿。';
  const alternateSave = { slotName: 'b', libraryKey: 'library-b', id: 'person', version: 'v1', content: alternateDraft, confirmed: false };
  const draft = original.replace('第一场在演播室主持。', '第二场在户外主持。');
  const button = name => page.getByRole('button', { name, exact: true });
  const nav = page.getByRole('navigation', { name: '主导航' });
  const currentNav = nav.locator('[aria-current="page"].active');
  const title = page.locator('.topbar-title');
  const library = title.getByLabel('切换编辑的知识库', { exact: true });
  const search = page.getByLabel('搜索词条', { exact: true });
  const body = page.getByLabel('词条正文', { exact: true });
  const chapters = page.getByLabel('跳转章节');
  const dialog = page.getByRole('dialog');
  const screenshot = name => page.screenshot({ path: join(evidence, 'editor-' + name + '.png'), animations: 'disabled' });
  const saves = () => page.evaluate(() => window.editorProbe.saves);
  const waitForDraft = (text, exists = true, writer = page) => writer.waitForFunction(([text, exists]) =>
    Object.values(localStorage).some(value => value.includes(text)) === exists, [text, exists], { polling: 100 });
  async function openEditor() {
    assert.equal(await currentNav.innerText(), '我的知识库');
    await nav.getByRole('button', { name: '编辑知识库' }).click();
    await page.waitForURL('**/#/local/edit');
    await body.waitFor();
    assert.equal(await currentNav.innerText(), '编辑知识库');
    assert.equal(await title.locator('strong').innerText(), '编辑知识库');
  }
  // Both windows read the same entry while it is clean. Writing a draft in
  // the second window must not let the first one's navigation erase it.
  async function checkSharedDraft() {
    await button('标点规范').click();
    const originalStyle = await body.inputValue();
    for (const leave of ['切换词条', '返回首页']) {
      const other = await context.newPage();
      other.on('pageerror', error => errors.push(error.message));
      await other.goto(page.url());
      const otherBody = other.getByLabel('词条正文');
      assert.equal(await otherBody.inputValue(), originalStyle);
      const note = leave + '前，另一窗口保留的草稿。';
      const shared = originalStyle + '\n\n' + note;
      await otherBody.fill(shared);
      await waitForDraft(note, true, other);
      await page.bringToFront();
      assert.equal(await body.inputValue(), originalStyle);
      if (leave === '返回首页') {
        await nav.getByRole('button', { name: '我的知识库' }).click();
        await page.waitForURL('**/#/local');
        await page.getByRole('heading', { name: '活动资料库' }).waitFor();
        await openEditor();
      } else {
        await button('晴海').click();
      }
      await button('标点规范').click();
      assert.equal(await body.inputValue(), shared);
      await page.getByText('已恢复草稿').waitFor();
      if (leave === '返回首页') await screenshot('shared-draft');
      assert.deepEqual(await other.evaluate(() => window.editorProbe.unexpected), []);
      assert.deepEqual(await other.evaluate(() => window.editorProbe.saves), []);
      assert.deepEqual(await other.evaluate(() => window.editorProbe.switches), []);
      await other.close();
      await body.fill(originalStyle);
      await waitForDraft(note, false);
    }
    await button('晴海').click();
  }
  async function checkSwitching() {
    const choose = label => library.selectOption({ label });
    const selected = () => library.locator('option:checked').innerText();
    await button('主播').click();
    await search.fill('夜场主持');
    for (const method of ['shell.ListLocalEntries', 'shell.ReadLocalEntry']) {
      await page.evaluate(method => { window.editorProbe.failRead = method; }, method);
      await choose('翻译资料库');
      await page.getByRole('alert').filter({ hasText: '无法读取所选知识库' }).waitFor();
      assert.equal(await selected(), '活动资料库');
      assert.equal(await body.inputValue(), draft);
      assert.equal(await search.inputValue(), '夜场主持');
      assert.equal(await page.evaluate(() => window.editorProbe.failRead), null);
    }
    await screenshot('switch-read-error');

    await choose('翻译资料库');
    assert.equal(await selected(), '翻译资料库');
    assert.equal(await body.inputValue(), alternate);
    assert.equal(await search.inputValue(), '');
    assert.equal(await button('全部').getAttribute('aria-pressed'), 'true');
    assert.equal(await title.locator('strong').innerText(), '编辑知识库');
    await screenshot('switched');
    await body.fill(alternateDraft);
    await choose('活动资料库');
    assert.equal(await body.inputValue(), draft);
    await button('潮汐').click();
    await choose('翻译资料库');
    assert.equal(await body.inputValue(), alternateDraft);
    await page.getByText('已恢复草稿').waitFor();
    assert.deepEqual(await saves(), []);
    await body.press('Control+s');
    await waitForDraft('翻译库草稿', false);
    assert.deepEqual(await saves(), [alternateSave]);
    assert.equal(await page.evaluate(() => window.editorProbe.a[0].content), original);
    assert.equal(await page.evaluate(() => window.editorProbe.b[0].content), alternateDraft);
    await button('刷新词条列表').click();
    assert.equal(await selected(), '翻译资料库');
    assert.equal(await body.inputValue(), alternateDraft);
    await screenshot('saved-copy');
    await choose('活动资料库');
    assert.match(await body.inputValue(), /海面的周期涨落/);
    await choose('翻译资料库');
    assert.equal(await body.inputValue(), alternateDraft);

    // Editing and saving B must leave Nonoka X using A.
    await nav.getByRole('button', { name: '我的知识库' }).click();
    await page.waitForURL('**/#/local');
    await page.getByRole('heading', { name: '活动资料库', exact: true }).waitFor();
    await page.locator('.slot-row').filter({ hasText: '活动资料库' }).getByText('使用中').waitFor();
    await page.locator('.slot-row').filter({ hasText: '翻译资料库' }).getByRole('button', { name: '切换' }).waitFor();
    assert.deepEqual(await page.evaluate(() => window.editorProbe.switches), []);
    await screenshot('unchanged-home');
    await openEditor();
    assert.equal(await selected(), '活动资料库');
    assert.match(await body.inputValue(), /海面的周期涨落/);
    await button('晴海').click();
    assert.equal(await body.inputValue(), draft);
  }
  async function checkUnregisteredLibrary() {
    const local = '# 晴海\n\n尚未登记的本机正文。';
    await page.evaluate(content => {
      const probe = window.editorProbe;
      probe.active = '';
      probe.slots = ['b'];
      probe[''] = [{ ...probe.b[0], content, version: 'v1' }];
      sessionStorage.setItem('fixture', JSON.stringify(probe));
    }, local);
    await page.reload();
    assert.equal(await body.inputValue(), local);
    assert.deepEqual(await library.locator('option').allTextContents(), ['本机知识库', '翻译资料库']);
    const localDraft = local + '\n\n本机修改。';
    await body.fill(localDraft);
    await library.selectOption({ label: '翻译资料库' });
    assert.equal(await body.inputValue(), alternateDraft);
    await library.selectOption({ label: '本机知识库' });
    assert.equal(await body.inputValue(), localDraft);
    await body.press('Control+s');
    await page.getByText('已保存', { exact: true }).waitFor();
    assert.equal((await saves()).at(-1).slotName, '');
    assert.equal(await page.evaluate(() => window.editorProbe[''][0].content), localDraft);
    await screenshot('unregistered');

    // Another window activates a saved library while an unnamed document is
    // open. Refresh must not silently reassign the editor to that library.
    await page.evaluate(() => { window.editorProbe.active = 'b'; });
    await button('刷新词条列表').click();
    await page.getByRole('alert').filter({ hasText: '请重新选择要编辑的知识库' }).waitFor();
    assert.equal(await body.inputValue(), localDraft);
    assert.equal(await library.inputValue(), '');
    await library.selectOption({ label: '翻译资料库' });
    assert.equal(await body.inputValue(), alternateDraft);

    const lists = await page.evaluate(() => {
      const probe = window.editorProbe;
      probe.active = '';
      probe.hasLiveDb = false;
      sessionStorage.setItem('fixture', JSON.stringify(probe));
      return probe.lists;
    });
    await page.reload();
    await page.getByText('请选择要编辑的知识库', { exact: true }).waitFor();
    assert.equal(await page.evaluate(() => window.editorProbe.lists), lists);
    assert.equal(await body.count(), 0);
    await screenshot('no-live-library');
    await library.selectOption({ label: '翻译资料库' });
    assert.equal(await body.inputValue(), alternateDraft);
  }
  context.setDefaultTimeout(8000);
  page.on('pageerror', error => errors.push(error.message));
  try {
    await context.route('**/*', route => {
      const request = route.request();
      if (new URL(request.url()).origin === origin && request.method() === 'GET' &&
        !['xhr', 'fetch'].includes(request.resourceType())) return route.continue();
      errors.push('Unexpected editor request: ' + request.url());
      return route.abort();
    });
    await context.addInitScript(installEditorBridge, {
      version: await host.evaluate(() => window.mygo.call('shell.Version')), original, alternate,
    });
    await page.goto(origin + '/#/local');
    await page.getByRole('heading', { name: '活动资料库' }).waitFor();
    assert.equal(await page.getByRole('main').getByRole('button', { name: '编辑知识库' }).count(), 0);
    await screenshot('home');
    const fields = ['fontFamily', 'fontSize', 'fontWeight', 'lineHeight', 'borderRadius'];
    let selectStyle;
    for (const action of ['提取知识库', '替换知识库']) {
      assert.equal(await button(action).count(), 0);
      await button('更多知识库操作').click();
      await button(action).waitFor();
      if (action === '提取知识库') await screenshot('home-actions');
      await button(action).click();
      if (action === '提取知识库') selectStyle = await controlStyle(dialog.locator('select'), fields);
      await page.getByRole('dialog', { name: action }).getByRole('button', { name: '关闭弹窗' }).click();
      await dialog.waitFor({ state: 'hidden' });
    }
    await openEditor();
    assert.equal(await title.getByRole('button').count(), 0);
    assert.deepEqual(await controlStyle(library, fields), selectStyle);
    assert.deepEqual(await library.locator('option').allTextContents(), ['活动资料库', '翻译资料库']);
    assert.equal(await library.locator('option:checked').innerText(), '活动资料库');
    assert.doesNotMatch(await library.getAttribute('title') || '', /同时切换 Nonoka X/);
    assert.equal(await body.inputValue(), original);
    await library.click();
    await screenshot('library-options');
    await page.keyboard.press('Escape');
    await checkSharedDraft();
    await search.fill('潮汐');
    await button('潮汐').waitFor();
    await button('晴海').waitFor({ state: 'hidden' });
    await search.fill('夜场主持');
    await button('晴海').waitFor();
    await button('潮汐').waitFor({ state: 'hidden' });
    await search.fill('');
    for (const [category, name] of [['通用', '潮汐'], ['翻译风格', '标点规范'], ['主播', '晴海']]) {
      await button(category).click();
      await button(name).waitFor();
      for (const other of ['晴海', '潮汐', '标点规范'].filter(item => item !== name)) {
        assert.equal(await button(other).count(), 0);
      }
    }
    await button('全部').click();
    const divider = page.getByRole('separator', { name: '调整列表宽度' });
    const leftWidth = () => page.getByLabel('知识条目').evaluate(el => el.offsetWidth);
    const initialWidth = await leftWidth();
    const box = await divider.boundingBox();
    const x = box.x + box.width / 2, y = box.y + box.height / 2;
    await page.mouse.move(x, y);
    await page.mouse.down();
    await page.mouse.move(x + 48, y, { steps: 5 });
    await page.mouse.up();
    const draggedWidth = await leftWidth();
    assert.ok(draggedWidth > initialWidth);
    await divider.press('ArrowLeft');
    const resized = await leftWidth();
    assert.ok(resized > initialWidth && resized < draggedWidth);
    await screenshot('resized');

    await button('潮汐').click();
    await chapters.selectOption({ label: '备注' });
    const scrollTop = await body.evaluate(el => el.scrollTop);
    assert.ok(scrollTop > 500);
    await page.waitForFunction(top => Object.values(localStorage).some(value =>
      value.includes('"scrollTop"') && JSON.parse(value).scrollTop === top), scrollTop);
    await page.reload();
    await page.getByRole('heading', { name: '潮汐', exact: true }).waitFor();
    assert.equal(await leftWidth(), resized);
    assert.equal(await body.evaluate(el => el.scrollTop), scrollTop);
    await screenshot('position');
    await button('晴海').click();
    const lists = await page.evaluate(() => window.editorProbe.lists);
    await button('刷新词条列表').click();
    await page.waitForFunction(before => window.editorProbe.lists > before, lists);
    await body.press('Control+f');
    const find = page.getByLabel('查找正文', { exact: true });
    await find.fill('演播室');
    await find.press('Enter');
    assert.equal(await body.evaluate(el => el.value.slice(el.selectionStart, el.selectionEnd)), '演播室');
    await page.keyboard.press('Escape');
    assert.doesNotMatch(await chapters.innerText(), /隐藏标题/);
    await chapters.selectOption({ label: '常用称呼' });
    assert.ok(await body.evaluate(el => el.selectionStart >= el.value.indexOf('## 常用称呼') &&
      el.selectionStart < el.value.indexOf('## 出场记录')));

    await body.fill(draft);
    originalFont = await rawFont(page);
    await button('预览').click();
    fonts = await workspaceFonts(page);
    await page.locator('.markdown').getByText('第二场在户外主持。').waitFor();
    assert.match(await page.locator('.markdown').innerText(), /晴海老师。/);
    assert.doesNotMatch(await page.locator('.markdown').innerText(), /引擎提示|隐藏标题|<!--|-->/);
    await screenshot('preview');
    await button('对比').click();
    assert.match(await page.locator('body').innerText(), /第一场在演播室主持/);
    assert.match(await page.locator('body').innerText(), /第二场在户外主持/);
    await screenshot('compare');
    await button('编辑').click();
    await waitForDraft('第二场在户外主持');
    await button('潮汐').click();
    assert.match(await body.inputValue(), /海面的周期涨落/);
    await button('晴海').click();
    assert.equal(await body.inputValue(), draft);
    await page.reload();
    await page.getByText(/已恢复草稿/).first().waitFor();
    assert.equal(await body.inputValue(), draft);
    await screenshot('restored');
    await checkSwitching();

    const saveRequest = { slotName: 'a', libraryKey: 'library-a', id: 'person', version: 'v1', content: draft, confirmed: false };
    await page.evaluate(() => { window.editorProbe.failSave = true; });
    await body.press('Control+s');
    await page.getByRole('alert').filter({ hasText: '本机知识库正在使用中' }).waitFor();
    assert.deepEqual(await saves(), [alternateSave, saveRequest]);
    assert.equal(await page.evaluate(() => window.editorProbe.a[0].content), original);
    assert.equal(await body.inputValue(), draft);
    await screenshot('save-error');
    await page.reload();
    await page.getByText('已恢复草稿').waitFor();
    assert.equal(await body.inputValue(), draft);
    await body.press('Control+s');
    await waitForDraft('第二场在户外主持', false);
    assert.deepEqual(await saves(), [alternateSave, saveRequest, saveRequest]);
    await page.reload();
    assert.equal(await body.inputValue(), draft);
    assert.equal(await page.getByText(/已恢复草稿/).count(), 0);

    const renamed = '# 晴海老师\n\n## 常用称呼\n\n晴海老师。';
    await body.fill(renamed);
    await button('保存').click();
    const confirm = dialog.filter({ has: button('确认保存') });
    await confirm.getByText(/删除章节/).waitFor();
    assert.match(await confirm.innerText(), /名称改为晴海老师/);
    await screenshot('confirm');
    assert.equal(await page.evaluate(() => window.editorProbe.a[0].content), draft);
    await button('确认保存').click();
    await button('晴海老师').waitFor();
    assert.deepEqual((await saves()).slice(3).map(input => input.confirmed), [false, true]);
    assert.equal(await page.evaluate(() => window.editorProbe.a[0].content), renamed);

    // Race with a second writer after the editor has read its version.
    await page.evaluate(() => {
      const entry = window.editorProbe.a[0];
      entry.version = 'external';
      entry.content += '\n\n另一窗口的修改。';
      sessionStorage.setItem('fixture', JSON.stringify(window.editorProbe));
    });
    const mine = renamed + '\n\n当前窗口的修改。';
    await body.fill(mine);
    await button('保存').click();
    const viewDiff = dialog.getByRole('button', { name: '查看差异' });
    await viewDiff.waitFor();
    await screenshot('conflict');
    await button('保留草稿').click();
    await waitForDraft('当前窗口的修改');
    assert.equal(await body.inputValue(), mine);
    await button('保存').click();
    await viewDiff.click();
    assert.match(await page.locator('body').innerText(), /另一窗口的修改/);
    assert.match(await page.locator('body').innerText(), /当前窗口的修改/);
    assert.equal(await page.evaluate(() => window.editorProbe.a[0].version), 'external');
    await page.setViewportSize({ width: 900, height: 640 });
    await screenshot('conflict-diff');
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth));
    assert.ok(await title.evaluate(el => el.scrollWidth <= el.clientWidth));
    assert.ok(await library.evaluate(el => el.getBoundingClientRect().right <= window.innerWidth));
    await button('重新加载').click();
    await button('取消').click();
    await button('编辑').click();
    assert.equal(await body.inputValue(), mine);
    await button('重新加载').click();
    await button('放弃并重新加载').click();
    await waitForDraft('当前窗口的修改', false);
    await page.reload();
    assert.equal(await body.inputValue(), renamed + '\n\n另一窗口的修改。');
    assert.equal((await saves()).length, 6);
    assert.equal(await page.evaluate(() => window.editorProbe.b[0].content), alternateDraft);
    await checkUnregisteredLibrary();
    assert.deepEqual(await page.evaluate(() => window.editorProbe.switches), []);
    assert.deepEqual(await page.evaluate(() => window.editorProbe.unexpected), []);
    assert.deepEqual(errors, []);
  } catch (error) {
    await screenshot('failure').catch(() => {});
    throw error;
  } finally {
    await context.close();
  }
  return {
    fonts, originalFont,
    check: '本机首页菜单、侧栏导航、独立选择编辑副本与保存、词条搜索、分栏、正文定位、预览对比、位置与多窗口草稿恢复、切库隔离、快捷保存及失败重试、改名删节确认、冲突与放弃草稿',
  };
}
