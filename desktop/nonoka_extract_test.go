package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func sourceZipFiles(t *testing.T, data []byte) map[string]string {
	t.Helper()
	r, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for _, f := range r.File {
		body, err := readZipFileBytes(f, sourceMaxFile)
		if err != nil {
			t.Fatal(err)
		}
		files[f.Name] = string(body)
	}
	return files
}

func TestExtractCurrentNonokaSource(t *testing.T) {
	root := t.TempDir()
	t.Setenv("APPDATA", root)
	old := localConfigDir
	localConfigDir = t.TempDir()
	t.Cleanup(func() { localConfigDir = old })
	dir := defaultNonokaKnowledgeDir()
	entries := map[string]string{
		"rendered/common/山海.md":        "\ufeff# 山海\r\n简介\r\n<!-- 旧值\n保密资料 -->\r\n## 档案\r\n- [本名] 山海\r\n- [中之人] 保密资料\r\n",
		"rendered/common/index.md":     "- 山海 [作品] | 山海 | | 保密资料\n- 其他 [作品] | 其他 | |\n",
		"rendered/streamer/蓝天.md":      "# 蓝天\n- [真实姓名] 保密资料\n- [昵称] 蓝天\n",
		"rendered/style/日常.md":         "# 日常\n [隐私] 保密资料\n## 约定\n正文\n",
		"rendered/common/.hidden.md":   "保密资料",
		"rendered/common/private.json": "保密资料",
		"rendered/other/忽略.md":         "保密资料",
		"glossary/terms.json":          "保密资料",
		"common/山海.md":                 "旧内容",
	}
	for rel, body := range entries {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	svc := new(shellService)
	if _, err := svc.ExtractNonokaSource(dir, true); err == nil {
		t.Fatal("must reject a path supplied by the page")
	}
	info, err := svc.ExtractNonokaSource("current", false)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.DiscardNonokaSource(info.ID)
	if info.Exported != 3 || info.SkippedPrivateLines != 3 || info.Method != "rendered-fallback" {
		t.Fatalf("summary: %+v", info)
	}
	data, err := svc.ReadNonokaSource(info.ID)
	if err != nil || len(data) != info.Bytes {
		t.Fatalf("preview: %v", err)
	}
	files := sourceZipFiles(t, data)
	var manifest map[string]any
	if len(files) != 5 || json.Unmarshal([]byte(files["source-manifest.json"]), &manifest) != nil ||
		manifest["format"] != "finesub-review-source-extract-1" || manifest["exported_count"] != float64(3) {
		t.Fatalf("unexpected files: %v", files)
	}
	if manifest["warning"] == nil || len(manifest["entries"].([]any)) != info.Exported {
		t.Fatal("missing Markdown-only visibility warning or entry list")
	}
	if !strings.Contains(files["rendered/common/index.md"], "山海 [作品]") ||
		!strings.Contains(files["rendered/common/山海.md"], "- [本名] 山海") {
		t.Fatal("missing content or entry type")
	}
	for _, text := range files {
		if strings.Contains(text, "保密资料") || strings.Contains(text, "旧内容") || strings.Contains(text, root) {
			t.Fatal("unexpected private, historical or machine-specific data")
		}
	}
	dst := filepath.Join(root, "导出.zip")
	if err := saveSourceZip(dst, data); err != nil {
		t.Fatal(err)
	}
	if saved, err := os.ReadFile(dst); err != nil || !bytes.Equal(data, saved) {
		t.Fatal("saved ZIP differs from preview")
	}
	if err := saveSourceZip(strings.TrimSuffix(dst, ".zip"), []byte("collision")); err == nil {
		t.Fatal("adding an extension must not overwrite an existing ZIP")
	}
	if saved, err := os.ReadFile(dst); err != nil || !bytes.Equal(data, saved) {
		t.Fatal("save without an extension overwrote an existing ZIP")
	}
	if err := saveSourceZip(filepath.Join(root, "自动补全"), data); err != nil {
		t.Fatal(err)
	}
	if saved, err := os.ReadFile(filepath.Join(root, "自动补全.zip")); err != nil || !bytes.Equal(data, saved) {
		t.Fatal("ZIP extension was not added")
	}
	if err := saveSourceZip(filepath.Join(dir, "knowledge.sqlite"), data); err == nil {
		t.Fatal("must not overwrite a database")
	}
	next, err := svc.ExtractNonokaSource("current", true)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.DiscardNonokaSource(next.ID)
	if next.SkippedPrivateLines != 3 {
		t.Fatal("local inclusion must not turn off private field filtering")
	}
	if _, err := svc.ReadNonokaSource(info.ID); err == nil {
		t.Fatal("stale preview was still readable")
	}
	svc.DiscardNonokaSource(info.ID)
	if _, err := svc.ReadNonokaSource(next.ID); err != nil {
		t.Fatal("discarding a stale preview cleared the newer one")
	}
	svc.DiscardNonokaSource(next.ID)
	if _, err := svc.ReadNonokaSource(next.ID); err == nil {
		t.Fatal("discarded preview was still readable")
	}
	for rel, original := range entries {
		if body, err := os.ReadFile(filepath.Join(dir, rel)); err != nil || string(body) != original {
			t.Fatalf("source changed: %s", rel)
		}
	}
}

func TestExtractNonokaSourceFailures(t *testing.T) {
	dir := t.TempDir()
	rendered := filepath.Join(dir, "rendered")
	if err := os.MkdirAll(filepath.Join(rendered, "common"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rendered, "common", "样例.md"), []byte("# 样例\n旧数据"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "knowledge.sqlite"), []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readNonokaSource("", dir, false); err == nil || !strings.Contains(err.Error(), "无法识别") {
		t.Fatal("a broken database must not silently fall back to rendered files")
	}
	if docs, err := readNonokaSource("", rendered, false); err != nil || len(docs.Documents) != 1 {
		t.Fatalf("explicit rendered folder failed: %v", err)
	}
	for _, docs := range []sourceDocuments{
		{}, {SkippedSubjects: 2},
		{Documents: []sourceDocument{{Path: "common/../secret.md", Body: "test"}}},
		{Documents: []sourceDocument{{Path: "common/file.md", Body: "<!-- x"}}},
		{Documents: []sourceDocument{{Path: "common/a.md", Body: "a"}, {Path: "common/A.md", Body: "b"}}},
		{Documents: []sourceDocument{{Path: "common/a.md", Body: "\xff"}}},
		{Documents: []sourceDocument{{Path: "common/large.md", Body: strings.Repeat("a", sourceMaxFile+1)}}},
	} {
		if _, err := packageNonokaSource(docs, false); err == nil {
			t.Fatal("expected refusal for invalid or empty extraction")
		}
	}
}
