package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func buildTestNonokaBundle(t *testing.T, dbContent string, rendered map[string]string, teamSlug, teamName, relName string) ([]byte, string) {
	t.Helper()
	files := map[string][]byte{
		"knowledge.sqlite": []byte(sqliteHeaderMagic + dbContent),
	}
	for rel, txt := range rendered {
		files["rendered/"+rel] = []byte(txt)
	}
	digests := map[string]string{}
	for rel, data := range files {
		digests[rel] = sha256Hex(data)
	}
	manifest := NonokaBundleManifest{
		Format:   nonokaBundleFormat,
		Profile:  "finesub-0.9.0",
		Engine:   "nonoka/finesub-knowledge",
		Schema:   6,
		Subjects: len(rendered),
		Team:     map[string]any{"slug": teamSlug, "name": teamName},
		Release:  map[string]any{"name": relName},
		Files:    digests,
	}
	manifestRaw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	writeEntry := func(name string, data []byte) {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	writeEntry("finesub-review-team-manifest.json", manifestRaw)
	for rel, data := range files {
		writeEntry(rel, data)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	raw := buf.Bytes()
	return raw, sha256Hex(raw)
}

func TestNonokaApplySwitchRollbackAndGlossaryGuard(t *testing.T) {
	tmp := t.TempDir()
	nonokaDir := filepath.Join(tmp, "Nonoka X", "engines", "finesub-knowledge", "knowledge")
	slotsDir := filepath.Join(tmp, "slots")
	if err := os.MkdirAll(filepath.Join(nonokaDir, "rendered", "common"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(nonokaDir, "glossary"), 0o755); err != nil {
		t.Fatal(err)
	}
	personalDB := []byte(sqliteHeaderMagic + "personal-db-v1")
	if err := os.WriteFile(filepath.Join(nonokaDir, "knowledge.sqlite"), personalDB, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nonokaDir, "rendered", "common", "私藏.md"), []byte("# 私藏\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	glossaryFile := filepath.Join(nonokaDir, "glossary", "genshin.json")
	if err := os.WriteFile(glossaryFile, []byte(`{"game":"genshin"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	bundle, sha := buildTestNonokaBundle(t, "team-db-v1", map[string]string{
		"common/晴海.md": "# 晴海\n团队条目\n",
	}, "mikan", "美香字幕组", "v1.0")

	// Reject mismatched SHA-256 without mutating Nonoka directory.
	if _, err := applyNonokaBundleBytes(nonokaDir, slotsDir, bundle, strings.Repeat("0", 64), ""); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("expected SHA-256 mismatch error, got %v", err)
	}

	// Reject while a live Nonoka PID file is present.
	runDir := nonokaDir + ".run"
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		t.Fatal(err)
	}
	pidFile := filepath.Join(runDir, strconv.Itoa(os.Getpid())+".json")
	if err := os.WriteFile(pidFile, []byte(`{"pid":`+strconv.Itoa(os.Getpid())+`}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := applyNonokaBundleBytes(nonokaDir, slotsDir, bundle, sha, ""); err == nil || !strings.Contains(err.Error(), "正在运行") {
		t.Fatalf("expected running-process guard error, got %v", err)
	}
	_ = os.Remove(pidFile)

	// Apply team bundle -> backs up personal, installs team DB + rendered, preserves glossary/.
	res, err := applyNonokaBundleBytes(nonokaDir, slotsDir, bundle, sha, "")
	if err != nil {
		t.Fatalf("applyNonokaBundleBytes: %v", err)
	}
	if res.Active != "team-mikan" || res.Previous != "personal" || !res.BackedUpPersonal {
		t.Fatalf("unexpected apply result: %+v", res)
	}
	gotGlossary, err := os.ReadFile(glossaryFile)
	if err != nil || string(gotGlossary) != `{"game":"genshin"}` {
		t.Fatalf("glossary was altered: %q err=%v", string(gotGlossary), err)
	}
	gotDB, _ := os.ReadFile(filepath.Join(nonokaDir, "knowledge.sqlite"))
	if !strings.Contains(string(gotDB), "team-db-v1") {
		t.Fatalf("expected team db, got %q", string(gotDB))
	}

	// Simulate user learning a new edit in Nonoka while team slot is active.
	if err := os.WriteFile(filepath.Join(nonokaDir, "rendered", "common", "晴海.md"), []byte("# 晴海\n新学到的事实\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := buildNonokaStatus(nonokaDir, slotsDir)
	if err != nil {
		t.Fatal(err)
	}
	if !st.HasUnsavedEdits || st.GlossaryFiles != 1 {
		t.Fatalf("expected unsaved edits and 1 glossary file, got %+v", st)
	}

	// Switch back to personal -> auto-saves team edits and restores personal DB + rendered.
	sw, err := switchNonokaSlotInternal(nonokaDir, slotsDir, "personal")
	if err != nil {
		t.Fatalf("switch personal: %v", err)
	}
	if sw.Active != "personal" || !sw.SavedPreviousEdits {
		t.Fatalf("unexpected switch result: %+v", sw)
	}
	gotDB, _ = os.ReadFile(filepath.Join(nonokaDir, "knowledge.sqlite"))
	if !strings.Contains(string(gotDB), "personal-db-v1") {
		t.Fatalf("expected personal db restored, got %q", string(gotDB))
	}

	// Switch back to team-mikan -> keeps previously learned edit.
	sw2, err := switchNonokaSlotInternal(nonokaDir, slotsDir, "team-mikan")
	if err != nil {
		t.Fatalf("switch back to team: %v", err)
	}
	if sw2.Active != "team-mikan" {
		t.Fatalf("expected team-mikan active, got %+v", sw2)
	}
	gotDoc, _ := os.ReadFile(filepath.Join(nonokaDir, "rendered", "common", "晴海.md"))
	if !strings.Contains(string(gotDoc), "新学到的事实") {
		t.Fatalf("learned edit was lost: %q", string(gotDoc))
	}

	// Updating this same team must not overwrite the edits saved above.
	next, nextSHA := buildTestNonokaBundle(t, "team-2", nil, "mikan", "美香字幕组", "v2")
	update, err := applyNonokaBundleBytes(nonokaDir, slotsDir, next, nextSHA, "")
	if err != nil || update.Active == update.Previous || update.Previous != "team-mikan" {
		t.Fatalf("updated slot: %+v, %v", update, err)
	}
	if _, err := switchNonokaSlotInternal(nonokaDir, slotsDir, update.Previous); err != nil {
		t.Fatal(err)
	}
	restored, err := os.ReadFile(filepath.Join(nonokaDir, "rendered", "common", "晴海.md"))
	if err != nil || !bytes.Equal(gotDoc, restored) {
		t.Fatalf("team update overwrote saved edits: %s, %v", restored, err)
	}
}

func TestNonokaFailedSwapRestoresOriginal(t *testing.T) {
	root := t.TempDir()
	live, staged := filepath.Join(root, "knowledge"), filepath.Join(root, "incoming")
	for _, dir := range []string{live, staged} {
		if err := os.MkdirAll(filepath.Join(dir, "rendered"), 0o755); err != nil {
			t.Fatal(err)
		}
		for _, file := range []string{"knowledge.sqlite", "rendered/条目.md"} {
			if err := os.WriteFile(filepath.Join(dir, file), []byte(dir), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	before, err := inventoryKnowledge(live)
	if err != nil {
		t.Fatal(err)
	}
	commitErr := errors.New("failed to write slots-state.json")
	err = replaceKnowledgePayload(staged, live, func() error { return commitErr })
	if !errors.Is(err, commitErr) {
		t.Fatalf("expected state write failure, got %v", err)
	}
	after, err := inventoryKnowledge(live)
	if err != nil || after != before {
		t.Fatalf("rollback changed the original DB or rendered/: %v", err)
	}
	wal := filepath.Join(live, "knowledge.sqlite-wal")
	if err := os.WriteFile(wal, []byte("pending"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := copyKnowledgePayload(staged, live); err == nil || !strings.Contains(err.Error(), "未写回") {
		t.Fatalf("expected WAL protection, got %v", err)
	}
	if data, err := os.ReadFile(wal); err != nil || string(data) != "pending" {
		t.Fatalf("discarded pending WAL: %v", err)
	}
}

func TestVerifyNonokaBundleRejectsTamperedOrInvalidFiles(t *testing.T) {
	// Tampered file inside ZIP
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	manifestRaw, _ := json.Marshal(NonokaBundleManifest{
		Format: nonokaBundleFormat,
		Files: map[string]string{
			"knowledge.sqlite": sha256Hex([]byte(sqliteHeaderMagic + "expected")),
		},
	})
	w, _ := zw.Create("finesub-review-team-manifest.json")
	_, _ = w.Write(manifestRaw)
	w2, _ := zw.Create("knowledge.sqlite")
	_, _ = w2.Write([]byte(sqliteHeaderMagic + "tampered"))
	_ = zw.Close()

	if _, _, err := verifyNonokaBundle(buf.Bytes(), ""); err == nil || !strings.Contains(err.Error(), "校验失败") {
		t.Fatalf("expected inner file checksum failure, got %v", err)
	}

	// Non-SQLite payload rejected even when checksum matches
	var buf2 bytes.Buffer
	zw2 := zip.NewWriter(&buf2)
	badDB := []byte("not a sqlite file")
	manifestRaw2, _ := json.Marshal(NonokaBundleManifest{
		Format: nonokaBundleFormat,
		Files:  map[string]string{"knowledge.sqlite": sha256Hex(badDB)},
	})
	w3, _ := zw2.Create("finesub-review-team-manifest.json")
	_, _ = w3.Write(manifestRaw2)
	w4, _ := zw2.Create("knowledge.sqlite")
	_, _ = w4.Write(badDB)
	_ = zw2.Close()

	if _, _, err := verifyNonokaBundle(buf2.Bytes(), ""); err == nil || !strings.Contains(err.Error(), "文件头无效") {
		t.Fatalf("expected invalid sqlite header error, got %v", err)
	}
}

func TestNonokaRejectsUnresolvedLocalMerge(t *testing.T) {
	database := []byte(sqliteHeaderMagic + "draft")
	manifest, err := json.Marshal(NonokaBundleManifest{
		Format:  nonokaBundleFormat,
		Files:   map[string]string{"knowledge.sqlite": sha256Hex(database)},
		Release: map[string]any{"merged_local": true, "unresolved_merge": true},
	})
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	archive := zip.NewWriter(&buf)
	for name, data := range map[string][]byte{"finesub-review-team-manifest.json": manifest, "knowledge.sqlite": database} {
		entry, err := archive.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := verifyNonokaBundle(buf.Bytes(), ""); err == nil || !strings.Contains(err.Error(), "待确认") {
		t.Fatalf("expected unresolved local merge rejection, got %v", err)
	}
}

func TestNonokaFolderDetection(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	oldConfig, oldSlots := localConfigDir, nonokaSlotsDirOv
	localConfigDir, nonokaSlotsDirOv = t.TempDir(), t.TempDir()
	t.Cleanup(func() { localConfigDir, nonokaSlotsDirOv = oldConfig, oldSlots })
	svc := new(shellService)
	standard, manual := defaultNonokaKnowledgeDir(), t.TempDir()
	writeDB := func(dir, contents string) {
		t.Helper()
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "knowledge.sqlite"), []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want string, found bool) {
		t.Helper()
		status, err := svc.NonokaStatus()
		if err != nil || status.HasLiveDB != found || status.NonokaDir != want {
			t.Fatalf("status: %+v, err: %v", status, err)
		}
		cfg, err := svc.GetLocalConfig()
		if err != nil || cfg.EffectiveDir != want || effectiveNonokaDir() != want {
			t.Fatalf("inconsistent config and working directory: %+v, err: %v", cfg, err)
		}
	}
	check(standard, false)
	writeDB(standard, "not a database")
	check(standard, false)
	if _, err := selectNonokaDir(manual); err == nil {
		t.Fatal("empty directory accepted")
	}
	writeDB(manual, "broken")
	if _, err := selectNonokaDir(manual); err == nil {
		t.Fatal("invalid database accepted")
	}
	if _, err := os.Stat(filepath.Join(localConfigDir, "local-config.json")); !os.IsNotExist(err) {
		t.Fatal("failed detection changed local configuration")
	}
	writeDB(manual, sqliteHeaderMagic+"manual")
	if status, err := selectNonokaDir(manual); err != nil || !status.HasLiveDB || status.NonokaDir != manual {
		t.Fatalf("valid selection: %+v, err: %v", status, err)
	}
	if _, err := svc.SaveLocalConfig(LocalConfigInput{Provider: "codex"}); err != nil {
		t.Fatal(err)
	}
	check(manual, true)
	writeDB(standard, sqliteHeaderMagic+"standard")
	check(manual, true)
	if err := os.Remove(filepath.Join(manual, "knowledge.sqlite")); err != nil {
		t.Fatal(err)
	}
	check(standard, true)
	if got, err := svc.PickNonokaDir(); err != nil || got.NonokaDir != standard {
		t.Fatalf("detected library should bypass dialog: %+v, err: %v", got, err)
	}
	if err := os.Remove(filepath.Join(standard, "knowledge.sqlite")); err != nil {
		t.Fatal(err)
	}
	check(standard, false)
	if err := writeNonokaState(nonokaSlotsDirOv, NonokaSlotsState{
		Format: nonokaStateFormat, Active: "personal", Previous: "old",
		Slots: map[string]NonokaSlotRecord{"personal": {Label: "个人知识库"}},
	}); err != nil {
		t.Fatal(err)
	}
	status, err := svc.NonokaStatus()
	if err != nil || status.Active != "" || status.ActiveLabel != "" || status.Previous != "" ||
		len(status.Slots) != 1 || status.Slots[0].Active {
		t.Fatalf("missing database should leave saved entries inactive: %+v, err: %v", status, err)
	}
	saved, err := readNonokaState(nonokaSlotsDirOv)
	if err != nil || saved.Active != "personal" || saved.Previous != "old" {
		t.Fatalf("detection changed saved state: %+v, err: %v", saved, err)
	}
}

func TestApplyNonokaReleaseOverHTTPWithSharedCookieClient(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("APPDATA", tmp)
	origCfgDir := localConfigDir
	origSlotsDir := nonokaSlotsDirOv
	localConfigDir = filepath.Join(tmp, "cfg")
	nonokaSlotsDirOv = filepath.Join(tmp, "slots")
	defer func() {
		localConfigDir = origCfgDir
		nonokaSlotsDirOv = origSlotsDir
	}()

	nonokaDir := defaultNonokaKnowledgeDir()
	if err := os.MkdirAll(nonokaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	bundle, sha := buildTestNonokaBundle(t, "release-42", map[string]string{
		"common/云岸.md": "# 云岸\n",
	}, "default", "默认组", "发布 42")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/login-test":
			http.SetCookie(w, &http.Cookie{Name: "review_access", Value: "ok-cookie", Path: "/"})
			w.WriteHeader(http.StatusOK)
		case "/api/releases/rel-42/nonoka-bundle":
			c, err := r.Cookie("review_access")
			if err != nil || c.Value != "ok-cookie" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/zip")
			_, _ = w.Write(bundle)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client, err := newReviewClient()
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Get(srv.URL + "/api/login-test")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	svc := &shellService{client: client}
	applied, err := svc.ApplyNonokaRelease(srv.URL, "rel-42", sha, "")
	if err != nil {
		t.Fatalf("ApplyNonokaRelease: %v", err)
	}
	if applied.Active != "team-default" || applied.Subjects != 1 || applied.BundleSHA256 != sha {
		t.Fatalf("unexpected applied result: %+v", applied)
	}
	dbBytes, err := os.ReadFile(filepath.Join(nonokaDir, "knowledge.sqlite"))
	if err != nil || !strings.Contains(string(dbBytes), "release-42") {
		t.Fatalf("release DB not written: err=%v content=%q", err, string(dbBytes))
	}
}

func TestApplyNonokaPackageDownloadGuards(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	var requested string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requested = r.URL.RequestURI()
		_, _ = w.Write([]byte("different content"))
	}))
	defer srv.Close()
	svc := &shellService{client: srv.Client()}
	input := NonokaPackageInput{ReleaseID: "older", Subjects: 1}
	if _, err := svc.ApplyNonokaPackage(srv.URL, input); err == nil || requested != "" {
		t.Fatal("missing digest should prevent the download")
	}
	input.SHA256 = strings.Repeat("0", 64)
	for _, endpoint := range []string{"download", "package"} {
		input.Independent = endpoint == "package"
		_, err := svc.ApplyNonokaPackage(srv.URL, input)
		if err == nil || !strings.Contains(err.Error(), "SHA-256") || requested != "/api/releases/older/"+endpoint {
			t.Fatalf("expected checksum refusal for %s, got %s, %v", endpoint, requested, err)
		}
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatal("failed download touched Nonoka")
	}
}

func TestLocalNonokaImporter(t *testing.T) {
	// Optional installed runtime. Only read its resources, always use temporary
	// output paths, even when the developer has a real Nonoka store.
	appDir := os.Getenv("REVIEW_TEST_NONOKA_APP")
	if appDir == "" {
		t.Skip("set REVIEW_TEST_NONOKA_APP to a local Nonoka X data directory")
	}
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	write := func(name, data string) {
		f, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte(data)); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 20; i++ {
		name := "测试条目" + strconv.Itoa(i)
		write("common/"+name+".md", "# "+name+"\n合成简介。\n## 档案\n本名: "+name+"\n类型: 梗\n")
	}
	write("common/index.md", "")
	write("streamer/index.md", "")
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	input := NonokaPackageInput{ReleaseID: "old", TeamSlug: "mika", SHA256: sha256Hex(buf.Bytes()), Subjects: 20}
	raw, err := buildLocalNonokaBundle(appDir, buf.Bytes(), input)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	applied, err := applyNonokaBundleBytes(filepath.Join(root, "knowledge"), filepath.Join(root, "slots"), raw, "", "")
	if err != nil || applied.Subjects != 20 || applied.Active != "team-mika" {
		t.Fatalf("apply local release: %+v, %v", applied, err)
	}
	// A local extraction uses only this generated fixture, never the installed user's database.
	dir := filepath.Join(root, "knowledge")
	before, err := inventoryKnowledge(dir)
	if err != nil {
		t.Fatal(err)
	}
	docs, err := readNonokaSource(appDir, filepath.Join(dir, "knowledge.sqlite"), true)
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := packageNonokaSource(docs, true)
	if err != nil || pkg.summary.Exported != 20 || pkg.summary.Schema != 6 {
		t.Fatalf("extract synthetic SQLite: %v", err)
	}
	if !strings.Contains(sourceZipFiles(t, pkg.raw)["rendered/common/测试条目0.md"], "合成简介") {
		t.Fatal("expected native rendered Markdown")
	}
	if after, err := inventoryKnowledge(dir); err != nil || before != after {
		t.Fatal("extract modified the source")
	}
	input.Subjects++
	if _, err := buildLocalNonokaBundle(appDir, buf.Bytes(), input); err == nil || !strings.Contains(err.Error(), "条目数") {
		t.Fatalf("unexpected count should prevent installation: %v", err)
	}
}

func TestSlotInventoryMatchesLegacyPythonAndGo(t *testing.T) {
	raw, err := os.ReadFile("testdata/slot_inventory.json")
	if err != nil {
		t.Fatal(err)
	}
	var sample struct {
		Files      map[string]string
		Go, Python string
	}
	if err := json.Unmarshal(raw, &sample); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "rendered", "empty"), 0700); err != nil {
		t.Fatal(err)
	}
	if got, err := inventoryKnowledge(root); err != nil || got != sha256Hex([]byte("{}")) {
		t.Fatalf("empty directories affect the inventory: %q, %v", got, err)
	}
	for path, contents := range sample.Files {
		p := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := inventoryKnowledge(root); err != nil || got != sample.Go {
		t.Fatalf("new digest %v, err %v", got, err)
	}
	for _, old := range []string{sample.Go, sample.Python} {
		slots := t.TempDir()
		st := NonokaSlotsState{
			Format: nonokaStateFormat,
			Active: "personal",
			Slots:  map[string]NonokaSlotRecord{"personal": {Kind: "personal", Inventory: old}},
		}
		if err := writeNonokaState(slots, st); err != nil {
			t.Fatal(err)
		}
		if v, err := buildNonokaStatus(root, slots); err != nil || v.HasUnsavedEdits {
			t.Fatalf("legacy version differs: %+v, %v", v, err)
		}
		if saved, _, err := saveBackActiveSlot(root, slots, &st); err != nil || saved {
			t.Fatalf("legacy save: %v, %v", saved, err)
		}
		if migrated := st.Slots["personal"]; migrated.Inventory != sample.Go || migrated.InventoryVersion != 1 {
			t.Fatalf("unexpected migration: %+v", migrated)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "knowledge.sqlite"), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	slot := NonokaSlotRecord{Inventory: sample.Python}
	if got, err := checkInventory(root, &slot); err != nil || got == slot.Inventory || slot.Inventory != sample.Python {
		t.Fatalf("actual edit mistaken for a migration: %q, %v", got, err)
	}
}
