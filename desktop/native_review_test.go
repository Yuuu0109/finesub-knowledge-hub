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

// Find also returns elements beyond a scroll viewport. Check actual positions
// before clicking actions that should always be visible without scrolling.
func reviewVisible(t *testing.T, tt *ui.Tester, name string) ui.Rect {
	t.Helper()
	box, found := tt.Find(name)
	size := tt.Image().Bounds()
	if !found || box.W <= 0 || box.H <= 0 || box.X < 0 || box.Y < 0 || box.X+box.W > float32(size.Dx())+1 || box.Y+box.H > float32(size.Dy())+1 {
		t.Fatalf("%s 超出窗口 %v，实际位置 %+v", name, size, box)
	}
	return box
}

func TestNativeEntryTypography(t *testing.T) {
	const line = "中文译名・日本語・Sample 123"
	const content = line + "\n\n台本中的称呼沿用官方译名。\n\nお疲れさま → 辛苦了"
	a := editorAppFixture(t, content)
	a.user = object{"name": "成员", "role": "member"}
	a.team = object{"name": "测试团队"}
	tt := ui.NewTester(a.view, 1280, 860)
	tt.SetLocale("zh-Hans")
	saveNativeImage(t, tt, "type-editor")
	clickReviewTest(t, tt, "预览")
	local := reviewVisible(t, tt, line)
	saveNativeImage(t, tt, "type-preview")

	item := reviewEntry{ID: "R", EntryID: "one", Title: "示例", Content: content, Category: "common", Number: 1, Status: "pending"}
	a.route = "entries"
	r := &a.review
	r.selected, r.filters.Page = item.EntryID, 1
	r.list = reviewList{Items: []reviewEntry{item, {ID: "R2", EntryID: "two", Title: "另一条", Summary: "日文 Test"}}, Total: 2}
	r.detail = &reviewDetail{Entry: item}
	r.detail.preparePreview()
	tt.Move(0, 0)
	tt.Frame()
	saveNativeImage(t, tt, "type-team")
	body := a.editor.document.body
	th := r.md.Theme
	if th == nil || th.Font != body.Font.Family || th.FontSize != body.Font.Size || th.LineHeight != body.LineHeight || th.Text != body.Theme.Text {
		t.Fatal("团队词条与编辑器的正文字体、行高或颜色不一致")
	}
	if team := reviewVisible(t, tt, line); team.H != local.H {
		t.Fatalf("同一行正文在本地预览与团队词条中的高度不同 %v / %v", local, team)
	}
	clickReviewTest(t, tt, "原文")
	reviewVisible(t, tt, content)
	clickReviewTest(t, tt, "正文")
	reviewVisible(t, tt, line)
}

