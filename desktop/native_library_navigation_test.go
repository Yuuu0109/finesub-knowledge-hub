package main

import (
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestNativeLibraryWorkspace(t *testing.T) {
	for _, w := range []int{900, 1280} {
		t.Run(fmt.Sprint(w), func(t *testing.T) {
			const body = "中文 日本語 Test"
			a := editorAppFixture(t, body)
			a.user = object{"role": "member", "name": "测试成员"}
			a.team = object{"name": "校对组", "can_manage": true}
			tt := ui.NewTester(a.view, w, 640)
			tt.SetLocale("zh-Hans")
			clickReviewTest(t, tt, "预览")
			tt.Move(0, 0)
			count := fmt.Sprintf("%d 字", a.editor.document.count)
			bounds := func(label string) ui.Rect { return reviewVisible(t, tt, label) }
			left, right := bounds("词条面板"), bounds("正文面板")
			if left.Y < 42 || left.Y > 66 || left.Y != right.Y {
				t.Fatal("双栏上方不应保留全局操作栏", left, right)
			}
			local := map[string]ui.Rect{}
			for _, label := range []string{"搜索词条", "全部", "刷新词条列表", "正文视图", body, count} {
				local[label] = bounds(label)
			}
			if saved := a.editor.width; saved != libraryDefaultWidth {
				t.Fatal("自动缩窄不应覆盖分栏宽度", saved)
			}
			tt.Key(ui.Cmd, ui.KeyK)
			tt.Type("日文")
			if len(a.editor.visible) != 1 || !tt.HasText("日文 Test") {
				t.Fatal("未按简介筛选", tt.Texts())
			}
			tt.Key(ui.Cmd, ui.KeyK)
			tt.Type("示例")
			if a.editor.query != "示例" {
				t.Fatal("Ctrl K 应全选并替换旧关键词", a.editor.query)
			}
			tt.Key(0, ui.KeyEscape)
			if a.editor.query != "" || len(a.editor.visible) != 2 {
				t.Fatal("Esc 未清空关键词")
			}
			clickReviewTest(t, tt, "翻译风格")
			clickReviewTest(t, tt, "清除筛选")
			if a.editor.category != 0 || len(a.editor.visible) != 2 || a.editor.document.entry.ID != "one" {
				t.Fatal("清除筛选不应切换编辑对象")
			}
			a.route = "entries"
			item := reviewEntry{ID: "v", EntryID: "one", Title: "示例", Category: "streamer", Content: body, Status: "pending"}
			r := &a.review
			r.list, r.selected = reviewList{Items: []reviewEntry{item}, Total: 1}, item.EntryID
			r.detail = &reviewDetail{Entry: item}
			r.detail.preparePreview()
			tt.Move(0, 0)
			tt.Frame()
			saveNativeImage(t, tt, fmt.Sprintf("library-team-%d", w))
			if left != bounds("词条列表") || right != bounds("词条预览") || r.split != libraryDefaultWidth {
				t.Fatal("本机与团队分栏未对齐", left, right, bounds("词条列表"), bounds("词条预览"))
			}
			for label, want := range local {
				got := bounds(label)
				if got.X != want.X || got.Y != want.Y || got.H != want.H {
					t.Errorf("%s 本地 %+v，团队 %+v", label, want, got)
				}
			}
			checkRow := func(top, bottom float32, labels ...string) {
				t.Helper()
				x := left.X
				for _, label := range labels {
					box := bounds(label)
					if box.X < x || box.X+box.W > left.X+left.W || box.Y < top || box.Y+box.H > bottom {
						t.Fatalf("团队列表操作重叠或越界 %s %+v", label, box)
					}
					x = box.X + box.W
				}
			}
			checkRow(left.Y, bounds("搜索词条").Y, "全部词条", "我的审核", "主播档案")
			entry := bounds("示例")
			checkRow(entry.Y+entry.H, bounds("刷新词条列表").Y, "提交改动", "改动审核")
			bounds("查看主播档案")
			r.split = 480
			tt.Frame()
			if r.split != 480 || a.editor.width != libraryDefaultWidth || bounds("词条预览").W < 412 {
				t.Fatal("两页的分栏设置应独立保留")
			}
		})
	}
}

func TestNativeReviewLibraryNavigation(t *testing.T) {
	var secondPage atomic.Int32
	a := reviewTestApp(t, "member", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/entries":
			q := r.URL.Query()
			if q.Get("page") == "2" {
				if q.Get("mine") != "true" || q.Get("q") != "词+" {
					t.Errorf("翻页丢失查询条件 %s", r.URL)
				}
				secondPage.Add(1)
				fmt.Fprint(w, `{"total":32,"items":[{"id":"vB","entry_id":"B","title":"词条 B"},{"id":"vC","entry_id":"C","title":"词条 C"}]}`)
				return
			}
			fmt.Fprint(w, `{"total":32,"items":[{"id":"vA","entry_id":"A","title":"词条 A"}]}`)
		case "/api/entries/A", "/api/entries/B", "/api/entries/C":
			id := strings.TrimPrefix(r.URL.Path, "/api/entries/")
			fmt.Fprintf(w, `{"entry":{"id":"v%[1]s","current_revision":"v%[1]s","entry_id":"%[1]s","title":"词条 %[1]s","content":"正文 %[1]s"}}`, id)
		default:
			t.Errorf("意外请求 %s", r.URL)
			http.NotFound(w, r)
		}
	})
	a.goTo("entries")
	tt := ui.NewTester(a.view, 1024, 768)
	clickReviewTest(t, tt, "我的审核")
	tt.Key(ui.Cmd, ui.KeyK)
	tt.Type("词+")
	tt.Advance(350 * time.Millisecond)
	clickReviewTest(t, tt, "下一页")
	clickReviewTest(t, tt, "词条 C")

	checkSelection := func(reads int32) {
		t.Helper()
		f := a.review.filters
		if secondPage.Load() != reads || !f.Mine || f.Page != 2 || f.Search != "词+" || a.review.selected != "C" || !tt.HasText("正文 C") {
			t.Fatalf("未恢复第二页选中词条 %s %s，读取 %d 次", a.route, a.query, secondPage.Load())
		}
	}
	checkSelection(1)
	clickReviewTest(t, tt, "刷新词条列表")
	checkSelection(2)
	clickReviewTest(t, tt, "开始审核")
	if a.route != "review" || a.param != "C" {
		t.Fatalf("打开错误词条 %s %s", a.route, a.param)
	}
	clickReviewTest(t, tt, "返回")
	checkSelection(3)
}
