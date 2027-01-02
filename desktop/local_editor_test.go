package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func savedEditorFixture(t *testing.T) (localEditorLibrary, string, NonokaSlotsState) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("APPDATA", root)
	oldConfig, oldSlots := localConfigDir, nonokaSlotsDirOv
	t.Cleanup(func() { localConfigDir, nonokaSlotsDirOv = oldConfig, oldSlots })
	work, slots, st := storageFixture(t)
	localConfigDir, nonokaSlotsDirOv = root, slots
	if err := saveLocalConfigLocked(LocalConfig{NonokaDir: work}); err != nil {
		t.Fatal(err)
	}
	lib, err := resolveEditorLibrary("team-test")
	if err != nil {
		t.Fatal(err)
	}
	return lib, work, st
}

func savedEditorCandidate(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeLocalFixture(t, dir, "knowledge.sqlite", []byte(sqliteHeaderMagic+"edited"))
	writeLocalFixture(t, dir, "rendered/common/测试.md", []byte("# 测试\n已编辑"))
	return dir
}

func TestLocalEditorSavedIndependentOfWorkingLock(t *testing.T) {
	lib, work, st := savedEditorFixture(t)
	original := st.Slots[lib.slotName]
	resolvedWork, err := filepath.EvalSymlinks(work)
	if err != nil {
		t.Fatal(err)
	}
	active, err := resolveEditorLibrary(st.Active)
	if err != nil || active.dir != resolvedWork || active.savedLive != "" || active.key("db") == lib.key("db") {
		t.Fatal("active slot must use the working library with its own draft key", err)
	}
	stateFile := filepath.Join(lib.slots, nonokaStateFile)
	data, err := os.ReadFile(stateFile)
	if err != nil {
		t.Fatal(err)
	}
	data = bytes.Replace(data, []byte(`"team-test": {`), []byte(`"team-test": {"extra":9007199254740993,`), 1)
	if err := os.WriteFile(stateFile, data, 0600); err != nil {
		t.Fatal(err)
	}
	candidate := savedEditorCandidate(t)
	unlock, err := acquireLockFile(work + ".lock")
	if err != nil {
		t.Fatal(err)
	}
	err = lib.commit(candidate, lib.inventory)
	unlock()
	if err != nil {
		t.Fatal("saved slot depended on the running library lock", err)
	}
	after, err := readNonokaState(lib.slots)
	if err != nil || after.Active != st.Active || after.Previous != st.Previous || after.Slots[st.Active].Inventory != st.Slots[st.Active].Inventory {
		t.Fatal("selection or other slot changed", err)
	}
	if raw, err := os.ReadFile(stateFile); err != nil || !bytes.Contains(raw, []byte("9007199254740993")) {
		t.Fatal("slot extensions were lost", err)
	}
	got := after.Slots[lib.slotName]
	if got.Path != original.Path || got.BasePath != original.BasePath {
		t.Fatal("saving a registered copy changed its stored paths")
	}
	if got.Inventory == original.Inventory || got.InventoryVersion != nonokaInventoryVersion || got.DirtySavedAt == "" || got.BundleSHA256 != original.BundleSHA256 {
		t.Fatal("missing save metadata")
	}
	if base, err := inventoryKnowledge(original.BasePath); err != nil || base != original.Inventory {
		t.Fatal("base was modified", err)
	}
	if item := storageTeam(t, work, lib.slots, after); item.CanClean || !item.CanDelete || !item.Modified || item.Incomplete {
		t.Fatalf("incorrect cleanup protection: %+v", item)
	}
	if _, err := switchNonokaSlotInternal(work, lib.slots, lib.slotName); err != nil {
		t.Fatal(err)
	}
	if current, err := currentEditorLibrary(); err != nil || current.key("db") != lib.key("db") {
		t.Fatal("draft identity changed after activation", err)
	}
	if actual, err := inventoryKnowledge(work); err != nil || actual != got.Inventory {
		t.Fatal("explicit switch did not restore the edited slot", err)
	}
	if personal, err := resolveEditorLibrary("personal"); err != nil || personal.key("db") != active.key("db") {
		t.Fatal("personal draft did not follow its saved copy", err)
	}
}

