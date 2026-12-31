package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func TestNonokaStorageEmptyReadOnly(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "empty", "nonoka-slots")
	prev := nonokaSlotsDirOv
	nonokaSlotsDirOv = dir
	t.Cleanup(func() { nonokaSlotsDirOv = prev })
	view, err := (&shellService{}).NonokaStorage()
	if err != nil || view.SlotsDir != dir || view.Slots == nil || len(view.Slots) != 0 || view.TotalBytes != 0 {
		t.Fatalf("empty profile: %+v, %v", view, err)
	}
	if _, err := os.Lstat(filepath.Dir(dir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("storage inspection created a directory: %v", err)
	}
}

func storageFixture(t *testing.T) (work, slots string, st NonokaSlotsState) {
	t.Helper()
	root := t.TempDir()
	work, slots = filepath.Join(root, "working"), filepath.Join(root, "nonoka-slots")
	writeLocalFixture(t, work, "knowledge.sqlite", []byte(sqliteHeaderMagic+"personal"))
	bundle, sha := buildTestNonokaBundle(t, "test", map[string]string{"common/测试.md": "词条"}, "test", "测试库", "v1")
	if _, err := applyNonokaBundleBytes(work, slots, bundle, sha, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := switchNonokaSlotInternal(work, slots, "personal"); err != nil {
		t.Fatal(err)
	}
	st, err := readNonokaState(slots)
	if err != nil {
		t.Fatal(err)
	}
	return work, slots, st
}

func TestNonokaStorageSizesAndProtection(t *testing.T) {
	work, slots, st := storageFixture(t)
	saved := st.Slots["team-test"]
	statePath := filepath.Join(slots, nonokaStateFile)
	before, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	// None of these belong to a registered copy.
	writeLocalFixture(t, slots, "other/untracked", []byte("ignored"))
	writeLocalFixture(t, work, "glossary/keep", []byte("ignored"))
	manifest, err := os.Stat(filepath.Join(saved.BasePath, "finesub-review-team-manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	view, err := scanNonokaStorage(work, slots, st)
	if err != nil || len(view.Slots) != 2 {
		t.Fatalf("%+v: %v", view, err)
	}
	p, team := view.Slots[0], view.Slots[1]
	wantLive := int64(len(sqliteHeaderMagic + "test" + "词条"))
	if p.Name != "personal" || !p.Active || p.CanDelete || p.CanClean || p.Files != 1 ||
		p.Bytes != int64(len(sqliteHeaderMagic+"personal")) || p.BaseBytes != 0 || p.Reason == "" ||
		team.Name != "team-test" || !team.Previous || team.ReleaseName != "v1" || team.Label != "测试库" ||
		team.Files != 5 || team.LiveBytes != wantLive || team.BaseBytes != wantLive+manifest.Size() ||
		team.Bytes != team.LiveBytes+team.BaseBytes || team.Modified || !team.CanDelete || !team.CanClean ||
		team.Revision == "" || team.Incomplete || view.TotalBytes != p.Bytes+team.Bytes {
		t.Fatalf("unexpected storage results: %+v", view)
	}
	if after, err := os.ReadFile(statePath); err != nil || !bytes.Equal(before, after) {
		t.Fatalf("scan rewrote state: %v", err)
	}

	// Older CLI records can carry the legacy inventory digest.
	saved.InventoryVersion = 0
	saved.Inventory = legacyPythonInventory(map[string]string{
		"knowledge.sqlite":      sha256Hex([]byte(sqliteHeaderMagic + "test")),
		"rendered/common/测试.md": sha256Hex([]byte("词条")),
	})
	st.Slots[team.Name] = saved
	if got := storageTeam(t, work, slots, st); !got.CanClean || st.Slots[team.Name].Inventory != saved.Inventory {
		t.Fatalf("legacy record rejected or changed: %+v", got)
	}
	for _, kind := range []string{"merged", "local", "team"} {
		saved.Kind = kind
		if kind == "team" {
			saved.DirtySavedAt = "2099-10-01T00:00:00Z"
		}
		st.Slots[team.Name] = saved
		got := storageTeam(t, work, slots, st)
		if got.CanClean || !got.CanDelete || got.Reason == "" || got.Revision == team.Revision {
			t.Fatalf("expected explicit deletion only: %+v", got)
		}
		if kind == "team" && (!got.Modified || got.UpdatedAt != saved.DirtySavedAt) {
			t.Fatalf("missing local edit metadata: %+v", got)
		}
	}
}

func storageTeam(t *testing.T, work, slots string, st NonokaSlotsState) NonokaStorageItem {
	t.Helper()
	view, err := scanNonokaStorage(work, slots, st)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range view.Slots {
		if item.Name == "team-test" {
			return item
		}
	}
	t.Fatal("missing team copy")
	return NonokaStorageItem{}
}

func TestNonokaStorageRejectsUnsafeCopies(t *testing.T) {
	for _, problem := range []string{"unknown current", "current with missing work", "external path", "working overlap", "shared path", "missing database", "changed original", "unrecorded edit", "extra file", "symlink"} {
		t.Run(problem, func(t *testing.T) {
			work, slots, st := storageFixture(t)
			rec := st.Slots["team-test"]
			switch problem {
			case "unknown current":
				st.Active = "missing"
			case "current with missing work":
				st.Active = "team-test"
				work = filepath.Join(t.TempDir(), "absent")
			case "external path":
				rec.Path = work
				st.Slots["team-test"] = rec
			case "working overlap":
				work = rec.BasePath
			case "shared path":
				st.Slots["alias"] = NonokaSlotRecord{Path: filepath.Join(rec.Path, "rendered")}
			case "missing database":
				if err := os.Remove(filepath.Join(rec.BasePath, "knowledge.sqlite")); err != nil {
					t.Fatal(err)
				}
			case "changed original":
				writeLocalFixture(t, rec.BasePath, "rendered/common/测试.md", []byte("改动"))
			case "unrecorded edit":
				writeLocalFixture(t, rec.Path, "rendered/common/测试.md", []byte("改动"))
			case "extra file":
				writeLocalFixture(t, rec.Path, "keep.txt", []byte("extra"))
			case "symlink":
				link := filepath.Join(rec.Path, "rendered", "outside")
				if err := os.Symlink(work, link); err != nil {
					if runtime.GOOS != "windows" {
						t.Skipf("symlink unavailable: %v", err)
					}
					// A Windows directory junction does not require Developer Mode.
					cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command",
						"New-Item -ItemType Junction -Path $env:TEST_LINK -Target $env:TEST_TARGET -ErrorAction Stop")
					cmd.Env = append(os.Environ(), "TEST_LINK="+link, "TEST_TARGET="+work)
					if out, err := cmd.CombinedOutput(); err != nil {
						t.Skipf("junction unavailable: %v: %s", err, out)
					}
				}
			}
			got := storageTeam(t, work, slots, st)
			if got.CanDelete || got.CanClean || got.Reason == "" || got.Revision != "" {
				t.Fatalf("unsafe item enabled: %+v", got)
			}
			if problem == "extra file" && (!got.Incomplete || got.Bytes != 0 || got.Files != 0) {
				t.Fatalf("partial size reported: %+v", got)
			}
		})
	}
}
