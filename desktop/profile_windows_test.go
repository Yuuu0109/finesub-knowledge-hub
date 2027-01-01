package main

import (
	"bytes"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func checkProfileFile(t *testing.T, path string, want []byte) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("unexpected profile file %s: %v", path, err)
	}
}

func checkProfileAbsent(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected no path at %s: %v", path, err)
	}
}

func TestWindowsProfileFreshInstallAndGeneration(t *testing.T) {
	root := t.TempDir()
	roaming, local := filepath.Join(root, "Roaming"), filepath.Join(root, "Local")
	t.Setenv("APPDATA", roaming)
	t.Setenv("LOCALAPPDATA", local)
	t.Setenv("MYGO_GENERATE", "")
	if err := prepareDesktopProfile(); err != nil {
		t.Fatal(err)
	}
	checkProfileAbsent(t, roaming)
	checkProfileAbsent(t, local)
	if defaultNonokaSlotsDir() != filepath.Join(roaming, "FineSub Knowledge Hub", "nonoka-slots") {
		t.Fatal(defaultNonokaSlotsDir())
	}

	t.Setenv("MYGO_GENERATE", "bindings.ts")
	old := filepath.Join(roaming, "FineSub Review")
	if err := os.MkdirAll(old, 0700); err != nil {
		t.Fatal(err)
	}
	if err := prepareDesktopProfile(); err != nil {
		t.Fatal(err)
	}
	checkProfileAbsent(t, filepath.Join(roaming, profileName))
	if _, err := os.Stat(old); err != nil {
		t.Fatal(err)
	}
}

func TestWindowsProfileUpgrade(t *testing.T) {
	root := t.TempDir()
	roaming, local := filepath.Join(root, "用户", "Roaming"), filepath.Join(root, "用户", "Local")
	t.Setenv("APPDATA", roaming)
	t.Setenv("LOCALAPPDATA", local)
	t.Setenv("MYGO_GENERATE", "")
	old := filepath.Join(roaming, "FineSub Review")
	next := filepath.Join(roaming, "FineSub Knowledge Hub")
	web := filepath.Join("WebView2", "EBWebView", "Default", "Local Storage", "leveldb", "000003.log")
	config := []byte(`{"llm":{"provider":"codex"},"future":true}`)
	personal := []byte(sqliteHeaderMagic + "personal")
	db := filepath.Join(defaultNonokaKnowledgeDir(), "knowledge.sqlite")
	for path, data := range map[string][]byte{
		filepath.Join(old, "local-config.json"):                config,
		filepath.Join(local, legacyProfileName, web):           []byte("draft"),
		filepath.Join(local, "com.finesub.review", ".cookies"): []byte("unrelated"),
		db: personal,
	} {
		if err := writePrivateFile(path, data); err != nil {
			t.Fatal(err)
		}
	}
	// Seed a real encrypted login and both knowledge slots using the old paths.
	isolateSessionDir(t)
	localConfigDir = old
	server := "https://review.example.test"
	u, _ := url.Parse(server)
	s := newTestShell(t)
	s.client.Jar.SetCookies(u, []*http.Cookie{
		{Name: accessCookie, Value: "member", HttpOnly: true, Path: "/", MaxAge: 600, Secure: true},
		{Name: adminCookie, Value: "admin", HttpOnly: true, Path: "/", MaxAge: 600, Secure: true},
	})
	if err := s.SaveReviewSession(server, ""); err != nil {
		t.Fatal(err)
	}
	bundle, sum := buildTestNonokaBundle(t, "team", map[string]string{"common/词条.md": "# 词条"}, "test", "测试", "v1")
	if _, err := applyNonokaBundleBytes(filepath.Dir(db), filepath.Join(old, "nonoka-slots"), bundle, sum, ""); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := prepareDesktopProfile(); err != nil {
			t.Fatal(err)
		}
		checkProfileAbsent(t, old)
		checkProfileAbsent(t, filepath.Join(local, legacyProfileName))
		checkProfileFile(t, filepath.Join(local, profileName, web), []byte("draft"))
		checkProfileFile(t, filepath.Join(local, "com.finesub.review", ".cookies"), []byte("unrelated"))
		checkProfileFile(t, filepath.Join(next, "local-config.json"), config)
	}
	localConfigDir = next
	restored := newTestShell(t)
	if info, err := restored.RestoreReviewSession(server); err != nil || info == nil || info.AdminUsername != "" {
		t.Fatalf("session did not survive migration: %v", err)
	}
	if got := restored.client.Jar.Cookies(u); len(got) != 1 || got[0].Name != accessCookie || got[0].Value != "member" {
		t.Fatal("migration should restore only account access")
	}
	slots := defaultNonokaSlotsDir()
	checkProfileFile(t, filepath.Join(slots, "team-test", "base", "knowledge.sqlite"), []byte(sqliteHeaderMagic+"team"))
	for _, slot := range []string{"personal", "team-test"} {
		if _, err := switchNonokaSlotInternal(filepath.Dir(db), slots, slot); err != nil {
			t.Fatal(err)
		}
		if slot == "personal" {
			checkProfileFile(t, db, personal)
		} else {
			checkProfileFile(t, db, []byte(sqliteHeaderMagic+"team"))
		}
	}
	checkProfileAbsent(t, old)
}

