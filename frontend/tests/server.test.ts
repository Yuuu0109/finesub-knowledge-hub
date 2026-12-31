import { test } from "node:test";
import assert from "node:assert/strict";
import { DEFAULT_SERVER, apiUrl, downloadFilename, redactDefaultServer } from "../src/server.ts";

test("desktop errors hide the built-in URL and host without changing unrelated URLs", () => {
  const host = new URL(DEFAULT_SERVER).hostname;
  const message = redactDefaultServer(`Get "${DEFAULT_SERVER}/api/bootstrap": dial tcp ${host}:443: timeout`);
  assert.ok(!message.includes(host));
  assert.match(message, /timeout/);
  assert.equal(redactDefaultServer("https://team.example.com"), "https://team.example.com");
});

test("the built-in team server is an HTTPS origin without credentials or a path", () => {
  const url = new URL(DEFAULT_SERVER);
  assert.equal(url.protocol, "https:");
  assert.equal(DEFAULT_SERVER, url.origin);
});

test("API paths cannot escape the configured server API", () => {
  assert.equal(apiUrl("/entries?page=2"), DEFAULT_SERVER + "/api/entries?page=2");
  for (const path of ["//evil.test", "/../admin", "/%2e%2e/admin", "/\\evil.test", "https://evil.test", "/entries#x"]) {
    assert.throws(() => apiUrl(path), path);
  }
});

test("download names support Chinese headers and strip unsafe path characters", () => {
  assert.equal(downloadFilename("attachment; filename*=UTF-8''%E5%AE%A1%E6%A0%B8.zip", "x.zip"), "审核.zip");
  assert.equal(downloadFilename('attachment; filename="../../test.zip"', "x.zip"), ".._.._test.zip");
  assert.equal(downloadFilename("attachment; filename*=UTF-8''%ZZ", "x.zip"), "x.zip");
});
