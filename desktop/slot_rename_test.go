package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestNonokaDisplayLabelHidesInternalNames(t *testing.T) {
	for _, tc := range []struct{ kind, name, label, want string }{
		{"personal", "personal", "", "个人知识库"},
		{"team", "team-default", "team-default", "团队知识库"},
		{"local", "local-123", "  ", "本机导入库"},
		{"merged", "merged-456", "", "合并结果"},
		{"", "unknown-1", "", "未命名知识库"},
		{"team", "team-default", "美香字幕组", "美香字幕组"},
	} {
		rec := NonokaSlotRecord{Kind: tc.kind, Label: tc.label}
		if got := rec.displayLabel(tc.name); got != tc.want {
			t.Errorf("displayLabel(%s) = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestRenameNonokaCopyChangesOnlyLocalLabel(t *testing.T) {
	work, slots := installCleanupCopies(t)
	stateFile := filepath.Join(slots, nonokaStateFile)
	read := func() map[string]any {
		t.Helper()
		raw, err := os.ReadFile(stateFile)
		if err != nil {
			t.Fatal(err)
		}
		var doc map[string]any
		d := json.NewDecoder(bytes.NewReader(raw))
		d.UseNumber()
		if err := d.Decode(&doc); err != nil {
			t.Fatal(err)
		}
		return doc
	}
	want := read()
	records := want["slots"].(map[string]any)
	want["future"] = true
	records["team-b"].(map[string]any)["extra"] = json.Number("9007199254740993")
	raw, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	if err := writePrivateFile(stateFile, raw); err != nil {
		t.Fatal(err)
	}
	before := cleanupPreview(t, work, slots)
	labels := map[string]string{"team-a": "上个版本", "team-b": "当前团队", "personal": strings.Repeat("库", 100)}
	for id, label := range labels {
		if err := renameNonokaCopy(slots, id, before[id].Label, "  "+label+"　"); err != nil {
			t.Fatalf("rename %s: %v", id, err)
		}
		records[id].(map[string]any)["local_label"] = label
	}
	if got := read(); !reflect.DeepEqual(got, want) {
		t.Fatalf("rename changed unrelated state: %+v", got)
	}
	status, err := buildNonokaStatus(work, slots)
	if err != nil || status.ActiveLabel != labels["team-b"] || len(status.Slots) != len(labels) || status.HasUnsavedEdits {
		t.Fatalf("current library after rename: %+v, %v", status, err)
	}
	after := cleanupPreview(t, work, slots)
	for _, row := range status.Slots {
		item := after[row.Name]
		if row.Label != labels[row.Name] || item.Label != row.Label || item.Bytes != before[row.Name].Bytes || item.Incomplete {
			t.Fatalf("inconsistent displays after rename: %+v, %+v", row, item)
		}
		record := records[row.Name].(map[string]any)
		for _, key := range []string{"path", "base_path"} {
			if dir, ok := record[key].(string); ok && dir != "" {
				if digest, err := inventoryKnowledge(dir); err != nil || digest != record["inventory"] {
					t.Fatalf("changed copy %s: %v", dir, err)
				}
			}
		}
	}
	// A delete dialog opened before a rename must require fresh confirmation.
	if !before["team-a"].CanClean || !after["team-a"].CanClean || before["team-a"].Revision == after["team-a"].Revision {
		t.Fatal("rename did not invalidate the pending cleanup revision")
	}
	req := NonokaCleanupRequest{Items: []NonokaCleanupItem{cleanupItem(before["team-a"])}}
	if _, err := removeNonokaCopies(work, slots, req); err == nil {
		t.Fatal("cleanup accepted the previous name's confirmation")
	}
	switched, err := switchNonokaSlotInternal(work, slots, "team-a")
	if err != nil || switched.Status.ActiveLabel != labels["team-a"] {
		t.Fatalf("alias lost after switching: %+v, %v", switched.Status, err)
	}
}

func TestRenameNonokaCopyRejectsInvalidAndConcurrentChanges(t *testing.T) {
	_, slots := installCleanupCopies(t)
	if err := renameNonokaCopy(slots, "team-a", "a", "本机名称"); err != nil {
		t.Fatal(err)
	}
	stateFile := filepath.Join(slots, nonokaStateFile)
	before, err := os.ReadFile(stateFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, input := range []struct{ id, current, label string }{
		{"team-a", "本机名称", " 　"},
		{"team-a", "本机名称", "两\n行"},
		{"team-a", "本机名称", "含\x00控制符"},
		{"team-a", "本机名称", strings.Repeat("库", 101)},
		{"missing", "missing", "未知"},
		{"../team-a", "本机名称", "越界"},
		{"team-a", "a", "过期的编辑"},
	} {
		if err := renameNonokaCopy(slots, input.id, input.current, input.label); err == nil {
			t.Fatalf("accepted invalid rename: %+v", input)
		}
	}
	unlock, err := acquireLockFile(filepath.Join(slots, ".slots.lock"))
	if err != nil {
		t.Fatal(err)
	}
	err = renameNonokaCopy(slots, "team-a", "本机名称", "并发编辑")
	unlock()
	if err == nil {
		t.Fatal("ignored another writer")
	}
	if got, err := os.ReadFile(stateFile); err != nil || !bytes.Equal(got, before) {
		t.Fatalf("rejected rename changed the saved list: %v", err)
	}
}

func TestRenameNonokaCopySurvivesOnlySameSlotUpdates(t *testing.T) {
	work, slots := installCleanupCopies(t)
	if err := renameNonokaCopy(slots, "team-b", "b", "常用库"); err != nil {
		t.Fatal(err)
	}
	raw, sum := buildTestNonokaBundle(t, "second", nil, "b", "团队新名称", "v2")
	update, err := applyNonokaBundleBytes(work, slots, raw, sum, "")
	if err != nil || update.Active != "team-b" || update.Status.ActiveLabel != "常用库" {
		t.Fatalf("lost local name on update: %+v, %v", update, err)
	}
	// An edited copy stays behind when the next release is installed separately.
	if err := os.WriteFile(filepath.Join(work, "knowledge.sqlite"), []byte(sqliteHeaderMagic+"edited"), 0600); err != nil {
		t.Fatal(err)
	}
	raw, sum = buildTestNonokaBundle(t, "third", nil, "b", "团队第三版", "v3")
	fork, err := applyNonokaBundleBytes(work, slots, raw, sum, "")
	if err != nil || fork.Active == "team-b" || fork.Status.ActiveLabel != "团队第三版" {
		t.Fatalf("separate copy inherited local name: %+v, %v", fork, err)
	}
	if err := renameNonokaCopy(slots, "team-b", "常用库", "团队新名称"); err != nil {
		t.Fatal(err)
	}
	state, err := os.ReadFile(filepath.Join(slots, nonokaStateFile))
	if err != nil || bytes.Contains(state, []byte(`"local_label"`)) || cleanupPreview(t, work, slots)["team-b"].Label != "团队新名称" {
		t.Fatalf("restoring the latest original name did not remove the alias: %v", err)
	}
}