func TestLocalEditorSavedRejectsUnsafeAndStaleTargets(t *testing.T) {
	lib, work, st := savedEditorFixture(t)
	for _, name := range []string{"../personal", "team-test/live", "team-test.", "missing", work} {
		if _, err := resolveEditorLibrary(name); err == nil {
			t.Fatalf("accepted invalid name %q", name)
		}
	}
	candidate := savedEditorCandidate(t)
	unlock, err := acquireLockFile(filepath.Join(lib.slots, ".slots.lock"))
	if err != nil {
		t.Fatal(err)
	}
	err = lib.commit(candidate, lib.inventory)
	unlock()
	if err == nil {
		t.Fatal("saved slot bypassed the slot lock")
	}
	original := st.Slots[lib.slotName]
	for _, problem := range []string{"outside", "shared", "overlap", "stale", "switched"} {
		st.Active = "personal"
		delete(st.Slots, "alias")
		rec := original
		switch problem {
		case "outside":
			rec.Path = work
		case "shared":
			st.Slots["alias"] = original
		case "overlap":
			rec.Path = rec.BasePath // live already exists
		case "stale":
			rec.Inventory = "another snapshot"
		case "switched":
			st.Active = lib.slotName
		}
		st.Slots[lib.slotName] = rec
		if err := writeNonokaState(lib.slots, st); err != nil {
			t.Fatal(err)
		}
		if err := lib.commit(candidate, lib.inventory); err == nil {
			t.Fatal("accepted unsafe slot", problem)
		}
	}
	if actual, err := inventoryKnowledge(lib.dir); err != nil || actual != lib.inventory {
		t.Fatal("a failed save modified the slot", err)
	}
}

func TestLocalEditorSavedCreatesLiveFromOriginal(t *testing.T) {
	work, st := editorFixture(t)
	base := filepath.Join(work.slots, "team-b", "base")
	if err := copyKnowledgePayload(work.dir, base); err != nil {
		t.Fatal(err)
	}
	st.Slots["team-b"] = NonokaSlotRecord{Kind: "team", Path: base, Inventory: st.Slots[st.Active].Inventory}
	if err := writeNonokaState(work.slots, st); err != nil {
		t.Fatal(err)
	}
	lib, err := resolveEditorLibrary("team-b")
	if err != nil {
		t.Fatal(err)
	}
	if err := lib.commit(savedEditorCandidate(t), lib.inventory); err != nil {
		t.Fatal(err)
	}
	after, err := readNonokaState(work.slots)
	got := after.Slots["team-b"]
	if err != nil || got.Path != filepath.Join(work.slots, "team-b", "live") || got.BasePath != base || !hasNonokaDatabase(got.Path) {
		t.Fatal("did not create a live copy", err)
	}
	if digest, err := inventoryKnowledge(base); err != nil || digest != lib.inventory {
		t.Fatal("original library changed", err)
	}
}

func TestLocalEditorSavedStateRaceRollsBackPayload(t *testing.T) {
	lib, _, st := savedEditorFixture(t)
	save, err := lib.prepareSavedUpdate("new inventory")
	if err != nil {
		t.Fatal(err)
	}
	st.Previous = ""
	if err := writeNonokaState(lib.slots, st); err != nil {
		t.Fatal(err)
	}
	err = replaceKnowledgePayload(savedEditorCandidate(t), lib.savedLive, save)
	if !errors.Is(err, errEditorChanged) {
		t.Fatal("stale state was accepted", err)
	}
	if digest, err := inventoryKnowledge(lib.dir); err != nil || digest != lib.inventory {
		t.Fatal("payload did not roll back", err)
	}
	if current, err := readNonokaState(lib.slots); err != nil || current.Previous != "" {
		t.Fatal("concurrent state change was overwritten", err)
	}
}

