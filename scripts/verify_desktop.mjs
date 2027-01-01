#!/usr/bin/env node
/**
 * Verify a MyGo desktop build before it can be distributed. No private key needed.
 *
 * Checks, in the order a release would be compromised:
 *   1. the manifest names the version in mygo.json;
 *   2. the archive it points at exists and has the size it claims;
 *   3. the Ed25519 signature of the archive's SHA-256 verifies against the
 *      public key in mygo.json — the key compiled into the app;
 *   4. a tampered archive does not verify;
 *   5. the portable executable is a Windows x64 GUI application with a native MyGo window;
 *   6. SHA256SUMS lists the artifacts, with the right digests.
 *
 * Usage: node scripts/verify_desktop.mjs [folder] [--portable-only] [--allow-previous-version]
 *        (default: desktop/build/windows-amd64)
 */
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { isInstallerArtifact, verifyPortableExecutable } from "./package_desktop.mjs";
import { createHash, createPublicKey, verify } from "node:crypto";
import { readFile, readdir, stat } from "node:fs/promises";
import { join, resolve } from "node:path";

const root = resolve(import.meta.dirname, "..");
const config = JSON.parse(await readFile(join(root, "desktop/mygo.json"), "utf8"));
const args = process.argv.slice(2);
const positional = args.filter((arg) => !arg.startsWith("--"));
const folder = resolve(positional[0] || join(root, "desktop", "build", "windows-amd64"));
const allowPrevious = args.includes("--allow-previous-version");
const portableOnly = args.includes("--portable-only");

const publicKey = config.updates?.publicKey;
assert.ok(publicKey, "mygo.json has no updates.publicKey");

const manifest = JSON.parse(await readFile(join(folder, "update-windows-amd64.json"), "utf8"));
assert.match(manifest.version, /^\d+\.\d+\.\d+(?:-[A-Za-z0-9.-]+)?$/);

// 1. The artifact is the version the source says it is.
if (!allowPrevious) {
  assert.equal(
    manifest.version,
    config.version,
    `Artifact version ${manifest.version} differs from mygo.json ${config.version}`,
  );
}

// 2. The archive must come from this exact release, not merely share a basename.
const legacy = allowPrevious && manifest.version === "0.4.1";
const repo = legacy ? "Yuuu0109/finesub-review-desktop" : config.updates.github;
assert.equal(manifest.url, `https://github.com/${repo}/releases/download/${config.updates.tagPrefix}${manifest.version}/finesub-review-${manifest.version}-windows-amd64.tar.gz`);

// 2. The archive the manifest names.
const archiveName = `finesub-review-${manifest.version}-windows-amd64.tar.gz`;
assert.equal(
  decodeURIComponent(manifest.url.split("/").pop()),
  archiveName,
  `Manifest points at ${manifest.url}, expected ${archiveName}`,
);
const archive = await readFile(join(folder, archiveName));
assert.equal(archive.length, manifest.size, `Archive is ${archive.length} bytes, manifest says ${manifest.size}`);

// 3. The signature over its SHA-256, with the key compiled into the app.
//    Node wants an SPKI structure around the raw 32-byte Ed25519 key.
const raw = Buffer.from(publicKey, "base64");
assert.equal(raw.length, 32, `Public key is ${raw.length} bytes, not a raw Ed25519 key`);
const spkiPrefix = Buffer.from("302a300506032b6570032100", "hex");
const key = createPublicKey({ key: Buffer.concat([spkiPrefix, raw]), format: "der", type: "spki" });
const digest = createHash("sha256").update(archive).digest();
const signature = Buffer.from(manifest.signature, "base64");
assert.equal(signature.length, 64, `Signature is ${signature.length} bytes, not an Ed25519 signature`);
assert.ok(verify(null, digest, key, signature), "The manifest signature does not verify against updates.publicKey");

// 4. A tampered archive must not verify: this is what stops a substituted download.
const tampered = Buffer.from(archive);
tampered[Math.floor(tampered.length / 2)] ^= 0xff;
const tamperedDigest = createHash("sha256").update(tampered).digest();
assert.ok(!verify(null, tamperedDigest, key, signature), "A tampered archive still verified");

