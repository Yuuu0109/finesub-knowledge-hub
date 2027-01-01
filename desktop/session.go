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
	runner  *cloudMergeRun // belongs to this client, guarded by mu like the cookies
}

type originSession struct {
	jar   *cookiejar.Jar
	saved deviceSession
	file  string
}

type deviceToken struct {
	Value   string
	Expires time.Time
}

// Keep the member key compatible with existing DPAPI files. Admin cookies
// belong exclusively to the running HTTP client's in-memory jar.
type deviceSession struct {
	Member        deviceToken `json:"review_access"`
	AdminUsername string      `json:"adminUsername,omitempty"`
}

// Only the username may cross the bridge. The server verifies the member.
type ReviewSessionInfo struct {
	AdminUsername string `json:"adminUsername"`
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
	s := &originSession{jar: jar}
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
	const limit = 30 * 24 * time.Hour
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
	for _, cookie := range cookies {
		if cookie.Name == accessCookie || cookie.Name == adminCookie {
			j.clearRunnerLocked(origin)
		}
		if cookie.Name != accessCookie {
			continue
		}
		// A new team or member must never inherit the old admin's name.
		s.saved = deviceSession{}
		if s.file != "" {
			if err := removeSessionFile(s.file); err != nil {
				log.Printf("清除旧登录状态失败：%v", err)
			}
			s.file = ""
		}
		expiry := sessionExpiry(cookie, now)
		if expiry.After(now) && (!cookie.Secure || u.Scheme == "https") {
			s.saved.Member = deviceToken{cookie.Value, expiry}
		}
	}
}

func (s *originSession) dropAdmin(u *url.URL) {
	s.jar.SetCookies(u, []*http.Cookie{{Name: adminCookie, Path: "/", MaxAge: -1}})
}

func removeSessionFile(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (s *originSession) save(origin string) error {
	if !s.saved.Member.Expires.After(time.Now()) {
		return errors.New("服务器没有返回可保存的访问会话")
	}
	data, err := json.Marshal(s.saved)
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

// A fresh page (including a reload in the same process) starts as a member.
// The caller must still validate the session with /auth/me.
func (s *shellService) RestoreReviewSession(server string) (*ReviewSessionInfo, error) {
	origin, path, err := sessionLocation(server)
	if err != nil {
		return nil, err
	}
	j := s.client.Jar.(*reviewJar)
	j.mu.Lock()
	defer j.mu.Unlock()
	j.clearRunnerLocked(origin)
	state := j.session(origin)
	u, _ := url.Parse(origin + "/api/auth/me")
	state.dropAdmin(u)
	for _, c := range state.jar.Cookies(u) {
		if c.Name == accessCookie {
			return &ReviewSessionInfo{AdminUsername: state.saved.AdminUsername}, nil
		}
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if len(data) == 0 || len(data) > 16*1024 {
		return nil, removeSessionFile(path)
	}
	plain, err := deviceSessionData(data, origin, false)
	if err != nil {
		return nil, removeSessionFile(path)
	}
	defer clear(plain)
	var record struct {
		deviceSession
		LegacyAdmin json.RawMessage `json:"review_session"`
	}
	if json.Unmarshal(plain, &record) != nil || !record.Member.Expires.After(time.Now()) || record.Member.Value == "" {
		return nil, removeSessionFile(path)
	}
	state.saved = record.deviceSession
	state.file = path
	if len(record.LegacyAdmin) != 0 {
		// Remove the legacy administrator token before restoring anything.
		clear(record.LegacyAdmin)
		if err := state.save(origin); err != nil {
			state.saved = deviceSession{}
			return nil, errors.Join(err, removeSessionFile(path))
		}
	}
	state.jar.SetCookies(u, []*http.Cookie{{
		Name: accessCookie, Value: record.Member.Value, HttpOnly: true, Secure: u.Scheme == "https",
		Path: "/", Expires: record.Member.Expires, SameSite: http.SameSiteStrictMode,
	}})
	return &ReviewSessionInfo{AdminUsername: record.AdminUsername}, nil
}

func (s *shellService) SaveReviewSession(server, adminUsername string) error {
	origin, path, err := sessionLocation(server)
	if err != nil {
		return err
	}
	j := s.client.Jar.(*reviewJar)
	j.mu.Lock()
	defer j.mu.Unlock()
	state := j.session(origin)
	state.saved.AdminUsername = adminUsername
	state.file = path
	return state.save(origin)
}

func (s *shellService) ForgetReviewSession(server string, adminOnly bool) error {
	origin, path, err := sessionLocation(server)
	if err != nil {
		return err
	}
	j := s.client.Jar.(*reviewJar)
	j.mu.Lock()
	defer j.mu.Unlock()
	j.clearRunnerLocked(origin)
	if adminOnly {
		// An offline logout cannot receive the server's deletion cookie.
		// Drop the administrator token while keeping the original member.
		state := j.origins[origin]
		if state == nil {
			return nil
		}
		u, _ := url.Parse(origin)
		state.dropAdmin(u)
		return nil
	}
	delete(j.origins, origin)
	return removeSessionFile(path)
}