func editorFixture(t *testing.T) (localEditorLibrary, NonokaSlotsState) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("APPDATA", root)
	oldConfig, oldSlots, oldRun := localConfigDir, nonokaSlotsDirOv, runLocalEditorAdapter
	localConfigDir = filepath.Join(root, "profile")
	nonokaSlotsDirOv = filepath.Join(localConfigDir, "nonoka-slots")
	t.Cleanup(func() {
		localConfigDir, nonokaSlotsDirOv, runLocalEditorAdapter = oldConfig, oldSlots, oldRun
	})
	dir := filepath.Join(root, "正在使用")
	writeLocalFixture(t, dir, "knowledge.sqlite", []byte(sqliteHeaderMagic+"original"))
	writeLocalFixture(t, dir, "rendered/common/示例.md", []byte("# 示例\n原文"))
	writeLocalFixture(t, dir, "glossary/keep", []byte("keep"))
	if err := saveLocalConfigLocked(LocalConfig{NonokaDir: dir}); err != nil {
		t.Fatal(err)
	}
	live := filepath.Join(nonokaSlotsDirOv, "team-a", "live")
	if err := copyKnowledgePayload(dir, live); err != nil {
		t.Fatal(err)
	}
	before, err := inventoryKnowledge(dir)
	if err != nil {
		t.Fatal(err)
	}
	st := NonokaSlotsState{Format: nonokaStateFormat, Active: "team-a", Slots: map[string]NonokaSlotRecord{
		"team-a": {Path: live, Label: "示例库", BundleSHA256: "bundle-a", Inventory: before},
		"team-b": {Path: filepath.Join(nonokaSlotsDirOv, "team-b", "live")},
	}}
	if err := writeNonokaState(nonokaSlotsDirOv, st); err != nil {
		t.Fatal(err)
	}
	lib, err := currentEditorLibrary()
	if err != nil {
		t.Fatal(err)
	}
	return lib, st
}

func TestLocalEditorIdentityAndWriteGuards(t *testing.T) {
	lib, st := editorFixture(t)
	original := st.Slots[st.Active]
	before := original.Inventory
	candidate := filepath.Join(t.TempDir(), "knowledge")
	writeLocalFixture(t, candidate, "knowledge.sqlite", []byte(sqliteHeaderMagic+"changed"))
	writeLocalFixture(t, candidate, "rendered/common/示例.md", []byte("# 示例\n新内容"))
	for _, path := range []string{lib.dir + ".lock", filepath.Join(lib.slots, ".slots.lock")} {
		unlock, err := acquireLockFile(path)
		if err != nil {
			t.Fatal(err)
		}
		err = lib.commit(candidate, before)
		unlock()
		if err == nil {
			t.Fatal("ignored external write lock", path)
		}
	}
	st.Active = "team-b"
	if err := writeNonokaState(lib.slots, st); err != nil {
		t.Fatal(err)
	}
	if err := lib.commit(candidate, before); !errors.Is(err, errEditorSwitched) {
		t.Fatal("old editor survived slot switch", err)
	}
	st.Active = "team-a"
	original.LocalLabel = "新显示名"
	st.Slots[st.Active] = original
	if err := writeNonokaState(lib.slots, st); err != nil {
		t.Fatal(err)
	}
	renamed, err := currentEditorLibrary()
	if err != nil || renamed.label != original.LocalLabel || renamed.key("a") != lib.key("a") || renamed.key("b") == lib.key("a") {
		t.Fatal("identity must follow the library, not its display name", err)
	}
	if got, err := inventoryKnowledge(lib.dir); err != nil || got != before {
		t.Fatal("failed writes modified the original", err)
	}
	if err := saveLocalConfigLocked(LocalConfig{NonokaDir: original.Path}); err != nil {
		t.Fatal(err)
	}
	if _, err := currentEditorLibrary(); err == nil {
		t.Fatal("managed backup accepted as a working library")
	}
}

func TestLocalEditorWorksWithoutSavedCopies(t *testing.T) {
	lib, st := editorFixture(t)
	nonokaSlotsDirOv = filepath.Join(localConfigDir, "empty-slots")
	work, err := currentEditorLibrary()
	if err != nil || work.dir != lib.dir || work.key("a") == lib.key("a") {
		t.Fatal("wrong identity without an active slot", err)
	}
	candidate := filepath.Join(t.TempDir(), "knowledge")
	writeLocalFixture(t, candidate, "knowledge.sqlite", []byte(sqliteHeaderMagic+"updated"))
	writeLocalFixture(t, candidate, "rendered/common/示例.md", []byte("# 示例\n新内容"))
	if err := work.commit(candidate, st.Slots[st.Active].Inventory); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(work.slots, nonokaStateFile)); !os.IsNotExist(err) {
		t.Fatal("editing invented a saved copy")
	}
}

