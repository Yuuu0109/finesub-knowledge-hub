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
 */
import { copyFile, mkdir, readFile, readdir, rm, writeFile } from "node:fs/promises";
import { createHash } from "node:crypto";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";

export function isInstallerArtifact(name) {
  return /(?:^|-)setup-[^/\\]*\.exe$/i.test(name) || /^install\.(?:ps1|sh)$/i.test(name);
}

export async function stageDesktopRelease({
  root = resolve(import.meta.dirname, ".."),
  source,
  out,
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
  const outDir = out ? resolve(out) : join(root, "output", `desktop-${version}`);

  let entries;
  try {
    entries = await readdir(sourceDir);
  } catch {
    throw new Error(`No build at ${sourceDir}; run \`mygo build\` in desktop/ first`);
  }

  const required = [
    "FineSub Review.exe",
    `finesub-review-${version}-windows-amd64.tar.gz`,
    "update-windows-amd64.json",
  ];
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
    if (isInstallerArtifact(name)) {
      excluded.push(name);
      continue;
    }
    selected.push(name);
  }

  await rm(outDir, { recursive: true, force: true });
  await mkdir(outDir, { recursive: true });

  const sums = [];
  for (const name of selected) {
    const target = join(outDir, name);
    await copyFile(join(sourceDir, name), target);
    const digest = createHash("sha256").update(await readFile(target)).digest("hex");
    sums.push(`${digest}  ${name}`);
  }

  await writeFile(join(outDir, "SHA256SUMS"), sums.join("\n") + "\n", "utf8");
  const checksumDigest = createHash("sha256")
    .update(await readFile(join(outDir, "SHA256SUMS")))
    .digest("hex");

  return {
    version,
    outDir,
    staged: [...selected, "SHA256SUMS"],
    excluded,
    sums: [...sums, `${checksumDigest}  SHA256SUMS`],
  };
}

if (process.argv[1] && import.meta.url === pathToFileURL(resolve(process.argv[1])).href) {
  const result = await stageDesktopRelease();
  console.log(`Prepared portable-only MyGo desktop release ${result.version}: ${result.outDir}`);
  if (result.excluded.length) {
    console.log(`  excluded installers: ${result.excluded.join(", ")}`);
  }
  for (const line of result.sums) console.log(`  ${line}`);
}
