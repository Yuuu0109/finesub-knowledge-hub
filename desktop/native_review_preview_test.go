package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// Run the pending UI interaction inside RoundTrip, before the response is
// delivered. This simulates a slow read without timers or a second UI thread.
type previewTransport http.HandlerFunc

func (f previewTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	w := httptest.NewRecorder()
	f(w, req)
	return w.Result(), nil
}

func previewTestApp(t *testing.T, intercept func(http.ResponseWriter, *http.Request) bool) *nativeApp {
	t.Helper()
	a := nativeFixture(t)
	a.user, a.team = object{"id": "U", "role": "member"}, object{"id": "T"}
	entries := []reviewEntry{
		{ID: "a1", EntryID: "A", Title: "主播甲", Category: "streamer", Content: "甲的正文"},
		{ID: "b1", EntryID: "B", Title: "词条乙", Category: "common", Content: "乙的正文"},
		{ID: "c1", EntryID: "C", Title: "词条丙", Category: "common", Content: "丙的正文"},
	}
	a.api.client = &http.Client{Transport: previewTransport(func(w http.ResponseWriter, req *http.Request) {
		if intercept(w, req) {
			return
		}
		if req.URL.Path == "/api/entries" {
			q := req.URL.Query()
			list := reviewList{Items: entries, Total: 31}
			if q.Get("page") == "2" || q.Get("q") != "" || q.Get("category") != "" {
				list.Items = entries[2:]
			}
			_ = json.NewEncoder(w).Encode(list)
			return
		}
		for _, e := range entries {
			if req.URL.Path == "/api/entries/"+e.EntryID {
				_ = json.NewEncoder(w).Encode(reviewDetail{Entry: e})
				return
			}
		}
		t.Fatalf("意外请求 %s", req.URL)
	})}
	a.goTo("entries", "", "status=pending")
	return a
}

func TestNativeReviewPreviewPendingList(t *testing.T) {
	var tt *ui.Tester
	a := previewTestApp(t, func(w http.ResponseWriter, req *http.Request) bool {
		if req.URL.Query().Get("page") == "2" {
			tt.Frame()
			clickReviewTest(t, tt, "词条乙")
			if req.Context().Err() != nil {
				t.Fatal("点击旧行取消了翻页请求")
			}
			clickReviewTest(t, tt, "查看主播档案")
			clickReviewTest(t, tt, "开始审核")
		}
		return false
	})
	tt = ui.NewTester(a.view, 1200, 820)
	a.loadReviewList(2)
	if a.route != "entries" || a.review.selected != "C" || a.review.detail.Entry.ID != "c1" {
		t.Fatal("翻页期间打开了旧预览或未切换到新结果")
	}
	tt.Frame()
	clickReviewTest(t, tt, "开始审核")
	if a.route != "review" || a.param != "C" {
		t.Fatal("新预览加载成功后未恢复审核")
	}
}

func TestNativeReviewPreviewSearchAndRetry(t *testing.T) {
	fail := true
	a := previewTestApp(t, func(w http.ResponseWriter, req *http.Request) bool {
		if fail && req.URL.Query().Get("q") == "丙" {
			w.WriteHeader(http.StatusBadGateway)
			return true
		}
		return false
	})
	tt := ui.NewTester(a.view, 1200, 820)
	clickReviewTest(t, tt, "搜索词条")
	tt.Type("丙")
	clickReviewTest(t, tt, "词条乙")
	if a.review.selected != "A" || !tt.HasText("甲的正文") {
		t.Fatal("输入期间旧行仍可切换，或旧预览闪空")
	}
	tt.Advance(350 * time.Millisecond)
	clickReviewTest(t, tt, "词条乙")
	clickReviewTest(t, tt, "开始审核")
	if a.route != "entries" || a.review.selected != "A" || a.review.problem == "" {
		t.Fatal("查询失败后仍能操作过期列表")
	}
	fail = false
	clickReviewTest(t, tt, "重试")
	if a.review.selected != "C" || !tt.HasText("丙的正文") {
		t.Fatal("重试没有切换到新列表与预览")
	}
}

func TestNativeReviewPreviewSupersededOrFailed(t *testing.T) {
	var tt *ui.Tester
	fail := false
	a := previewTestApp(t, func(w http.ResponseWriter, req *http.Request) bool {
		if req.URL.Path == "/api/entries/B" {
			if fail {
				w.WriteHeader(http.StatusBadGateway)
				return true
			}
			tt.Frame()
			clickReviewTest(t, tt, "开始审核")
			clickReviewTest(t, tt, "词条丙")
		}
		return false
	})
	tt = ui.NewTester(a.view, 1200, 820)
	a.reviewPreview(a.review.list.Items[1])
	if a.route != "entries" || a.review.selected != "C" || a.review.detail.Entry.ID != "c1" {
		t.Fatal("快速切换后预览与选中行不一致")
	}
	fail = true
	tt.Frame()
	clickReviewTest(t, tt, "词条乙")
	if a.review.problem == "" || tt.HasText("丙的正文") {
		t.Fatal("预览请求失败后仍显示旧词条")
	}
	clickReviewTest(t, tt, "通用")
	if a.review.problem != "" || a.review.selected != "C" || !tt.HasText("丙的正文") {
		t.Fatal("切换分类后未恢复预览")
	}
}
