package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestNativeDraftTransfer(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows DPAPI")
	}
	a := nativeFixture(t)
	scope := draftScope{defaultServer, "team", "user"}
	if width := scope.typedValue("finesub-team-library-width", json.RawMessage(`{"width":232}`)); width != float32(250) {
		t.Fatal("legacy team width outside the native range", width)
	}
	local := "finesub-local:" + strings.Repeat("b", 64) + ":draft:example"
	team := defaultServer + ":finesub-edit:team:user:entry"
	sample := editorDraft{strings.Repeat("a", 64), "本机草稿"}
	remote := reviewDraft{Content: "团队草稿", Source: "示例", BaseRevision: "revision"}
	data, _ := json.Marshal(object{"format": transferFormat, "records": object{
		local: sample, team: remote, defaultServer + ":finesub-edit:other:user:entry": remote,
		defaultServer + ":finesub-edit:user:entry": remote, "session": "ignore", "update-route": object{"route": "review"},
	}})
	archive, err := parseDraftArchive(strings.NewReader(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	if err = a.writeState(team, reviewDraft{Content: "新稿"}); err != nil {
		t.Fatal(err)
	}
	count, err := a.importDraftArchive(scope, archive)
	if err != nil || count != (draftTransferResult{1, 4, 1}) {
		t.Fatal(err, count)
	}
	var stored editorDraft
	if err = a.readState(local, &stored); err != nil || stored != sample {
		t.Fatal(stored, err)
	}
	if err = a.swapState(local, sample, nil); err != nil {
		t.Fatal(err)
	}
	count, err = a.importDraftArchive(scope, archive)
	if err != nil || count.added != 0 {
		t.Fatal("discarded draft returned", err, count)
	}
	var remoteStored reviewDraft
	if err = a.readState(team, &remoteStored); err != nil || remoteStored.Content != "新稿" {
		t.Fatal("draft conflict overwritten", err)
	}
	if _, err = parseDraftArchive(strings.NewReader("{}")); err == nil {
		t.Fatal("invalid transfer accepted")
	}
}

func TestNativeUpdateProtectsEditorAndMerge(t *testing.T) {
	a := nativeFixture(t)
	a.route = "local/edit"
	a.editor.slot = "copyB"
	a.editor.library.LibraryKey = "libraryB"
	r := a.routeForRestart()
	if r.Slot != "copyB" || r.LibraryKey != "libraryB" {
		t.Fatal(r)
	}
	a.route = "merge"
	a.ingest.merge.editing = object{"deterministic_draft": "原文"}
	a.ingest.merge.draft = "未保存修改"
	if a.canLeave() {
		t.Fatal("unsaved merge would be lost")
	}
	a.ingest.merge.draft = "原文"
	if !a.canLeave() {
		t.Fatal("unchanged session blocked")
	}
}

func nativeFixture(t *testing.T) *nativeApp {
	t.Helper()
	old := localConfigDir
	localConfigDir = t.TempDir()
	t.Cleanup(func() { localConfigDir = old })
	t.Setenv("APPDATA", localConfigDir)
	t.Setenv("LOCALAPPDATA", localConfigDir)
	client, err := newReviewClient()
	if err != nil {
		t.Fatal(err)
	}
	a := newNativeApp(&shellService{client: client})
	t.Cleanup(a.cancel)
	return a
}

func TestNativeHTTPBoundaries(t *testing.T) {
	if num(object{"expires_at": float64(1800000000)}, "expires_at") != 1800000000 {
		t.Fatal("timestamp lost precision")
	}
	for _, p := range []string{"", "file", "//host/p", "/../account", "/%2e%2e/escape", "/list\\data", "/x#fragment", "/profile/name with space", "/%2fexample.org"} {
		if _, err := teamURL(defaultServer, p); err == nil {
			t.Fatalf("accepted %q", p)
		}
	}
	for _, address := range []string{"http://example.org", "https://example.org/path", "https://user@example.org"} {
		if _, err := teamURL(address, "/entries"); err == nil {
			t.Fatal(address)
		}
	}
	if downloadName("attachment; filename*=UTF-8''%E5%AD%97%E5%B9%95%2Fx.zip") != "字幕_x.zip" {
		t.Fatal("UTF-8 filename")
	}
	a := nativeFixture(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/uploads":
			if r.Header.Get("X-CSRF-Token") != "session" {
				t.Error("missing csrf")
			}
			if err := r.ParseMultipartForm(1024); err != nil {
				t.Error(err)
				return
			}
			defer r.MultipartForm.RemoveAll()
			if !reflect.DeepEqual(r.MultipartForm.Value["tag"], []string{"a", "b"}) {
				t.Error("field order")
			}
			for i, file := range r.MultipartForm.File["files"] {
				f, err := file.Open()
				if err != nil {
					t.Error(err)
					return
				}
				data, _ := io.ReadAll(f)
				f.Close()
				if file.Filename != []string{"甲.md", "乙.md"}[i] || string(data) != file.Filename {
					t.Error("file order")
				}
			}
			io.WriteString(w, "{}")
		case "/api/forbidden":
			w.WriteHeader(403)
			io.WriteString(w, "{\"detail\":\"权限不足\"}")
		case "/api/invalid":
			w.WriteHeader(403)
			io.WriteString(w, "{\"detail\":\"会话校验失败\"}")
		case "/api/conflict":
			w.WriteHeader(409)
		default:
			w.WriteHeader(401)
		}
	}))
	defer server.Close()
	a.api.server = server.URL
	a.setCSRF("session")
	form := uploadForm{Values: url.Values{"tag": {"a", "b"}}, Files: []uploadFile{{"files", "甲.md", []byte("甲.md")}, {"files", "乙.md", []byte("乙.md")}}}
	if err := a.api.call("POST", "/uploads", form, nil); err != nil {
		t.Fatal(err)
	}
	for p, expired := range map[string]bool{"/auth/login": false, "/auth/register": false, "/auth/sign-in": false, "/entries": true, "/forbidden": false, "/invalid": true, "/conflict": false} {
		if err := a.api.call("GET", p, nil, nil); statusOf(err) == 0 || expiredSession(err) != expired {
			t.Errorf("%s %v", p, err)
		}
	}
	old := a.api
	a.resetCloud()
	if old.ctx.Err() != context.Canceled || a.api.csrf != "" || a.api.ctx.Err() != nil {
		t.Fatal("old request context or CSRF token survived")
	}
}
func TestNativeSavedStateAndRestart(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("requires Windows DPAPI")
	}
	a := nativeFixture(t)
	r := resumeRoute{Route: "review", User: "user", Team: "team", Param: "text", Saved: time.Now()}
	if err := a.writeState(updateRouteKey, r); err != nil {
		t.Fatal(err)
	}
	a.restoreRoute()
	if a.resume.Route != "review" {
		t.Fatal("resume lost")
	}
	a.resumePage()
	if a.route != "local" {
		t.Error("restored private route before sign-in")
	}
	a.restoreRoute()
	var stored *resumeRoute
	if err := a.readState(updateRouteKey, &stored); err != nil || stored != nil {
		t.Fatalf("not consumed: %v, %v", stored, err)
	}
	if err := a.swapState("key", nil, "私人正文"); err != nil {
		t.Fatal(err)
	}
	if err := a.swapState("key", nil, "新草稿"); err == nil {
		t.Fatal("overwrote another window")
	}
	dir, _ := stateDirectory()
	file := filepath.Join(dir, recordName("key"))
	raw, err := os.ReadFile(file)
	if err != nil || strings.Contains(string(raw), "私人正文") {
		t.Fatal("state not sealed")
	}
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := a.writeState("key", "overwrite"); err == nil {
		t.Fatal("overwrote corrupted content")
	}
	if err := a.writeState("unrelated", true); err != nil {
		t.Fatal(err)
	}
	a.busy = "安装中"
	if a.canLeave() {
		t.Fatal("allowed exit during replacement")
	}
}
func saveNativeImage(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	dir := os.Getenv("REVIEW_NATIVE_SCREENSHOTS")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}
func TestNativeShellLayout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/settings":
			fmt.Fprint(w, `{"team_id":"team","name":"校对组"}`)
		case "/api/users":
			fmt.Fprint(w, "[]")
		default:
			t.Errorf("unexpected shell request %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	for _, size := range [][2]int{{900, 640}, {1280, 860}, {1600, 900}} {
		w, h := size[0], size[1]
		t.Run(fmt.Sprintf("%dx%d", w, h), func(t *testing.T) {
			a := nativeFixture(t)
			a.api.server = server.URL
			name := "美香字幕组"
			copyName := "个人知识库"
			a.user = object{"role": "member", "name": "测试成员", "username": "member"}
			a.team = object{"id": "team", "name": "校对组", "can_manage": true}
			if w == 900 {
				name = strings.Repeat("特别节目翻译与终校参考资料", 4)
				copyName = strings.Repeat("个人备份", 12)
				a.team["name"] = strings.Repeat("翻译校对团队", 16)
				a.user["name"] = strings.Repeat("成员昵称", 20)
			}
			a.account.ready, a.account.initialized = true, true
			a.local.loaded = true
			a.local.status = NonokaStatusView{
				HasLiveDB: true, Active: "active", ActiveLabel: name, HasUnsavedEdits: w == 900,
				NonokaDir: `C:\Users\Test\AppData\Roaming\Nonoka X\engines\finesub-knowledge\knowledge`,
				Slots: []NonokaSlotItem{
					{Name: "active", Label: name, UpdatedAt: "2026-12-29T08:00:00+08:00", Active: true, ReleaseName: "v1.0", Subjects: 12},
					{Name: "personal", Label: copyName, UpdatedAt: "2026-12-28T08:00:00+08:00"},
				},
			}
			tt := ui.NewTester(a.view, w, h)
			saveNativeImage(t, tt, fmt.Sprintf("library-%d", w))
			bounds := func(label string) ui.Rect {
				t.Helper()
				r, ok := tt.Find(label)
				if !ok || r.W <= 0 || r.H <= 0 || r.X < 0 || r.Y < 0 || r.X+r.W > float32(w) || r.Y+r.H > float32(h) {
					t.Fatalf("%q outside %dx%d: %+v", label, w, h, r)
				}
				return r
			}
			for _, text := range []string{"合并知识库", "更多知识库操作", "切换到 " + copyName} {
				bounds(text)
			}
			nav, trigger := bounds("共享与同步"), bounds("用户菜单")
			if trigger.X >= nav.X+nav.W || trigger.X+trigger.W > nav.X+nav.W+16 ||
				trigger.Y < nav.Y+nav.H || trigger.Y+trigger.H < float32(h)-40 || !tt.HasText("普通成员") {
				t.Fatal("用户菜单入口应保留在侧栏左下角", nav, trigger)
			}
			checkClosed := func() {
				t.Helper()
				for _, label := range []string{"切换团队", "管理员登录", "管理设置", "设置", "账号设置", "退出账号", "退出管理员登录"} {
					if _, found := tt.Find(label); found {
						t.Fatalf("用户菜单收起时仍显示 %s", label)
					}
				}
			}
			openMenu := func(management, exit string) {
				t.Helper()
				checkClosed()
				localClick(t, tt, "用户菜单")
				rows := []string{"切换团队"}
				if management != "" {
					rows = append(rows, management)
				}
				for _, label := range []string{"管理员登录", "管理设置", "退出账号", "退出管理员登录", "登录", "加入团队"} {
					if _, found := tt.Find(label); found != (label == management || label == exit) {
						t.Fatalf("菜单入口与权限不符，%q 可见 %v", label, found)
					}
				}
				var bottom float32
				for _, label := range append(rows, "设置", "账号设置", exit) {
					row := bounds(label)
					if row.Y < bottom || row.Y+row.H > trigger.Y || row.X >= trigger.X+trigger.W {
						t.Fatalf("%s 未在用户菜单入口上方依次排列：%+v %+v", label, row, trigger)
					}
					bottom = row.Y + row.H
				}
			}
			openMenu("管理员登录", "退出账号")
			saveNativeImage(t, tt, fmt.Sprintf("user-menu-%d", w))
			tt.Key(0, ui.KeyEscape)
			openMenu("管理员登录", "退出账号")
			tt.ClickAt(float32(w)-10, float32(h)-10)
			openMenu("管理员登录", "退出账号")
			localClick(t, tt, "用户菜单")
			openMenu("管理员登录", "退出账号")
			localClick(t, tt, "管理员登录")
			if !a.account.loginOpen || !tt.HasText("管理员账号") || tt.HasText("注册账号") || a.route != "local" {
				t.Fatal("应在原页面确认管理员身份", tt.Texts())
			}
			tt.Key(0, ui.KeyEscape)
			if a.account.loginOpen || a.admin() || a.route != "local" {
				t.Fatal("取消管理员登录不应改变权限或页面")
			}
			a.team["can_manage"] = false
			tt.Frame()
			checkClosed()
			for _, label := range []string{"搜索知识库", "Ctrl K", "查看通知"} {
				if _, ok := tt.Find(label); ok {
					t.Fatalf("已移除的全局操作仍可见 %s", label)
				}
			}
			if top := bounds("知识库配置").Y; top < 42 || top > 72 {
				t.Fatal("主页应紧接窗口标题栏", top)
			}
			tt.Key(ui.Cmd, ui.KeyK)
			if a.route != "local" || tt.Focused("搜索知识库") {
				t.Fatal("主页不应再响应全局搜索快捷键")
			}
			openMenu("", "退出账号")
			if err := tt.Click("账号设置"); err != nil || a.route != "account" {
				t.Fatalf("personal settings %s %v", a.route, err)
			}
			if _, ok := tt.Find("退出账号"); ok {
				t.Fatal("选择账号设置后菜单未收起")
			}
			a.route = "local"
			a.team["can_manage"] = true
			a.user["role"] = "admin"
			tt.Frame()
			openMenu("管理设置", "退出管理员登录")
			if err := tt.Click("管理设置"); err != nil || a.route != "settings" || a.account.tab != "knowledge" {
				t.Fatalf("管理设置 %s %v", a.route, err)
			}
			localClick(t, tt, "用户菜单")
			if err := tt.Click("切换团队"); err != nil || a.route != "teams" {
				t.Fatalf("切换团队 %s %v", a.route, err)
			}
		})
	}
}