func TestNativeReviewLayout(t *testing.T) {
	long := strings.Repeat("中国語と日本語longEnglishIdentifier", 8)
	item := reviewEntry{ID: "R", Current: "R", EntryID: "E", Category: "common", Status: "pending", Number: 2, Title: long, Kind: long, Summary: long, Content: long, Push: object{"nodes": 1}}
	for _, size := range [][2]int{{900, 640}, {1280, 860}} {
		w, h := size[0], size[1]
		t.Run(fmt.Sprint(w), func(t *testing.T) {
			a := reviewTestApp(t, "admin", func(resp http.ResponseWriter, req *http.Request) {
				if req.URL.Path != "/api/entries" || req.URL.Query().Get("category") != "translation" {
					t.Errorf("筛选未生效 %s", req.URL)
				}
				fmt.Fprint(resp, `{"items":[],"total":0}`)
			})
			a.route = "entries"
			r := &a.review
			r.split = 250
			r.filters = reviewFilters{Page: 1, Search: "术语"}
			r.list = reviewList{Items: []reviewEntry{item}, Total: 100}
			r.selected = item.EntryID
			r.detail = &reviewDetail{Entry: item}
			r.detail.preparePreview()
			tt := ui.NewTester(a.view, w, h)
			reviewFrame(t, tt, fmt.Sprintf("entries-%d", w))
			left, right := reviewVisible(t, tt, "全部状态"), reviewVisible(t, tt, "全部记录")
			list, preview := reviewVisible(t, tt, "词条列表"), reviewVisible(t, tt, "词条预览")
			last := reviewVisible(t, tt, "纠错")
			if left.Y != right.Y || left.X+left.W > right.X || last.X+last.W > right.X+right.W+1 || right.X+right.W > list.X+list.W {
				t.Fatalf("最窄分栏未容纳筛选项 %+v %+v %+v", left, right, last)
			}
			if list.X+list.W+10 > preview.X || preview.X+preview.W > float32(w)-12 {
				t.Fatalf("分栏间隙或边距不足 %+v %+v", list, preview)
			}
			for _, s := range []string{"改动审核", "提交改动", "查看详情", "清除筛选", "下一页"} {
				reviewVisible(t, tt, s)
			}
			clickReviewTest(t, tt, "纠错")
			if r.filters.Category != "translation" {
				t.Fatal("分类按钮不可用")
			}

			a.route = "review"
			r.detail = &reviewDetail{Entry: item, preview: item.Content, Related: []reviewEntry{{ID: "other", Title: long + "关联合集"}}}
			r.edit = reviewEdit{key: "layout", original: item.draft(), reviewDraft: reviewDraft{BaseRevision: "older", Content: long}}
			tt.Frame()
			clickReviewTest(t, tt, "编辑")
			reviewFrame(t, tt, fmt.Sprintf("stale-%d", w))
			for _, s := range []string{"Markdown 正文", "保存新版本", "丢弃", "删除此词条", "覆盖继续", "通过", "退回", "驳回"} {
				reviewVisible(t, tt, s)
			}
			clickReviewTest(t, tt, "覆盖继续")
			if a.dialog.yes == nil {
				t.Fatal("过期草稿无法继续操作")
			}
			a.dialog = confirmation{}
			a.route = "quick"
			a.user["role"] = "member"
			r.deck = reviewDeck{Items: []reviewCard{{reviewEntry: item, Topic: long, reviewChange: reviewChange{Before: strings.Repeat(long, 4), After: long}}, {reviewEntry: reviewEntry{ID: "other", Title: "下一题"}}}, Total: 2}
			tt.Frame()
			clickReviewTest(t, tt, "有疑问？选填原因或建议")
			reviewFrame(t, tt, fmt.Sprintf("quick-%d", w))
			for _, s := range []string{"正确   1", "有问题   2", "不确定   3", "跳过   S", "撤回上一题   Z", "原因或修改建议"} {
				reviewVisible(t, tt, s)
			}
			anchor := reviewVisible(t, tt, "查看全文")
			tt.Scroll(anchor.X-40, anchor.Y, 0, 3000)
			reviewVisible(t, tt, "未附证据")
			clickReviewTest(t, tt, "跳过   S")
			if r.deck.Items[0].ID != "other" {
				t.Fatal("跳过按钮不可用")
			}

			a.user["role"] = "admin"
			row := reviewTriageRow{reviewEntry: item, Stamp: "stamp", OK: 2, Issue: 1, Rows: []reviewChange{{Section: "读音", Before: "原词", After: "纠正"}}}
			r.triage = reviewTriage{scope: "all", page: 1, Total: 30, Count: 30, Risk: 2, Items: []reviewTriageRow{row}}
			tt.Frame()
			reviewFrame(t, tt, fmt.Sprintf("triage-%d", w))
			for _, s := range []string{"可批量通过 28", "下一页", "通过并发布", "详情", "编辑", "退回", "通过"} {
				reviewVisible(t, tt, s)
			}
			clickReviewTest(t, tt, "退回")
			if r.triage.returning != row.ID {
				t.Fatal("退回操作未展开")
			}
			reviewVisible(t, tt, "确认退回")

			a.route = "streamer"
			fields := map[string][]reviewField{
				"重要经历": {{key: "2026 年", value: "首次直播"}},
				"说话风格": {{key: "口头禅", value: "谢谢大家！"}},
			}
			r.profile = reviewProfile{entry: reviewEntry{ID: "P", Title: "主播档案示例"}, sections: fields, entries: []reviewEntry{item}, kinds: []string{"全部", long}, kind: long}
			tt.Frame()
			reviewFrame(t, tt, fmt.Sprintf("profile-%d", w))
			timeline, style := reviewVisible(t, tt, "年表"), reviewVisible(t, tt, "说话风格")
			if (w == 900) != (timeline.Y < style.Y) {
				t.Fatalf("档案未按宽度切换分栏 %+v %+v", timeline, style)
			}
			reviewVisible(t, tt, "详情")
			delete(fields, "说话风格")
			tt.Frame()
			if single := reviewVisible(t, tt, "年表"); single.W < float32(w)/2 {
				t.Fatalf("只有年表时保留了空栏 %+v", single)
			}
		})
	}
}

