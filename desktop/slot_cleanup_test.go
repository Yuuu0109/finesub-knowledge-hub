package main

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Install through the normal import path so the records, manifest and stored
// inventories are exactly the ones cleanup sees after a real switch.
func installCleanupCopies(t *testing.T) (string, string) {
	t.Helper()
	root := t.TempDir()
	work, slots := filepath.Join(root, "knowledge"), filepath.Join(root, "slots")
	if err := writePrivateFile(filepath.Join(work, "knowledge.sqlite"), []byte(sqliteHeaderMagic+"personal")); err != nil {
		t.Fatal(err)
	}
	for _, slug := range []string{"a", "b"} {
		raw, sum := buildTestNonokaBundle(t, slug, map[string]string{"common/词条.md": slug}, slug, slug, "v1")
		if _, err := applyNonokaBundleBytes(work, slots, raw, sum, ""); err != nil {
			t.Fatal(err)
		}
	}
	return work, slots
}

func cleanupPreview(t *testing.T, work, slots string) map[string]NonokaStorageItem {
	t.Helper()
	state, err := readNonokaState(slots)
	if err != nil {
		t.Fatal(err)
	}
	view, err := scanNonokaStorage(work, slots, state)
	if err != nil {
		t.Fatal(err)
	}
	items := make(map[string]NonokaStorageItem)
	for _, item := range view.Slots {
		items[item.Name] = item
	}
	return items
}

func cleanupItem(item NonokaStorageItem) NonokaCleanupItem {
	return NonokaCleanupItem{Name: item.Name, Revision: item.Revision}
}

