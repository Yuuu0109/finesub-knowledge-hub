import { test } from "node:test";
import assert from "node:assert/strict";
import { mkdtemp, mkdir, readFile, readdir, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { isInstallerArtifact, stageDesktopRelease } from "./package_desktop.mjs";

test("identifies Windows and Linux installer artifacts", () => {
  assert.equal(isInstallerArtifact("finesub-review-setup-0.4.1-amd64.exe"), true);
  assert.equal(isInstallerArtifact("install.ps1"), true);
  assert.equal(isInstallerArtifact("install.sh"), true);
  assert.equal(isInstallerArtifact("FineSub Review.exe"), false);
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

    await writeFile(join(source, "FineSub Review.exe"), "portable-exe-bytes");
    await writeFile(join(source, archiveName), "tar-gz-bytes");
    await writeFile(join(source, deltaName), "delta-bytes");
    await writeFile(join(source, "update-windows-amd64.json"), '{"version":"' + version + '"}');
    await writeFile(join(source, setupName), "installer-bytes");
    await writeFile(join(source, "install.ps1"), "installer-script");
    // Stale file in previous output folder should be cleaned up.
    await writeFile(join(out, setupName), "stale-installer");

    const result = await stageDesktopRelease({ source, out });
    const files = (await readdir(out)).sort();

    assert.deepEqual(files, [
      "FineSub Review.exe",
      "SHA256SUMS",
      deltaName,
      archiveName,
      "update-windows-amd64.json",
    ].sort());
    assert.deepEqual(result.excluded.sort(), [setupName, "install.ps1"].sort());

    const sums = await readFile(join(out, "SHA256SUMS"), "utf8");
    assert.doesNotMatch(sums, /setup-|install\.ps1/);
    assert.match(sums, /FineSub Review\.exe/);
    assert.match(sums, new RegExp(archiveName.replace(/\./g, "\\.")));
  } finally {
    await rm(work, { recursive: true, force: true });
  }
});