func TestNativeReviewCursor(t *testing.T) {
	f, selected := reviewQuery("mine=true&selected=A&q=%E8%AF%8D%2B&page=3&status=pending&group_id=g&batch_id=A%2FB&reviewed=no&category=common&extra=never")
	if selected != "A" || f.Search != "词+" || f.Page != 3 || !f.reviewing() {
		t.Fatalf("%+v", f)
	}
	u, err := url.Parse(f.nextPath("r+3", 1))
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
	body, button := reviewVisible(t, tt, "未附证据"), reviewVisible(t, tt, "跳过   S")
	if button.Y-body.Y-body.H > 48 || button.Y < body.Y+body.H || tt.HasText("第 0 版") || tt.HasText("· v0") {
		t.Fatalf("快审操作区或版本显示异常 %+v %+v %q", body, button, tt.Texts())
	}
	clickReviewTest(t, tt, "刷新")
	tt.Key(ui.Cmd, ui.KeyK)
	tt.Key(0, ui.KeyS)
	if !tt.HasText("乙") {
		t.Fatal("快审页的 Ctrl+K 不应抢占跳过快捷键", tt.Texts())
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

func TestNativeReviewQueueTracksRevisionsAndSkipsSeenPages(t *testing.T) {
	// B is revised while C is open. The new order is B2, A, C.
	queue := []reviewEntry{{ID: "a1", EntryID: "A"}, {ID: "b1", EntryID: "B"}, {ID: "c1", EntryID: "C"}}
	a := reviewTestApp(t, "admin", func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/api/entries" {
			q := req.URL.Query()
			if q.Get("status") != "pending" || q.Get("category") != "common" || q.Has("page") {
				t.Errorf("队列丢失筛选条件或混用页码 %s", req.URL)
			}
			start := 0
			if after := q.Get("after"); after != "" {
				start = slices.IndexFunc(queue, func(item reviewEntry) bool { return item.ID == after }) + 1
				if start == 0 {
					t.Errorf("未知游标 %s", after)
				}
			}
			// Simulate a server returning just one row per page.
			_ = json.NewEncoder(w).Encode(reviewList{Items: queue[start:min(start+1, len(queue))], Total: len(queue) - start})
			return
		}
		for _, item := range queue {
			if req.URL.Path == "/api/entries/"+item.EntryID {
				item.Current = item.ID
				_ = json.NewEncoder(w).Encode(reviewDetail{Entry: item})
				return
			}
		}
		w.WriteHeader(http.StatusNotFound)
	})
	a.goTo("review", "B", "status=pending&category=common")
	a.nextReview()
	if a.param != "C" {
		t.Fatal("未进入 C", a.param, a.message)
	}
	queue = []reviewEntry{{ID: "b2", EntryID: "B"}, queue[0], queue[2]}
	a.nextReview()
	if a.review.finished || a.review.anchor != "b2" {
		t.Fatal("新修订被当成已读", a.param, a.review.anchor)
	}
	a.nextReview()
	if a.param != "A" || a.review.finished {
		t.Fatal("漏掉 A", a.param, a.message)
	}
	// A newly pending row behind visited rows must still be reachable.
	queue = append(queue, reviewEntry{ID: "d1", EntryID: "D"})
	a.nextReview()
	if a.param != "D" || a.review.finished {
		t.Fatal("未跳过已访问的 C 继续查找 D", a.param, a.message)
	}
	a.nextReview()
	if !a.review.finished {
		t.Fatal("已访问完整队列后未结束", a.param, a.message)
	}
}