func TestLocalEditorDraftSurvivesFirstPersonalBackup(t *testing.T) {
	root := t.TempDir()
	t.Setenv("APPDATA", root)
	oldConfig, oldSlots := localConfigDir, nonokaSlotsDirOv
	localConfigDir, nonokaSlotsDirOv = filepath.Join(root, "profile"), filepath.Join(root, "slots")
	t.Cleanup(func() { localConfigDir, nonokaSlotsDirOv = oldConfig, oldSlots })
	work := defaultNonokaKnowledgeDir()
	writeLocalFixture(t, work, "knowledge.sqlite", []byte(sqliteHeaderMagic+"first personal library"))
	initial, err := currentEditorLibrary()
	if err != nil {
		t.Fatal(err)
	}
	key := initial.key("first-db")
	bundle, hash := buildTestNonokaBundle(t, "team", nil, "example", "示例", "发布版")
	res, err := applyNonokaBundleBytes(work, nonokaSlotsDirOv, bundle, hash, "")
	if err != nil || !res.BackedUpPersonal {
		t.Fatal("first switch failed to back up personal library", err)
	}
	if team, err := currentEditorLibrary(); err != nil || team.key("first-db") == key {
		t.Fatal("draft leaked into a different slot", err)
	}
	if _, err := switchNonokaSlotInternal(work, nonokaSlotsDirOv, "personal"); err != nil {
		t.Fatal(err)
	}
	personal, err := currentEditorLibrary()
	if err != nil || personal.key("first-db") != key || personal.key("another-db") == key {
		t.Fatal("first backup lost its draft or accepted a different database", err)
	}
	st, err := readNonokaState(nonokaSlotsDirOv)
	if err != nil {
		t.Fatal(err)
	}
	st.Active = ""
	if err := writeNonokaState(nonokaSlotsDirOv, st); err != nil {
		t.Fatal(err)
	}
	if unselected, err := currentEditorLibrary(); err != nil || unselected.key("first-db") == key {
		t.Fatal("an unrelated working library inherited an unselected personal draft", err)
	}
}

