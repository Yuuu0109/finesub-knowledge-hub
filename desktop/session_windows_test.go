package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"testing"
	"time"
)

func TestReviewSessionResetClearsCloudMerge(t *testing.T) {
	isolateSessionDir(t)
	const origin = "https://review.example.test:8100"
	u, _ := url.Parse(origin)
	for _, action := range []string{"restore", "leave", "drop-admin"} {
		t.Run(action, func(t *testing.T) {
			s := newTestShell(t)
			j := s.client.Jar.(*reviewJar)
			j.SetCookies(u, []*http.Cookie{
				{Name: accessCookie, Value: "member", Path: "/"},
				{Name: adminCookie, Value: "admin", Path: "/"},
			})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			j.runner = &cloudMergeRun{scope: mergeScope{origin, "A", "user"}, cancel: cancel}
			var err error
			if action == "restore" {
				_, err = s.RestoreReviewSession(origin)
			} else {
				err = s.ForgetReviewSession(origin, action == "drop-admin")
			}
			if err != nil || j.runner != nil || ctx.Err() == nil {
				t.Fatalf("cloud merge survived %s: %v", action, err)
			}
		})
	}
}

func newTestShell(t *testing.T) *shellService {
	t.Helper()
	client, err := newReviewClient()
	if err != nil {
		t.Fatal(err)
	}
	return &shellService{client: client}
}

func isolateSessionDir(t *testing.T) {
	t.Helper()
	prev := localConfigDir
	localConfigDir = t.TempDir()
	t.Cleanup(func() { localConfigDir = prev })
}

func readSavedSession(t *testing.T, server string) deviceSession {
	t.Helper()
	origin, file, err := sessionLocation(server)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := os.ReadFile(file)
	if err != nil || len(sealed) == 0 || bytes.Contains(sealed, []byte("member-token")) || bytes.Contains(sealed, []byte("mika")) {
		t.Fatal("expected DPAPI protected data", err)
	}
	plain, err := deviceSessionData(sealed, origin, false)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(plain)
	if bytes.Contains(plain, []byte(adminCookie)) || bytes.Contains(plain, []byte("admin-token")) ||
		bytes.Contains(plain, []byte("adminUsername")) || bytes.Contains(plain, []byte("mika")) {
		t.Fatal("administrator token or username reached the session file")
	}
	var saved deviceSession
	if err := json.Unmarshal(plain, &saved); err != nil {
		t.Fatal(err)
	}
	return saved
}