func TestNativeReviewReopenedRevision(t *testing.T) {
	for _, scenario := range []string{"本人通过后重开", "其他管理员通过后重开"} {
		t.Run(scenario, func(t *testing.T) {
			decisions := 0
			a := reviewTestApp(t, "admin", func(w http.ResponseWriter, req *http.Request) {
				switch req.URL.Path {
				case "/api/entries/A/decision":
					fmt.Fprint(w, `{"status":"approved"}`)
				case "/api/entries/A", "/api/entries/B":
					id := strings.TrimPrefix(req.URL.Path, "/api/entries/")
					n := 0
					if id == "A" {
						n = decisions
					}
					fmt.Fprintf(w, `{"entry":{"id":"%s1","entry_id":"%s","current_revision":"%s1","status":"pending","decision_count":%d}}`, id, id, id, n)
				case "/api/entries":
					switch req.URL.Query().Get("after") {
					case "A1":
						fmt.Fprint(w, `{"total":1,"items":[{"id":"B1","entry_id":"B","status":"pending"}]}`)
					case "B1":
						fmt.Fprint(w, `{"total":0,"items":[]}`)
					default:
						fmt.Fprintf(w, `{"total":2,"items":[{"id":"A1","entry_id":"A","status":"pending","decision_count":%d},{"id":"B1","entry_id":"B","status":"pending"}]}`, decisions)
					}
				default:
					t.Errorf("unexpected request: %s", req.URL)
				}
			})
			a.goTo("review", "A", "status=pending")
			if scenario == "本人通过后重开" {
				a.decideReview("approved")
				// A server without decision_count still reports the status.
			} else {
				a.nextReview()
				decisions++
			}
			if a.param != "B" {
				t.Fatal(a.param, a.message)
			}
			a.nextReview()
			if a.param != "A" || a.review.finished {
				t.Fatal("同一修订重开后漏审", a.param, a.message)
			}
			a.nextReview()
			if !a.review.finished {
				t.Fatal("未发生新裁决时不应反复回绕")
			}
		})
	}
}

func TestNativeReviewConflictProtectsInputs(t *testing.T) {
	version := "a1"
	a := reviewTestApp(t, "admin", func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/api/entries/A":
			fmt.Fprintf(w, `{"entry":{"id":%q,"entry_id":"A","current_revision":%q,"status":"pending"}}`, version, version)
		case "/api/entries/A/decision":
			version = "a2"
			w.WriteHeader(http.StatusConflict)
			fmt.Fprint(w, `{"detail":"内容版本已经变化，请刷新后重新裁决"}`)
		default:
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	})
	a.goTo("review", "A", "status=pending")
	r := &a.review
	r.autoNext, r.note, r.reason = false, "旧版备注", "旧版裁决理由"
	tt := ui.NewTester(a.view, 1100, 760)
	clickReviewTest(t, tt, "刷新")
	if a.dialog.yes != nil || !r.unsavedDetail() {
		t.Fatal("同一修订刷新不应干扰输入")
	}
	clickReviewTest(t, tt, "通过")
	if version != "a2" || a.dialog.yes == nil || r.detail.Entry.ID != "a1" {
		t.Fatal("裁决冲突后未经确认切换修订", r.detail.Entry.ID, a.message)
	}
	clickReviewTest(t, tt, "取消")
	if r.note != "旧版备注" || r.reason != "旧版裁决理由" || r.detail.Entry.ID != "a1" {
		t.Fatal("取消后丢失原版输入")
	}
	clickReviewTest(t, tt, "刷新")
	if a.dialog.yes == nil {
		t.Fatal("手动刷新切换版本也需确认")
	}
	clickReviewTest(t, tt, "确认")
	if r.detail.Entry.ID != "a2" || r.unsavedDetail() {
		t.Fatal("旧版输入被带入新版本")
	}
}

