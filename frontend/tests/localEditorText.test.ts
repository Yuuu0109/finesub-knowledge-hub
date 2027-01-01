import { test } from "node:test";
import assert from "node:assert/strict";
import { diffLines, findMatches, findSections, previewText } from "../src/localEditorText.ts";

test("reading hides engine comments without moving heading offsets in the editor", () => {
  const text = "# 称呼\n<!-- 注释\n## 隐藏 -->\n## 读音\n- 内容 <!-- 备注 -->";
  assert.equal(previewText(text), "# 称呼\n\n\n## 读音\n- 内容 ");
  assert.equal(previewText("<!-- 未写完"), "<!-- 未写完");
  assert.deepEqual(findSections(text).map(s => s.offset), [0, text.indexOf("## 读音")]);
});

test("findMatches treats the query literally and returns UTF-16 textarea offsets", () => {
  const text = "𠮷İ字 A+[b].*\\ 内文 a+[B].*\\";
  const query = "a+[b].*\\";
  const hits = findMatches(text, query);
  assert.deepEqual(hits, [text.indexOf("A+"), text.indexOf("a+")]);
  assert.deepEqual(hits.map((i) => text.slice(i, i + query.length)), ["A+[b].*\\", "a+[B].*\\"]);
  assert.deepEqual(findMatches("中文中文", "中文"), [0, 2]);
  assert.deepEqual(findMatches("AAAAA", "aa"), [0, 2]);
  assert.deepEqual(findMatches("无", ""), []);
  assert.deepEqual(findMatches("", "无"), []);
});

test("findSections locates top-level Markdown headings in the original text", () => {
  const text = [
    "# 第一章", "𠮷", "", "~~~md", "## 代码内", "~~~", "", "   ### 第二节 ###", "",
    "> ## 引用内", "", "    # 代码缩进", "", "第三节", "-----", "", "###### 尾声", "#", "##没有空格",
  ].join("\r\n");
  assert.deepEqual(findSections(text), [
    { title: "第一章", level: 1, offset: 0 },
    { title: "第二节", level: 3, offset: text.indexOf("   ###") },
    { title: "第三节", level: 2, offset: text.indexOf("第三节") },
    { title: "尾声", level: 6, offset: text.indexOf("######") },
  ]);
  assert.deepEqual(findSections("没有标题\n\n```\n# 代码内\n```"), []);
});

test("diffLines groups adjacent edits and preserves Markdown whitespace", () => {
  assert.deepEqual(diffLines("甲\r\n旧版\r\n乙", "甲\n新版\n  说明\n乙"), [
    "@@ -1,3 +1,4 @@", " 甲", "-旧版", "+新版", "+  说明", " 乙",
  ]);
  assert.deepEqual(diffLines("重复\n中间\n重复", "重复\n重复"), ["@@ -1,3 +1,2 @@", " 重复", "-中间", " 重复"]);
  assert.deepEqual(diffLines("标题\n---", "标题\n+++"), ["@@ -1,2 +1,2 @@", " 标题", "- ---", "+ +++"]);
  assert.deepEqual(diffLines("正文", "正文\n"), ["@@ -1,1 +1,2 @@", " 正文", "+"]);
  assert.deepEqual(diffLines("甲\r\n乙", "甲\n乙"), []);
  assert.deepEqual(diffLines("相同", "相同"), []);
  assert.deepEqual(diffLines("", "新增"), ["@@ -0,0 +1,1 @@", "+新增"]);
  assert.deepEqual(diffLines("删除", ""), ["@@ -1,1 +0,0 @@", "-删除"]);
});

test("diffLines shows separate hunks with shifted line numbers for distant edits", () => {
  const rows = Array.from({ length: 50000 }, (_, i) => "行" + (i + 1));
  const next = [...rows];
  next.splice(49998, 1, "尾部");
  next.splice(1, 0, "开头");
  assert.deepEqual(diffLines(rows.join("\n"), next.join("\n")), [
    "@@ -1,4 +1,5 @@", " 行1", "+开头", " 行2", " 行3", " 行4",
    "@@ -49996,5 +49997,5 @@", " 行49996", " 行49997", " 行49998", "-行49999", "+尾部", " 行50000",
  ]);
});

test("diffLines bounds the rendered preview for wholesale rewrites", () => {
  const old = Array.from({ length: 50000 }, (_, i) => "旧" + i);
  const next = old.map((_, i) => "新" + i);
  const lines = diffLines(old.join("\n"), next.join("\n"));
  assert.ok(lines.length < 1000);
  assert.ok(lines.includes("-旧0") && lines.includes("+新49999"));
  assert.ok(lines.some((line) => line.includes("省略")));
});
