package main

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	accessCookie = "review_access"
	adminCookie  = "review_session"
)

// A regular cookie jar shares cookies between ports. A desktop server is an
// exact origin, including its scheme and port, even on a local development host.
type reviewJar struct {
	mu      sync.Mutex
	origins map[string]*originSession
}

type originSession struct {
	jar    *cookiejar.Jar
	tokens map[string]deviceToken
	file   string // empty until the user opts in
}

type deviceToken struct {
	Value   string
	Expires time.Time
}

func newReviewJar() *reviewJar {
	return &reviewJar{origins: make(map[string]*originSession)}
}

func reviewOrigin(u *url.URL) string {
	return u.Scheme + "://" + strings.ToLower(u.Host)
}

func (j *reviewJar) session(origin string) *originSession {
	if s := j.origins[origin]; s != nil {
		return s
	}
	// The standard jar constructor with nil options always succeeds.
	jar, _ := cookiejar.New(nil)
	s := &originSession{jar: jar, tokens: make(map[string]deviceToken)}
	j.origins[origin] = s
	return s
}

func (j *reviewJar) Cookies(u *url.URL) []*http.Cookie {
	j.mu.Lock()
	defer j.mu.Unlock()
	if s := j.origins[reviewOrigin(u)]; s != nil {
		return s.jar.Cookies(u)
	}
	return nil
}

// Preserve the issuance deadline rather than resetting Max-Age on each launch.
func sessionExpiry(cookie *http.Cookie, now time.Time) time.Time {
	if cookie.MaxAge < 0 || cookie.Value == "" || !cookie.HttpOnly || cookie.Path != "/" || cookie.Domain != "" {
		return time.Time{}
	}
	limit := 30 * 24 * time.Hour
	if cookie.Name == adminCookie {
		limit = 12 * time.Hour
	}
	if cookie.MaxAge > 0 {
		return now.Add(time.Duration(min(cookie.MaxAge, int(limit/time.Second))) * time.Second)
	}
	if cookie.Expires.After(now.Add(limit)) {
		return now.Add(limit)
	}
	return cookie.Expires
}

func (j *reviewJar) SetCookies(u *url.URL, cookies []*http.Cookie) {
	j.mu.Lock()
	defer j.mu.Unlock()
	origin := reviewOrigin(u)
	s := j.session(origin)
	s.jar.SetCookies(u, cookies)
	now := time.Now()
	changed := false
	for _, cookie := range cookies {
		if cookie.Name != accessCookie && cookie.Name != adminCookie {
			continue
		}
		changed = true
		expiry := sessionExpiry(cookie, now)
		if expiry.After(now) && (!cookie.Secure || u.Scheme == "https") {
			s.tokens[cookie.Name] = deviceToken{cookie.Value, expiry}
		} else {
			delete(s.tokens, cookie.Name)
		}
		if cookie.Name == accessCookie {
			// A new member session always gets its own remember-device choice.
			delete(s.tokens, adminCookie)
			if s.file != "" {
				if err := removeSessionFile(s.file); err != nil {
					log.Printf("清除旧登录状态失败：%v", err)
				}
				s.file = ""
			}
		}
	}
	if changed && s.file != "" {
		if err := s.save(origin); err != nil {
			log.Printf("更新已记住的登录状态失败：%v", err)
		}
	}
}

func removeSessionFile(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (s *originSession) save(origin string) error {
	if !s.tokens[accessCookie].Expires.After(time.Now()) {
		return removeSessionFile(s.file)
	}
	data, err := json.Marshal(s.tokens)
	if err != nil {
		return err
	}
	defer clear(data)
	sealed, err := deviceSessionData(data, origin, true)
	if err != nil {
		return err
	}
	return writePrivateFile(s.file, sealed)
}

func sessionLocation(server string) (string, string, error) {
	origin, err := validateReviewServerOrigin(server)
	if err != nil {
		return "", "", err
	}
	config, err := localConfigPath()
	if err != nil {
		return "", "", err
	}
	origin = strings.ToLower(origin)
	return origin, filepath.Join(filepath.Dir(config), "sessions", sha256Hex([]byte(origin))+".dat"), nil
}

// RestoreReviewSession only reports whether the app should ask /auth/me.
// The server remains authoritative for identity, permissions and revocation.
func (s *shellService) RestoreReviewSession(server string) (bool, error) {
	origin, path, err := sessionLocation(server)
	if err != nil {
		return false, err
	}
	j := s.client.Jar.(*reviewJar)
	j.mu.Lock()
	defer j.mu.Unlock()
	state := j.session(origin)
	u, _ := url.Parse(origin + "/api/auth/me")
	for _, c := range state.jar.Cookies(u) {
		if c.Name == accessCookie {
			return true, nil
		}
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if len(data) == 0 || len(data) > 16*1024 {
		return false, removeSessionFile(path)
	}
	plain, err := deviceSessionData(data, origin, false)
	if err != nil {
		return false, removeSessionFile(path)
	}
	defer clear(plain)
	var tokens map[string]deviceToken
	now := time.Now()
	if json.Unmarshal(plain, &tokens) != nil || !tokens[accessCookie].Expires.After(now) || tokens[accessCookie].Value == "" {
		return false, removeSessionFile(path)
	}
	for _, name := range []string{accessCookie, adminCookie} {
		t := tokens[name]
		if t.Value == "" || !t.Expires.After(now) {
			continue
		}
		state.tokens[name] = t
		state.jar.SetCookies(u, []*http.Cookie{{
			Name: name, Value: t.Value, HttpOnly: true, Secure: u.Scheme == "https",
			Path: "/", Expires: t.Expires, SameSite: http.SameSiteStrictMode,
		}})
	}
	state.file = path
	return true, nil
}

func (s *shellService) RememberDevice(server string, enabled bool) error {
	origin, path, err := sessionLocation(server)
	if err != nil {
		return err
	}
	j := s.client.Jar.(*reviewJar)
	j.mu.Lock()
	defer j.mu.Unlock()
	state := j.session(origin)
	if !enabled {
		state.file = ""
		return removeSessionFile(path)
	}
	if !state.tokens[accessCookie].Expires.After(time.Now()) {
		return errors.New("服务器没有返回可保存的访问会话")
	}
	state.file = path
	if err := state.save(origin); err != nil {
		state.file = ""
		return err
	}
	return nil
}

func (s *shellService) ForgetReviewSession(server string, adminOnly bool) error {
	origin, path, err := sessionLocation(server)
	if err != nil {
		return err
	}
	j := s.client.Jar.(*reviewJar)
	j.mu.Lock()
	defer j.mu.Unlock()
	if adminOnly {
		// An offline logout cannot receive the server's deletion cookie.
		// Drop the administrator token while keeping the original member.
		state := j.origins[origin]
		if state == nil {
			return nil
		}
		u, _ := url.Parse(origin)
		state.jar.SetCookies(u, []*http.Cookie{{Name: adminCookie, Path: "/", MaxAge: -1}})
		delete(state.tokens, adminCookie)
		if state.file != "" {
			return state.save(origin)
		}
		return nil
	}
	delete(j.origins, origin)
	return removeSessionFile(path)
}
