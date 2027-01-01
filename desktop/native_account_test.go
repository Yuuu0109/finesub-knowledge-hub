package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/egoist/mygo/ui"
)

func newNativeAccountTest(t *testing.T, server string) *nativeApp {
	t.Helper()
	client, err := newReviewClient()
	if err != nil {
		t.Fatal(err)
	}
	a := newNativeApp(&shellService{client: client})
	t.Cleanup(func() { a.cancel(); client.CloseIdleConnections() })
	a.api.server = server
	prev := localConfigDir
	localConfigDir = t.TempDir()
	t.Cleanup(func() { localConfigDir = prev })
	return a
}

func TestNativeAccountRegistrationAndPermissions(t *testing.T) {
	a := newNativeAccountTest(t, "http://127.0.0.1")
	a.account.ready = true
	a.openLogin()
	view := ui.NewTester(a.view, 900, 640)
	if err := view.Click("注册账号"); err != nil {
		t.Fatal(err)
	}
	if !a.account.login.register || !view.HasText("团队口令") || view.HasText("昵称") {
		t.Fatalf("注册表单有误 %q", view.Texts())
	}
	a.account.login.username = " ReAdEr "
	a.account.login.password = "example-pass"
	for _, bad := range []string{"", "  ", strings.Repeat("甲", 129)} {
		a.account.login.invite = bad
		if _, _, err := a.loginRequest(); err == nil {
			t.Error("缺少合法团队口令")
		}
	}
	a.account.login.invite = " join-A "
	path, body, err := a.loginRequest()
	if err != nil || path != "/auth/register" || !reflect.DeepEqual(body, object{"username": "ReAdEr", "password": "example-pass", "invite": "join-A"}) {
		t.Fatal("注册字段或大小写不匹配")
	}
	a.user = object{"id": "1", "username": "writer", "name": "甲", "role": "member"}
	a.team = object{"id": "A"}
	a.account.initialized = true
	if _, _, err := a.loginRequest(); err == nil {
		t.Fatal("无团队授权的账号可确认管理权限")
	}
	a.team["can_manage"] = true
	path, body, err = a.loginRequest()
	if err != nil || path != "/auth/login" || str(body, "username") != "writer" || len(body) != 2 {
		t.Fatal("管理员确认必须使用当前账号")
	}
	a.goTo("account")
	if a.account.login != (loginFields{}) || a.account.loginOpen {
		t.Fatal("登录信息未清理")
	}
	view.Frame()
	if !view.HasText("修改密码并重新登录") {
		t.Fatal(view.Texts())
	}
	if a.canOpen("settings") {
		t.Fatal("普通成员进入管理设置")
	}
}

func TestNativeAccountLegacyServerAndLossOfMembership(t *testing.T) {
	var denied atomic.Bool
	var checks atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/bootstrap":
			fmt.Fprint(w, `{"initialized":true}`)
		case "/api/auth/me":
			checks.Add(1)
			if denied.Load() {
				w.WriteHeader(http.StatusUnauthorized)
				fmt.Fprint(w, `{"detail":"请重新登录"}`)
				return
			}
			fmt.Fprint(w, `{"account":true,"user":{"id":"reader","name":"Reader","role":"member"},"team":null,"teams":[],"csrf":"current"}`)
		default:
			t.Errorf("没有团队时发出了受限请求 %s", r.URL.Path)
		}
	}))
	defer server.Close()
	a := newNativeAccountTest(t, server.URL)
	a.connectAccount(true)
	if a.account.ready || !strings.Contains(a.account.connectionError, "更新服务器") {
		t.Fatal("旧服务器错误开放了个人账号登录")
	}
	a.account.ready = true
	a.user = object{"id": "reader", "role": "admin"}
	a.team = object{"id": "A"}
	a.account.notices = []object{{"id": "old"}}
	a.account.code = "old"
	a.search = "旧检索"
	a.setCSRF("old")
	a.fail(&teamError{code: 403, detail: "团队权限已变更"})
	if a.admin() || a.team != nil || a.user == nil || a.csrf != "current" || a.account.code != "" || a.search != "" || a.unreadCount() != 0 || checks.Load() != 1 {
		t.Fatal("成员资格变更未清理旧团队信息，或误清理个人账号")
	}
	denied.Store(true)
	a.pollNotices()
	if a.user != nil || a.csrf != "" || a.route != "local" {
		t.Fatal("会话失效后仍保留登录状态")
	}
}

