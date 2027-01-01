package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fixtureMergeModel struct {
	t     *testing.T
	calls int
}

func (*fixtureMergeModel) EngineName() string { return "fixture" }
func (*fixtureMergeModel) ModelName() string  { return "fixture" }
func (f *fixtureMergeModel) Invoke(_ context.Context, task map[string]any, _ []string) (map[string]any, map[string]any, error) {
	f.calls++
	data, _ := json.Marshal(task)
	if bytes.Contains(data, []byte("私人")) || task["target_path"] != "common/星.md" {
		f.t.Fatal("model received unrelated data")
	}
	conflict := task["conflicts"].([]any)[0].(map[string]any)
	ids := []any{}
	for _, option := range conflict["options"].([]any) {
		ids = append(ids, option.(map[string]any)["evidence_ids"].([]any)[0])
	}
	op := map[string]any{"op": "update_row", "section": "档案", "match_key": "生日", "body": "[生日] 二月",
		"evidence_ids": ids, "conflict_note": "导入库包含核实后的更正"}
	return map[string]any{"operations": []any{op}}, nil, nil
}

func TestLocalMergeMultipleSources(t *testing.T) {
	root := t.TempDir()
	base, first, second := filepath.Join(root, "a", "rendered"), filepath.Join(root, "b", "rendered"), filepath.Join(root, "c", "rendered")
	const path = "common/星.md"
	writeLocalFixture(t, base, path, []byte("# 星\n原文\n"))
	writeLocalFixture(t, first, path, []byte("# 星\n第一次\n"))
	writeLocalFixture(t, second, path, []byte("# 星\n第一次\n"))
	writeLocalFixture(t, second, "common/月.md", []byte("# 月\n第二次\n"))
	p, err := prepareLocalKnowledge("", filepath.Join(root, "work"), base, first, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.appendSource("", nil, second); err == nil {
		t.Fatal("lost unresolved conflicts")
	}
	next, err := p.appendSource("", map[string]string{path: "incoming"}, second)
	if err != nil {
		t.Fatal(err)
	}
	if next.preview.ID == p.preview.ID || next.preview.Subjects != 2 || next.preview.Added != 1 || next.preview.Identical != 1 ||
		len(next.preview.Conflicts) != 0 || len(p.preview.Conflicts) != 1 || len(next.inputPaths) != 2 {
		t.Fatal("incorrect cumulative preview", next.preview, p.preview)
	}
	if _, err := next.release(nil); err != nil {
		t.Fatal(err)
	}
	if _, err := next.backup("", nil); err == nil {
		t.Fatal("text-only input incorrectly offered a native backup")
	}
	if modelSafe(sourceDocument{Body: "# 星\n- [隐私] 只留在本机"}) || modelSafe(sourceDocument{Body: "# 星\n<!--旧记录-->"}) {
		t.Fatal("private lines are not eligible for the model")
	}
}

func TestLocalMergeNativeModel(t *testing.T) {
	app := os.Getenv("REVIEW_TEST_NONOKA_APP")
	if app == "" {
		t.Skip("requires the installed engine")
	}
	root := t.TempDir()
	makeSource := func(group, contents string) string {
		dir := filepath.Join(root, group, "rendered")
		writeLocalFixture(t, dir, "common/星.md", []byte("# 星\n合成资料。\n## 档案\n"+contents))
		writeLocalFixture(t, dir, "common/index.md", []byte("- 星 [游戏] | 星 | | \n"))
		return dir
	}
	base := makeSource("a", "- [生日] 一月\n- [原有] 保留\n")
	first := makeSource("b", "- [生日] 二月\n- [新增] 保留\n")
	second := makeSource("c", "- [追加] 第三方\n")
	writeLocalFixture(t, base, "common/私人.md", []byte("# 私人\n私人资料。\n"))
	p, err := prepareLocalKnowledge(app, filepath.Join(root, "target"), base, first, false)
	if err != nil {
		t.Fatal(err)
	}
	if p.preview.ModelEligible != 1 || p.conflicts["common/星.md"].Suggested == nil {
		t.Fatalf("missing proposal: %+v %+v", p.preview, p.conflicts)
	}
	if _, err := p.selected(map[string]string{"common/星.md": "suggested"}); err != nil {
		t.Fatal(err)
	}
	model := &fixtureMergeModel{t: t}
	next, err := p.resolve(context.Background(), app, model)
	if err != nil {
		t.Fatal(err)
	}
	if next.preview.ModelResolved != 1 || len(next.preview.Conflicts) != 0 || len(p.preview.Conflicts) != 1 {
		t.Fatal("unexpected resolution", next.preview)
	}
	all, err := next.appendSource(app, nil, second)
	if err != nil {
		t.Fatal(err)
	}
	if all.preview.Merged != 1 || all.preview.ModelResolved != 1 {
		t.Fatal(all.preview)
	}
	raw, err := all.release(nil)
	if err != nil {
		t.Fatal(err)
	}
	docs, db, err := readLocalZIP(raw)
	if err != nil || db != nil {
		t.Fatal("export contained database", err)
	}
	var merged string
	for _, doc := range docs.Documents {
		if doc.Path == "common/星.md" {
			merged = doc.Body
		}
	}
	for _, word := range []string{"[生日] 二月", "[原有] 保留", "[新增] 保留", "第三方"} {
		if !strings.Contains(merged, word) {
			t.Fatalf("missing %s in %s", word, merged)
		}
	}
	p.includeLocal = true
	if _, err := p.resolve(context.Background(), app, model); err == nil || model.calls != 1 {
		t.Fatal("private input reached model")
	}
}

func TestLocalMergeNativeTeamUpdate(t *testing.T) {
	app := os.Getenv("REVIEW_TEST_NONOKA_APP")
	if app == "" || !strings.EqualFold(app, filepath.Join(os.Getenv("APPDATA"), "Nonoka X")) {
		t.Skip("requires installed Nonoka")
	}
	root := t.TempDir()
	cfg, slots := localConfigDir, nonokaSlotsDirOv
	localConfigDir, nonokaSlotsDirOv = filepath.Join(root, "cfg"), filepath.Join(root, "slots")
	t.Cleanup(func() { localConfigDir, nonokaSlotsDirOv = cfg, slots })
	target, base := filepath.Join(root, "work"), filepath.Join(root, "rendered")
	if err := saveLocalConfigLocked(LocalConfig{NonokaDir: target}); err != nil {
		t.Fatal(err)
	}
	writeLocalFixture(t, base, "common/星.md", []byte("# 星\n合成资料。\n## 档案\n- [原有] 保留\n"))
	initial, err := prepareLocalKnowledge(app, target, "", base, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := initial.apply(app, nonokaSlotsDirOv, nil); err != nil {
		t.Fatal(err)
	}
	if effectiveNonokaDir() != target {
		t.Fatal("expected isolated target")
	}
	before, err := inventoryKnowledge(target)
	if err != nil {
		t.Fatal(err)
	}
	team := localKnowledgePlan{docs: []sourceDocument{{Path: "common/月.md", Kind: "游戏", Body: "# 月\n团队版本。\n"}}}
	raw, err := team.release(nil)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/api/releases/current/package" || r.ContentLength != 0 {
			http.Error(w, "unexpected request", 400)
			return
		}
		_, _ = w.Write(raw)
	}))
	defer server.Close()
	s := shellService{client: server.Client()}
	input := NonokaPackageInput{ReleaseID: "current", ReleaseName: "团队一", Subjects: 1, Independent: true, SHA256: sha256Hex(nil)}
	if _, err := s.PreviewTeamMerge(server.URL, input, true); err == nil {
		t.Fatal("bad team hash accepted")
	}
	input.SHA256 = sha256Hex(raw)
	preview, err := s.PreviewTeamMerge(server.URL, input, true)
	if err != nil {
		t.Fatal(err)
	}
	if !preview.PreservesHistory || preview.History == nil || preview.History.Revisions < 1 || preview.Added != 1 || preview.ModelEligible != 0 {
		t.Fatal(preview)
	}
	if now, err := inventoryKnowledge(target); err != nil || now != before {
		t.Fatal("preview changed live store", err)
	}
	// Re-importing our exact snapshot should not double the existing evidence.
	updated, err := s.AppendLocalMerge(preview.ID, nil, "current")
	if err != nil {
		t.Fatal(err)
	}
	if listed, err := s.ListLearningArchives(); err != nil || len(listed) != 0 {
		t.Fatal("preview must not create learning archives", listed, err)
	}
	if len(s.localPlan.sources) != 1 {
		t.Fatal("expected only the local SQLite snapshot, never the published package")
	}
	source := s.localPlan.sources[0]
	rawBackup, err := s.localPlan.backup(app, nil)
	if err != nil {
		t.Fatal(err)
	}
	archives, err := s.ListLearningArchives()
	if err != nil || len(archives) != 1 || !strings.Contains(archives[0].Source, sha256Hex(source)[:8]) {
		t.Fatal("expected one archive for the backed-up input", archives, err)
	}
	backup := writeLocalFixture(t, root, "本机完整备份.zip", rawBackup)
	reopen, _, err := readLocalKnowledge(app, backup, false, true)
	if err != nil || len(reopen.Documents) != 2 || reopen.History.Revisions <= preview.History.Revisions {
		t.Fatal("backup did not keep history", reopen.History, err)
	}
	if now, err := inventoryKnowledge(target); err != nil || now != before {
		t.Fatal("backup modified the active library", err)
	}
	if _, err := s.ApplyLocalKnowledge(preview.ID, nil); err == nil {
		t.Fatal("stale preview accepted")
	}
	result, err := s.ApplyLocalKnowledge(updated.ID, nil)
	if err != nil || result.Subjects != 2 || result.Learning == nil || result.Learning.Events != 0 || result.Learning.Evidence != 0 {
		t.Fatal("team application", result, err)
	}
	after, err := s.ListLearningArchives()
	if err != nil || len(after) != 1 || after[0] != archives[0] || after[0].Archived != result.Learning.Archived ||
		after[0].Duplicates != result.Learning.Duplicates {
		t.Fatal("applying the same input duplicated or changed its archive", after, result.Learning, err)
	}
	page, err := s.ReadLearningArchive(after[0].ID, 0, 20)
	if err != nil || page.Total != result.Learning.Archived || page.Total == 0 || len(page.Items) != min(page.Total, 20) {
		t.Fatal("missing native learning details", page, result.Learning, err)
	}
	for _, item := range page.Items {
		if item.Kind == "" || item.Reason == "" || item.Value == "" {
			t.Fatal("incomplete native learning detail", item)
		}
	}
	stored, err := os.ReadFile(filepath.Join(archiveRoot(nonokaSlotsDirOv), after[0].ID, "knowledge.sqlite"))
	if err != nil || !bytes.Equal(stored, source) {
		t.Fatal("source archive differs from the isolated input", err)
	}
	snap, err := mergeSnapshot(app, filepath.Join(target, "knowledge.sqlite"), true)
	if err != nil || snap.History.Revisions <= preview.History.Revisions || snap.History.Evidence < preview.History.Evidence || snap.History.Acks < preview.History.Acks {
		t.Fatal(snap.History, err)
	}
	writeLocalFixture(t, target, "rendered/common/星.md", []byte("# 星\n未收录的修改\n"))
	if err := checkMergeRendered(target); err == nil {
		t.Fatal("ignored pending edit")
	}
}
