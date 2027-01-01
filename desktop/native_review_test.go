package main

import (
	"encoding/json"
	"fmt"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func reviewFrame(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	if dir := os.Getenv("REVIEW_NATIVE_SCREENSHOTS"); dir != "" {
		file, err := os.Create(filepath.Join(dir, "native-review-"+name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		if err := png.Encode(file, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}
}

func reviewTestApp(t *testing.T, role string, handler http.HandlerFunc) *nativeApp {
	t.Helper()
	dir := localConfigDir
	localConfigDir = t.TempDir()
	t.Cleanup(func() { localConfigDir = dir })
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	a := newNativeApp(&shellService{client: server.Client()})
	t.Cleanup(a.cancel)
	a.api.server = server.URL
	a.setCSRF("test-review")
	a.user = object{"role": role, "id": "U", "name": "成员"}
	a.team = object{"id": "T", "name": "测试团队"}
	return a
}

func clickReviewTest(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	if err := tt.Click(name); err != nil {
		t.Fatalf("无法点击 %q: %v; %q", name, err, tt.Texts())
	}
}

func TestNativeReviewCursor(t *testing.T) {
	f, selected := reviewQuery("mine=true&selected=A&q=%E8%AF%8D%2B&page=3&status=pending&group_id=g&batch_id=A%2FB&reviewed=no&category=common&extra=never")
	if selected != "A" || f.Search != "词+" || f.Page != 3 || !f.reviewing() {
		t.Fatalf("%+v", f)
	}
	u, err := url.Parse(f.nextPath("r+3"))
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if q.Get("page") != "" || q.Get("selected") != "" || q.Get("extra") != "" || q.Get("after") != "r+3" || q.Get("limit") != "1" || q.Get("mine") != "true" || q.Get("q") != "词+" || q.Get("category") != "common" || q.Get("group_id") != "g" || q.Get("batch_id") != "A/B" || q.Get("reviewed") != "no" || q.Get("status") != "pending" {
		t.Fatal(q)
	}
}

func TestNativeReviewStaleReads(t *testing.T) {
	a := &nativeApp{route: "entries"}
	a.reviewRead(func(teamAPI) error {
		a.route = "quick"
		return fmt.Errorf("旧响应")
	}, func() { t.Fatal("过期响应覆盖了快审") })
	if a.message != "" || a.route != "quick" {
		t.Fatal(a.message, a.route)
	}
	a.reviewRead(func(teamAPI) error {
		a.reviewRead(func(teamAPI) error { return nil }, func() { a.review.selected = "new" })
		return nil
	}, func() { t.Fatal("旧请求不能覆盖新选中项") })
	if a.review.selected != "new" {
		t.Fatal(a.review.selected)
	}
}

func TestNativeReviewEntriesPreviewAndRole(t *testing.T) {
	a := reviewTestApp(t, "member", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/entries":
			if r.URL.Query().Get("q") != "词+" {
				t.Errorf("筛选丢失 %s", r.URL)
			}
			fmt.Fprint(w, `{"items":[{"id":"v1","title":"第一条","entry_id":"E","category":"common","status":"approved","number":1}],"total":1}`)
		case "/api/entries/E":
			fmt.Fprint(w, `{"entry":{"id":"v1","entry_id":"E","title":"第一条","category":"common","status":"approved","content":"正文内容<!-- 不显示 -->","number":1,"current_revision":"v1"},"versions":[{"id":"v1","number":1,"status":"approved"}],"diff":["--- 新词条","+++ v1","@@"," +内容"]}`)
		default:
			t.Errorf("意外请求 %s", r.URL)
			w.WriteHeader(404)
		}
	})
	a.goTo("entries", "", "q=%E8%AF%8D%2B")
	if a.review.detail == nil || a.review.detail.preview != "正文内容" {
		t.Fatal(a.message, a.review.detail)
	}
	tt := ui.NewTester(a.view, 900, 640)
	reviewFrame(t, tt, "entries")
	tt.Key(ui.Cmd, ui.KeyK)
	if !tt.Focused("搜索词条") {
		t.Fatalf("Ctrl+K 未聚焦搜索框：%v", tt.Texts())
	}
	clickReviewTest(t, tt, "查看详情")
	reviewFrame(t, tt, "member-detail")
	if a.route != "review" || slices.Contains(tt.Texts(), "编辑") || slices.Contains(tt.Texts(), "通过") || !tt.HasText("提交备注") {
		t.Fatalf("权限或页面错误 %s %q", a.route, tt.Texts())
	}
	clickReviewTest(t, tt, "返回")
	if a.route != "entries" || a.review.selected != "E" || a.review.filters.Search != "词+" {
		t.Fatalf("未恢复列表 %s %s", a.route, a.query)
	}
}

func TestNativeReviewDraftAndConflict(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows DPAPI")
	}
	current := "v1"
	posts := 0
	a := reviewTestApp(t, "admin", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/entries/E":
			fmt.Fprintf(w, `{"entry":{"id":%q,"entry_id":"E","current_revision":%q,"title":"术语","number":2,"content":"旧稿","source":"出处","status":"pending","push_summary":{"nodes":1}},"comparison":{"kind":"previous","number":1},"versions":[{"id":%q,"number":2}]}`, current, current, current)
		case "/api/entries/E/revisions":
			var body object
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			if r.Header.Get("X-CSRF-Token") != "test-review" || body["base_revision"] != "v1" || body["content"] != "日本語正文" || body["operation"] != "upsert" {
				t.Errorf("错误修订请求 %v", body)
			}
			posts++
			current = "v2"
			w.WriteHeader(409)
			fmt.Fprint(w, `{"detail":"其他管理员已修改"}`)
		default:
			w.WriteHeader(404)
		}
	})
	a.goTo("review", "E", "status=pending")
	tt := ui.NewTester(a.view, 1160, 820)
	clickReviewTest(t, tt, "编辑")
	reviewFrame(t, tt, "admin-edit")
	if !tt.HasText(reviewPushWarning) {
		t.Fatal("缺少结构化投稿提醒")
	}
	clickReviewTest(t, tt, "Markdown 正文")
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("日本語正文")
	tt.Advance(220 * time.Millisecond)
	if a.review.edit.stored != nil {
		t.Fatal("过早写入")
	}
	tt.Advance(250 * time.Millisecond)
	if a.review.edit.stored == nil || a.review.edit.stored.Content != "日本語正文" {
		t.Fatalf("没有保存草稿: %s %+v", a.message, a.review.edit)
	}
	a.team["id"] = "other"
	a.goTo("review", "E", "status=pending")
	if a.review.edit.dirty() {
		t.Fatal("跨团队恢复了草稿")
	}
	a.team["id"] = "T"
	a.goTo("review", "E", "status=pending")
	if a.review.edit.Content != "日本語正文" {
		t.Fatal(a.review.edit)
	}
	a.saveReviewRevision()
	if posts != 0 || a.dialog.yes == nil {
		t.Fatal("未确认即保存")
	}
	yes := a.dialog.yes
	a.dialog = confirmation{}
	yes()
	if posts != 1 || a.review.edit.Content != "日本語正文" || a.review.edit.BaseRevision != "v1" || a.review.detail.Entry.ID != "v2" {
		t.Fatal(posts, a.message, a.review.edit)
	}
	a.saveReviewRevision()
	a.decideReview("approved")
	if posts != 1 || a.dialog.yes != nil {
		t.Fatal("过期草稿不应再次提交")
	}
	a.review.tab = 3
	tt.Frame()
	if !tt.HasText("覆盖继续") {
		t.Fatal(tt.Texts())
	}
}

