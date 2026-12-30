package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"testing"
	"time"
)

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

func TestDeviceSessionRoundTrip(t *testing.T) {
	isolateSessionDir(t)
	server := "https://review.example.test:8100"
	u, _ := url.Parse(server + "/api/auth/enter")
	s := newTestShell(t)
	access := &http.Cookie{Name: accessCookie, Value: "member-token", Path: "/", MaxAge: 2592000, HttpOnly: true, Secure: true}
	admin := &http.Cookie{Name: adminCookie, Value: "admin-token", Path: "/", MaxAge: 43200, HttpOnly: true, Secure: true}
	s.client.Jar.SetCookies(u, []*http.Cookie{access, {Name: "unrelated", Value: "value", Path: "/"}})
	if ok, err := newTestShell(t).RestoreReviewSession(server); err != nil || ok {
		t.Fatal("memory-only login survived restart", err)
	}
	if err := s.RememberDevice(server, true); err != nil {
		t.Fatal(err)
	}
	issued := s.client.Jar.(*reviewJar).origins[server].tokens[accessCookie]
	u.Path = "/api/auth/login"
	s.client.Jar.SetCookies(u, []*http.Cookie{admin})
	_, file, _ := sessionLocation(server)
	sealed, err := os.ReadFile(file)
	if err != nil || len(sealed) == 0 || bytes.Contains(sealed, []byte("member-token")) || bytes.Contains(sealed, []byte("admin-token")) {
		t.Fatal("expected DPAPI protected data", err)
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
	if ok, err := newTestShell(t).RestoreReviewSession(other); err != nil || ok {
		t.Fatal("encrypted login reused across origins", err)
	}
	restart := func(want int) *shellService {
		t.Helper()
		next := newTestShell(t)
		ok, err := next.RestoreReviewSession(server)
		if err != nil || ok != (want != 0) || len(next.client.Jar.Cookies(u)) != want {
			t.Fatalf("restore: want %d cookies, active=%t, err=%v", want, ok, err)
		}
		if ok {
			got := next.client.Jar.(*reviewJar).origins[server].tokens[accessCookie]
			if got.Value != issued.Value || !got.Expires.Equal(issued.Expires) {
				t.Fatal("restoring a saved session changed its member or deadline")
			}
		}
		return next
	}
	s = restart(2)
	if err := s.ForgetReviewSession(server, true); err != nil || len(s.client.Jar.Cookies(u)) != 1 {
		t.Fatal("offline admin logout should keep only the member", err)
	}
	s = restart(1)
	s.client.Jar.SetCookies(u, []*http.Cookie{admin})
	s = restart(2)
	u.Path = "/api/auth/logout"
	s.client.Jar.SetCookies(u, []*http.Cookie{{Name: adminCookie, MaxAge: -1, Path: "/"}})
	s = restart(1)
	u.Path = "/api/auth/leave"
	s.client.Jar.SetCookies(u, []*http.Cookie{{Name: accessCookie, MaxAge: -1, Path: "/"}})
	restart(0)
	if _, err = os.Stat(file); !os.IsNotExist(err) {
		t.Fatal("leave retained a session file")
	}
}

func TestDeviceSessionExpirationAndOptOut(t *testing.T) {
	isolateSessionDir(t)
	server := "http://127.0.0.1:8765"
	u, _ := url.Parse(server + "/api/auth/me")
	s := newTestShell(t)
	for _, name := range []string{accessCookie, adminCookie} {
		s.client.Jar.SetCookies(u, []*http.Cookie{{Name: name, Value: "abc", Path: "/", MaxAge: 99999999, HttpOnly: true}})
	}
	state := s.client.Jar.(*reviewJar).origins[server]
	if time.Until(state.tokens[adminCookie].Expires) > 12*time.Hour || time.Until(state.tokens[accessCookie].Expires) > 30*24*time.Hour {
		t.Fatal("desktop expiration cap exceeded")
	}
	state.tokens[adminCookie] = deviceToken{"expired", time.Now().Add(-time.Hour)}
	if err := s.RememberDevice(server, true); err != nil {
		t.Fatal(err)
	}
	next := newTestShell(t)
	if ok, err := next.RestoreReviewSession(server); err != nil || !ok || len(next.client.Jar.Cookies(u)) != 1 {
		t.Fatal("admin expiry should preserve member only", err)
	}
	if err := next.RememberDevice(server, false); err != nil || len(next.client.Jar.Cookies(u)) != 1 {
		t.Fatal("opt-out should retain the running session", err)
	}
	if ok, err := newTestShell(t).RestoreReviewSession(server); err != nil || ok {
		t.Fatal("opt-out was ignored", err)
	}
	if err := next.RememberDevice(server, true); err != nil {
		t.Fatal(err)
	}
	if err := next.ForgetReviewSession(server, false); err != nil || len(next.client.Jar.Cookies(u)) != 0 {
		t.Fatal("revoked session still in memory", err)
	}
	if ok, err := newTestShell(t).RestoreReviewSession(server); err != nil || ok {
		t.Fatal("revoked session restored", err)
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
		if ok, err := shell.RestoreReviewSession(origin); err != nil || ok || len(shell.client.Jar.Cookies(u)) != 0 {
			t.Fatal("invalid member must not restore either role", err)
		}
		if _, err := os.Stat(file); !os.IsNotExist(err) {
			t.Fatal("invalid session was not discarded", err)
		}
	}
}
