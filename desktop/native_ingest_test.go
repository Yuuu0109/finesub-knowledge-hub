package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestIngestDirectorySelection(t *testing.T) {
	root := filepath.Join(t.TempDir(), "rendered")
	put := func(name string, data []byte) {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, rel := range []string{"common/甲.md", "style/乙.md", "common/.hidden.md", "common/sub/注.md", "other/私人.md", "knowledge.sqlite", "index.md"} {
		put(rel, []byte(rel))
	}
	f, err := readRenderedUpload(root)
	if err != nil {
		t.Fatal(err)
	}
	var rel []string
	if err = json.Unmarshal([]byte(f.relativeJSON), &rel); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(rel, []string{"rendered/common/甲.md", "rendered/style/乙.md"}) || len(f.files) != len(rel) {
		t.Fatalf("unexpected files %v", rel)
	}
	for i, file := range f.files {
		if file.Field != "folder" || file.Name != filepath.Base(rel[i]) || string(file.Data) != strings.TrimPrefix(rel[i], "rendered/") {
			t.Fatalf("mismatched file %s", file.Name)
		}
	}
	put("common/甲.md", make([]byte, sourceMaxFile))
	if _, err := readRenderedUpload(root); err != nil {
		t.Fatalf("inclusive limit: %v", err)
	}
	if !bytes.Equal(f.files[0].Data, []byte("common/甲.md")) {
		t.Fatal("selection changed after file edit")
	}
	put("common/甲.md", make([]byte, sourceMaxFile+1))
	if _, err := readRenderedUpload(root); err == nil {
		t.Fatal("oversized file accepted")
	}
	if _, err := readRenderedUpload(filepath.Dir(root)); err == nil {
		t.Fatal("wrong directory accepted")
	}
	if _, err := readImportUpload([]string{filepath.Join(root, "knowledge.sqlite")}); err == nil {
		t.Fatal("database accepted")
	}
}

func TestIngestGroupsAndBaseline(t *testing.T) {
	first := object{"stamp": "a"}
	second := object{"stamp": "b"}
	contents := []byte("old package")
	s := contributionState{
		preview: object{"items": []object{first, second}, "origin": object{"format": "FineSub JSONL"}},
		frozen:  uploadForm{Fields: map[string]string{"source": "独立历史记录"}, Files: []uploadFile{{Field: "file", Name: "发布.zip", Data: contents}}},
		chosen:  map[string]bool{"a": true},
	}
	if _, _, err := s.confirmedForm(true); err == nil {
		t.Fatal("partial group accepted")
	}
	s.chosen["b"] = true
	second["errors"] = []any{"invalid"}
	if len(s.eligible()) != 0 {
		t.Fatal("invalid group has selectable rows")
	}
	delete(second, "errors")
	s.preview["can_seed"] = true
	s.preview["origin"] = object{"format": "Markdown"}
	s.seed = true
	s.checksum = sha256Hex(contents)
	if _, _, err := s.confirmedForm(false); err == nil {
		t.Fatal("member may not seed")
	}
	s.checksum = strings.Repeat("a", 64)
	if _, _, err := s.confirmedForm(true); err == nil {
		t.Fatal("wrong checksum accepted")
	}
	s.checksum = strings.ToUpper(sha256Hex(contents))
	out, path, err := s.confirmedForm(true)
	if err != nil || path != "/contributions/baseline" || out.Fields["trusted_sha256"] != s.checksum || out.Fields["selection_json"] != `["a","b"]` {
		t.Fatalf("bad baseline: %v %v", out.Fields, err)
	}
	if len(s.frozen.Fields) != 1 {
		t.Fatal("preview modified by confirmation")
	}
	s.chosen = map[string]bool{"a": true}
	if _, _, err := s.confirmedForm(true); err == nil {
		t.Fatal("partial baseline accepted")
	}
}

func TestIngestBatchEligibility(t *testing.T) {
	invalid := object{"id": "a", "grouped": true, "error": "bad"}
	b := ingestBatch{active: object{"items": []object{invalid, {"id": "b", "grouped": true}, {"id": "c", "classification": "duplicate"}, {"id": "d"}}}, chosen: map[string]bool{}}
	if ids, blocked := b.eligible(); !blocked || !slices.Equal(ids, []string{"d"}) {
		t.Fatalf("blocked group selectable %v", ids)
	}
	delete(invalid, "error")
	b.toggleGroup(true)
	if !b.chosen["a"] || !b.chosen["b"] || len(b.chosen) != 2 {
		t.Fatal("group split")
	}
	b.toggleGroup(false)
	if len(b.chosen) != 0 {
		t.Fatal("partial group retained")
	}
}

func TestIngestImportPollRejectsStaleResponses(t *testing.T) {
	a := ingestApp(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/imports/b2" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		io.WriteString(w, `{"id":"b2","status":"processing"}`)
	})
	a.route, a.user["role"] = "imports", "admin"
	b := &a.ingest.batch
	processing := object{"id": "b1", "status": "processing"}
	preview := object{"id": "b1", "status": "preview", "items": []object{{"id": "i1"}, {"id": "i2"}}}
	old := &importPoll{id: "b1", teamID: "team"}
	b.active, b.poll = processing, old
	a.leaveIngest()
	current := &importPoll{id: "b1", teamID: "team"}
	b.active, b.poll = processing, current
	a.finishImportPoll(old, nil, io.ErrUnexpectedEOF)
	if b.poll != current || b.paused || a.problem {
		t.Fatal("an error from the previous visit stopped the new request")
	}
	a.finishImportPoll(current, preview, nil)
	delete(b.chosen, "i1")
	a.finishImportPoll(old, processing, nil)
	if str(b.active, "status") != "preview" || len(b.chosen) != 1 || !b.chosen["i2"] {
		t.Fatal("previous response overwrote the new preview or its selection")
	}

	b.active, b.poll = processing, old
	a.openImport("b2")
	a.finishImportPoll(old, preview, nil)
	if b.poll != nil || str(b.active, "id") != "b2" || a.param != "b2" {
		t.Fatal("previous response changed the active batch")
	}
	uploadPoll := &importPoll{id: "b2", teamID: "team"}
	b.poll = uploadPoll
	tt := ui.NewTester(a.view, 1100, 740)
	for _, button := range []string{"上传待审核知识", "取消"} {
		if err := tt.Click(button); err != nil {
			t.Fatal(err)
		}
	}
	a.finishImportPoll(uploadPoll, nil, io.ErrUnexpectedEOF)
	if b.poll != nil || b.upload || b.paused || a.problem {
		t.Fatal("poll started before upload blocked subsequent polling")
	}
}

