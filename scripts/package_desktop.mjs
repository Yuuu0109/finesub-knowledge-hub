/**
 * Stage a MyGo desktop build for portable-only release.
 *
 * `mygo build` writes both the portable executable / updater archive and the
 * Windows NSIS installer (`*-setup-*.exe`, `install.ps1`) into
 * `desktop/build/windows-amd64/`. This script:
 *   - checks that `desktop/mygo.json` and `frontend/package.json` agree on version;
 *   - confirms `CHANGELOG.md` has a section for the version;
 *   - stages only the portable executable and in-app updater assets into a clean
 *     `output/desktop-<version>/` folder, excluding installers and install scripts;
 *   - regenerates `output/desktop-<version>/SHA256SUMS` for the staged artifacts.
 *
 * Run `mygo build` first (with MYGO_UPDATER_PRIVATE_KEY set to sign).
 * Local preview: node scripts/package_desktop.mjs --preview [windows-amd64 folder]
 */
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import fs, { copyFile, lstat, mkdir, mkdtemp, open, readFile, readdir, rm, rmdir, unlink, writeFile } from "node:fs/promises";
import { createHash } from "node:crypto";
import { dirname, join, resolve } from "node:path";
import { pathToFileURL } from "node:url";

const exeName = "FineSub Knowledge Hub.exe";
const sumsName = "SHA256SUMS";

export function verifyPortableExecutable(exe) {
  assert.ok(exe.length >= 1024 * 1024, `${exeName} is only ${exe.length} bytes`);
  assert.equal(exe.subarray(0, 2).toString(), "MZ", `${exeName} is not a Windows executable`);
  const pe = exe.readUInt32LE(60);
  assert.ok(pe <= exe.length - 26, `${exeName} has a PE header outside the file`);
  assert.equal(exe.subarray(pe, pe + 4).toString(), "PE\0\0");
  assert.equal(exe.readUInt16LE(pe + 4), 0x8664, `${exeName} is not Windows x64`);
  assert.equal(exe.readUInt16LE(pe + 24), 0x20b, `${exeName} is not PE32+`);

  // The shell embeds its pages: it serves them itself through a mygo:// handler so
  // it can attach the CSP, and a portable copy must carry them inside the binary.
  //
  // The markers must be strings only the frontend brings. "FineSub" is NOT one of
  // them: it appears in main.go's appName const and in the window title, so it is
  // present even in a build with no pages at all — a check on it would never fail,
  // which is worse than no check. These two were verified against a build whose
  // ui/ held only .gitkeep:
  //   assets/  the directory Vite emits its output into
  //   index-   Vite's content-hashed entry name, e.g. assets/index-B8OPzfxW.js
  const frontendMarkers = ["assets/", "index-"];
  const missing = frontendMarkers.filter((marker) => !exe.includes(Buffer.from(marker, "utf8")));
  assert.equal(
    missing.length,
    0,
    `${exeName} does not embed the frontend (missing ${missing.join(", ")}); run node scripts/embed_frontend.mjs before go build`,
  );
}

export function isInstallerArtifact(name) {
  return /(?:^|-)setup-[^/\\]*\.exe$/i.test(name) || /^install\.(?:ps1|sh)$/i.test(name);
}

const digest = bytes => createHash("sha256").update(bytes).digest("hex");
const archiveName = version => "finesub-review-" + version + "-windows-amd64.tar.gz";
const updateName = "update-windows-amd64.json";
const isDelta = (name, version) =>
  /^finesub-review-\d+\.\d+\.\d+[\w.-]*-to-/.test(name) &&
  [".delta", ".patch"].some(ext => name.endsWith("-to-" + version + "-windows-amd64" + ext));

// Only manage folders made by this packager. Never follow a junction, trust
// a checksum as a path, or delete extra files the user put in an output.
async function packageFiles(dir, version, preview) {
  if (!(await lstat(dir)).isDirectory()) return null;
  const top = await readdir(dir, { withFileTypes: true });
  if (!top.some(e => e.isFile() && e.name === sumsName)) return null;
  if (preview && (top.length !== 2 || !top.some(e => e.isDirectory() && e.name === "windows-amd64"))) return null;
  const folder = preview ? join(dir, "windows-amd64") : dir;
  const files = preview ? await readdir(folder, { withFileTypes: true }) : top.filter(e => e.name !== sumsName);
  const required = preview ? [exeName] : [exeName, archiveName(version), updateName];
  if (!required.every(name => files.some(e => e.name === name))) return null;
  if (!files.every(e => e.isFile() && (required.includes(e.name) || (!preview && isDelta(e.name, version))))) return null;
  const lines = (await readFile(join(dir, sumsName), "utf8")).trim().split(/\r?\n/);
  if (lines.length !== files.length) return null;
  for (const file of files) {
    const sum = digest(await readFile(join(folder, file.name)));
    if (!lines.includes(sum + "  " + file.name)) return null;
  }
  return files.map(e => join(folder, e.name));
}