func TestLocalEditorSavesOnlyVerifiedSnapshots(t *testing.T) {
	lib, st := editorFixture(t)
	svc := &shellService{}
	entry := LocalEntry{ID: "example", Name: "示例", Category: "common", Content: "# 示例\n原文"}
	entry.Version = sha256Hex([]byte(entry.Content))
	before := st.Slots[st.Active].Inventory
	state := "confirm"
	var race bool
	runLocalEditorAdapter = func(_, tmp, _ string, input any) error {
		request := input.(map[string]any)
		reply := localEditorReply{LibraryID: "database"}
		switch request["operation"] {
		case "editor_list":
			reply.Entries = []LocalEntry{{ID: entry.ID, Name: entry.Name, Category: entry.Category}}
			reply.ReadOnlyReason = "示例只读原因"
		case "editor_read":
			reply.LocalEntry = entry
		case "editor_save":
			source := filepath.Dir(request["source"].(string))
			if source == lib.dir || !storagePathsOverlap(source, tmp) {
				t.Fatal("save adapter received the live library")
			}
			reply.State, reply.Entry = state, entry
			if state == "saved" {
				reply.Entry.Content = request["content"].(string)
				reply.Entry.Version = sha256Hex([]byte(reply.Entry.Content))
				if race {
					entry.Content = "# 示例\n其他程序的新内容"
					entry.Version = sha256Hex([]byte(entry.Content))
					writeLocalFixture(t, lib.dir, "rendered/common/示例.md", []byte(entry.Content))
				}
				writeLocalFixture(t, tmp, "knowledge/knowledge.sqlite", []byte(sqliteHeaderMagic+"edited"))
				writeLocalFixture(t, tmp, "knowledge/rendered/common/示例.md", []byte(reply.Entry.Content))
			}
		default:
			t.Fatal("unexpected editor request")
		}
		raw, err := json.Marshal(reply)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(tmp, "editor.json"), raw, 0600)
	}
	list, err := svc.ListLocalEntries("")
	if err != nil || len(list.Entries) != 1 || list.ReadOnlyReason == "" || list.Label != "示例库" {
		t.Fatal(list, err)
	}
	if _, err := svc.ReadLocalEntry("", lib.key("other"), entry.ID); !errors.Is(err, errEditorSwitched) {
		t.Fatal("different database accepted", err)
	}
	got, err := svc.ReadLocalEntry("", list.LibraryKey, entry.ID)
	if err != nil || got != entry {
		t.Fatal(got, err)
	}
	edit := LocalEntrySaveInput{LibraryKey: list.LibraryKey, ID: entry.ID, Content: "# 示例\n编辑", Version: entry.Version}
	for _, state = range []string{"confirm", "conflict"} {
		result, err := svc.SaveLocalEntry(edit)
		if err != nil || result.State != state || result.Entry != entry {
			t.Fatal(result, err)
		}
		if inventory, err := inventoryKnowledge(lib.dir); err != nil || inventory != before {
			t.Fatal("live library changed without a successful save", err)
		}
	}
	state, race = "saved", true
	result, err := svc.SaveLocalEntry(edit)
	if err != nil || result.State != "conflict" || result.Entry != entry || result.Entry.Version == edit.Version {
		t.Fatal("did not return the concurrent edit", result, err)
	}
	race = false
	edit.Version = entry.Version
	result, err = svc.SaveLocalEntry(edit)
	if err != nil || result.State != "saved" || result.Entry.Content != edit.Content {
		t.Fatal("valid edit not saved", result, err)
	}
	if content, err := os.ReadFile(filepath.Join(lib.dir, "rendered", "common", "示例.md")); err != nil || string(content) != edit.Content {
		t.Fatal("rendered content not updated", err)
	}
	if content, err := os.ReadFile(filepath.Join(lib.dir, "glossary", "keep")); err != nil || string(content) != "keep" {
		t.Fatal("glossary changed", err)
	}
	if saved, err := inventoryKnowledge(st.Slots[st.Active].Path); err != nil || saved != before {
		t.Fatal("saved slot was modified", err)
	}
	if status, err := svc.NonokaStatus(); err != nil || !status.HasUnsavedEdits {
		t.Fatal("slot switching will discard edits", err)
	}
}

func TestLocalEditorRejectsInvalidInputBeforeCallingEngine(t *testing.T) {
	lib, _ := editorFixture(t)
	runLocalEditorAdapter = func(_, _, _ string, _ any) error {
		t.Fatal("unsafe input reached adapter")
		return nil
	}
	input := LocalEntrySaveInput{LibraryKey: lib.key("id"), ID: "example", Version: "base"}
	for _, text := range []string{"  \n", strings.Repeat("字", 333334)} {
		input.Content = text
		if _, err := (&shellService{}).SaveLocalEntry(input); err == nil {
			t.Fatal("blank or oversized input accepted")
		}
	}
	input.Content = "# 示例"
	writeLocalFixture(t, lib.dir, "knowledge.sqlite-wal", []byte("pending"))
	if _, err := (&shellService{}).SaveLocalEntry(input); err == nil {
		t.Fatal("uncheckpointed WAL discarded")
	}
}

func TestLocalEditorReadInventoryStatCacheInvalidatesOnChange(t *testing.T) {
	lib, _, _ := savedEditorFixture(t)
	delete(editorInvCache, lib.dir)
	first, err := resolveEditorLibraryMode(lib.slotName, true)
	if err != nil || first.inventory == "" {
		t.Fatalf("first read resolve failed: %v", err)
	}
	cached, ok := editorInvCache[lib.dir]
	if !ok || cached.inventory != first.inventory || cached.statSig == "" {
		t.Fatalf("inventory cache not populated: %+v", cached)
	}
	// Second read resolve hits the stat cache without failing.
	second, err := resolveEditorLibraryMode(lib.slotName, true)
	if err != nil || second.inventory != first.inventory {
		t.Fatalf("cached read resolve failed: %v", err)
	}
	// Modifying a rendered file changes statSig and causes verification to fail against stale slot inventory.
	writeLocalFixture(t, lib.dir, "rendered/common/tampered.md", []byte("# 外部修改\n"))
	if _, err := resolveEditorLibraryMode(lib.slotName, true); err == nil {
		t.Fatal("stat cache failed to detect on-disk change")
	}
}

