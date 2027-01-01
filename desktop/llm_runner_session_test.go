package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

func mergeTestIdentity(team, user, csrf string) map[string]any {
	return map[string]any{
		"account": true,
		"team":    map[string]string{"id": team},
		"user":    map[string]string{"id": user, "role": "admin"},
		"csrf":    csrf,
	}
}

func TestCloudMergeChecksIdentityBeforeLeasingAndSending(t *testing.T) {
	for _, change := range []string{"no-account", "wrong-team", "wrong-account", "demoted", "rotated"} {
		t.Run(change, func(t *testing.T) {
			leased := false
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/auth/me":
					identity := mergeTestIdentity("A", "user", "token")
					switch change {
					case "no-account":
						delete(identity, "account")
					case "wrong-team":
						identity = mergeTestIdentity("B", "user", "token")
					case "wrong-account":
						identity = mergeTestIdentity("A", "other", "token")
					case "demoted":
						if leased {
							identity["user"] = map[string]string{"id": "user", "role": "member"}
						}
					case "rotated":
						if leased {
							identity["csrf"] = "new"
						}
					}
					_ = json.NewEncoder(w).Encode(identity)
				case "/api/merge-sessions/s/tasks/lease":
					if leased || change == "no-account" || change == "wrong-team" || change == "wrong-account" {
						t.Error("unexpected lease")
						http.Error(w, "denied", http.StatusForbidden)
						return
					}
					leased = true
					_, _ = w.Write([]byte(`{"leased":[{"unit_id":"one","target_path":"private.md"}]}`))
				default:
					t.Errorf("unexpected request: %s", r.URL)
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			model := budgetInvoker{calls: map[string]int{}}
			final := executeMergeSync(context.Background(), srv.Client(), mergeScope{srv.URL, "A", "user"}, "s", model, nil)
			if final.Running || final.Error == "" || final.CurrentPath != "" || len(model.calls) != 0 {
				t.Fatalf("continued after identity change: %+v, calls: %v", final, model.calls)
			}
		})
	}
}

// Simulate a model that returns a late response despite context cancellation.
type heldMergeModel struct {
	started chan context.Context
	release chan struct{}
}

func (m heldMergeModel) EngineName() string { return "test" }
func (m heldMergeModel) ModelName() string  { return "test" }
func (m heldMergeModel) Invoke(ctx context.Context, _ map[string]any, _ []string) (map[string]any, map[string]any, error) {
	m.started <- ctx
	<-m.release
	return map[string]any{}, nil, nil
}

func TestCloudMergeSwitchTeamCancelsOnlyPreviousRun(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(accessCookie)
		if err != nil {
			t.Errorf("no access cookie: %v", err)
			http.Error(w, "missing", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/auth/me":
			_ = json.NewEncoder(w).Encode(mergeTestIdentity(c.Value, "user", c.Value))
		case "/api/merge-sessions/" + c.Value + "/tasks/lease":
			if r.Header.Get("X-CSRF-Token") != c.Value {
				t.Error("wrong session CSRF")
			}
			_, _ = w.Write([]byte(`{"leased":[{"unit_id":"one","target_path":"private.md"},{"unit_id":"two"}]}`))
		default:
			t.Errorf("unexpected request: %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	client, err := newReviewClient()
	if err != nil {
		t.Fatal(err)
	}
	s := &shellService{client: client}
	j := client.Jar.(*reviewJar)
	origBroadcast := mergeRunnerBroadcast
	stale := false
	mergeRunnerBroadcast = func(state MergeRunnerState) {
		if state.TeamID == "A" && stale {
			t.Error("progress from the previous team was broadcast")
		}
	}
	defer func() {
		j.mu.Lock()
		j.clearRunnerLocked(srv.URL)
		mergeRunnerBroadcast = origBroadcast
		j.mu.Unlock()
	}()
	login := func(team string) {
		j.SetCookies(u, []*http.Cookie{{Name: accessCookie, Value: team, Path: "/", HttpOnly: true}})
	}
	start := func(team string) (context.Context, chan struct{}) {
		t.Helper()
		model := heldMergeModel{make(chan context.Context, 1), make(chan struct{})}
		if _, err := s.startCloudMerge(mergeScope{srv.URL, team, "user"}, team, model); err != nil {
			t.Fatal(err)
		}
		select {
		case ctx := <-model.started:
			return ctx, model.release
		case <-time.After(5 * time.Second):
			t.Fatalf("model did not run: %+v", s.GetMergeRunnerState(srv.URL, team, "user"))
			return nil, nil
		}
	}
	login("A")
	first, releaseFirst := start("A")
	other, _ := url.Parse("https://other.example.test")
	j.SetCookies(other, []*http.Cookie{{Name: accessCookie, Value: "other", Path: "/"}})
	j.SetCookies(u, []*http.Cookie{{Name: "unrelated", Value: "cookie", Path: "/"}})
	if first.Err() != nil || s.GetMergeRunnerState(srv.URL, "A", "user").CurrentPath != "private.md" {
		t.Fatal("unrelated cookies disturbed the current team")
	}
	if s.GetMergeRunnerState(srv.URL, "B", "user") != (MergeRunnerState{}) ||
		s.StopMergeRunner(srv.URL, "A", "A", "other") != (MergeRunnerState{}) || first.Err() != nil {
		t.Fatal("another team or account could read or stop the current run")
	}
	j.mu.Lock()
	old := j.runner
	j.mu.Unlock()
	login("B")
	if first.Err() == nil || s.GetMergeRunnerState(srv.URL, "A", "user") != (MergeRunnerState{}) {
		t.Fatal("the old run survived a team switch")
	}
	j.mu.Lock()
	stale = true
	j.mu.Unlock()
	second, releaseSecond := start("B")
	defer close(releaseSecond)
	close(releaseFirst)
	j.publishProgress(old, MergeRunnerState{TeamID: "A", CurrentPath: "stale.md"})
	s.StopMergeRunner(srv.URL, "A", "B", "user")
	if current := s.GetMergeRunnerState(srv.URL, "B", "user"); current.SessionID != "B" || !current.Running || second.Err() != nil {
		t.Fatalf("old run interfered with new team: %+v", current)
	}
	j.SetCookies(u, []*http.Cookie{{Name: adminCookie, Path: "/", MaxAge: -1}})
	if second.Err() == nil || s.GetMergeRunnerState(srv.URL, "B", "user") != (MergeRunnerState{}) {
		t.Fatal("administrator logout did not stop and clear the run")
	}
}