// Preview and signed releases have different contents. Retain the latest
// output of each kind and ignore newer versions when rebuilding an older tag.
export async function pruneDesktopPackages(output, version, preview) {
  if (!(await lstat(output)).isDirectory()) throw Error("Invalid desktop output directory");
  if (!/^\d+\.\d+\.\d+(?:-[A-Za-z0-9.-]+)?$/.test(version)) throw Error("Invalid release version");
  const current = join(output, preview ? "desktop-preview" : "desktop-" + version);
  if (!await packageFiles(current, version, preview)) throw Error("Current desktop package checksum mismatch");
  const removed = [];
  for (const entry of await readdir(output, { withFileTypes: true })) {
    if (!entry.isDirectory()) continue;
    const oldVersion = /^desktop-(\d+\.\d+\.\d+)$/.exec(entry.name)?.[1];
    if (preview) {
      if (entry.name !== "desktop-llm-preview" && !/^desktop-preview-(?:fixed|backup-[a-f0-9]{8,64})$/.test(entry.name)) continue;
    } else if (!oldVersion || oldVersion.localeCompare(version.split("-")[0], "en", { numeric: true }) >= 0) {
      continue;
    }
    const dir = join(output, entry.name);
    const files = await packageFiles(dir, oldVersion, preview);
    if (!files) continue;
    // Delete the executable first: Windows refuses if that version is open.
    const exe = join(dir, preview ? "windows-amd64" : "", exeName);
    await unlink(exe);
    for (const file of files) if (file !== exe) await unlink(file);
    if (preview) await rmdir(join(dir, "windows-amd64"));
    await unlink(join(dir, sumsName));
    await rmdir(dir);
    removed.push(entry.name);
  }
  return removed;
}

