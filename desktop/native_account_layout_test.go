package main

import (
	"fmt"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// Use the normal shell for layout checks. Long names and the largest set
// of role-specific buttons must fit at the minimum supported window size.
func TestNativeAccountLayout(t *testing.T) {
	for _, size := range [][2]int{{900, 640}, {1280, 860}} {
		w, h := size[0], size[1]
		t.Run(fmt.Sprint(w), func(t *testing.T) {
			a := nativeFixture(t)
			a.local.loaded = true
			s := &a.account
			s.ready, s.initialized = true, true
			tt := ui.NewTester(a.view, w, h)
			capture := func(name string, labels ...string) {
				t.Helper()
				tt.Frame()
				saveNativeImage(t, tt, fmt.Sprintf("account-%d-%s", w, name))
				for _, label := range labels {
					r, ok := tt.Find(label)
					if !ok || r.W <= 0 || r.H <= 0 || r.X < 0 || r.Y < 0 || r.X+r.W > float32(w) || r.Y+r.H > float32(h) {
						t.Fatalf("%s %s 超出窗口范围 %+v", name, label, r)
					}
				}
			}
			click := func(label string) {
				t.Helper()
				if err := tt.Click(label); err != nil {
					t.Fatalf("%s %v", label, err)
				}
			}
			click("用户菜单")
			click("登录")
			if !s.loginOpen || a.route != "local" {
				t.Fatal("登录应在当前页面弹出")
			}
			capture("login", "账号登录", "注册账号", "取消", "关闭")
			s.login.username = "reader"
			click("关闭")
			if s.loginOpen || s.login != (loginFields{}) || a.route != "local" {
				t.Fatal("关闭按钮须清理登录表单并停留在原工作区")
			}
			click("用户菜单")
			click("登录")
			click("注册账号")
			s.login.username = "reader"
			s.login.password = strings.Repeat("x", 10)
			capture("register", "团队口令", "注册", "取消")
			tt.Key(0, ui.KeyEscape)
			if s.loginOpen || s.login != (loginFields{}) || a.route != "local" {
				t.Fatal("关闭登录时须清理凭据且保留原页面")
			}
			long := strings.Repeat("字幕校对与后期制作团队", 7)
			a.user = object{"id": "one", "username": "reader", "name": long, "role": "member"}
			a.team = object{"id": "team", "slug": "default", "name": "海岸字幕组", "profile": "finesub-0.10.0", "active": true, "current": true, "can_manage": true, "admin_ids": []string{}}
			a.teams = []object{a.team, {"id": "other", "name": long, "slug": "other", "active": true, "profile": "finesub-0.9.0", "admin_ids": []string{}}}
			tt.Frame()
			click("用户菜单")
			click("账号设置")
			s.nickname, s.password = "未保存昵称", "unsaved-value"
			capture("personal", "保存昵称", "修改密码并重新登录")
			click("用户菜单")
			click("管理员登录")
			if !s.loginOpen || s.login != (loginFields{}) {
				t.Fatal("管理员登录意外带入其他表单")
			}
			s.login.password = strings.Repeat("x", 10)
			capture("admin-login", "取消")
			click("取消")
			if s.loginOpen || s.login != (loginFields{}) || a.route != "account" || s.nickname != "未保存昵称" || s.password != "unsaved-value" {
				t.Fatal("取消管理员登录时破坏了原账号表单")
			}
			click("我的团队")
			capture("my-teams", "切换", "加入团队")
			const date = "2026-12-31T12:00:00Z"
			a.route = "notices"
			s.notices = []object{{"id": "n", "text": long, "entry_id": "entry", "created_at": date}, {"id": "n2", "text": "团队知识库已更新", "created_at": date, "read": true}}
			capture("notices", "查看词条", "全部标为已读")
			a.user = object{"id": "admin", "username": "admin", "name": "管理员", "role": "admin", "is_super_admin": true}
			a.settings = object{"profiles": object{"finesub-0.10.0": object{"name": "FineSub 0.10.0"}, "finesub-0.9.0": object{"name": "FineSub 0.9.0"}}}
			a.route = "settings"
			a.clearAccountForms()
			s.tab, s.name, s.profile = "knowledge", "海岸字幕组", "finesub-0.10.0"
			capture("knowledge", "保存设置", "操作记录")
			s.tab = "members"
			s.members = []object{
				{"id": "one", "name": long, "username": strings.Repeat("reader", 10), "role": "member", "active": true, "account_active": true, "has_membership": true, "joined_at": date},
				{"id": "manager", "name": "团队管理员", "username": "manager", "role": "admin", "active": true, "account_active": true, "joined_at": date},
				{"id": "admin", "name": "管理员", "username": "admin", "role": "admin", "is_super_admin": true, "active": true, "account_active": true, "joined_at": date},
				{"id": "other", "name": "临时协助者", "username": "helper", "role": "member", "active": false, "account_active": false, "joined_at": date},
			}
			a.people = s.members
			capture("members", "停用成员", "设为管理员", "全局停用账号", "创建管理员账号", "搜索成员")
			click("创建管理员账号")
			capture("create-account", "创建账号", "取消")
			click("取消")
			s.tab, s.managed = "teams", a.teams
			capture("teams", "新建团队", "分配管理员", "停用团队")
			a.people = append(a.people, object{"id": "manager-two", "name": long, "username": strings.Repeat("admin", 12), "role": "admin", "active": true})
			click("分配管理员")
			capture("grants", "保存授权", "取消")
			click("取消")
			s.tab = "invites"
			s.invites = []object{
				{"id": "a", "status": "active", "hint": "9123", "created_by": "one", "created_at": date, "uses": 10, "max_uses": 25, "expires_at": float64(1811000000)},
				{"id": "b", "status": "revoked", "hint": "7461", "created_by": "manager", "created_at": date, "uses": 1},
			}
			capture("invites", "查看使用者", "撤销", "创建团队口令")
			click("创建团队口令")
			capture("invite-create", "不限次数", "生成团队口令")
			click("取消")
			s.tab, s.auditPage = "audit", 1
			s.logs = []object{
				{"id": "1", "actor": long, "action": "team.admins", "created_at": date, "detail": object{"admin_ids": strings.Split(strings.Repeat("test-account-id,", 99)+"final-id", ",")}},
				{"id": "2", "actor": "管理员", "action": "auth.login", "created_at": date},
			}
			capture("audit", "展开详情", "上一页", "下一页")
			click("展开详情")
			capture("audit-expanded", "收起详情")
			click("收起详情")
			if !tt.HasText("展开详情") {
				t.Fatal("无法再次展开审计详情")
			}
		})
	}
}
