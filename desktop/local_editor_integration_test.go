package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Only borrow the interpreter and the verified engine. Never use the
// installed application's database, profile, slot state or rendered files.
func nativeEditorFixture(t *testing.T) (string, string) {
	t.Helper()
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
		closeEditorDaemon()
		localConfigDir, nonokaSlotsDirOv, localEditorAppDirOverride = oldCfg, oldSlots, oldApp
	})
	localConfigDir, nonokaSlotsDirOv, localEditorAppDirOverride = filepath.Join(root, "profile"), filepath.Join(root, "slots"), app
	work := filepath.Join(root, "工作库")
	if err := saveLocalConfigLocked(LocalConfig{NonokaDir: work}); err != nil {
		t.Fatal(err)
	}
	return app, work
}

func editorInventory(t *testing.T, dir string) string {
	t.Helper()
	digest, err := inventoryKnowledge(dir)
	if err != nil {
		t.Fatal(err)
	}
	return digest
}

func TestLocalEditorNativeRoundTrip(t *testing.T) {
	app, work := nativeEditorFixture(t)
	source := filepath.Join(t.TempDir(), "rendered")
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
	glossary := writeLocalFixture(t, work, "glossary/extra.txt", []byte("独立术语表"))
	original := editorInventory(t, work)
	shell := &shellService{}
	list, err := shell.ListLocalEntries(installed.Active)
	if err != nil || list.LibraryKey == "" || list.Label != installed.Status.ActiveLabel || len(list.Entries) != 2 {
		t.Fatalf("list: %+v, %v", list, err)
	}
	read := func(id string) LocalEntry {
		t.Helper()
		entry, err := (&shellService{}).ReadLocalEntry(installed.Active, list.LibraryKey, id)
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
	if first.ID == "" || other.ID == "" || editorInventory(t, work) != original {
		t.Fatal("reading the generated library changed its data or lost an entry")
	}
	input := func(entry LocalEntry, content string) LocalEntrySaveInput {
		return LocalEntrySaveInput{SlotName: installed.Active, LibraryKey: list.LibraryKey, ID: entry.ID, Version: entry.Version, Content: content}
	}
	save := func(request LocalEntrySaveInput, want string) LocalEntrySaveResult {
		t.Helper()
		before := editorInventory(t, work)
		result, err := shell.SaveLocalEntry(request)
		if err != nil || result.State != want || result.Entry.ID != request.ID {
			t.Fatalf("expected %s, got %q: %v", want, result.State, err)
		}
		if want != "saved" && editorInventory(t, work) != before {
			t.Fatalf("%s changed the database or rendered files", want)
		}
		return result
	}

	invalid := strings.Replace(first.Content, "- 初始内容", "- 列一 | 列二 | 列三", 1)
	if _, err := shell.SaveLocalEntry(input(first, invalid)); err == nil || editorInventory(t, work) != original {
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
	again, err := (&shellService{}).ListLocalEntries(installed.Active)
	if err != nil || again.LibraryKey != list.LibraryKey || len(again.Entries) != 2 || read(other.ID) != second ||
		!strings.Contains(second.Content, "独立改动") {
		t.Fatalf("lost unrelated entry or library identity: %v", err)
	}
	if data, err := os.ReadFile(glossary); err != nil || string(data) != "独立术语表" {
		t.Fatalf("glossary changed: %v", err)
	}
	if editorInventory(t, filepath.Join(nonokaSlotsDirOv, installed.Active, "live")) != original {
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
		dirty := editorInventory(t, work)
		if _, err := shell.SaveLocalEntry(request); err == nil || !strings.Contains(err.Error(), "rendered") || editorInventory(t, work) != dirty {
			t.Fatalf("pending edits to %s were not protected: %v", path, err)
		}
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestLocalEditorNativeInactiveSlot(t *testing.T) {
	app, work := nativeEditorFixture(t)
	slots := nonokaSlotsDirOv
	for _, slug := range []string{"b", "a"} {
		team := localKnowledgePlan{docs: []sourceDocument{{
			Path: "common/同名词条.md", Kind: "游戏",
			Body: "# 同名词条\n\n来自" + slug + "。\n\n## 档案\n- [本名] 同名词条\n\n## 背景\n- 初始内容\n",
		}}}
		raw, err := team.release(nil)
		if err != nil {
			t.Fatal(err)
		}
		bundle, err := buildLocalNonokaBundle(app, raw, NonokaPackageInput{
			TeamSlug: slug, TeamName: "团队" + slug, Subjects: 1, SHA256: sha256Hex(raw),
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := applyNonokaBundleBytes(work, slots, bundle, "", ""); err != nil {
			t.Fatal(err)
		}
	}
	before, err := readNonokaState(slots)
	if err != nil || before.Active != "team-a" || before.Previous != "team-b" || !cleanupPreview(t, work, slots)["team-b"].CanClean {
		t.Fatalf("expected A active and an unmodified B: %v", err)
	}
	a, b := before.Slots["team-a"], before.Slots["team-b"]
	open := func(slot string) (string, LocalEntry) {
		t.Helper()
		s := &shellService{}
		list, err := s.ListLocalEntries(slot)
		if err != nil || len(list.Entries) != 1 || list.LibraryKey == "" || (slot != "" && list.Label != before.Slots[slot].Label) {
			t.Fatalf("open %q: %+v, %v", slot, list, err)
		}
		entry, err := s.ReadLocalEntry(slot, list.LibraryKey, list.Entries[0].ID)
		if err != nil {
			t.Fatal(err)
		}
		return list.LibraryKey, entry
	}
	shell := &shellService{}
	edit := func(slug, change string) (string, LocalEntry) {
		t.Helper()
		slot := "team-" + slug
		key, entry := open(slot)
		if entry.Intro != "来自"+slug+"。" {
			t.Fatalf("wrong entry for %s: %s", slot, entry.Intro)
		}
		result, err := shell.SaveLocalEntry(LocalEntrySaveInput{
			SlotName: slot, LibraryKey: key, ID: entry.ID, Version: entry.Version,
			Content: strings.Replace(entry.Content, "初始内容", change, 1),
		})
		if err != nil || result.State != "saved" || !strings.Contains(result.Entry.Content, change) {
			t.Fatalf("save %s: %s, %v", slot, result.State, err)
		}
		return key, result.Entry
	}

	keyA, savedA := edit("a", "正在使用的改动")
	working := editorInventory(t, work)
	pid := writeLocalFixture(t, work+".run", strconv.Itoa(os.Getpid())+".json", []byte("{}"))
	if working == a.Inventory || checkNonokaIdle(work) == nil {
		t.Fatal("expected a busy working library with outstanding changes")
	}
	keyB, savedB := edit("b", "仅在副本修改")
	if key, reopened := open("team-b"); keyA == keyB || key != keyB || reopened != savedB {
		t.Fatal("edited copy lost its identity or contents on reopening")
	}
	after, err := readNonokaState(slots)
	if err != nil || after.Active != before.Active || after.Previous != before.Previous ||
		editorInventory(t, work) != working || editorInventory(t, a.Path) != a.Inventory ||
		editorInventory(t, a.BasePath) != a.Inventory || editorInventory(t, b.BasePath) != b.Inventory {
		t.Fatalf("editing B changed the current selection, A, or an original archive: %v", err)
	}
	modified := after.Slots["team-b"]
	item := cleanupPreview(t, work, slots)["team-b"]
	if modified.DirtySavedAt == "" || modified.Inventory == b.Inventory || editorInventory(t, b.Path) != modified.Inventory ||
		!item.Modified || !item.CanDelete || item.CanClean {
		t.Fatalf("edited B missing or not protected from automatic cleanup: %+v", item)
	}

	// Only an explicit switch from the home page should update the working library.
	if err := os.Remove(pid); err != nil {
		t.Fatal(err)
	}
	switched, err := shell.SwitchNonokaSlot("team-b")
	if err != nil || switched.Active != "team-b" || switched.Previous != "team-a" || !switched.SavedPreviousEdits ||
		editorInventory(t, work) != modified.Inventory || editorInventory(t, a.Path) != working {
		t.Fatalf("switch lost changes: %+v, %v", switched, err)
	}
	if key, current := open(""); key != keyB || current != savedB {
		t.Fatal("the working library does not contain the changes made to B")
	}
	if key, archived := open("team-a"); key != keyA || archived != savedA {
		t.Fatal("switching to B lost A's previous edits")
	}
}