func TestWindowsProfilePartialUpgrade(t *testing.T) {
	for _, tc := range []string{"local", "roaming", "shared"} {
		t.Run(tc, func(t *testing.T) {
			roaming, local := t.TempDir(), t.TempDir()
			root := roaming
			if tc == "local" {
				root = local
			} else if tc == "shared" {
				local = roaming
			}
			if err := writePrivateFile(filepath.Join(root, legacyProfileName, "marker"), []byte(tc)); err != nil {
				t.Fatal(err)
			}
			if err := migrateWindowsProfiles(roaming, local); err != nil {
				t.Fatal(err)
			}
			checkProfileAbsent(t, filepath.Join(root, legacyProfileName))
			checkProfileFile(t, filepath.Join(root, profileName, "marker"), []byte(tc))
		})
	}
}

func TestWindowsProfileWaitsForWebViewShutdown(t *testing.T) {
	local := t.TempDir()
	old := filepath.Join(local, legacyProfileName)
	if err := os.MkdirAll(filepath.Join(old, "WebView2"), 0700); err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(windows.StringToUTF16Ptr(old), windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		t.Fatal(err)
	}
	// Keep the profile locked past the normal directory retry window.
	timer := time.AfterFunc(1250*time.Millisecond, func() { windows.CloseHandle(h) })
	defer func() {
		if timer.Stop() {
			windows.CloseHandle(h)
		}
	}()
	if err := migrateWindowsProfiles(t.TempDir(), local); err != nil {
		t.Fatal(err)
	}
	checkProfileAbsent(t, old)
}

func TestWindowsProfileRollbackDoesNotOverwriteLaterEdits(t *testing.T) {
	profile := filepath.Join(t.TempDir(), legacyProfileName)
	state := filepath.Join(profile, "nonoka-slots", nonokaStateFile)
	before, after := []byte("original"), []byte("migrated")
	if err := restoreProfileSlots(state, before, after); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected missing state: %v", err)
	}
	checkProfileAbsent(t, profile)
	if err := writePrivateFile(state, []byte("later edit")); err != nil {
		t.Fatal(err)
	}
	if err := restoreProfileSlots(state, before, after); err == nil {
		t.Fatal("expected concurrent edit warning")
	}
	checkProfileFile(t, state, []byte("later edit"))
}

func TestWindowsProfileFailurePreservesData(t *testing.T) {
	for _, tc := range []string{"roaming conflict", "local conflict", "malformed slots", "slots busy", "rename denied"} {
		t.Run(tc, func(t *testing.T) {
			roaming, local := t.TempDir(), t.TempDir()
			old, cache := filepath.Join(roaming, legacyProfileName), filepath.Join(local, legacyProfileName)
			slots := filepath.Join(old, "nonoka-slots")
			state := filepath.Join(slots, nonokaStateFile)
			if err := writeNonokaState(slots, NonokaSlotsState{
				Format: nonokaStateFormat,
				Slots:  map[string]NonokaSlotRecord{"personal": {Path: filepath.Join(slots, "personal", "live")}},
			}); err != nil {
				t.Fatal(err)
			}
			if err := writePrivateFile(filepath.Join(cache, "draft"), []byte("draft")); err != nil {
				t.Fatal(err)
			}
			conflict := ""
			switch tc {
			case "roaming conflict", "local conflict":
				conflict = roaming
				if tc == "local conflict" {
					conflict = local
				}
				if err := writePrivateFile(filepath.Join(conflict, profileName, "keep"), []byte("existing")); err != nil {
					t.Fatal(err)
				}
			case "malformed slots":
				if err := writePrivateFile(state, []byte("{")); err != nil {
					t.Fatal(err)
				}
			case "slots busy":
				unlock, err := acquireLockFile(filepath.Join(slots, ".slots.lock"))
				if err != nil {
					t.Fatal(err)
				}
				defer unlock()
			case "rename denied":
				h, err := windows.CreateFile(windows.StringToUTF16Ptr(old), windows.GENERIC_READ,
					windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
				if err != nil {
					t.Fatal(err)
				}
				defer windows.CloseHandle(h)
			}
			before, err := os.ReadFile(state)
			if err != nil {
				t.Fatal(err)
			}
			if err := migrateWindowsProfiles(roaming, local); err == nil {
				t.Fatal("migration should have stopped")
			}
			checkProfileFile(t, state, before)
			checkProfileFile(t, filepath.Join(cache, "draft"), []byte("draft"))
			for _, root := range []string{roaming, local} {
				if root == conflict {
					checkProfileFile(t, filepath.Join(root, profileName, "keep"), []byte("existing"))
				} else {
					checkProfileAbsent(t, filepath.Join(root, profileName))
				}
			}
		})
	}
}