func TestNativeReviewNewRevisionProtectsInputs(t *testing.T) {
	posts := 0
	a := reviewTestApp(t, "admin", func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/api/entries/A":
			version := "a1"
			if posts == 2 {
				version = "a2"
			}
			fmt.Fprintf(w, `{"entry":{"id":%q,"entry_id":"A","current_revision":%q,"status":"pending"}}`, version, version)
		case "/api/entries/A/revisions":
			posts++
			if posts == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			fmt.Fprint(w, `{"id":"a2"}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	a.goTo("review", "A", "status=pending")
	r := &a.review
	r.note, r.reason, r.edit.Content = "旧版备注", "旧版理由", "正文改动"
	tt := ui.NewTester(a.view, 1100, 760)
	a.saveReviewRevision()
	if posts != 0 || !strings.Contains(a.dialog.body, "裁决理由") {
		t.Fatal("保存新修订前需要明确确认放弃输入")
	}
	tt.Frame()
	clickReviewTest(t, tt, "取消")
	if posts != 0 || !r.edit.dirty() || r.note != "旧版备注" || r.reason != "旧版理由" {
		t.Fatal("取消保存丢失输入")
	}
	for i := 1; i <= 2; i++ {
		a.saveReviewRevision()
		tt.Frame()
		clickReviewTest(t, tt, "确认")
		if posts != i || a.dialog.yes != nil {
			t.Fatal("提交次数错误或二次确认", posts, a.message)
		}
		if i == 1 && (!r.edit.dirty() || r.note != "旧版备注" || r.reason != "旧版理由") {
			t.Fatal("保存失败丢失输入")
		}
	}
	if r.detail.Entry.ID != "a2" || r.unsavedDetail() || r.edit.dirty() {
		t.Fatal("保存成功后未切换到新的修订")
	}
}

func TestNativeReviewDecisionConfirmsBeforeDiscardingNote(t *testing.T) {
	posts := 0
	a := reviewTestApp(t, "admin", func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/api/entries/A":
			fmt.Fprint(w, `{"entry":{"id":"a","entry_id":"A","current_revision":"a","status":"pending"}}`)
		case "/api/entries/A/decision":
			var body object
			if err := json.NewDecoder(req.Body).Decode(&body); err != nil || body["reason"] != "已核对" || body["status"] != "approved" {
				t.Errorf("裁决请求错误 %v %v", body, err)
			}
			posts++
			if posts == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			fmt.Fprint(w, `{"id":"a","status":"approved"}`)
		case "/api/entries":
			fmt.Fprint(w, `{"items":[{"id":"b","entry_id":"B"}],"total":1}`)
		case "/api/entries/B":
			fmt.Fprint(w, `{"entry":{"id":"b","entry_id":"B","current_revision":"b","status":"pending"}}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	a.goTo("review", "A", "status=pending")
	a.review.note, a.review.reason = "未提交的备注", "已核对"
	tt := ui.NewTester(a.view, 1100, 760)
	clickReviewTest(t, tt, "通过")
	if a.dialog.yes == nil || posts != 0 {
		t.Fatalf("确认前已提交裁决 posts=%d", posts)
	}
	clickReviewTest(t, tt, "取消")
	if posts != 0 || a.review.note != "未提交的备注" || a.review.reason != "已核对" {
		t.Fatal("取消后裁决已提交或输入丢失")
	}
	clickReviewTest(t, tt, "通过")
	clickReviewTest(t, tt, "确认")
	if posts != 1 || a.param != "A" || a.review.note != "未提交的备注" || a.review.reason != "已核对" {
		t.Fatal("裁决失败后丢失输入")
	}
	clickReviewTest(t, tt, "通过")
	clickReviewTest(t, tt, "确认")
	if posts != 2 || a.param != "B" || a.dialog.yes != nil || a.review.unsavedDetail() {
		t.Fatal("重试裁决后没有正常跳转", posts, a.param, a.message)
	}
}

func TestNativeReviewAutoNextQueueWrapNoteAndSearchPreserve(t *testing.T) {
	var lastVerdict string
	reopen := false
	// Pending queue order: A -> B -> C. Start reviewing from B (middle).
	pending := []string{"A", "B", "C"}
	a := reviewTestApp(t, "admin", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/entries":
			after := r.URL.Query().Get("after")
			var items []object
			start := 0
			if after != "" {
				start = len(pending)
				for i, id := range pending {
					if "rev-"+id == after {
						start = i + 1
						break
					}
				}
			}
			for _, id := range pending[start:] {
				items = append(items, object{"id": "rev-" + id, "entry_id": id, "title": "词条" + id, "category": "common", "status": "pending", "number": 1})
			}
			if r.URL.Query().Get("limit") == "1" && len(items) > 1 {
				items = items[:1]
			}
			_ = json.NewEncoder(w).Encode(object{"items": items, "total": len(items)})
		case "/api/entries/A", "/api/entries/B", "/api/entries/C":
			id := strings.TrimPrefix(r.URL.Path, "/api/entries/")
			status := "pending"
			if id == "A" && reopen {
				status = "approved"
			}
			fmt.Fprintf(w, `{"entry":{"id":"rev-%s","entry_id":"%s","current_revision":"rev-%s","title":"词条%s","category":"common","status":%q,"content":"正文%s","number":1},"versions":[{"id":"rev-%s","number":1,"status":%q}]}`, id, id, id, id, status, id, id, status)
		case "/api/entries/A/reviews":
			var body object
			_ = json.NewDecoder(r.Body).Decode(&body)
			lastVerdict = str(body, "verdict")
			if reopen {
				fmt.Fprint(w, `{"id":"r1","status":"pending"}`)
			} else {
				fmt.Fprint(w, `{"id":"r1","status":"approved"}`)
			}
		default:
			w.WriteHeader(404)
		}
	})

	// 1. Auto-next preference stays unchecked across enterReview/nextReview.
	a.goTo("review", "B", "status=pending")
	if !a.review.autoNext {
		t.Fatal("autoNext should default to true")
	}
	tt := ui.NewTester(a.view, 1100, 760)
	clickReviewTest(t, tt, "处理后自动下一条")
	if a.review.autoNext || !a.reviewAutoNextOff {
		t.Fatal("failed to turn off autoNext")
	}

	// 2. Starting from middle (B): B -> C -> wraps around to A -> finishes without skipping A.
	a.nextReview()
	if a.param != "C" || a.review.autoNext {
		t.Fatalf("expected C with autoNext still off, got param=%s autoNext=%v", a.param, a.review.autoNext)
	}
	a.nextReview()
	if a.param != "A" || a.review.finished || a.review.autoNext {
		t.Fatalf("expected wrap-around to A, got param=%s finished=%v autoNext=%v", a.param, a.review.finished, a.review.autoNext)
	}
	a.nextReview()
	if !a.review.finished {
		t.Fatalf("expected queue to finish after visiting all items, got param=%s", a.param)
	}

	// 3. Review note uses verdict "note" and surfaces reopen notice if server returns pending.
	reopen = true
	a.goTo("review", "A", "status=pending")
	a.review.note = "补充说明"
	tt.Frame()
	clickReviewTest(t, tt, "提交备注")
	if lastVerdict != "note" || !strings.Contains(a.message, "退回待审") {
		t.Fatalf("unexpected note submission: verdict=%q message=%q", lastVerdict, a.message)
	}

	// 4. Team library search preserves previous list and preview while typing.
	a.goTo("entries")
	if len(a.review.list.Items) != 3 || a.review.detail == nil {
		t.Fatalf("expected initial entries and preview: %+v", a.review.list)
	}
	tt.Frame()
	clickReviewTest(t, tt, "搜索词条")
	tt.Type("词")
	if len(a.review.list.Items) != 3 || a.review.detail == nil || a.review.searchAt.IsZero() {
		t.Fatalf("search cleared list or preview while typing: items=%d detail=%v", len(a.review.list.Items), a.review.detail != nil)
	}
}