func TestNativeAccountLoginSwitchAndRestore(t *testing.T) {
	var current atomic.Int32
	var calls atomic.Int32
	var read atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		team := "A"
		if current.Load() != 0 {
			team = "B"
		}
		var data object
		if r.Method == "POST" {
			if err := json.NewDecoder(r.Body).Decode(&data); err != nil {
				t.Error(err)
			}
			if r.URL.Path != "/api/auth/sign-in" && r.Header.Get("X-CSRF-Token") != "csrf-"+team {
				t.Error("提交未使用当前团队的 CSRF")
			}
		}
		var result any
		switch r.URL.Path {
		case "/api/bootstrap":
			result = object{"initialized": true, "account_auth": true}
		case "/api/auth/sign-in", "/api/auth/switch", "/api/auth/me":
			switch r.URL.Path {
			case "/api/auth/sign-in":
				if str(data, "username") != "reader" {
					t.Error("登录账号错误")
				}
			case "/api/auth/switch":
				if str(data, "team_id") != "B" {
					t.Error("切换团队请求错误")
				}
				current.Store(1)
				team = "B"
			case "/api/auth/me":
				if _, err := r.Cookie(accessCookie); err != nil {
					t.Error("未恢复个人账号")
				}
			}
			if r.Method == "POST" {
				http.SetCookie(w, &http.Cookie{Name: accessCookie, Value: "access-" + team, Path: "/", HttpOnly: true, MaxAge: 900})
			}
			result = object{"account": true, "csrf": "csrf-" + team, "user": object{"id": "one", "username": "reader", "role": "member", "name": "Reader"}, "team": object{"id": team, "name": team}, "teams": []object{{"id": "A", "name": "A"}, {"id": "B", "name": "B"}}}
		case "/api/settings":
			result = object{"team_id": team, "name": team, "profile": "finesub-0.10.0"}
		case "/api/users":
			result = []object{{"id": "1", "name": "成员" + team}}
		case "/api/notices/read":
			read.Store(true)
			result = object{"ok": true}
		case "/api/notices":
			result = []object{{"id": "N", "text": "通知" + team, "read": read.Load()}}
		case "/api/entries":
			result = object{"total": 0, "items": []object{}}
		case "/api/auth/leave":
			result = object{"ok": true}
		default:
			t.Errorf("意外请求 %s", r.URL.Path)
			w.WriteHeader(404)
			return
		}
		if err := json.NewEncoder(w).Encode(result); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	a := newNativeAccountTest(t, server.URL)
	a.restoreAccount()
	if calls.Load() != 0 {
		t.Fatal("无已保存会话时启动不应联网")
	}
	a.openLogin()
	a.account.login.username, a.account.login.password = "reader", "example-pass"
	a.submitLogin()
	if str(a.team, "id") != "A" || a.unreadCount() != 1 || a.account.loginOpen || a.account.login != (loginFields{}) || a.route != "local" {
		t.Fatalf("登录或通知恢复失败 %s", a.message)
	}
	a.goTo("teams")
	a.search = "旧搜索"
	ctx := a.api.ctx
	tt := ui.NewTester(a.viewAccount, 640, 530)
	if err := tt.Click("切换"); err != nil {
		t.Fatal(err)
	}
	if str(a.team, "id") != "B" || a.search != "" || ctx.Err() == nil || a.csrf != "csrf-B" || len(a.people) != 1 || str(a.people[0], "name") != "成员B" || str(a.account.notices[0], "text") != "通知B" {
		t.Fatal("切换后仍包含旧团队数据")
	}
	a.goTo("notices")
	tt.Frame()
	if err := tt.Click("全部标为已读"); err != nil || a.unreadCount() != 0 {
		t.Fatalf("通知已读 %v", err)
	}
	if runtime.GOOS == "windows" {
		client, err := newReviewClient()
		if err != nil {
			t.Fatal(err)
		}
		defer client.CloseIdleConnections()
		b := newNativeApp(&shellService{client: client})
		defer func() { b.cancel() }()
		b.api.server = server.URL
		// The user can open login while the startup restore is in flight.
		b.account.loginOpen = true
		b.restoreAccount()
		if str(b.team, "id") != "B" || b.admin() || b.route != "local" || b.account.loginOpen {
			t.Fatalf("未能恢复账号 %s", b.message)
		}
	}
	a.route = "local"
	a.signOut()
	if a.user != nil || a.team != nil || a.csrf != "" || a.account.notices != nil {
		t.Fatal("退出没有清除当前身份")
	}
}

