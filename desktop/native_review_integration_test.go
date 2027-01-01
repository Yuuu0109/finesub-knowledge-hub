package main

import (
	"crypto/rand"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// Run the native views against a private API and real worker. Each client
// owns a separate cookie jar so a member cannot inherit admin permissions.
func TestNativeReviewFastAPI(t *testing.T) {
	admin, work := isolatedIngestApp(t)
	call := func(method, endpoint string, body, out any) {
		t.Helper()
		if err := admin.api.call(method, endpoint, body, out); err != nil {
			t.Fatal(endpoint, err)
		}
	}
	var invite object
	call("POST", "/team/invites", object{}, &invite)
	m := newNativeAccountTest(t, admin.api.server)
	m.accountAction("/auth/register", object{"username": "reader", "password": rand.Text(), "invite": str(invite, "code")})
	if m.team == nil || str(m.team, "id") != str(admin.team, "id") || m.admin() {
		t.Fatal("成员注册后身份错误", m.message)
	}

	body := "# 测试词条\n节目中的问候语。\n\n## 档案\n本名: 测试词条\n类型: 梗\n\n## 用法\n- 出自测试节目。\n"
	form := uploadForm{Fields: map[string]string{"name": "审核测试", "source": "测试节目", "category": "common"}, Files: []uploadFile{{Field: "files", Name: "测试词条.md", Data: []byte(body)}}}
	var queued, preview object
	call("POST", "/imports", form, &queued)
	work()
	path := "/imports/" + str(queued, "id")
	call("GET", path, nil, &preview)
	items := rows(preview, "items")
	if len(items) != 1 || str(preview, "status") != "preview" {
		t.Fatal("导入预检失败", preview)
	}
	call("POST", path+"/confirm", object{"item_ids": []string{str(items[0], "id")}}, nil)
	m.goTo("entries")
	if m.admin() || m.review.detail == nil || m.review.selected == "" {
		t.Fatal(m.message, m.review.list)
	}
	id := m.review.selected
	tt := ui.NewTester(m.view, 1024, 768)
	clickReviewTest(t, tt, "改动审核")
	if len(m.review.deck.Items) < 2 {
		t.Fatal(m.review.deck, m.message)
	}
	tt.Key(0, ui.Key1)
	if m.review.deck.Done != 1 {
		t.Fatal(m.message, m.review.deck.Done)
	}
	tt.Key(0, ui.KeyZ)
	if m.review.deck.Done != 0 {
		t.Fatal(m.message, m.review.deck.Done)
	}
	clickReviewTest(t, tt, "查看全文")
	if m.review.detail == nil || m.review.detail.Entry.EntryID != id {
		t.Fatal(m.message)
	}
	m.review.note = "成员审核备注"
	tt.Frame()
	clickReviewTest(t, tt, "提交备注")
	if len(m.review.detail.Reviews) != 1 || m.review.detail.Reviews[0].Body != "成员审核备注" {
		t.Fatal(m.message, m.review.detail.Reviews)
	}
	if err := m.api.call("GET", "/quick/queue", nil, nil); statusOf(err) != 403 {
		t.Fatal("普通成员读取裁决队列", err)
	}
	t.Log("普通成员实际登录、团队词条、快审投票撤回、备注回读与 403 通过")
	admin.goTo("quick")
	if len(admin.review.triage.Items) != 1 {
		t.Fatal(admin.message, admin.review.triage)
	}
	adminUI := ui.NewTester(admin.view, 1280, 860)
	clickReviewTest(t, adminUI, "编辑")
	if admin.review.triage.editing == nil {
		t.Fatal("没有打开编辑", admin.message, adminUI.Texts())
	}
	next := strings.ReplaceAll(admin.review.edit.Content, "节目中的问候语。", "节目中的问候语，已核对。")
	if !strings.Contains(next, "已核对") {
		t.Fatal("测试数据不符")
	}
	clickReviewTest(t, adminUI, "修改正文")
	adminUI.Key(ui.Cmd, ui.KeyA)
	adminUI.Type(next)
	clickReviewTest(t, adminUI, "保存并通过")
	if admin.review.triage.Total != 0 || admin.review.triage.editing != nil {
		t.Fatal(admin.message)
	}
	m.goTo("review", id)
	if m.review.detail.Entry.Status != "approved" || m.review.detail.Entry.Content != next || len(m.review.detail.Versions) != 2 {
		t.Fatalf("快审后状态不一致: %s %+v", m.message, m.review.detail)
	}
	t.Log("管理员快审修改并通过，普通成员重新读取确认新正文和批准状态")
	admin.goTo("review", id)
	a1 := admin.review.detail.Entry
	admin.review.tab = 3
	adminUI.Frame()
	clickReviewTest(t, adminUI, "Markdown 正文")
	adminUI.Key(ui.Cmd, ui.KeyA)
	adminUI.Type(next + "\n")
	clickReviewTest(t, adminUI, "保存新版本")
	if admin.review.detail.Entry.ID == a1.ID || admin.review.detail.Entry.Status != "pending" {
		t.Fatal("保存新版本失败", admin.message, adminUI.Texts())
	}
	admin.review.autoNext = false
	adminUI.Frame()
	clickReviewTest(t, adminUI, "退回")
	if admin.review.detail.Entry.Status != "needs_changes" {
		t.Fatal("提交退回失败", admin.message, adminUI.Texts())
	}
	m.goTo("entries", "", "status=needs_changes")
	if m.review.list.Total != 1 || m.review.selected != id {
		t.Fatal("成员无法看到退回状态", m.message)
	}
	t.Log("管理员详情提交修订、退回，成员按状态检索回读通过")
}