func TestDeviceSessionRoundTrip(t *testing.T) {
	isolateSessionDir(t)
	server := "https://review.example.test:8100"
	u, _ := url.Parse(server + "/api/auth/sign-in")
	s := newTestShell(t)
	access := &http.Cookie{Name: accessCookie, Value: "member-token", Path: "/", MaxAge: 2592000, HttpOnly: true, Secure: true}
	admin := &http.Cookie{Name: adminCookie, Value: "admin-token", Path: "/", MaxAge: 43200, HttpOnly: true, Secure: true}
	s.client.Jar.SetCookies(u, []*http.Cookie{access, {Name: "unrelated", Value: "value", Path: "/"}})
	if err := s.SaveReviewSession(server, ""); err != nil {
		t.Fatal(err)
	}
	issued := readSavedSession(t, server).Access
	u.Path = "/api/auth/login"
	s.client.Jar.SetCookies(u, []*http.Cookie{admin})
	if err := s.SaveReviewSession(server, "mika"); err != nil {
		t.Fatal(err)
	}
	saved := readSavedSession(t, server)
	if saved.Access != issued || issued.Value != access.Value {
		t.Fatal("elevation changed the saved account or deadline")
	}
	_, file, _ := sessionLocation(server)
	sealed, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	other := "https://review.example.test:8101"
	otherURL, _ := url.Parse(other + "/api/auth/me")
	if len(s.client.Jar.Cookies(otherURL)) != 0 {
		t.Fatal("cookies leaked to a different port")
	}
	_, otherFile, _ := sessionLocation(other)
	if err := os.WriteFile(otherFile, sealed, 0600); err != nil {
		t.Fatal(err)
	}
	if info, err := newTestShell(t).RestoreReviewSession(other); err != nil || info != nil {
		t.Fatal("encrypted login reused across origins", err)
	}
	checkAccount := func(next *shellService) {
		t.Helper()
		info, err := next.RestoreReviewSession(server)
		if err != nil || info == nil || info.AdminUsername != "" {
			t.Fatal("expected only an account session marker", err)
		}
		cookies := next.client.Jar.Cookies(u)
		if len(cookies) != 1 || cookies[0].Name != accessCookie || cookies[0].Value != issued.Value {
			t.Fatal("expected only the original account on restore")
		}
		if got := next.client.Jar.(*reviewJar).origins[server].saved.Access; got != issued {
			t.Fatal("restoring changed the account or deadline")
		}
	}
	checkAccount(newTestShell(t))
	if len(s.client.Jar.Cookies(u)) != 3 {
		t.Fatal("the running app lost its current login")
	}
	s = newTestShell(t)
	checkAccount(s)
	s.client.Jar.SetCookies(u, []*http.Cookie{admin})
	checkAccount(s) // reloading the page in the same process
	s.client.Jar.SetCookies(u, []*http.Cookie{admin})
	if err := s.ForgetReviewSession(server, true); err != nil || len(s.client.Jar.Cookies(u)) != 1 {
		t.Fatal("offline admin logout should keep only the account", err)
	}
	checkAccount(newTestShell(t))
	s.client.Jar.SetCookies(u, []*http.Cookie{admin})
	u.Path = "/api/auth/logout"
	s.client.Jar.SetCookies(u, []*http.Cookie{{Name: adminCookie, MaxAge: -1, Path: "/"}})
	checkAccount(newTestShell(t))
	u.Path = "/api/auth/leave"
	s.client.Jar.SetCookies(u, []*http.Cookie{{Name: accessCookie, MaxAge: -1, Path: "/"}})
	if info, err := newTestShell(t).RestoreReviewSession(server); err != nil || info != nil {
		t.Fatal("leave retained a session", err)
	}
	if _, err = os.Stat(file); !os.IsNotExist(err) {
		t.Fatal("leave retained a session file")
	}
}

func TestDeviceSessionTeamSwitch(t *testing.T) {
	isolateSessionDir(t)
	const server = "https://review.example.test"
	u, _ := url.Parse(server + "/api/auth/switch")
	s := newTestShell(t)
	access := func(team string) *http.Cookie {
		return &http.Cookie{Name: accessCookie, Value: team, HttpOnly: true, Secure: true, Path: "/", MaxAge: 3600}
	}
	admin := &http.Cookie{Name: adminCookie, Value: "admin-token", HttpOnly: true, Secure: true, Path: "/"}
	s.client.Jar.SetCookies(u, []*http.Cookie{access("team-a"), admin})
	if err := s.SaveReviewSession(server, ""); err != nil {
		t.Fatal(err)
	}
	s.client.Jar.SetCookies(u, []*http.Cookie{access("team-b")})
	if got := s.client.Jar.Cookies(u); len(got) != 1 || got[0].Name != accessCookie || got[0].Value != "team-b" {
		t.Fatal("the new team inherited an administrator cookie")
	}
	if info, err := newTestShell(t).RestoreReviewSession(server); err != nil || info != nil {
		t.Fatal("previous team restored during account rotation", err)
	}
	// A newly issued admin cookie belongs to the new team even if it arrives first.
	s.client.Jar.SetCookies(u, []*http.Cookie{admin, access("team-c")})
	if len(s.client.Jar.Cookies(u)) != 2 {
		t.Fatal("new team privileges were discarded")
	}
	if err := s.SaveReviewSession(server, ""); err != nil {
		t.Fatal(err)
	}
	next := newTestShell(t)
	if info, err := next.RestoreReviewSession(server); err != nil || info == nil {
		t.Fatal("current team was not remembered", err)
	}
	if got := next.client.Jar.Cookies(u); len(got) != 1 || got[0].Name != accessCookie || got[0].Value != "team-c" {
		t.Fatal("restart should retain only the latest account cookie")
	}
}

