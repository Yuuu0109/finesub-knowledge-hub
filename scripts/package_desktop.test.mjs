import { test } from "node:test";
import assert from "node:assert/strict";
import fs, { cp, mkdtemp, mkdir, readFile, readdir, rename, rm, stat, symlink, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { isInstallerArtifact, pruneDesktopPackages, stageDesktopRelease, verifyPortableExecutable } from "./package_desktop.mjs";

test("identifies Windows and Linux installer artifacts", () => {
  assert.equal(isInstallerArtifact("finesub-review-setup-0.4.1-amd64.exe"), true);
  assert.equal(isInstallerArtifact("install.ps1"), true);
  assert.equal(isInstallerArtifact("install.sh"), true);
  assert.equal(isInstallerArtifact("FineSub Knowledge Hub.exe"), false);
  assert.equal(isInstallerArtifact("finesub-review-0.4.1-windows-amd64.tar.gz"), false);
  assert.equal(isInstallerArtifact("update-windows-amd64.json"), false);
});

test("stageDesktopRelease keeps only portable executable, updater assets, and clean SHA256SUMS", async () => {
  const work = await mkdtemp(join(tmpdir(), "finesub-stage-test-"));
  try {
    const source = join(work, "build");
    const out = join(work, "out");
    await mkdir(source, { recursive: true });
    await mkdir(out, { recursive: true });

    const { version } = JSON.parse(await readFile(join(import.meta.dirname, "../desktop/mygo.json"), "utf8"));
    const archiveName = `finesub-review-${version}-windows-amd64.tar.gz`;
    const setupName = `finesub-review-setup-${version}-amd64.exe`;
    const deltaName = `finesub-review-0.4.0-to-${version}-windows-amd64.patch`;
    const mygoDelta = deltaName.replace(".patch", ".delta");

    await writeFile(join(source, "FineSub Knowledge Hub.exe"), "portable-exe-bytes");
    const launchers = ["FineSub Review.exe", "FineSub.Review.exe", "FineSub.Knowledge.Hub.exe"];
    for (const name of launchers) await writeFile(join(source, name), "launch-proxy");
    await writeFile(join(source, archiveName), "tar-gz-bytes");
    await writeFile(join(source, "finesub-review-0.1.0-windows-amd64.tar.gz"), "stale");
    await writeFile(join(source, deltaName), "delta-bytes");
    await writeFile(join(source, "update-windows-amd64.json"), JSON.stringify({
      version, deltas: [{ from: "0.4.0", url: "https://example.org/" + mygoDelta, size: 5 }],
    }));
    await writeFile(join(source, setupName), "installer-bytes");
    await writeFile(join(source, "install.ps1"), "installer-script");
    // Stale file in previous output folder should be cleaned up.
    await writeFile(join(out, setupName), "stale-installer");

    await assert.rejects(stageDesktopRelease({ source, out }), /Missing update delta/);
    assert.deepEqual(await readdir(out), [setupName]);
    await writeFile(join(source, mygoDelta), "delta");
    const result = await stageDesktopRelease({ source, out });
    const files = (await readdir(out)).sort();

    assert.deepEqual(files, [
      "FineSub Knowledge Hub.exe",
      "SHA256SUMS",
      deltaName,
      mygoDelta,
      archiveName,
      "update-windows-amd64.json",
    ].sort());
    assert.deepEqual(result.excluded.sort(), [...launchers, setupName, "install.ps1", "finesub-review-0.1.0-windows-amd64.tar.gz"].sort());

    const sums = await readFile(join(out, "SHA256SUMS"), "utf8");
    assert.doesNotMatch(sums, /setup-|install\.ps1/);
    assert.match(sums, /FineSub Knowledge Hub\.exe/);
    assert.match(sums, new RegExp(archiveName.replace(/\./g, "\\.")));
  } finally {
    await rm(work, { recursive: true, force: true });
  }
});

async function fixture(t, version = "0.10.0") {
  const root = await mkdtemp(join(tmpdir(), "finesub-preview-test-"));
  t.after(() => rm(root, { recursive: true, force: true, maxRetries: 4 }));
  const source = join(root, "build");
  for (const dir of [source, join(root, "desktop")]) await mkdir(dir);
  await writeFile(join(root, "desktop/mygo.json"), JSON.stringify({ version }));
  await writeFile(join(root, "CHANGELOG.md"), "## " + version + " — test\nrelease notes\n");
  return { root, source, version, output: join(root, "output") };
}

function previewBytes(version, marker) {
  const data = Buffer.alloc(1024 * 1024);
  data.write("MZ");
  data.writeUInt32LE(128, 60);
  data.write("PE\0\0", 128);
  data.writeUInt16LE(0x8664, 132);
  data.writeUInt16LE(0x20b, 152);
  data.writeUInt16LE(2, 128 + 24 + 68);
  data.write("main.(*nativeApp).view-" + marker, 256);
  data.write("ProductVersion\0" + version + "\0", 512, "utf16le");
  return data;
}

test("portable build needs a native window and no stale embedded application", () => {
  const exe = previewBytes("0.5.0", "native");
  verifyPortableExecutable(exe);
  exe.writeUInt16LE(3, 128 + 24 + 68);
  assert.throws(() => verifyPortableExecutable(exe), /Windows GUI/);
  exe.writeUInt16LE(2, 128 + 24 + 68);
  exe.write("assets/index-", 768);
  assert.throws(() => verifyPortableExecutable(exe), /Vite/);
  exe.fill(0, 256, 300);
  assert.throws(() => verifyPortableExecutable(exe), /native window/);
});

test("preview updates in place and removes only verified prior previews after success", async t => {
  const { root, source, version, output } = await fixture(t);
  const input = join(source, "FineSub Knowledge Hub.exe");
  const stage = () => stageDesktopRelease({ root, source, preview: true });
  const old = previewBytes(version, "old"), fresh = previewBytes(version, "new");
  await writeFile(input, old);
  await writeFile(join(source, "install.ps1"), "installer");
  const { outDir } = await stage();
  const portable = join(outDir, "windows-amd64", "FineSub Knowledge Hub.exe");
  const backup = join(output, "desktop-preview-backup-12345678");
  const fixed = join(output, "desktop-preview-fixed");
  const llm = join(output, "desktop-llm-preview");
  await cp(outDir, backup, { recursive: true });
  await cp(outDir, fixed, { recursive: true });
  await cp(outDir, llm, { recursive: true });
  await writeFile(join(output, "finesub-review-server-update.tar.gz"), "server");
  await writeFile(input, previewBytes("0.9.0", "wrong-version"));
  await assert.rejects(stage, /version differs/);
  await writeFile(input, "broken");
  await assert.rejects(stage, /only .* bytes/);
  assert.deepEqual(await readFile(portable), old);
  assert.ok((await stat(backup)).isDirectory());
  assert.deepEqual(await readFile(join(llm, "windows-amd64", "FineSub Knowledge Hub.exe")), old);
  await writeFile(input, fresh);
  assert.deepEqual((await stage()).removed.sort(), ["desktop-llm-preview", "desktop-preview-backup-12345678", "desktop-preview-fixed"]);
  assert.deepEqual(await readFile(portable), fresh);
  assert.deepEqual((await readdir(output)).sort(), ["desktop-preview", "finesub-review-server-update.tar.gz"]);
  assert.deepEqual(await readdir(join(outDir, "windows-amd64")), ["FineSub Knowledge Hub.exe"]);
  const before = await stat(portable);
  await cp(outDir, llm, { recursive: true });
  await writeFile(join(llm, "个人文件.txt"), "keep");
  assert.deepEqual((await stage()).removed, []);
  assert.equal(await readFile(join(llm, "个人文件.txt"), "utf8"), "keep");
  assert.equal((await stat(portable)).ino, before.ino);
  await writeFile(join(outDir, "个人文件.txt"), "keep");
  await assert.rejects(stage, /Unrecognized/);
  assert.equal(await readFile(join(outDir, "个人文件.txt"), "utf8"), "keep");
});

test("a locked preview folder stays in place and failed EXE replacement restores its checksums", async t => {
  const { root, source, version, output } = await fixture(t);
  const input = join(source, "FineSub Knowledge Hub.exe");
  const stage = () => stageDesktopRelease({ root, source, preview: true });
  const old = previewBytes(version, "old"), fresh = previewBytes(version, "new");
  await writeFile(input, old);
  const { outDir } = await stage();
  const portable = join(outDir, "windows-amd64", "FineSub Knowledge Hub.exe");
  const checksum = join(outDir, "SHA256SUMS");
  const original = await readFile(checksum);
  await writeFile(input, fresh);
  let busy = true;
  t.mock.method(fs, "rename", async (from, to) => {
    assert.notEqual(from, outDir, "do not rename a folder open in Explorer");
    if (busy && to === portable) throw Object.assign(Error("EXE locked"), { code: "EPERM" });
    return rename(from, to);
  });
  await assert.rejects(stage, /EXE locked/);
  assert.deepEqual(await readFile(portable), old);
  assert.deepEqual(await readFile(checksum), original);
  assert.deepEqual(await readdir(output), ["desktop-preview"]);
  busy = false;
  await stage();
  assert.deepEqual(await readFile(portable), fresh);
  assert.notDeepEqual(await readFile(checksum), original);
  assert.deepEqual(await readdir(output), ["desktop-preview"]);
});

test("release cleanup protects newer, foreign, modified and linked directories", async t => {
  const { output, source } = await fixture(t);
  async function release(version) {
    const f = await fixture(t, version);
    const out = join(output, "desktop-" + version);
    await writeFile(join(source, "FineSub Knowledge Hub.exe"), version);
    await writeFile(join(source, "finesub-review-" + version + "-windows-amd64.tar.gz"), "package");
    await writeFile(join(source, "update-windows-amd64.json"), JSON.stringify({ version }));
    await stageDesktopRelease({ root: f.root, source, out });
    return out;
  }
  const old = await release("0.9.0");
  await release("0.11.0");
  const modified = await release("0.8.0");
  const extra = await release("0.7.0");
  await writeFile(join(modified, "FineSub Knowledge Hub.exe"), "changed");
  await writeFile(join(extra, "notes.md"), "personal");
  const external = join(source, "external");
  await rename(await release("0.6.0"), external);
  const link = join(output, "desktop-0.6.0");
  try {
    await symlink(external, link, process.platform === "win32" ? "junction" : "dir");
  } catch (error) {
    if (error.code !== "EPERM") throw error;
    t.diagnostic("No link creation permission; using a foreign directory instead");
    await mkdir(link);
  }
  await assert.rejects(pruneDesktopPackages(output, "0.10.0", false), /ENOENT/);
  assert.ok((await stat(old)).isDirectory());
  await release("0.10.0");
  assert.deepEqual(await pruneDesktopPackages(output, "0.10.0", false), ["desktop-0.9.0"]);
  assert.deepEqual((await readdir(output)).sort(), [
    "desktop-0.10.0", "desktop-0.11.0", "desktop-0.6.0", "desktop-0.7.0", "desktop-0.8.0",
  ]);
  assert.equal(await readFile(join(modified, "FineSub Knowledge Hub.exe"), "utf8"), "changed");
  assert.equal(await readFile(join(external, "FineSub Knowledge Hub.exe"), "utf8"), "0.6.0");
});