// 5. The portable executable itself.
const exeName = legacy ? "FineSub Review.exe" : "FineSub Knowledge Hub.exe";
const exe = await readFile(join(folder, exeName));
verifyPortableExecutable(exe, { legacy });

// MyGo swaps files by name, then relaunches the original path. Check the
// actual signed bytes, including the portable names GitHub gives downloads.
const tar = (flag, ...args) => execFileSync("tar", [flag, archiveName, ...args],
  { cwd: folder, timeout: 30000, maxBuffer: 128 * 1024 * 1024 });
const launchers = legacy ? [] : ["FineSub Review.exe", "FineSub.Review.exe", "FineSub.Knowledge.Hub.exe"];
const names = tar("-tzf").toString().trim().split(/\r?\n/);
assert.deepEqual(names.sort(), [exeName, ...launchers].sort(), "Wrong update archive layout");
assert.ok(tar("-xOzf", exeName).equals(exe), "Archive and portable executable differ");
let launcher;
for (const name of launchers) {
  const bytes = tar("-xOzf", name);
  assert.equal(bytes.subarray(0, 2).toString(), "MZ");
  assert.ok(bytes.includes(Buffer.from(exeName)), `Wrong relaunch target in ${name}`);
  launcher ??= bytes;
  assert.ok(launcher.equals(bytes), `Mismatched launcher ${name}`);
}

// 6. SHA256SUMS covers the artifacts it lists, with the right digests.
let sumsPath = join(folder, "SHA256SUMS");
try {
  if (!(await stat(sumsPath)).isFile()) sumsPath = join(folder, "..", "SHA256SUMS");
} catch {
  sumsPath = join(folder, "..", "SHA256SUMS");
}
const sums = (await readFile(sumsPath, "utf8")).trim().split(/\r?\n/);
const listed = new Map();
for (const line of sums) {
  const match = /^([a-f0-9]{64}) [ *](.+)$/.exec(line);
  assert.ok(match, `Invalid checksum line: ${line}`);
  assert.ok(!listed.has(match[2]), `Duplicate checksum entry: ${match[2]}`);
  listed.set(match[2], match[1]);
}
for (const [name, expected] of listed) {
  const candidates = [join(folder, name), join(folder, "..", name)];
  let found = null;
  for (const candidate of candidates) {
    try {
      if ((await stat(candidate)).isFile()) {
        found = candidate;
        break;
      }
    } catch {
      // try the next location
    }
  }
  assert.ok(found, `SHA256SUMS lists ${name}, which is not in the build`);
  const actual = createHash("sha256").update(await readFile(found)).digest("hex");
  assert.equal(actual, expected, `Checksum mismatch for ${name}`);
}

const artifacts = (await readdir(folder)).sort();
if (portableOnly) {
  const forbiddenFiles = artifacts.filter(isInstallerArtifact);
  assert.deepEqual(
    forbiddenFiles,
    [],
    `Portable-only release must not contain installers: ${forbiddenFiles.join(", ")}`,
  );
  const forbiddenSums = [...listed.keys()].filter(isInstallerArtifact);
  assert.deepEqual(
    forbiddenSums,
    [],
    `Portable-only SHA256SUMS must not list installers: ${forbiddenSums.join(", ")}`,
  );
  assert.ok(listed.has(exeName), `Portable-only SHA256SUMS must include ${exeName}`);
  assert.ok(listed.has(archiveName), `Portable-only SHA256SUMS must include ${archiveName}`);
}
console.log(`verified ${manifest.version} from ${folder}`);
console.log(`  archive   ${archiveName} (${(archive.length / 1048576).toFixed(1)} MiB, signature ok)`);
console.log(`  portable  ${exeName} (${(exe.length / 1048576).toFixed(1)} MiB, Windows x64 GUI, ${legacy ? "legacy" : "native MyGo UI"})`);
console.log(`  checksums ${listed.size} entries in SHA256SUMS`);
console.log(`  files     ${artifacts.join(", ")}`);