func TestDeviceSessionExpirationAndRevocation(t *testing.T) {
	isolateSessionDir(t)
	server := "http://127.0.0.1:8765"
	u, _ := url.Parse(server + "/api/auth/me")
	s := newTestShell(t)
	for _, name := range []string{accessCookie, adminCookie} {
		s.client.Jar.SetCookies(u, []*http.Cookie{{Name: name, Value: "abc", Path: "/", MaxAge: 99999999, HttpOnly: true}})
	}
	state := s.client.Jar.(*reviewJar).origins[server]
	if time.Until(state.saved.Access.Expires) > 30*24*time.Hour {
		t.Fatal("desktop expiration cap exceeded")
	}
	if err := s.SaveReviewSession(server, ""); err != nil {
		t.Fatal(err)
	}
	next := newTestShell(t)
	if info, err := next.RestoreReviewSession(server); err != nil || info == nil || len(next.client.Jar.Cookies(u)) != 1 {
		t.Fatal("only the account should survive restart", err)
	}
	next.client.Jar.SetCookies(u, []*http.Cookie{{Name: accessCookie, Value: "new-member", Path: "/", MaxAge: 900, HttpOnly: true}})
	if info, err := next.RestoreReviewSession(server); err != nil || info == nil || info.AdminUsername != "" {
		t.Fatal("a replacement account inherited an admin username", err)
	}
	if err := next.SaveReviewSession(server, ""); err != nil {
		t.Fatal(err)
	}
	if err := next.ForgetReviewSession(server, false); err != nil || len(next.client.Jar.Cookies(u)) != 0 {
		t.Fatal("revoked session still in memory", err)
	}
	if info, err := newTestShell(t).RestoreReviewSession(server); err != nil || info != nil {
		t.Fatal("revoked session restored", err)
	}
}

func TestDeviceSessionRestoresOnlyAccountAccess(t *testing.T) {
	isolateSessionDir(t)
	origin, file, err := sessionLocation("https://review.example.test")
	if err != nil {
		t.Fatal(err)
	}
	member := deviceToken{"member-token", time.Now().UTC().Add(7 * time.Hour)}
	data, err := json.Marshal(map[string]any{
		accessCookie:    member,
		adminCookie:     deviceToken{"admin-token", time.Now().Add(time.Hour)},
		"adminUsername": "mika",
	})
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := deviceSessionData(data, origin, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := writePrivateFile(file, sealed); err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(origin + "/api/auth/me")
	for range 2 {
		s := newTestShell(t)
		info, err := s.RestoreReviewSession(origin)
		if err != nil || info == nil || info.AdminUsername != "" {
			t.Fatal("restored unexpected credentials", err)
		}
		if got := s.client.Jar.Cookies(u); len(got) != 1 || got[0].Name != accessCookie || got[0].Value != member.Value {
			t.Fatal("only account access should be restored")
		}
		if got := readSavedSession(t, origin); got.Access != member {
			t.Fatal("removing extra credentials changed the account or deadline")
		}
	}
}

func TestDeviceSessionInvalidMember(t *testing.T) {
	isolateSessionDir(t)
	origin, file, err := sessionLocation("https://review.example.test")
	if err != nil {
		t.Fatal(err)
	}
	plain, err := json.Marshal(map[string]deviceToken{
		accessCookie: {"old-member", time.Now().Add(-time.Minute)},
		adminCookie:  {"admin", time.Now().Add(time.Hour)},
	})
	if err != nil {
		t.Fatal(err)
	}
	expired, err := deviceSessionData(plain, origin, true)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(origin + "/api/auth/me")
	for _, data := range [][]byte{expired, []byte("damaged"), nil} {
		if err := writePrivateFile(file, data); err != nil {
			t.Fatal(err)
		}
		shell := newTestShell(t)
		if info, err := shell.RestoreReviewSession(origin); err != nil || info != nil || len(shell.client.Jar.Cookies(u)) != 0 {
			t.Fatal("invalid member must not restore either role", err)
		}
		if _, err := os.Stat(file); !os.IsNotExist(err) {
			t.Fatal("invalid session was not discarded", err)
		}
	}
}