func TestNativeSidebarWithoutTeam(t *testing.T) {
	a := nativeFixture(t)
	a.local.loaded = true
	a.account.ready, a.account.initialized = true, true
	tt := ui.NewTester(a.view, 900, 640)
	nav := reviewVisible(t, tt, "编辑知识库")
	trigger := reviewVisible(t, tt, "用户菜单")
	if !tt.HasText("未登录") || trigger.X >= nav.X+nav.W || trigger.Y+trigger.H < 600 {
		t.Fatal("未登录时应保留左下角用户菜单", trigger)
	}
	for _, label := range []string{"登录", "设置"} {
		if _, ok := tt.Find(label); ok {
			t.Fatalf("未展开用户菜单时出现了 %s", label)
		}
	}
	localClick(t, tt, "用户菜单")
	for _, label := range []string{"加入团队", "切换团队", "管理员登录", "管理设置", "账号设置", "退出账号", "查看通知"} {
		if _, ok := tt.Find(label); ok {
			t.Fatalf("未登录时出现了 %s", label)
		}
	}
	config := reviewVisible(t, tt, "设置")
	login := reviewVisible(t, tt, "登录")
	if login.Y+login.H > config.Y || config.Y+config.H > trigger.Y {
		t.Fatal("登录与设置应依次排列在用户菜单入口上方", login, config, trigger)
	}
	saveNativeImage(t, tt, "user-menu-guest-900")
	tt.Key(0, ui.KeyDown)
	if !tt.Focused("设置") {
		t.Fatal("方向键应在菜单内移动焦点")
	}
	tt.Key(0, ui.KeyUp)
	tt.Key(0, ui.KeyEnter)
	if !a.account.loginOpen || !tt.HasText("账号登录") || !tt.HasText("注册账号") || a.route != "local" {
		t.Fatal("登录应在当前页面打开账号弹窗", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	if a.account.loginOpen || a.user != nil || a.route != "local" {
		t.Fatal("关闭登录弹窗后应保持未登录状态")
	}
	if _, ok := tt.Find("设置"); ok {
		t.Fatal("选择登录后应收起用户菜单")
	}
	a.user = object{"role": "member", "username": "reader"}
	tt.Frame()
	if tt.HasText("未登录") || !tt.HasText("个人账号") || !tt.HasText("reader") {
		t.Fatal("未加入团队时应显示个人账号", tt.Texts())
	}
	localClick(t, tt, "用户菜单")
	for _, label := range []string{"登录", "管理员登录", "管理设置", "切换团队"} {
		if _, ok := tt.Find(label); ok {
			t.Fatalf("个人账号不应出现 %s", label)
		}
	}
	var bottom float32
	for _, label := range []string{"加入团队", "设置", "账号设置", "退出账号"} {
		row := reviewVisible(t, tt, label)
		if row.Y < bottom || row.Y+row.H > trigger.Y {
			t.Fatalf("个人账号菜单项 %s 重叠或越界：%+v", label, row)
		}
		bottom = row.Y + row.H
	}
	if err := tt.Click("加入团队"); err != nil || a.route != "teams" {
		t.Fatalf("加入团队 %s %v", a.route, err)
	}
	localClick(t, tt, "用户菜单")
	if err := tt.Click("账号设置"); err != nil || a.route != "account" {
		t.Fatalf("个人账号设置 %s %v", a.route, err)
	}
}

func TestNativeShellAndTeamRelease(t *testing.T) {
	a := nativeFixture(t)
	a.local.loaded = true
	tt := ui.NewTester(a.view, 900, 640)
	if !tt.HasText("我的知识库") || tt.HasText("团队知识库") {
		t.Fatal(tt.Texts())
	}
	saveNativeImage(t, tt, "home")
	localClick(t, tt, "用户菜单")
	if err := tt.Click("设置"); err != nil || !tt.HasText("模型提供方") || tt.HasText("检查更新") {
		t.Fatal(err, tt.Texts())
	}
	saveNativeImage(t, tt, "config")
	localClick(t, tt, "关于")
	if !tt.HasText("检查更新") || !tt.HasText("字体许可") || tt.HasText("保存配置") {
		t.Fatal(tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	if a.local.panel != "" {
		t.Fatal(a.local.panel)
	}
	a.user = object{"role": "admin", "name": "测试管理员"}
	a.team = object{"id": "alpha", "name": "校对组"}
	a.route = "releases"
	r := &a.releases
	r.selected = map[string]bool{}
	r.history = []object{{"id": "release1", "current": true, "status": "ready", "name": "第一版", "count": 3, "report": object{"sha256": strings.Repeat("a", 64)}}}
	r.candidates = []object{
		{"id": "one", "group_id": "group", "title": "节目", "structured_push": true},
		{"id": "two", "group_id": "group", "title": "术语"},
		{"id": "three", "group_id": "group", "title": "考证", "blockers": []any{"需要处理冲突"}},
	}
	tt = ui.NewTester(a.view, 1280, 860)
	if !tt.HasText("团队知识库") || !tt.HasText("创建发布") {
		t.Fatal(tt.Texts())
	}
	saveNativeImage(t, tt, "releases")
	if err := tt.Click("节目"); err != nil || len(r.selected) != 2 || r.selected["three"] {
		t.Fatalf("selection %v %v", err, r.selected)
	}
	if err := tt.Click("创建发布 · 2"); err != nil || !r.publishing {
		t.Fatal(err, tt.Texts())
	}
	r.exception = true
	if _, err := r.payload(); err == nil {
		t.Fatal("missing exception reason")
	}
	r.reason = "已核对授权"
	body, err := r.payload()
	if err != nil || str(body, "notes") != "共享例外：已核对授权" {
		t.Fatal(body, err)
	}
	r.rollback = r.history[0]
	if _, err := r.payload(); err == nil {
		t.Fatal("rollback without preview")
	}
	r.preview = object{"parent_id": "v2"}
	if _, err := r.payload(); err == nil {
		t.Fatal("rollback without a reason")
	}
	r.notes = "回退错误数据"
	body, err = r.payload()
	if err != nil || str(body, "expected_parent") != "v2" || len(body["revision_ids"].([]string)) != 0 {
		t.Fatal(body, err)
	}
	if releaseBlocker(object{"status": "ready", "count": 1}) == "" {
		t.Fatal("accepted missing checksum")
	}
	a.user = object{"role": "member"}
	if a.canOpen("settings") || a.canOpen("merge") || a.canOpen("imports") {
		t.Fatal("privileged route")
	}
}
func TestNativeConfirmationAndUpdate(t *testing.T) {
	a := nativeFixture(t)
	var confirmed bool
	a.confirm("确认替换", "会先保存当前库", func() { confirmed = true })
	tt := ui.NewTester(a.view, 900, 640)
	tt.ClickAt(5, 5)
	if a.dialog.yes == nil || confirmed {
		t.Fatal("outside click dismissed confirmation")
	}
	tt.Key(0, ui.KeyEnter)
	if confirmed || a.dialog.yes != nil {
		t.Fatal("cancel must be the default")
	}
	a.busy = "处理中"
	tt.SetSize(920, 640)
	_ = tt.Click("用户菜单")
	if _, open := tt.Find("设置"); open || a.local.panel != "" {
		t.Fatal("interaction during mutation")
	}
	a.busy = ""
	a.updates = nativeUpdates{open: true, info: &UpdateInfo{Version: "test", Prepared: true}}
	tt.SetSize(900, 640)
	if !tt.HasText("重启生效") || !tt.HasText("不会撤销") {
		t.Fatal(tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	if a.updates.open || !a.updates.info.Prepared {
		t.Fatal("lost installed update")
	}
	a.task("失败", func() error { return errors.New(defaultServer) }, a.fail)
	if a.busy != "" || strings.Contains(a.message, defaultServer) {
		t.Fatal("task cleanup")
	}
}

func TestNativeReviewClientHeaderTimeoutMatchesBackendValidation(t *testing.T) {
	client, err := newReviewClient()
	if err != nil {
		t.Fatal(err)
	}
	tr, ok := client.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("unexpected transport %T", client.Transport)
	}
	if tr.ResponseHeaderTimeout < 90*time.Second || tr.ResponseHeaderTimeout >= client.Timeout {
		t.Fatalf("ResponseHeaderTimeout=%v, Timeout=%v; expected >=90s and <Timeout", tr.ResponseHeaderTimeout, client.Timeout)
	}
}

func TestNativeReleaseSilentPollLightweightStatusAndPauseOnError(t *testing.T) {
	statusCalls := 0
	fullCalls := 0
	statusState := "queued"
	failStatus := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/releases/status":
			statusCalls++
			if failStatus {
				w.WriteHeader(502)
				return
			}
			latest := ""
			processing := statusState == "queued" || statusState == "processing"
			if statusState == "ready" {
				latest = "rel-1"
			}
			fmt.Fprintf(w, `{"latest_release":%q,"processing":%v,"statuses":{"rel-1":%q}}`, latest, processing, statusState)
		case "/api/releases":
			fullCalls++
			fmt.Fprintf(w, `[{"id":"rel-1","name":"第一版","status":%q,"current":%v,"count":1,"report":{}}]`, statusState, statusState == "ready")
		case "/api/releases/candidates":
			fmt.Fprint(w, `[]`)
		default:
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	a := nativeFixture(t)
	a.api.server = server.URL
	a.user = object{"role": "admin", "id": "u"}
	a.team = object{"id": "t", "name": "组"}
	a.route = "releases"
	a.releases.history = []object{{"id": "rel-1", "name": "第一版", "status": "queued"}}

	// Poll while processing: silent (no a.busy), only hits lightweight /releases/status.
	statusState = "processing"
	a.pollReleases()
	if a.busy != "" || statusCalls != 1 || fullCalls != 0 || str(a.releases.history[0], "status") != "processing" {
		t.Fatalf("expected silent status-only poll: busy=%q statusCalls=%d fullCalls=%d status=%q", a.busy, statusCalls, fullCalls, str(a.releases.history[0], "status"))
	}

	// Failure pauses polling so subsequent ticks do not spam errors.
	failStatus = true
	a.pollReleases()
	if !a.releases.paused || statusCalls != 2 {
		t.Fatalf("expected polling to pause after error: paused=%v statusCalls=%d", a.releases.paused, statusCalls)
	}
	a.pollReleases()
	if statusCalls != 2 {
		t.Fatalf("paused release polling continued making requests: %d", statusCalls)
	}

	// Manual refresh clears pause; subsequent poll sees ready and fetches full list silently.
	failStatus = false
	a.releases.paused = false
	statusState = "ready"
	a.pollReleases()
	if a.busy != "" || fullCalls != 1 || !yes(a.releases.history[0], "current") {
		t.Fatalf("expected silent full refresh on completion: busy=%q fullCalls=%d history=%v", a.busy, fullCalls, a.releases.history)
	}
}

func TestNativeImportSilentPollAndUnsavedGuards(t *testing.T) {
	importCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/imports/b1" {
			importCalls++
			fmt.Fprint(w, `{"id":"b1","name":"测试批次","status":"preview","items":[{"id":"i1","path":"common/a.md","classification":"new"}]}`)
			return
		}
		w.WriteHeader(404)
	}))
	defer server.Close()
	a := nativeFixture(t)
	a.api.server = server.URL
	a.user = object{"role": "admin", "id": "u"}
	a.team = object{"id": "t", "name": "组"}
	a.route = "imports"
	a.ingest.batch.active = object{"id": "b1", "status": "queued"}

	a.pollIngest()
	if a.busy != "" || importCalls != 1 || str(a.ingest.batch.active, "status") != "preview" {
		t.Fatalf("import poll blocked or failed: busy=%q calls=%d active=%v", a.busy, importCalls, a.ingest.batch.active)
	}

	// Unsaved upload form blocks leaving and prompts confirmation on goTo.
	a.ingest.batch.upload = true
	a.ingest.batch.name = "未上传批次"
	if a.canLeave() {
		t.Fatal("unsaved import form passed canLeave")
	}
	a.goTo("local")
	if a.route != "imports" || a.dialog.yes == nil {
		t.Fatalf("goTo did not prompt for unsaved import form: route=%s dialog=%v", a.route, a.dialog.title)
	}
	a.dialog.yes()
	if a.route != "local" {
		t.Fatalf("confirming leave did not navigate: %s", a.route)
	}

	// Unsaved contribution form blocks leaving.
	a.route = "contribute"
	a.ingest.submission = contributionState{mode: "delete", path: "common/待删.md"}
	if a.canLeave() {
		t.Fatal("unsaved contribution form passed canLeave")
	}
	a.ingest.submission.submitted = "已提交 1 项改动"
	if !a.canLeave() {
		t.Fatal("submitted contribution form still blocked leaving")
	}

	// Unsaved review note / reason blocks leaving.
	a.route = "review"
	a.review.note = "还没提交的备注"
	if a.canLeave() {
		t.Fatal("unsaved review note passed canLeave")
	}
	a.review.note = ""
	a.review.reason = "还没提交的裁决理由"
	if a.canLeave() {
		t.Fatal("unsaved review reason passed canLeave")
	}
	a.review.reason = ""
	if !a.canLeave() {
		t.Fatal("clean review blocked leaving")
	}
}