func TestLocalEditorDaemonClosesOnCopyFailure(t *testing.T) {
	closeEditorDaemon()
	t.Cleanup(closeEditorDaemon)
	released := false
	d := &editorDaemon{
		appDir: t.TempDir(), tempRoot: os.TempDir(), tmpDir: t.TempDir(),
		idle: time.NewTimer(time.Hour), release: func() { released = true },
	}
	editorDaemonMu.Lock()
	activeEditorDaemon = d
	editorDaemonMu.Unlock()
	_, err := runEditorDaemonRead(t.Context(), d.appDir, t.TempDir(), true, map[string]any{"operation": "editor_list"})
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected missing source database, got %v", err)
	}
	if activeEditorDaemon != nil || !released {
		t.Error("copy failure left a daemon running without an idle timer")
	}
	if _, err := os.Stat(d.tmpDir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("daemon temporary directory still exists: %v", err)
	}
}

func TestLocalEditorNativeFailedSnapshotsAreRemoved(t *testing.T) {
	app, work := nativeEditorFixture(t)
	// SQLite can back up an empty file, but the resulting snapshot has no
	// FineSub tables. Each retry must clean up before accepting more work.
	writeLocalFixture(t, work, "knowledge.sqlite", nil)
	for i := 1; i <= 3; i++ {
		_, err := runEditorDaemonRead(t.Context(), app, work, false, map[string]any{"operation": "editor_list"})
		if err == nil || !strings.Contains(err.Error(), "请选择 FineSub 或 Nonoka 的知识库文件") {
			t.Fatalf("expected snapshot validation failure, got %v", err)
		}
		editorDaemonMu.Lock()
		d := activeEditorDaemon
		editorDaemonMu.Unlock()
		if d == nil {
			t.Fatal("validation failure unexpectedly stopped the daemon")
		}
		snapshots, err := filepath.Glob(filepath.Join(d.tmpDir, "snap-*"))
		if err != nil || len(snapshots) != 0 {
			t.Errorf("attempt %d retained %v: %v", i, snapshots, err)
		}
	}
}

func blockedEditorDaemon(t *testing.T) io.Reader {
	t.Helper()
	// A fake daemon accepts the request and never sends a reply until killed.
	input, stdin := io.Pipe()
	stdout, output := io.Pipe()
	kill := func() {
		_ = input.Close()
		_ = output.Close()
	}
	closeEditorDaemon()
	t.Cleanup(closeEditorDaemon)
	t.Cleanup(kill)
	editorDaemonMu.Lock()
	activeEditorDaemon = &editorDaemon{
		appDir: filepath.Join(os.Getenv("APPDATA"), "Nonoka X"), tempRoot: os.TempDir(),
		stdin: stdin, stdout: bufio.NewReader(stdout), kill: kill,
	}
	editorDaemonMu.Unlock()
	return input
}

func TestLocalEditorShutdownCancelsActiveAndQueuedReads(t *testing.T) {
	_, _, st := savedEditorFixture(t)
	a := newNativeApp(&shellService{})
	defer a.appCancel()
	input := blockedEditorDaemon(t)
	results := make(chan error, 2)
	read := func(id string) {
		_, err := a.readEditorDocument(a.editorContext(), st.Active, "test-library", id)
		results <- err
	}
	go read("one")
	started := make(chan error, 1)
	go func() {
		_, err := bufio.NewReader(input).ReadBytes('\n')
		started <- err
	}()
	select {
	case err := <-started:
		if err != nil {
			t.Fatal(err)
		}
	case err := <-results:
		t.Fatalf("read failed before reaching the daemon: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("daemon did not receive the read request")
	}
	go read("two")
	// OnClosed cancels the app before synchronously closing the daemon.
	a.appCancel()
	closed := make(chan struct{})
	go func() {
		closeEditorDaemon()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("shutting down waited for a blocked read")
	}
	for range 2 {
		select {
		case err := <-results:
			if !errors.Is(err, context.Canceled) {
				t.Errorf("read retried or reopened the daemon after shutdown: %v", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("queued read did not finish")
		}
	}
}
