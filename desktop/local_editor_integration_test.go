package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Only borrow the interpreter and the verified engine. Never use the
// installed application's database, profile, slot state or rendered files.
func TestLocalEditorNativeRoundTrip(t *testing.T) {
	app := os.Getenv("REVIEW_TEST_NONOKA_APP")
	if app == "" {
		t.Skip("set REVIEW_TEST_NONOKA_APP to run the native editor on a generated library")
	}
	root := t.TempDir()
	for _, env := range []string{"APPDATA", "LOCALAPPDATA", "HOME", "USERPROFILE", "TEMP", "TMP"} {
		t.Setenv(env, root)
	}
	oldCfg, oldSlots, oldApp := localConfigDir, nonokaSlotsDirOv, localEditorAppDirOverride
	t.Cleanup(func() {
		localConfigDir, nonokaSlotsDirOv, localEditorAppDirOverride = oldCfg, oldSlots, oldApp
	})
	localConfigDir, nonokaSlotsDirOv, localEditorAppDirOverride = filepath.Join(root, "profile"), filepath.Join(root, "slots"), app
	work, source := filepath.Join(root, "工作库"), filepath.Join(root, "input", "rendered")
	for _, name := range []string{"测试词条", "备用词条"} {
		body := "# " + name + "\n\n合成简介。\n\n## 档案\n- [本名] " + name + "\n\n## 背景\n- 初始内容\n"
		writeLocalFixture(t, source, "common/"+name+".md", []byte(body))
	}
	plan, err := prepareLocalKnowledge(app, work, "", source, false)
	if err != nil {
		t.Fatal(err)
	}
	installed, err := plan.apply(app, nonokaSlotsDirOv, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := saveLocalConfigLocked(LocalConfig{NonokaDir: work}); err != nil {
		t.Fatal(err)
	}
	glossary := writeLocalFixture(t, work, "glossary/extra.txt", []byte("独立术语表"))
	inventory := func(dir string) string {
		t.Helper()
		digest, err := inventoryKnowledge(dir)
		if err != nil {
			t.Fatal(err)
		}
		return digest
	}
	original := inventory(work)
	shell := &shellService{}
	list, err := shell.ListLocalEntries()
	if err != nil || list.LibraryKey == "" || list.Label != installed.Status.ActiveLabel || len(list.Entries) != 2 {
		t.Fatalf("list: %+v, %v", list, err)
	}
	read := func(id string) LocalEntry {
		t.Helper()
		entry, err := (&shellService{}).ReadLocalEntry(list.LibraryKey, id)
		if err != nil || entry.ID != id || entry.Version == "" || entry.Content == "" {
			t.Fatalf("reopen %s: %v", id, err)
		}
		return entry
	}
	entries := map[string]LocalEntry{}
	for _, row := range list.Entries {
		if row.ID == "" || row.Intro != "合成简介。" || row.Category != "common" || row.Content != "" {
			t.Fatalf("unexpected summary: %+v", row)
		}
		entries[row.Name] = read(row.ID)
	}
	first, other := entries["测试词条"], entries["备用词条"]
	if first.ID == "" || other.ID == "" || inventory(work) != original {
		t.Fatal("reading the generated library changed its data or lost an entry")
	}
	input := func(entry LocalEntry, content string) LocalEntrySaveInput {
		return LocalEntrySaveInput{LibraryKey: list.LibraryKey, ID: entry.ID, Version: entry.Version, Content: content}
	}
	save := func(request LocalEntrySaveInput, want string) LocalEntrySaveResult {
		t.Helper()
		before := inventory(work)
		result, err := shell.SaveLocalEntry(request)
		if err != nil || result.State != want || result.Entry.ID != request.ID {
			t.Fatalf("expected %s, got %q: %v", want, result.State, err)
		}
		if want != "saved" && inventory(work) != before {
			t.Fatalf("%s changed the database or rendered files", want)
		}
		return result
	}

	invalid := strings.Replace(first.Content, "- 初始内容", "- 列一 | 列二 | 列三", 1)
	if _, err := shell.SaveLocalEntry(input(first, invalid)); err == nil || inventory(work) != original {
		t.Fatal("invalid Markdown was accepted or changed the live library")
	}
	// An unrelated edit made after opening the first entry must survive its save.
	second := save(input(other, strings.Replace(other.Content, "初始内容", "独立改动", 1)), "saved").Entry
	request := input(first, strings.Replace(first.Content, "初始内容", "修订正文", 1))
	saved := save(request, "saved").Entry
	if saved.Version == first.Version || !strings.Contains(saved.Content, "修订正文") || read(first.ID) != saved {
		t.Fatal("committed entry did not survive reopening")
	}
	request.Content = strings.Replace(first.Content, "初始内容", "过期正文", 1)
	if save(request, "conflict").Entry != saved {
		t.Fatal("conflict did not return the current entry")
	}

	confirm := func(entry LocalEntry, content, affected string) LocalEntry {
		t.Helper()
		req := input(entry, content)
		prompt := save(req, "confirm")
		if prompt.Entry != entry || !strings.Contains(strings.Join(prompt.Changes, " "), affected) {
			t.Fatalf("missing confirmation for %s: %v", affected, prompt.Changes)
		}
		req.Confirmed = true
		return save(req, "saved").Entry
	}
	renamed := confirm(saved, strings.Replace(saved.Content, "# 测试词条", "# 改名词条", 1), "改名词条")
	if renamed.Name != "改名词条" || read(first.ID) != renamed {
		t.Fatal("renamed entry was not persisted")
	}
	body, tail, ok := strings.Cut(renamed.Content, "\n## 背景\n")
	if !ok {
		t.Fatal("missing test section")
	}
	if _, next, found := strings.Cut(tail, "\n## "); found {
		body += "\n## " + next
	}
	trimmed := confirm(renamed, body, "背景")
	if strings.Contains(trimmed.Content, "## 背景") || read(first.ID) != trimmed {
		t.Fatal("confirmed deletion did not persist")
	}
	again, err := (&shellService{}).ListLocalEntries()
	if err != nil || again.LibraryKey != list.LibraryKey || len(again.Entries) != 2 || read(other.ID) != second ||
		!strings.Contains(second.Content, "独立改动") {
		t.Fatalf("lost unrelated entry or library identity: %v", err)
	}
	if data, err := os.ReadFile(glossary); err != nil || string(data) != "独立术语表" {
		t.Fatalf("glossary changed: %v", err)
	}
	if inventory(filepath.Join(nonokaSlotsDirOv, installed.Active, "live")) != original {
		t.Fatal("editing the working library changed the saved copy")
	}
	// A pending manual edit in another rendered file must not be swept away
	// when the engine refreshes its Markdown projections after a save.
	rendered := filepath.Join(work, "rendered", "common", "改名词条.md")
	raw, err := os.ReadFile(rendered)
	if err != nil || !strings.Contains(string(raw), "# 改名词条") || strings.Contains(string(raw), "## 背景") {
		t.Fatalf("rendered Markdown out of sync with SQLite: %v", err)
	}
	request = input(second, strings.Replace(second.Content, "独立改动", "编辑器新改动", 1))
	for _, path := range []string{rendered, filepath.Join(filepath.Dir(rendered), "index.md")} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, append(data, []byte("\n外部编辑\n")...), 0600); err != nil {
			t.Fatal(err)
		}
		dirty := inventory(work)
		if _, err := shell.SaveLocalEntry(request); err == nil || !strings.Contains(err.Error(), "rendered") || inventory(work) != dirty {
			t.Fatalf("pending edits to %s were not protected: %v", path, err)
		}
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
}