func TestNativeReviewMemberKeysAndUndo(t *testing.T) {
	var voted object
	a := reviewTestApp(t, "member", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/quick/cards":
			fmt.Fprint(w, `{"total":2,"items":[{"id":"R","entry_id":"E","part":"A","title":"甲","section":"简介","after":"内容"},{"id":"R","entry_id":"E","part":"B","title":"乙","section":"简介","before":"旧","after":"新"}]}`)
		case "/api/quick/vote":
			if err := json.NewDecoder(r.Body).Decode(&voted); err != nil {
				t.Error(err)
			}
			fmt.Fprint(w, `{"id":"V"}`)
		case "/api/quick/undo":
			var b object
			if err := json.NewDecoder(r.Body).Decode(&b); err != nil || b["id"] != "V" {
				t.Error(b, err)
			}
			fmt.Fprint(w, `{"ok":true}`)
		default:
			t.Errorf("未知请求 %s", r.URL)
			w.WriteHeader(404)
		}
	})
	a.goTo("quick")
	tt := ui.NewTester(a.view, 1024, 768)
	reviewFrame(t, tt, "quick")
	tt.Key(ui.Cmd, ui.KeyK)
	tt.Key(0, ui.Key1)
	if voted != nil || !tt.Focused("搜索知识库") {
		t.Fatal("全局搜索输入触发了快捷审核")
	}
	clickReviewTest(t, tt, "刷新")
	tt.Key(0, ui.KeyS)
	if !tt.HasText("乙") {
		t.Fatal(tt.Texts())
	}
	clickReviewTest(t, tt, "有疑问？选填原因或建议")
	clickReviewTest(t, tt, "原因或修改建议")
	tt.Type("核对来源")
	tt.Key(0, ui.Key1)
	if voted != nil {
		t.Fatal("输入框触发了投票")
	}
	clickReviewTest(t, tt, "收起说明")
	tt.Key(0, ui.Key2)
	if voted["choice"] != "issue" || voted["part"] != "B" || voted["reason"] != "核对来源" || !tt.HasText("甲") {
		t.Fatal(voted, tt.Texts())
	}
	tt.Key(0, ui.KeyZ)
	if !tt.HasText("乙") || a.review.deck.Done != 0 {
		t.Fatal("撤回后没有回到对应问题", tt.Texts())
	}
}

