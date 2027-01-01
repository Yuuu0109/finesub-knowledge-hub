import assert from 'node:assert/strict';
import { join } from 'node:path';

// Run inside verify_desktop_ui's offline session. No native folders are opened.
export async function verifyStorageUI(page, evidence) {
  const home = page.locator('.library-home');
  const dialog = name => page.getByRole('dialog', { name, exact: true });
  const button = (scope, name) => scope.getByRole('button', { name, exact: true });
  const slotRow = (scope, label) => scope.locator('.slot-row').filter({ hasText: label });
  const panel = dialog('管理本地知识库');
  const row = label => panel.locator('.copy-row').filter({ hasText: label });
  const selected = name => panel.getByRole('checkbox', { name: '选择 ' + name, exact: true });
  const removed = () => page.evaluate(() => window.copyProbe.calls);
  const item = name => ({ name, revision: name + '-1' });
  const viewport = page.viewportSize();
  const requests = await page.evaluate(() => window.requests.length);
  await page.evaluate(async () => {
    const original = window.mygo.call;
    const status = await original('shell.NonokaStatus');
    const probe = window.copyProbe = { original, calls: [], switches: [], renames: [], scans: 0 };
    const copy = (name, label, size, options = {}) => ({
      name, label, kind: 'team', releaseName: '', updatedAt: '2026-12-29T00:00:00Z',
      reason: '', revision: name + '-1', active: false, previous: false, modified: false,
      canDelete: true, canClean: false, incomplete: false, bytes: size * 1048576, files: 8,
      liveBytes: size * 524288, baseBytes: size * 524288, ...options,
    });
    let slots = [
      copy('team-default', '美香字幕组', 6, { active: true, canDelete: false, reason: '使用中', releaseName: 'v2.0' }),
      copy('personal', '个人知识库', 1, { kind: 'personal', canDelete: false, reason: '个人知识库备份', liveBytes: 1048576, baseBytes: 0 }),
      copy('team-old', '旧版团队库', 4, { previous: true, canClean: true }),
      copy('team-extra', '旧版术语库', 2, { canClean: true }),
      copy('team-edited', '本机修订版', 8, { modified: true, reason: '含本地改动', releaseName: '知识库 · 2026-12-29 02:30' }),
      copy('local-import', '本机导入库', 3, { kind: 'local' }),
      copy('merged-local', '合并结果', 12, { kind: 'merged' }),
    ];
    const currentStatus = () => {
      const active = slots.find(slot => slot.active);
      return { ...status, slots, active: active.name, activeLabel: active.label,
        previous: slots.find(slot => slot.previous)?.name || '' };
    };
    window.mygo.call = async (method, ...args) => {
      if (method === 'shell.NonokaStatus' && !window.scenario.failNonoka) return currentStatus();
      if (method === 'shell.SwitchNonokaSlot') {
        const [name] = args;
        probe.switches.push(name);
        slots = slots.map(slot => ({ ...slot, previous: slot.active, active: slot.name === name }));
        return { active: name, status: currentStatus(), savedPreviousEdits: true };
      }
      if (method === 'shell.RenameNonokaCopy') {
        const [name, currentLabel, label] = args;
        probe.renames.push(args);
        if (!slots.some(slot => slot.name === name && slot.label === currentLabel)) throw new Error('知识库已变化');
        if (probe.rejectRename) {
          probe.rejectRename = false;
          throw new Error('未能保存知识库名称');
        }
        slots = slots.map(slot => slot.name === name ? { ...slot, label } : slot);
        return;
      }
      if (method === 'shell.NonokaStorage') {
        probe.scans++;
        if (probe.empty) return { slotsDir: status.slotsDir, slots: [], totalBytes: 0 };
        if (probe.incomplete) return { slotsDir: status.slotsDir, slots: [
          copy('team-unreadable', '无法读取', 0, { incomplete: true, canDelete: false, reason: '知识库位置异常' }),
        ], totalBytes: 0 };
        return { slotsDir: status.slotsDir, slots, totalBytes: slots.reduce((sum, slot) => sum + slot.bytes, 0) };
      }
      if (method === 'shell.RemoveNonokaCopies') {
        const [input] = args;
        probe.calls.push(JSON.parse(JSON.stringify(input)));
        if (probe.stale) {
          probe.stale = false;
          slots = slots.map(slot => slot.modified ? { ...slot, revision: slot.name + '-2' } : slot);
          throw new Error('知识库已变化，请刷新列表');
        }
        const targets = slots.filter(slot => input.items.some(item => item.name === slot.name));
        slots = slots.filter(slot => !targets.includes(slot));
        return { removed: targets.length, freedBytes: targets.reduce((sum, slot) => sum + slot.bytes, 0), warning: '' };
      }
      return original(method, ...args);
    };
  });
  try {
    await page.evaluate(() => { window.scenario.failNonoka = true; });
    await button(home, '刷新本地知识库').click();
    await home.getByRole('alert').filter({ hasText: '知识库状态读取失败' }).waitFor();
    assert.equal(await home.getByText('暂无已保存的知识库').count(), 0);
    assert.ok(await button(home, '管理本地知识库').isVisible());
    await button(home, '管理本地知识库').click();
    await row('个人知识库').waitFor();
    await button(panel, '关闭弹窗').click();
    await page.evaluate(() => { window.scenario.failNonoka = false; });
    await button(home, '刷新本地知识库').click();
    const previous = slotRow(home, '旧版团队库');
    await previous.waitFor();
    assert.equal(await button(home, '切回上一个').count(), 0);
    await button(previous, '切换').click();
    await previous.getByText('使用中').waitFor();
    await home.getByText('已切换至 旧版团队库（原改动已自动保存）').waitFor();

    await button(slotRow(home, '美香字幕组'), '切换').click();
    await slotRow(home, '美香字幕组').getByText('使用中').waitFor();
    assert.deepEqual(await page.evaluate(() => window.copyProbe.switches), ['team-old', 'team-default']);

    await button(home, '管理本地知识库').click();
    await row('个人知识库').waitFor();
    assert.equal(await panel.getByText('上一个', { exact: true }).count(), 0);
    assert.doesNotMatch(await panel.innerText(), /personal|team-default|team-old|local-import|merged-local/);
    const total = panel.locator('.storage-total strong');
    assert.equal(await total.innerText(), '36 MB');
    await panel.getByText('7 个知识库', { exact: true }).waitFor();
    assert.equal(await row('本机修订版').locator('.copy-size').innerText(), '8 MB');
    const savedTimes = await panel.locator('.copy-meta').allInnerTexts();
    assert.equal(savedTimes.length, 7);
    for (const text of savedTimes) assert.match(text, /^保存时间：\d+\/\d+ \d+:\d+$/);
    assert.doesNotMatch(await panel.locator('.copy-list').innerText(), /个文件|原始版|本地版|知识库 · 2026|v2\.0/);
    for (const label of ['美香字幕组', '个人知识库']) {
      assert.equal(await button(row(label), '删除').count(), 0);
      assert.ok(await selected(label).isDisabled());
    }
    const sort = panel.getByLabel('知识库排序');
    await sort.selectOption('size');
    assert.deepEqual(await panel.locator('.copy-size').allTextContents(),
      ['12 MB', '8 MB', '6 MB', '4 MB', '3 MB', '2 MB', '1 MB']);
    await sort.selectOption('default');
    const location = panel.getByText('存放位置', { exact: true });
    await location.click();
    assert.match(await panel.locator('.location code').innerText(), /nonoka-slots$/);
    await location.click();
    const all = panel.getByRole('checkbox', { name: '选择全部可删除的知识库' });
    await all.check();
    assert.equal(await panel.locator('.copy-row input:checked').count(), 5);
    await all.uncheck();
    await panel.screenshot({ path: join(evidence, 'copies.png') });
    await page.setViewportSize({ width: 900, height: 640 });
    assert.ok(await panel.locator('.modal-body').evaluate(el => el.scrollWidth <= el.clientWidth + 1));
    await panel.screenshot({ path: join(evidence, 'copies-900.png') });
    await page.setViewportSize(viewport);

    const quick = button(panel, '一键清理');
    const clean = dialog('确认清理知识库');
    await quick.click();
    await clean.getByText(/旧版团队库/).waitFor();
    const summary = await clean.innerText();
    assert.match(summary, /旧版术语库/);
    assert.match(summary, /团队库 · .*8 个文件/);
    assert.doesNotMatch(summary, /team-old|team-extra/);
    assert.match(summary, /将从本机永久删除 2 个知识库，预计释放 6 MB/);
    assert.match(summary, /不影响 Nonoka X 当前知识库和云端数据/);
    assert.match(summary, /无法切回上一个/);
    assert.doesNotMatch(summary, /本机修订版|本机导入库|合并结果/);
    await clean.screenshot({ path: join(evidence, 'copies-clean.png') });
    await button(clean, '取消').click();
    await quick.click();
    await clean.waitFor();
    await page.mouse.click(5, 5);
    await clean.waitFor({ state: 'detached' });
    assert.deepEqual(await removed(), []);
    await quick.click();
    await button(clean, '确认清理').click();
    await row('旧版团队库').waitFor({ state: 'detached' });
    assert.deepEqual(await removed(), [{ items: [item('team-old'), item('team-extra')], quick: true }]);
    assert.equal(await total.innerText(), '30 MB');
    assert.match(await panel.getByRole('status').innerText(), /已删除 2 个知识库，释放 6 MB/);
    assert.ok(await quick.isDisabled());

    const rename = dialog('重命名知识库');
    const field = rename.getByRole('textbox', { name: '本机显示名称' });
    const save = button(rename, '保存');
    const renameActive = button(panel, '重命名 美香字幕组');
    await renameActive.click();
    assert.equal(await field.inputValue(), '美香字幕组');
    await field.fill('取消这次修改');
    const box = await field.boundingBox();
    const middleY = box.y + box.height / 2;
    await page.mouse.move(box.x + box.width / 2, middleY);
    await page.mouse.down();
    await page.mouse.move(5, middleY, { steps: 12 });
    await page.mouse.up();
    assert.ok(await rename.isVisible(), '拖选文字时在弹窗外松手不应关闭弹窗');
    const selection = () => field.evaluate(el => el.value.slice(el.selectionStart, el.selectionEnd));
    assert.equal(await selection(), '取消这次修改');
    await page.mouse.click(5, middleY);
    assert.ok(await rename.isVisible(), '选中文字后误点遮罩不应关闭弹窗');
    assert.ok(await field.evaluate(el => el.matches(':focus')));
    assert.equal(await selection(), '取消这次修改');
    await button(rename, '取消').click();
    await renameActive.click();
    assert.equal(await field.inputValue(), '美香字幕组');
    await field.fill('   ');
    await field.press('Enter');
    assert.ok(await rename.isVisible());
    assert.deepEqual(await page.evaluate(() => window.copyProbe.renames), []);
    await field.fill('工作字幕库');
    await rename.screenshot({ path: join(evidence, 'copies-rename.png') });
    await field.press('Enter');
    await row('工作字幕库').getByText('使用中').waitFor();
    await button(panel, '关闭弹窗').click();
    await home.getByRole('heading', { name: '工作字幕库' }).waitFor();
    assert.equal(await home.getByText('旧版团队库', { exact: true }).count(), 0);

    await slotRow(home, '工作字幕库').getByText('使用中').waitFor();
    await button(home, '管理本地知识库').click();
    await button(panel, '重命名 个人知识库').click();
    assert.equal(await field.inputValue(), '个人知识库');
    await field.fill('我的备份');
    await page.evaluate(() => { window.copyProbe.rejectRename = true; });
    await save.click();
    await rename.getByRole('alert').filter({ hasText: '未能保存知识库名称' }).waitFor();
    assert.equal(await field.inputValue(), '我的备份');
    await save.click();
    await row('我的备份').waitFor();
    assert.ok(await selected('我的备份').isDisabled());
    assert.deepEqual(await page.evaluate(() => window.copyProbe.renames), [
      ['team-default', '美香字幕组', '工作字幕库'],
      ['personal', '个人知识库', '我的备份'],
      ['personal', '个人知识库', '我的备份'],
    ]);
    const confirm = dialog('确认删除知识库');
    await button(panel, '重命名 合并结果').click();
    await field.fill('本机导入库');
    await save.click();
    await row('本机导入库（2）').waitFor();
    await sort.selectOption('size');
    assert.match(await row('本机导入库（2）').innerText(), /12 MB/);
    await button(panel, '重命名 本机导入库（2）').click();
    assert.equal(await field.inputValue(), '本机导入库');
    await button(rename, '取消').click();
    await button(row('本机导入库（2）'), '删除').click();
    assert.match(await confirm.innerText(), /本机导入库（2）/);
    assert.doesNotMatch(await confirm.innerText(), /本机导入库（1）|merged-local/);
    await button(confirm, '取消').click();
    await selected('本机导入库（1）').check();
    await selected('本机导入库（2）').check();
    await button(panel, '删除所选').click();
    assert.match(await confirm.innerText(), /预计释放 15 MB/);
    assert.match(await confirm.innerText(), /请先确认已备份/);
    await button(confirm, '确认删除').click();
    await row('本机导入库（2）').waitFor({ state: 'detached' });
    assert.deepEqual((await removed())[1], { items: [item('local-import'), item('merged-local')], quick: false });
    assert.equal(await total.innerText(), '15 MB');

    const removeEdited = button(row('本机修订版'), '删除');
    await page.evaluate(() => { window.copyProbe.stale = true; });
    await removeEdited.click();
    await confirm.getByText(/本机修订版/).waitFor();
    await button(confirm, '确认删除').click();
    await panel.getByText(/知识库已变化/).waitFor();
    assert.ok(await row('本机修订版').isVisible());
    const scans = await page.evaluate(() => window.copyProbe.scans);
    await button(panel, '刷新知识库列表').click();
    await page.waitForFunction(count => window.copyProbe.scans > count, scans);
    await removeEdited.click();
    await button(confirm, '确认删除').click();
    await row('本机修订版').waitFor({ state: 'detached' });
    assert.deepEqual((await removed()).slice(2), [
      { items: [item('team-edited')], quick: false },
      { items: [{ name: 'team-edited', revision: 'team-edited-2' }], quick: false },
    ]);
    assert.equal(await total.innerText(), '7 MB');
    await page.evaluate(() => { window.copyProbe.incomplete = true; });
    await button(panel, '刷新知识库列表').click();
    await row('无法读取').getByText('未知').waitFor();
    assert.ok(await all.isDisabled() && await quick.isDisabled());
    await page.evaluate(() => { window.copyProbe.empty = true; });
    await button(panel, '刷新知识库列表').click();
    await panel.getByText('暂无本地知识库').waitFor();
    assert.equal(await total.innerText(), '0 B');
    await button(panel, '关闭弹窗').click();
    await slotRow(home, '我的备份').waitFor();
    assert.equal(await home.getByText('本机修订版', { exact: true }).count(), 0);
    assert.equal(await page.evaluate(() => window.requests.length), requests);
  } finally {
    await page.setViewportSize(viewport);
    await page.evaluate(() => {
      window.mygo.call = window.copyProbe.original;
      delete window.copyProbe;
    });
  }
  await button(home, '刷新本地知识库').click();
  await slotRow(home, '美香字幕组').getByText('v1.0').waitFor();
  return '我的知识库支持逐项切换、自动保存提示、知识库改名与回显、占用统计、保护项、清理和删除，当前库状态读取失败时仍可管理本地知识库';
}