func TestNativeAccountAdminActionsAndStaleData(t *testing.T) {
	me := object{"id": "owner", "role": "admin"}
	member := object{"id": "reader", "role": "member", "name": "甲", "username": "reader", "active": true, "account_active": true, "has_membership": true}
	user := object{"id": "reader", "name": "甲", "username": "reader", "role": "member", "active": true}
	if n := len(accountMemberActions(me, member, user)); n != 1 {
		t.Fatalf("团队管理员可见操作 %d", n)
	}
	// Team administrators get /users.active=false when membership has
	// been disabled. Only the member list tells them the account is active.
	member["active"] = false
	suspended := &nativeApp{route: "settings", user: me, team: object{"id": "A"}, people: []object{{"id": "reader", "active": false}}}
	suspended.account.tab = "members"
	suspended.account.members = []object{member}
	if !ui.NewTester(suspended.viewAccount, 640, 550).HasText("恢复成员") {
		t.Fatal("团队管理员无法恢复仅在当前团队停用的成员")
	}
	member["active"] = true
	me["is_super_admin"] = true
	if n := len(accountMemberActions(me, member, user)); n != 3 {
		t.Fatalf("超级管理员可见操作 %d", n)
	}
	if n := len(accountMemberActions(me, member, nil)); n != 2 {
		t.Fatal("没有账号字段时允许全局操作")
	}
	if n := len(accountMemberActions(me, me, me)); n != 0 {
		t.Fatal("允许修改自身权限")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/users":
			fmt.Fprint(w, `[{"id":"reader","role":"admin","username":"reader","active":true,"name":"甲"}]`)
		case "/api/team/members":
			_ = json.NewEncoder(w).Encode([]object{member})
		case "/api/teams":
			fmt.Fprint(w, `[{"id":"A","active":true,"admin_ids":["external","late"]}]`)
		case "/api/team/invites":
			fmt.Fprint(w, `{"id":"invite","hint":"1234","code":"example-1234"}`)
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer server.Close()
	a := newNativeAccountTest(t, server.URL)
	if err := verifyGlobalAccount(a.api, me, member, user); err == nil {
		t.Fatal("未发现全局角色已改变")
	}
	team := object{"id": "A", "active": true, "admin_ids": []string{"external"}}
	if err := verifyAccountTeam(a.api, team, true); err == nil {
		t.Fatal("未发现管理员授权列表已改变")
	}
	a.route, a.user, a.team = "settings", me, team
	s := &a.account
	s.tab = "invites"
	tt := ui.NewTester(a.viewAccount, 640, 540)
	if err := tt.Click("创建团队口令"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("生成团队口令"); err != nil {
		t.Fatal(err)
	}
	if s.code == "" || len(s.invites) != 1 || s.invites[0]["code"] != nil {
		t.Fatal("完整口令只能在创建成功时显示一次")
	}
	if err := tt.Click("完成"); err != nil || s.code != "" {
		t.Fatalf("口令未清理 %v", err)
	}
	s.tab, s.managed = "teams", []object{team}
	a.people = []object{{"id": "manager", "name": "管理人", "username": "manager", "role": "admin", "active": true}}
	tt.Frame()
	if err := tt.Click("分配管理员"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("管理人 · manager"); err != nil {
		t.Fatal(err)
	}
	if !sameAccountIDs(s.selected, []string{"manager", "external"}) {
		t.Fatalf("未保留列表外授权 %v", s.selected)
	}
}