func TestNativeReviewTriageSafety(t *testing.T) {
	a := reviewTestApp(t, "admin", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"total":3,"count":3,"risk":2,"items":[{"title":"可通过","id":"R","entry_id":"E","stamp":"stamp","rows":[{"section":"读音","part":"1","before":"旧","after":"新"}]},{"title":"风险","id":"S","stamp":"x","risks":["发布基线冲突"]},{"title":"错误","id":"T","stamp":"y","errors":["正文格式有误"]}]}`)
	})
	a.goTo("quick")
	tt := ui.NewTester(a.view, 900, 640)
	reviewFrame(t, tt, "triage")
	if !tt.HasText("待审核") || tt.HasText("快速审核") {
		t.Fatal(tt.Texts())
	}
	clickReviewTest(t, tt, "全选本页可批量通过项（0/1）")
	q := &a.review.triage
	if len(q.Items) != 3 {
		t.Fatal(q)
	}
	q.Items[1].selected = true
	q.Items[2].selected = true
	chosen, n := q.chosen()
	if n != 1 || len(chosen) != 1 || chosen[0]["stamp"] != "stamp" || q.Items[1].approvable() || q.Items[2].approvable() {
		t.Fatal(n, chosen)
	}
	a.bulkTriage(true)
	if a.dialog.yes == nil || !strings.Contains(a.dialog.body, "1 项") {
		t.Fatal("批量发布缺少确认")
	}
}

func TestNativeReviewStreamer(t *testing.T) {
	a := reviewTestApp(t, "member", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/entries/X":
			fmt.Fprint(w, `{"entry":{"id":"R","entry_id":"X","title":"主演","category":"streamer","content":"介绍《例子》\n<!--隐藏-->\n## 档案\n- 本名：姓名\n## 直播内容\n- 固定环节：来信、问答\n## 重要经历\n- 2024 年末：首播"}}`)
		case "/api/entries":
			if r.URL.Query().Get("category") == "streamer" {
				t.Error("明确给 ID 时不能依赖第一页")
			}
			fmt.Fprintf(w, `{"items":[{"id":%q,"title":"相关知识","category":%q}]}`, r.URL.Query().Get("category"), r.URL.Query().Get("category"))
		default:
			w.WriteHeader(404)
		}
	})
	a.goTo("streamer", "X")
	p := a.review.profile
	if p.name != "姓名" || p.program != "《例子》" || !slices.Contains(p.kinds, "未标注类型") || strings.Contains(p.visible, "隐藏") {
		t.Fatal(p)
	}
	tt := ui.NewTester(a.view, 1100, 800)
	reviewFrame(t, tt, "profile")
	for _, s := range []string{"固定环节", "首播", "问答", "来信"} {
		if !tt.HasText(s) {
			t.Fatalf("%s %v", s, tt.Texts())
		}
	}
}