export async function stageDesktopRelease({
  root = resolve(import.meta.dirname, ".."),
  source,
  out,
  preview = false,
} = {}) {
  const config = JSON.parse(await readFile(join(root, "desktop/mygo.json"), "utf8"));
  const version = config.version;
  if (!/^\d+\.\d+\.\d+(?:-[A-Za-z0-9.-]+)?$/.test(version)) {
    throw new Error("Invalid release version");
  }

  const pkg = JSON.parse(await readFile(join(root, "frontend/package.json"), "utf8"));
  if (pkg.version !== version) {
    throw new Error(`frontend/package.json is ${pkg.version} but desktop/mygo.json is ${version}`);
  }

  // mygo build reads the release notes from this section, so a missing one means
  // a release with empty notes.
  const changelog = await readFile(join(root, "CHANGELOG.md"), "utf8");
  const escaped = version.replace(/\./g, "\\.");
  if (!new RegExp(`^## (?:桌面版 )?${escaped} —`, "m").test(changelog)) {
    throw new Error(`CHANGELOG.md has no section for ${version}`);
  }

  const sourceDir = source ? resolve(source) : join(root, "desktop", "build", "windows-amd64");
  const outDir = out ? resolve(out) : join(root, "output", preview ? "desktop-preview" : "desktop-" + version);

  let entries;
  try {
    entries = await readdir(sourceDir);
  } catch {
    throw new Error(`No build at ${sourceDir}; run \`mygo build\` in desktop/ first`);
  }

  const required = preview ? [exeName] : [exeName, archiveName(version), updateName];
  for (const name of required) {
    if (!entries.includes(name)) {
      if (name === "update-windows-amd64.json") {
        throw new Error("The build has no update manifest; it was not signed (set MYGO_UPDATER_PRIVATE_KEY)");
      }
      throw new Error(`Missing required portable release artifact: ${name}`);
    }
  }

  const excluded = [];
  const selected = [];
  for (const name of entries.sort()) {
    if (name === "SHA256SUMS") continue;
    if (!required.includes(name) && (preview || !isDelta(name, version))) {
      excluded.push(name);
      continue;
    }
    selected.push(name);
  }

  const output = dirname(outDir);
  await mkdir(output, { recursive: true });
  if (!(await lstat(output)).isDirectory()) throw Error("Invalid desktop output directory");
  const work = await mkdtemp(join(output, ".desktop-stage-"));
  const next = join(work, "next"), previous = join(work, "previous");
  const folder = preview ? join(next, "windows-amd64") : next;
  const sums = [];
  let keepPrevious = false;
  try {
    await mkdir(folder, { recursive: true });
    for (const name of selected) {
      const src = join(sourceDir, name);
      if (!(await lstat(src)).isFile()) throw Error("Invalid build artifact: " + name);
      const sum = digest(await readFile(src));
      await copyFile(src, join(folder, name));
      sums.push(sum + "  " + name);
    }
    await writeFile(join(next, sumsName), sums.join("\n") + "\n", "utf8");
    if (!await packageFiles(next, version, preview)) throw Error("Staged package checksum mismatch");
    if (preview) {
      const exe = await readFile(join(folder, exeName));
      verifyPortableExecutable(exe);
      assert.ok(exe.includes(Buffer.from("ProductVersion\0" + version + "\0", "utf16le")),
        "Preview executable version differs from desktop/mygo.json");
    } else {
      const manifest = JSON.parse(await readFile(join(folder, updateName), "utf8"));
      assert.equal(manifest.version, version, "Update manifest version mismatch");
      for (const delta of manifest.deltas || []) {
        const file = decodeURIComponent(new URL(delta.url).pathname.split("/").pop());
        assert.ok(isDelta(file, version) && selected.includes(file), "Missing update delta: " + file);
        assert.equal((await lstat(join(folder, file))).size, delta.size, "Wrong size for " + file);
      }
      if (!out) {
        execFileSync(process.execPath, [join(import.meta.dirname, "verify_desktop.mjs"), next, "--portable-only"],
          { windowsHide: true });
      }
    }

    const existing = await lstat(outDir).catch(error => {
      if (error.code !== "ENOENT") throw error;
    });
    let installDirectory = true;
    if (existing) {
      if (!existing.isDirectory()) throw Error("Invalid desktop package directory");
      const files = await packageFiles(outDir, version, preview);
      if (!files) {
        const entries = await readdir(outDir, { withFileTypes: true });
        if (!entries.every(e => out && e.isFile() && isInstallerArtifact(e.name)))
          throw Error("Unrecognized or modified desktop package: " + outDir);
      } else {
        const previousSums = await readFile(join(outDir, sumsName), "utf8");
        installDirectory = previousSums.trim().replaceAll("\r\n", "\n") !== sums.join("\n");
      }
      if (installDirectory) {
        if (files && process.platform === "win32") {
          // A running executable cannot be opened for writing on Windows.
          const handle = await open(join(outDir, preview ? "windows-amd64" : "", exeName), "r+")
            .catch(error => { throw Error("请先关闭旧版 FineSub Knowledge Hub，原包已保留", { cause: error }); });
          await handle.close();
        }
        if (files && preview) {
          // Explorer can hold a directory open even when the EXE is closed.
          // Replace the two verified preview files without moving either folder.
          // Install the EXE last so a failed rename leaves the old program intact.
          const manifest = join(outDir, sumsName);
          await copyFile(manifest, previous);
          await fs.rename(join(next, sumsName), manifest);
          keepPrevious = true;
          try {
            await fs.rename(join(folder, exeName), files[0]);
          } catch (error) {
            await fs.rename(previous, manifest);
            keepPrevious = false;
            throw error;
          }
          installDirectory = false;
        } else {
          await fs.rename(outDir, previous);
          keepPrevious = true;
        }
      }
    }
    if (installDirectory) {
      try {
        await fs.rename(next, outDir);
      } catch (error) {
        if (keepPrevious) await fs.rename(previous, outDir);
        keepPrevious = false;
        throw error;
      }
    }
    keepPrevious = false;
  } finally {
    if (!keepPrevious) await rm(work, { recursive: true, force: true, maxRetries: 4 });
  }
  const removed = out ? [] : await pruneDesktopPackages(output, version, preview);
  const checksumDigest = digest(await readFile(join(outDir, sumsName)));

  return {
    version,
    outDir,
    staged: [...selected, "SHA256SUMS"],
    excluded,
    removed,
    sums: [...sums, `${checksumDigest}  SHA256SUMS`],
  };
}

if (process.argv[1] && import.meta.url === pathToFileURL(resolve(process.argv[1])).href) {
  const args = process.argv.slice(2);
  if (args.length && (args[0] !== "--preview" || args.length > 2)) {
    throw Error("Usage: node scripts/package_desktop.mjs [--preview [windows-amd64 folder]]");
  }
  const result = await stageDesktopRelease({ preview: args[0] === "--preview", source: args[1] });
  for (const name of result.removed) console.log("Removed old desktop package: " + name);
  console.log(`Prepared portable-only MyGo desktop release ${result.version}: ${result.outDir}`);
  if (result.excluded.length) {
    console.log(`  excluded: ${result.excluded.join(", ")}`);
  }
  for (const line of result.sums) console.log(`  ${line}`);
}