func TestIngestContributionDraftsSurviveModeChanges(t *testing.T) {
	a := ingestApp(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/releases":
			io.WriteString(w, `[{"id":"new","status":"ready","current":true},{"id":"previous","status":"ready"}]`)
		case "/api/contributions/preview":
			if err := r.ParseMultipartForm(1 << 20); err != nil || r.FormValue("base") != "previous" || len(r.MultipartForm.File["file"]) != 1 {
				t.Errorf("continued file preview used the wrong baseline: %v %v", r.Form, err)
			}
			io.WriteString(w, `{"items":[]}`)
		case "/api/contributions/submit":
			if err := r.ParseMultipartForm(1 << 20); err != nil || r.FormValue("delete_path") != "common/drop.md" ||
				r.FormValue("material") != "" || len(r.MultipartForm.File) != 0 {
				t.Errorf("submitted unrelated draft: %v %v", r.Form, err)
			}
			io.WriteString(w, `{"created":1}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	})
	s := &a.ingest.submission
	s.mode, s.loaded, s.pushAvailable = "material", true, true
	s.material.text = "尚未提取的资料"
	tt := ui.NewTester(a.view, 1100, 740)
	if err := tt.Click("文件与提案"); err != nil {
		t.Fatal(err)
	}
	if s.mode != "file" || a.canLeave() {
		t.Fatal("hidden material did not block leaving")
	}
	s.material = ingestMaterial{}
	s.path = "common/drop.md"
	if a.canLeave() {
		t.Fatal("hidden deletion did not block leaving")
	}
	s.material.text = "尚未提取的资料"
	s.files.files = []uploadFile{{Name: "new.md", Field: "file"}}
	s.list, s.picked = PushList{ID: "list"}, map[string]bool{"selected": true}
	s.base, s.current = "previous", "latest"
	for _, mode := range []string{"local", "file", "local", "delete"} {
		a.chooseContributionMode(mode)
		form, err := s.form()
		wantBase := "previous"
		if mode == "local" {
			wantBase = "latest"
		}
		if err != nil || form.Fields["base"] != wantBase {
			t.Fatalf("%s used wrong baseline: %v %v", mode, form.Fields, err)
		}
	}
	if !s.picked["selected"] || s.list.ID != "list" || len(s.files.files) != 1 {
		t.Fatal("mode change dropped a selection")
	}
	form, err := s.form()
	if err != nil {
		t.Fatal(err)
	}
	s.frozen = form
	s.preview = object{"items": []object{{"stamp": "a"}}}
	s.chosen = map[string]bool{"a": true}
	a.submitContribution()
	if s.submitted == "" || s.path != "" || a.canLeave() {
		t.Fatal("submission should complete only the active form")
	}
	a.continueContribution()
	if s.submitted != "" || s.mode != "file" || len(s.files.files) != 1 || !s.picked["selected"] || s.material.text != "尚未提取的资料" {
		t.Fatal("continuing after submission lost other drafts")
	}
	a.chooseContributionMode("local")
	if form, err := s.form(); err != nil || form.Fields["base"] != "new" {
		t.Fatalf("local entries did not use the new current release: %v %v", form.Fields, err)
	}
	a.chooseContributionMode("file")
	a.previewContribution()
	if s.preview == nil || s.base != "previous" {
		t.Fatalf("continued draft was silently rebased: %q %s", s.base, a.message)
	}
}

func TestIngestContinuedDraftBaseOutsideRecentReleases(t *testing.T) {
	for _, mode := range []string{"file", "material", "delete"} {
		t.Run(mode, func(t *testing.T) {
			a := ingestApp(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/releases" {
					t.Errorf("unexpected path %s", r.URL.Path)
				}
				io.WriteString(w, `[{"id":"new","status":"ready","current":true,"name":"新版"}]`)
			})
			s := &a.ingest.submission
			s.mode, s.loaded, s.submitted = "local", true, "已提交"
			switch mode {
			case "file":
				s.files.files = []uploadFile{{Name: "new.md", Field: "file"}}
			case "material":
				s.material = ingestMaterial{
					permitted: true, title: "词条", ticket: object{"id": "ticket", "facts": []object{{"group": "g"}}},
					group: "g", selected: map[string]bool{"0": true},
				}
			case "delete":
				s.path = "common/old.md"
			}
			// An empty library may have had its first release while the draft was hidden.
			a.continueContribution()
			if _, err := s.form(); err == nil || s.base != "" || s.mode != mode || s.current != "new" {
				t.Fatalf("expected an explicit baseline selection: %q %q %v", s.mode, s.base, err)
			}
			// The release list is capped. A missing older base still belongs to the draft.
			s.base = "older"
			a.refreshContributionBase()
			if form, err := s.form(); err != nil || form.Fields["base"] != "older" {
				t.Fatalf("lost older baseline: %v %v", form.Fields, err)
			}
		})
	}
}

func TestIngestMergeEligibilityAndSplit(t *testing.T) {
	u := object{"status": "ready", "ai_status": "completed", "bucket": "entity_ambiguity"}
	if mergeDirect(u) || mergeStage(u) != "manual" {
		t.Fatal("ambiguous legacy item auto approved")
	}
	u["needs_manual_review"] = false
	u["can_auto_approve"] = false
	if mergeDirect(u) || mergeStage(u) != "ready" {
		t.Fatal("server eligibility ignored")
	}
	u["can_auto_approve"] = true
	if !mergeDirect(u) {
		t.Fatal("eligible item blocked")
	}
	same := object{"source_id": "a", "title": "A", "raw_path": "common/name.md"}
	second := object{"source_id": "b", "title": "A", "raw_path": "common/name.md"}
	u["candidates"] = []object{{"sources": []object{same, second}}}
	if len(mergeSplitSources(u)) != 2 {
		t.Fatal("independent sources unavailable")
	}
	second["raw_path"] = "common/other.md"
	if mergeSplitSources(u) != nil {
		t.Fatal("mixed paths accepted")
	}
	if _, err := mergeTitles(map[string]string{"1": "同名A", "2": " 同名a "}); err == nil {
		t.Fatal("duplicate title accepted")
	}
}

func TestIngestMaterialGroup(t *testing.T) {
	m := ingestMaterial{permitted: true, ticket: object{"id": "one", "facts": []object{{"group": 1, "label": "角色名", "value": "甲"}, {"group": 2, "label": "角色名", "value": "乙"}}}}
	m.chooseGroup("1")
	m.selected["0"] = true
	m.selected["1"] = true
	if !m.valid() || !slices.Equal(m.indices(), []string{"0"}) || m.title != "甲" {
		t.Fatal("wrong facts")
	}
	m.chooseGroup("2")
	if m.valid() || m.title != "乙" {
		t.Fatal("group switched with stale selection")
	}
}

func TestIngestNativeReceiptAndPicker(t *testing.T) {
	a := ingestApp(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected network request to %s", r.URL.Path)
		w.WriteHeader(404)
	})
	more := false
	s := &a.ingest.submission
	s.mode, s.loaded, s.pushAvailable, s.receiptsOpen = "local", true, true, true
	s.list = PushList{ID: "list", Entries: []PushEntry{{Title: "第一词条", Key: "1", Category: "common"}, {Title: "第二词条", Key: "2", Category: "style"}}}
	s.picked = map[string]bool{}
	s.receipts = ingestReceipts{Page: 1, More: &more, Items: []object{
		{"id": "draft", "status": "approved", "path": "common/待发布.md"},
		{"id": "released", "status": "published", "release_id": "r", "path": "common/已发布.md"},
	}}
	tt := ui.NewTester(a.view, 900, 640)
	click := func(name string) {
		t.Helper()
		if err := tt.Click(name); err != nil {
			t.Fatalf("%s: %v %q", name, err, tt.Texts())
		}
	}
	click("绑定到本机")
	if !strings.Contains(a.dialog.body, "Nonoka X") || !strings.Contains(a.dialog.body, "common/已发布.md") {
		t.Fatal("missing binding warning or offered binding on wrong row")
	}
	click("取消")
	click("返回提交")
	click("第一词条")
	click("搜索可分享词条")
	tt.Type("翻译风格")
	if tt.HasText("第一词条") || !tt.HasText("第二词条") || !s.picked["1"] {
		t.Fatal("filter lost selected entry")
	}
	click("第二词条")
	if len(s.picked) != 2 {
		t.Fatal("entry not selected")
	}
	click("清空选择")
	if len(s.picked) != 0 {
		t.Fatal("selection not cleared")
	}
	a.resetCloud()
	if s.list.ID != "" || s.pushAvailable || s.receipts.Items != nil {
		t.Fatal("receipt or local selection leaked across accounts")
	}
}

func ingestApp(t *testing.T, handler http.HandlerFunc) *nativeApp {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	client, err := newReviewClient()
	if err != nil {
		t.Fatal(err)
	}
	a := newNativeApp(&shellService{client: client})
	t.Cleanup(a.cancel)
	a.api.server = srv.URL
	a.setCSRF("test")
	a.route = "contribute"
	a.user = object{"role": "member", "id": "user"}
	a.team = object{"name": "团队", "id": "team", "profile": "finesub-0.10.0"}
	a.settings = object{"name": "团队", "profile": "finesub-0.10.0"}
	return a
}

func TestIngestNativeContribution(t *testing.T) {
	a := ingestApp(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/releases":
			io.WriteString(w, `[{"id":"base","name":"初版","status":"ready","current":true}]`)
		case "/api/contributions/receipts":
			http.NotFound(w, r)
		case "/api/contributions/preview", "/api/contributions/submit":
			if err := r.ParseMultipartForm(1 << 20); err != nil || r.Method != "POST" || r.Header.Get("X-CSRF-Token") != "test" || r.FormValue("base") != "base" || r.FormValue("delete_path") != "common/test.md" {
				t.Errorf("invalid form %v %v", r.Form, err)
			}
			if strings.HasSuffix(r.URL.Path, "preview") {
				io.WriteString(w, `{"items":[{"path":"common/test.md","action":"deleted","stamp":"draft","rows":[{"before":"原文","after":""}]}],"summary":{"deleted":1}}`)
			} else {
				if r.FormValue("selection_json") != `["draft"]` {
					t.Error("selection mismatch")
				}
				io.WriteString(w, `{"created":1}`)
			}
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	})
	a.enterIngest()
	view := func(c *ui.Context) { ui.Column(c).Fill().Gap(10).Children(func() { a.viewIngest(c) }) }
	tt := ui.NewTester(view, 660, 550)
	click := func(text string) {
		if err := tt.Click(text); err != nil {
			t.Fatalf("%s: %v, %v, %v", text, err, tt.Texts(), a.message)
		}
	}
	if tt.HasText("多源汇总") || tt.HasText("导入批次") || tt.HasText("本机词条") {
		t.Fatal("unavailable action exposed")
	}
	click("提议删除")
	click("已发布的条目路径")
	tt.Type("common/test.md")
	click("预览差异")
	if len(a.ingest.submission.chosen) != 0 {
		t.Fatal("deletion selected by default")
	}
	click("全选可提交项")
	click("提交审核 · 1")
	if !tt.HasText("已提交 1 项改动") {
		t.Fatalf("submit not reflected: %v, %s", tt.Texts(), a.message)
	}
}

func TestIngestReceiptCapabilityAndRetry(t *testing.T) {
	var count atomic.Int32
	a := ingestApp(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/releases":
			io.WriteString(w, `[]`)
		case "/api/contributions/receipts":
			io.WriteString(w, `{"items":[],"page":1,"has_more":false}`)
		case "/api/contributions/submit":
			attempt := count.Add(1)
			f, h, err := r.FormFile("file")
			if err != nil {
				t.Error(err)
				w.WriteHeader(400)
				return
			}
			defer f.Close()
			data, _ := io.ReadAll(f)
			if string(data) != "wire" || h.Filename != "分享词条.finesub.json" {
				t.Error("wire changed")
			}
			if attempt == 1 {
				w.WriteHeader(503)
				return
			}
			io.WriteString(w, `{"created":0,"pushes":[{}],"replayed":true}`)
		default:
			t.Error("unexpected path", r.URL.Path)
			w.WriteHeader(404)
		}
	})
	a.enterIngest()
	s := &a.ingest.submission
	if !s.pushAvailable {
		t.Fatalf("compatible server not detected %s", a.message)
	}
	s.mode = "local"
	s.frozen = uploadForm{Fields: map[string]string{"base": ""}, Files: []uploadFile{{Field: "file", Name: "分享词条.finesub.json", Data: []byte("wire")}}}
	s.chosen = map[string]bool{"a": true}
	s.preview = object{"items": []object{{"stamp": "a"}}}
	a.submitContribution()
	if count.Load() != 1 || !s.uncertain || s.preview == nil {
		t.Fatal("failed submission silently retried or lost")
	}
	a.submitContribution()
	if count.Load() != 2 || !strings.Contains(s.submitted, "无需重复提交") {
		t.Fatal("retry did not use frozen bundle")
	}
	if receiptBindable(object{"id": "a", "status": "published"}) || receiptBindable(object{"id": "a", "status": "approved", "release_id": "r"}) || !receiptBindable(object{"id": "a", "status": "published", "release_id": "r"}) {
		t.Fatal("invalid receipt gate")
	}
}
