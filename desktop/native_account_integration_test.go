package main

import (
	"crypto/rand"
	"testing"

	"github.com/egoist/mygo/ui"
)

// Exercise two clients against the same private FastAPI database, including
// the membership mutation that clears a user's selected team server-side.
func TestNativeAccountFastAPI(t *testing.T) {
	admin, _ := isolatedIngestApp(t)
	admin.goTo("settings")
	manager := ui.NewTester(admin.view, 1100, 780)
	click := func(a *nativeApp, view *ui.Tester, name string) {
		t.Helper()
		if err := view.Click(name); err != nil {
			t.Fatalf("找不到操作 %s %v", name, err)
		}
		if a.problem {
			t.Fatalf("操作 %s 失败 %s", name, a.message)
		}
	}
	click(admin, manager, "团队口令管理")
	click(admin, manager, "创建团队口令")
	click(admin, manager, "生成团队口令")
	code := admin.account.code
	if code == "" {
		t.Fatal("未生成团队口令")
	}
	click(admin, manager, "完成")
	member := newNativeAccountTest(t, admin.api.server)
	reader := ui.NewTester(member.view, 900, 640)
	click(member, reader, "用户菜单")
	click(member, reader, "登录")
	click(member, reader, "注册账号")
	member.account.login.username = "ReAdEr"
	member.account.login.password = rand.Text()
	member.account.login.invite = code
	reader.Frame()
	click(member, reader, "注册")
	id := str(member.user, "id")
	team := str(admin.team, "id")
	if id == "" || str(member.user, "name") != "ReAdEr" || str(member.team, "id") != team || member.admin() || member.account.loginOpen || member.route != "local" {
		t.Fatal("个人账号注册后身份不正确")
	}
	member.goTo("account")
	member.account.nickname = "新昵称"
	reader.Frame()
	click(member, reader, "保存昵称")
	click(admin, manager, "成员管理")
	if str(accountFind(admin.account.members, id), "name") != "新昵称" {
		t.Fatal("刷新后没有回显新昵称")
	}
	click(admin, manager, "停用成员")
	click(admin, manager, "确认")
	member.revalidateAccount()
	if member.team != nil || member.user == nil || member.canOpen("entries") {
		t.Fatal("成员停用后应保留账号并离开团队")
	}
	click(admin, manager, "恢复成员")
	click(admin, manager, "确认")
	member.revalidateAccount()
	member.goTo("teams")
	reader.Frame()
	click(member, reader, "切换")
	if str(member.team, "id") != team {
		t.Fatal("恢复成员后无法重新切换至该团队")
	}
	click(admin, manager, "用户菜单")
	click(admin, manager, "退出管理员登录")
	if admin.admin() || admin.user == nil || str(admin.team, "id") != team {
		t.Fatal("退出管理员登录应保留个人账号与团队")
	}
	click(admin, manager, "用户菜单")
	if _, ok := manager.Find("管理员登录"); !ok {
		t.Fatal("退出管理身份后应恢复管理员登录入口")
	}
	click(member, reader, "用户菜单")
	click(member, reader, "退出账号")
	if member.user != nil || member.team != nil || !reader.HasText("未登录") {
		t.Fatal("退出账号应恢复未登录入口")
	}
}
