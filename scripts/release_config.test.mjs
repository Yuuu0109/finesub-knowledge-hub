import { test } from 'node:test';
import assert from 'node:assert/strict';
import { releaseMetadata } from './release_config.mjs';
const config = { version: '0.4.1', updates: { tagPrefix: 'desktop-v' } };
const pkg = { version: '0.4.1' };
const source = 'const ( version = "0.4.1" )';
const notes = '# Changes\n\n## 0.4.1 — 2026-11-06\n\n- Updated\n\n## 0.4.0 — older\n\n- Old';
test('release metadata selects only the matching release notes', () => {
  assert.deepEqual(releaseMetadata(config, pkg, source, notes, 'desktop-v0.4.1'),
    { version: '0.4.1', tag: 'desktop-v0.4.1', notes: '- Updated' });
});
test('reject mismatched executable, package and tag versions', () => {
  assert.throws(() => releaseMetadata(config, { version: '0.4.0' }, source, notes));
  assert.throws(() => releaseMetadata(config, pkg, 'version = "0.4.0"', notes));
  assert.throws(() => releaseMetadata(config, pkg, source, notes, 'desktop-v0.4.2'));
});
test('reject missing and empty release notes', () => {
  assert.throws(() => releaseMetadata(config, pkg, source, '# Nothing'));
  assert.throws(() => releaseMetadata(config, pkg, source, '## 0.4.1 — date\n\n## 0.4.0 — date\n- old'));
});

test('Knowledge Hub keeps the Review update channel and migrates before using the Windows profile', async () => {
  const { readFile } = await import('node:fs/promises');
  const read = name => readFile(new URL('../desktop/' + name, import.meta.url), 'utf8');
  const current = JSON.parse(await read('mygo.json'));
  assert.equal(current.name, 'FineSub Knowledge Hub');
  assert.equal(current.identifier, 'com.finesub.review');
  assert.equal(current.slug, 'finesub-review');
  assert.equal(current.updates.github, 'Yuuu0109/finesub-knowledge-hub');
  assert.equal(current.updates.publicKey, '1lrzm1qHE6saKJscB2Yu/tfDLzs2qU9KGXTMshqvoGw=');
  assert.equal(current.updates.tagPrefix, 'desktop-v');
  assert.equal(current.updates.deltas, 0);
  const main = await read('main.go');
  assert.match(main, /appName\s*=\s*"FineSub Knowledge Hub"/);
  assert.match(main, /prepareDesktopProfile\(\)[\s\S]*mygo\.App\.SetName\(profileName\)/);
  assert.match(await read('profile_windows.go'), /profileName\s*=\s*appName/);
});