func TestNonokaCleanupQuickRefreshesState(t *testing.T) {
	work, slots := installCleanupCopies(t)
	if _, err := switchNonokaSlotInternal(work, slots, "personal"); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(work, "knowledge.sqlite")
	edited := []byte(sqliteHeaderMagic + "unsaved work")
	if err := os.WriteFile(db, edited, 0600); err != nil {
		t.Fatal(err)
	}
	items := cleanupPreview(t, work, slots)
	a, b := items["team-a"], items["team-b"]
	if !a.CanClean || !b.CanClean || !b.Previous || a.Bytes == 0 || b.Bytes == 0 {
		t.Fatalf("unexpected cleanup candidates: %+v", items)
	}
	req := NonokaCleanupRequest{Quick: true, Items: []NonokaCleanupItem{cleanupItem(a), cleanupItem(b)}}
	result, err := removeNonokaCopies(work, slots, req)
	if err != nil || result.Removed != 2 || result.FreedBytes != a.Bytes+b.Bytes || result.Warning != "" {
		t.Fatalf("cleanup: %+v, %v", result, err)
	}
	for _, item := range req.Items {
		if _, err := os.Lstat(filepath.Join(slots, item.Name)); !os.IsNotExist(err) {
			t.Fatalf("copy still present: %s, %v", item.Name, err)
		}
	}
	status, err := buildNonokaStatus(work, slots)
	if err != nil || status.Active != "personal" || status.Previous != "" || len(status.Slots) != 1 || !status.HasUnsavedEdits {
		t.Fatalf("status after cleanup: %+v, %v", status, err)
	}
	if data, err := os.ReadFile(db); err != nil || !bytes.Equal(data, edited) {
		t.Fatalf("working database changed: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(slots, "personal", "live", "knowledge.sqlite")); err != nil || string(data) != sqliteHeaderMagic+"personal" {
		t.Fatalf("personal backup changed: %v", err)
	}
}

func TestNonokaCleanupModifiedCopyRequiresExplicitSelection(t *testing.T) {
	work, slots := installCleanupCopies(t)
	if err := os.WriteFile(filepath.Join(work, "rendered", "common", "词条.md"), []byte("local edits"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := switchNonokaSlotInternal(work, slots, "personal"); err != nil {
		t.Fatal(err)
	}
	items := cleanupPreview(t, work, slots)
	b := items["team-b"]
	if !b.Modified || !b.CanDelete || b.CanClean {
		t.Fatalf("edited copy: %+v", b)
	}
	req := NonokaCleanupRequest{Quick: true, Items: []NonokaCleanupItem{cleanupItem(b)}}
	if _, err := removeNonokaCopies(work, slots, req); err == nil {
		t.Fatal("quick cleanup accepted a locally edited copy")
	}
	req.Quick = false
	result, err := removeNonokaCopies(work, slots, req)
	if err != nil || result.Removed != 1 || result.FreedBytes != b.Bytes {
		t.Fatalf("explicit cleanup: %+v, %v", result, err)
	}
	remaining := cleanupPreview(t, work, slots)
	if len(remaining) != 2 || !remaining["personal"].Active || !remaining["team-a"].CanClean {
		t.Fatalf("unexpected remaining copies: %+v", remaining)
	}
}

func TestNonokaCleanupRejectsWholeBatch(t *testing.T) {
	work, slots := installCleanupCopies(t)
	items := cleanupPreview(t, work, slots)
	a := cleanupItem(items["team-a"])
	stateFile := filepath.Join(slots, nonokaStateFile)
	before, err := os.ReadFile(stateFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		last NonokaCleanupItem
	}{
		{"active", cleanupItem(items["team-b"])},
		{"personal", cleanupItem(items["personal"])},
		{"unknown", NonokaCleanupItem{Name: "missing", Revision: a.Revision}},
		{"traversal", NonokaCleanupItem{Name: "../knowledge", Revision: a.Revision}},
		{"duplicate", a},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := NonokaCleanupRequest{Items: []NonokaCleanupItem{a, tc.last}}
			if _, err := removeNonokaCopies(work, slots, req); err == nil {
				t.Fatal("accepted invalid batch")
			}
			if after, err := os.ReadFile(stateFile); err != nil || !bytes.Equal(before, after) {
				t.Fatalf("invalid batch changed saved list: %v", err)
			}
			for _, dir := range []string{
				work, filepath.Join(slots, "team-a", "live"), filepath.Join(slots, "team-b", "live"),
				filepath.Join(slots, "personal", "live"),
			} {
				if _, err := os.Stat(filepath.Join(dir, "knowledge.sqlite")); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestNonokaCleanupRechecksLockAndRevision(t *testing.T) {
	work, slots := installCleanupCopies(t)
	if _, err := switchNonokaSlotInternal(work, slots, "personal"); err != nil {
		t.Fatal(err)
	}
	items := cleanupPreview(t, work, slots)
	req := NonokaCleanupRequest{Items: []NonokaCleanupItem{cleanupItem(items["team-a"]), cleanupItem(items["team-b"])}}
	unlock, err := acquireLockFile(filepath.Join(slots, ".slots.lock"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = removeNonokaCopies(work, slots, req)
	unlock()
	if err == nil {
		t.Fatal("ignored another writer")
	}
	// Replace the second copy with another valid bundle of exactly the same
	// size. Both remain deletable, but the old confirmation must expire.
	raw, sum := buildTestNonokaBundle(t, "b", map[string]string{"common/词条.md": "x"}, "b", "b", "v1")
	if _, err := applyNonokaBundleBytes(work, slots, raw, sum, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := switchNonokaSlotInternal(work, slots, "personal"); err != nil {
		t.Fatal(err)
	}
	b := cleanupPreview(t, work, slots)["team-b"]
	if !b.CanClean || b.Bytes != items["team-b"].Bytes || b.Revision == items["team-b"].Revision {
		t.Fatalf("expected updated, still removable copy: %+v", b)
	}
	if _, err := removeNonokaCopies(work, slots, req); err == nil {
		t.Fatal("accepted stale preview")
	}
	path := filepath.Join(slots, "team-b", "live", "rendered", "common", "词条.md")
	if got, err := os.ReadFile(path); err != nil || string(got) != "x" {
		t.Fatalf("lost the edited file: %v", err)
	}
	after := cleanupPreview(t, work, slots)
	if len(after) != 3 || !after["team-a"].CanClean || !after["team-b"].Previous {
		t.Fatalf("partial cleanup: %+v", after)
	}
}

func TestNonokaCleanupRollsBackOnWindowsFileLocks(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("only Windows blocks renaming an open directory")
	}
	work, slots := installCleanupCopies(t)
	if _, err := switchNonokaSlotInternal(work, slots, "personal"); err != nil {
		t.Fatal(err)
	}
	items := cleanupPreview(t, work, slots)
	req := NonokaCleanupRequest{Items: []NonokaCleanupItem{cleanupItem(items["team-a"]), cleanupItem(items["team-b"])}}
	// os.Open on Windows shares reads and writes but not deletion or renaming.
	// Block the second move, then block the state commit after both moves.
	for _, locked := range []string{"team-b", nonokaStateFile} {
		t.Run(locked, func(t *testing.T) {
			open, err := os.Open(filepath.Join(slots, locked))
			if err != nil {
				t.Fatal(err)
			}
			result, err := removeNonokaCopies(work, slots, req)
			open.Close()
			if err == nil || result.Removed != 0 || result.FreedBytes != 0 {
				t.Fatalf("expected rollback: %+v, %v", result, err)
			}
			if locked == "team-b" && !strings.Contains(err.Error(), "“b”") {
				t.Fatalf("expected second move to fail: %v", err)
			}
			after := cleanupPreview(t, work, slots)
			if len(after) != 3 || !after["team-b"].Previous || !after["personal"].Active {
				t.Fatalf("selection changed: %+v", after)
			}
			for _, item := range req.Items {
				if !after[item.Name].CanClean || after[item.Name].Revision != item.Revision {
					t.Fatalf("copy not restored: %+v", after[item.Name])
				}
			}
			if pending, err := filepath.Glob(filepath.Join(slots, ".cleanup-*")); err != nil || len(pending) != 0 {
				t.Fatalf("cleanup staging area not empty: %v, %v", pending, err)
			}
		})
	}
}
