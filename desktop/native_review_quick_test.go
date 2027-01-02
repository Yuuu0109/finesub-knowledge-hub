package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestNativeReviewBulkPublicationConfirmsBeforeDiscardingReason(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	t.Setenv("LOCALAPPDATA", t.TempDir())
	var posts atomic.Int32
	a := reviewTestApp(t, "admin", func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/api/quick/queue":
			if posts.Load() >= 2 {
				fmt.Fprint(w, `{"total":1,"count":1,"items":[{"id":"A","stamp":"a","title":"甲"}]}`)
				return
			}
			fmt.Fprint(w, `{"total":2,"count":2,"items":[{"id":"A","stamp":"a","title":"甲"},{"id":"B","stamp":"b","title":"乙"}]}`)
		case "/api/quick/bulk":
			var body struct {
				Items   []object
				Publish bool
			}
			if err := json.NewDecoder(req.Body).Decode(&body); err != nil || !body.Publish ||
				len(body.Items) != 1 || body.Items[0]["id"] != "B" {
				t.Errorf("unexpected bulk request: %+v %v", body, err)
			}
			if posts.Add(1) == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			fmt.Fprint(w, `{"approved":1,"release_id":"r"}`)
		case "/api/releases":
			fmt.Fprint(w, `[{"id":"r","status":"queued","name":"发布任务"}]`)
		case "/api/releases/candidates":
			fmt.Fprint(w, `[]`)
		default:
			t.Errorf("unexpected path %s", req.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	a.goTo("quick")
	q := &a.review.triage
	if len(q.Items) != 2 {
		t.Fatal("missing queue", a.message)
	}
	q.returning, q.reason, q.Items[1].selected = "A", "需要补充材料", true
	tt := ui.NewTester(a.view, 1100, 820)
	clickReviewTest(t, tt, "通过并发布")
	if !strings.Contains(a.dialog.body, "退回说明") || posts.Load() != 0 {
		t.Fatalf("expected one pre-submit warning, got %q, posts=%d", a.dialog.body, posts.Load())
	}
	clickReviewTest(t, tt, "取消")
	if posts.Load() != 0 || !q.Items[1].selected || q.reason != "需要补充材料" {
		t.Fatal("cancelled submission changed the queue or lost input")
	}
	clickReviewTest(t, tt, "通过并发布")
	clickReviewTest(t, tt, "确认")
	if posts.Load() != 1 || a.route != "quick" || q.reason != "需要补充材料" || a.review.problem == "" {
		t.Fatal("failed submission lost the return reason", a.message)
	}
	clickReviewTest(t, tt, "重试")
	if q.returning != "A" || q.reason != "需要补充材料" {
		t.Fatal("refreshing the unchanged row after failure lost its return reason")
	}
	q.Items[1].selected = true
	tt.Frame()
	clickReviewTest(t, tt, "通过并发布")
	clickReviewTest(t, tt, "确认")
	if posts.Load() != 2 || a.dialog.yes != nil || a.route != "releases" || !a.releases.processing() || a.review.unsavedQuick() {
		t.Fatalf("successful publication left a second confirmation or stale state: %q, %s, %s", a.dialog.title, a.route, a.message)
	}
	a.goTo("quick")
	if len(q.Items) != 1 || q.Items[0].ID != "A" || q.Items[0].selected {
		t.Fatal("published row still present or selected")
	}
}
