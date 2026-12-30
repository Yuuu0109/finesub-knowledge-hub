package main

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeLocalFixture(t *testing.T, root, name string, content []byte) string {
	t.Helper()
	p := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, content, 0600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLocalKnowledgeMergePreview(t *testing.T) {
	root := t.TempDir()
	base := filepath.Join(root, "rendered")
	target := filepath.Join(root, "knowledge")
	writeLocalFixture(t, base, "common/山海.md", []byte("# 山海\r\n原文\r\n"))
	writeLocalFixture(t, base, "common/index.md", []byte("- 山海 [作品] | 山海 | | \n"))
	writeLocalFixture(t, base, "streamer/蓝天.md", []byte("# 蓝天\r\n共同内容\r\n"))
	pkg, err := packageNonokaSource(sourceDocuments{Documents: []sourceDocument{
		{Path: "common/山海.md", Kind: "梗", Body: "# 山海\n补充"},
		{Path: "streamer/蓝天.md", Body: "# 蓝天\n共同内容"},
		{Path: "common/星星.md", Kind: "游戏", Body: "# 星星\n新增"},
	}}, false)
	if err != nil {
		t.Fatal(err)
	}
	source := writeLocalFixture(t, root, "提取.zip", pkg.raw)
	p, err := prepareLocalKnowledge("", target, base, source, false)
	if err != nil {
		t.Fatal(err)
	}
	v := p.preview
	const path = "common/山海.md"
	if v.Subjects != 3 || v.Identical != 1 || v.Added != 1 || len(v.Conflicts) != 1 || v.Conflicts[0] != path {
		t.Fatalf("unexpected preview: %+v", v)
	}
	s := &shellService{localPlan: p}
	if _, err := s.PreviewLocalKnowledge(base, "file", false); err == nil {
		t.Fatal("page must not supply paths")
	}
	if _, err := s.LocalKnowledgeConflict(v.ID, "streamer/蓝天.md"); err == nil {
		t.Fatal("non-conflict was readable")
	}
	pair, err := s.LocalKnowledgeConflict(v.ID, path)
	if err != nil || !strings.Contains(pair.Base.Body, "原文") || !strings.Contains(pair.Incoming.Body, "补充") || pair.Base.Kind != "作品" || pair.Incoming.Kind != "梗" {
		t.Fatal("bad conflict data", pair, err)
	}
	if _, err := p.release(nil); err == nil {
		t.Fatal("unresolved conflict must block export")
	}
	// An edit after preview must never silently change its comparison or output.
	writeLocalFixture(t, base, path, []byte("# 山海\n预览之后"))
	for side, want := range map[string]string{"base": "原文", "incoming": "补充"} {
		raw, err := p.release(map[string]string{path: side})
		if err != nil {
			t.Fatal(err)
		}
		files := sourceZipFiles(t, raw)
		if len(files) != 5 || !strings.Contains(files[path], want) || !strings.Contains(files["common/index.md"], "星星 [游戏]") {
			t.Fatalf("unexpected merge for %s: %v", side, files)
		}
		saved := writeLocalFixture(t, root, "合并.zip", raw)
		replace, err := prepareLocalKnowledge("", target, "", saved, false)
		if err != nil || replace.preview.Subjects != 3 || replace.preview.Conflicts == nil {
			t.Fatal("saved result cannot be reused as a replacement", err)
		}
		if unchanged, err := replace.release(nil); err != nil || !bytes.Equal(unchanged, raw) {
			t.Fatal("indexed release changed before native validation", err)
		}
	}
	s.DiscardLocalKnowledge("stale")
	if s.localPlan != p {
		t.Fatal("stale close discarded a newer preview")
	}
	s.DiscardLocalKnowledge(v.ID)
	if _, err := s.LocalKnowledgeConflict(v.ID, path); err == nil {
		t.Fatal("discarded preview is still accessible")
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatal("preview or export touched the live library")
	}
}

func TestLocalKnowledgeInvalidInput(t *testing.T) {
	for _, names := range [][]string{
		{"../outside.md"}, {"common/a.md", "common/A.md"}, {"common/a.md", "rendered/common/a.md"},
		{"other/a.md"}, {"common/.secret.md"}, {"finesub-review-compat.json"}, {"common/wrong.md"},
	} {
		var buf bytes.Buffer
		z := zip.NewWriter(&buf)
		for _, name := range names {
			f, err := z.Create(name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.Write([]byte("# a\n")); err != nil {
				t.Fatal(err)
			}
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		root := t.TempDir()
		src := writeLocalFixture(t, root, "invalid.zip", buf.Bytes())
		if _, err := prepareLocalKnowledge("", filepath.Join(root, "knowledge"), "", src, false); err == nil {
			t.Fatalf("unexpectedly accepted %v", names)
		}
	}
}

func TestLocalKnowledgeChangedTarget(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "knowledge")
	slots := filepath.Join(root, "slots")
	bundle, _ := buildTestNonokaBundle(t, "test", map[string]string{"common/a.md": "# a\n"}, "local", "本机", "")
	before, err := inventoryKnowledge(target)
	if err != nil {
		t.Fatal(err)
	}
	original := writeLocalFixture(t, target, "rendered/common/b.md", []byte("# b\n"))
	p := localKnowledgePlan{inventory: before, bundle: bundle, preview: LocalKnowledgePreview{Target: target}}
	if _, err := p.apply("", slots, nil); err == nil || !strings.Contains(err.Error(), "已变化") {
		t.Fatal("target changed while the preview was open", err)
	}
	p.inventory, err = inventoryKnowledge(target)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.apply("", slots, nil); err == nil || !strings.Contains(err.Error(), "无法自动备份") {
		t.Fatal("rendered-only library would be overwritten", err)
	}
	if content, err := os.ReadFile(original); err != nil || string(content) != "# b\n" {
		t.Fatal("live Markdown changed")
	}
}

func TestLocalKnowledgeNativeRoundTrip(t *testing.T) {
	appDir := os.Getenv("REVIEW_TEST_NONOKA_APP")
	if appDir == "" {
		t.Skip("requires the installed Nonoka engine, uses only generated stores")
	}
	root := t.TempDir()
	target, slots := filepath.Join(root, "knowledge"), filepath.Join(root, "slots")
	source := filepath.Join(root, "input", "rendered")
	writeLocalFixture(t, source, "common/测试条目.md", []byte("# 测试条目\n合成简介。\n## 档案\n本名: 测试条目\n类型: 梗\n"))
	first, err := prepareLocalKnowledge(appDir, target, "", source, false)
	if err != nil {
		t.Fatal(err)
	}
	original, err := first.apply(appDir, slots, nil)
	if err != nil || original.Subjects != 1 || !strings.HasPrefix(original.Active, "local-") {
		t.Fatalf("initial install: %+v, %v", original, err)
	}
	before, err := inventoryKnowledge(target)
	if err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(target, "knowledge.sqlite")
	snapshot, err := prepareLocalKnowledge(appDir, target, "", db, false)
	if err != nil || snapshot.preview.Subjects != 1 || snapshot.preview.Conflicts == nil || len(snapshot.bundle) == 0 {
		t.Fatal("SQLite replacement did not preserve the store", err)
	}
	native := writeLocalFixture(t, root, "完整库.zip", snapshot.bundle)
	second := filepath.Join(root, "补充", "rendered")
	writeLocalFixture(t, second, "common/新增条目.md", []byte("# 新增条目\n第二个条目。\n## 档案\n本名: 新增条目\n类型: 梗\n"))
	if _, err := prepareLocalKnowledge(appDir, target, native, second, false); err == nil || !strings.Contains(err.Error(), "仅自己可见") {
		t.Fatal("private-only database should require explicit inclusion", err)
	}
	merge, err := prepareLocalKnowledge(appDir, target, db, second, true)
	if err != nil || merge.preview.Subjects != 2 {
		t.Fatal("merge preview", err)
	}
	if now, err := inventoryKnowledge(target); err != nil || now != before {
		t.Fatal("preview changed the original store", err)
	}
	result, err := merge.apply(appDir, slots, nil)
	if err != nil || result.Previous != original.Active || !strings.HasPrefix(result.Active, "merged-") {
		t.Fatalf("apply merge: %+v, %v", result, err)
	}
	all, err := readNonokaSource(appDir, target, true)
	if err != nil || len(all.Documents) != 2 {
		t.Fatal("read merged library", err)
	}
	public, err := readNonokaSource(appDir, target, false)
	if err != nil || len(public.Documents) != 0 || public.SkippedSubjects != 2 {
		t.Fatal("a private entry became shareable", err)
	}
	if _, err := switchNonokaSlotInternal(target, slots, result.Previous); err != nil {
		t.Fatal(err)
	}
	if now, err := inventoryKnowledge(target); err != nil || now != before {
		t.Fatal("rollback did not restore original database and Markdown", err)
	}
}
