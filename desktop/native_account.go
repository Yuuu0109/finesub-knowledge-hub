package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Credentials, invite codes and unsaved forms never enter the persistent state.
type accountState struct {
	ready, initialized, connecting, checking bool
	notices                                  []object
	generation                               uint64
	connectionError                          string
	loginOpen                                bool
	login                                    loginFields
	accountForms
}

// A login dialog can cover another form, including the password editor.
type loginFields struct {
	register                   bool
	username, password, invite string
}

type accountForms struct {
	username, password, invite, currentPassword, nickname string
	tab, search, name, profile                            string
	members, invites, managed, logs                       []object
	auditPage                                             int
	edit                                                  string
	target                                                object
	slug, teamName, teamProfile                           string
	selected                                              []string
	permanent, unlimited                                  bool
	days, uses, code                                      string
}

func (a *nativeApp) clearAccountForms() {
	a.account.accountForms = accountForms{}
}

func (a *nativeApp) openLogin() {
	s := &a.account
	if s.loginOpen || !a.canLeave() || a.user != nil && (!yes(a.team, "can_manage") || a.admin()) {
		return
	}
	s.loginOpen = true
	if a.user == nil && !s.ready {
		a.connectAccount(true)
	}
}

func (a *nativeApp) closeLogin() {
	a.account.loginOpen = false
	a.account.login = loginFields{}
}

func (a *nativeApp) unreadCount() int {
	count := 0
	for _, n := range a.account.notices {
		if !yes(n, "read") {
			count++
		}
	}
	return count
}

type accountResponse struct {
	identity, settings object
	people, notices    []object
	warning            error
}

func (r *accountResponse) load(api teamAPI, path string, body object) error {
	var err error
	if body == nil {
		err = api.call("GET", path, nil, &r.identity)
	} else {
		err = api.call("POST", path, body, &r.identity)
	}
	if err != nil {
		return err
	}
	if !yes(r.identity, "account") || str(obj(r.identity, "user"), "id") == "" || str(r.identity, "csrf") == "" {
		return errors.New("请使用个人账号重新登录")
	}
	return nil
}

// A successful sign-in has already rotated cookies. Failure to read metadata
// must never turn it into a failed login or let the previous team survive.
func (r *accountResponse) fetchTeam(api teamAPI) {
	team := obj(r.identity, "team")
	if str(team, "id") == "" {
		return
	}
	api.csrf = str(r.identity, "csrf")
	if err := api.call("GET", "/settings", nil, &r.settings); err != nil {
		r.warning = errors.Join(r.warning, err)
		return
	}
	if str(r.settings, "team_id") != str(team, "id") {
		r.settings = nil
		r.warning = errors.New("团队已变更，请重新确认当前团队")
		return
	}
	if err := api.call("GET", "/users", nil, &r.people); err != nil {
		r.warning = errors.Join(r.warning, err)
	}
	if err := api.call("GET", "/notices", nil, &r.notices); err != nil {
		r.warning = errors.Join(r.warning, err)
	}
}

func (a *nativeApp) changedIdentity(id object) bool {
	user := obj(id, "user")
	return str(a.user, "id") != str(user, "id") || str(a.team, "id") != str(obj(id, "team"), "id") ||
		str(a.user, "role") != str(user, "role") || yes(a.user, "is_super_admin") != yes(user, "is_super_admin") ||
		a.csrf != str(id, "csrf")
}

func (a *nativeApp) resetAccountScope() {
	if a.svc != nil && a.svc.client != nil {
		if jar, ok := a.svc.client.Jar.(*reviewJar); ok {
			jar.mu.Lock()
			jar.clearRunnerLocked(a.api.server)
			jar.mu.Unlock()
		}
	}
	a.resetCloud()
	a.account = accountState{generation: a.account.generation + 1, ready: a.account.ready, initialized: a.account.initialized}
}

func (a *nativeApp) applyIdentity(r accountResponse) {
	changed := a.changedIdentity(r.identity)
	if changed {
		if err := a.flushReview(); err != nil {
			a.fail(err)
			return
		}
		a.resetAccountScope()
	}
	a.user = obj(r.identity, "user")
	a.team = obj(r.identity, "team")
	a.teams = rows(r.identity, "teams")
	a.setCSRF(str(r.identity, "csrf"))
	if r.settings != nil {
		a.settings = r.settings
		a.people = r.people
		a.account.notices = r.notices
	} else if changed && a.team != nil {
		a.settings = object{"team_id": str(a.team, "id"), "name": str(a.team, "name"), "profile": str(a.team, "profile")}
	}
	if changed {
		// Never reuse a detail route, page filter or team form in a new scope.
		switch a.route {
		case "local", "local/edit", "config":
		case "account":
			a.account.nickname = str(a.user, "name")
		default:
			if a.team == nil {
				a.goTo("teams")
			} else {
				a.goTo("entries")
			}
		}
	}
	if r.warning != nil {
		a.accountWarning(r.warning)
	}
}

// A failed identity check must not schedule itself through ordinary
// permission-error handling. An invalid session still follows the shared
// expiry path so pending review drafts are flushed before leaving.
func (a *nativeApp) accountWarning(err error) {
	if expiredSession(err) {
		a.fail(err)
		return
	}
	a.toast(err.Error())
	a.problem = true
}

func (a *nativeApp) invalidateAccountReads() {
	a.account.generation++
	a.account.checking = false
}

func (a *nativeApp) dropAccount(adminOnly bool, message string) {
	server := a.api.server
	a.resetAccountScope()
	if adminOnly {
		// Offline logout preserves the member session. Try restoring it
		// before asking for credentials the next time the dialog opens.
		a.account.ready = false
	}
	switch a.route {
	case "local", "local/edit", "config":
	default:
		a.goTo("local")
	}
	if err := a.svc.ForgetReviewSession(server, adminOnly); err != nil {
		message += "。清除本机登录记录失败，请检查应用数据目录权限"
	}
	a.toast(message)
}

func (a *nativeApp) expireAccount() {
	a.dropAccount(false, "登录已失效，请重新登录")
}

func (a *nativeApp) signOut() {
	if a.user == nil || !a.canLeave() {
		return
	}
	admin := a.admin()
	api := a.api
	var result accountResponse
	var disconnect error
	a.invalidateAccountReads()
	a.task("正在退出", func() error {
		var cancel context.CancelFunc
		api.ctx, cancel = context.WithTimeout(api.ctx, 15*time.Second)
		defer cancel()
		if admin {
			disconnect = result.load(api, "/auth/logout", object{})
			if disconnect == nil {
				result.fetchTeam(api)
			}
		} else {
			disconnect = api.call("POST", "/auth/leave", object{}, nil)
		}
		// Offline logout still clears the matching local credential.
		return nil
	}, func(error) {
		if admin && disconnect == nil {
			a.applyIdentity(result)
			a.toast("已退出管理员登录")
			return
		}
		msg := "已退出账号"
		if disconnect != nil {
			msg = "已在本机退出，服务器暂时无法确认退出状态"
			if admin {
				msg = "已在本机退出管理员，联网后可恢复成员身份"
			}
		}
		a.dropAccount(admin, msg)
	})
}

// Startup and periodic checks never block local work. Each callback returns
// to the UI thread and verifies the scope captured before network access.
func (a *nativeApp) accountBackground(work func() func()) {
	if a.win == nil {
		work()()
		return
	}
	go func() { a.update(work()) }()
}

func (a *nativeApp) restoreAccount() { a.connectAccount(false) }

func (a *nativeApp) connectAccount(explicit bool) {
	s := &a.account
	if s.connecting || a.user != nil {
		return
	}
	s.connecting = true
	s.connectionError = ""
	s.ready = false
	gen, svc, api := s.generation, a.svc, a.api
	a.accountBackground(func() func() {
		var result accountResponse
		var bootstrap object
		var cancel context.CancelFunc
		api.ctx, cancel = context.WithTimeout(api.ctx, 15*time.Second)
		defer cancel()
		saved, readErr := svc.RestoreReviewSession(api.server)
		if readErr != nil {
			result.warning = errors.New("无法读取本机登录记录，请重新登录")
		}
		var err error
		if saved != nil || explicit {
			err = api.call("GET", "/bootstrap", nil, &bootstrap)
			if err == nil && !yes(bootstrap, "account_auth") {
				err = errors.New("团队服务器不支持个人账号，请先更新服务器")
			}
			if err == nil && saved != nil {
				err = result.load(api, "/auth/me", nil)
				if err == nil {
					result.fetchTeam(api)
				}
			}
		}
		return func() {
			if s.generation != gen {
				return
			}
			s.connecting = false
			s.ready = yes(bootstrap, "account_auth")
			s.initialized = yes(bootstrap, "initialized")
			if err != nil {
				if statusOf(err) == 401 && saved != nil && s.ready {
					open := s.loginOpen
					a.expireAccount()
					s.loginOpen = open
					return
				}
				s.ready = false
				s.connectionError = err.Error()
				a.fail(err)
				return
			}
			if result.identity != nil {
				a.applyIdentity(result)
				return
			}
			if result.warning != nil {
				a.fail(result.warning)
			}
			if !explicit && saved == nil && s.loginOpen {
				a.connectAccount(true)
			}
		}
	})
}

func (a *nativeApp) accountAction(path string, body object) {
	if a.busy != "" {
		return
	}
	api, svc := a.api, a.svc
	var result accountResponse
	a.invalidateAccountReads()
	a.task("正在连接团队", func() error {
		var cancel context.CancelFunc
		api.ctx, cancel = context.WithTimeout(api.ctx, 15*time.Second)
		defer cancel()
		if err := result.load(api, path, body); err != nil {
			return err
		}
		if err := svc.SaveReviewSession(api.server, ""); err != nil {
			result.warning = errors.New("已登录，但未能保存账号登录状态")
		}
		result.fetchTeam(api)
		return nil
	}, func(err error) {
		a.account.login.password = ""
		if err != nil {
			if path == "/auth/login" && statusOf(err) == 401 {
				a.revalidateAccount()
			}
			a.fail(err)
			return
		}
		a.closeLogin()
		if path == "/auth/join" {
			a.account.invite = ""
		}
		a.applyIdentity(result)
		if a.route == "teams" && a.team != nil {
			a.goTo("entries")
		}
	})
}

func (a *nativeApp) revalidateAccount() { a.checkAccount(false) }
func (a *nativeApp) pollNotices()       { a.checkAccount(true) }

func (a *nativeApp) checkAccount(poll bool) {
	s := &a.account
	if a.user == nil || s.checking || a.busy != "" {
		return
	}
	s.checking = true
	gen, api := s.generation, a.api
	a.accountBackground(func() func() {
		var result accountResponse
		var cancel context.CancelFunc
		api.ctx, cancel = context.WithTimeout(api.ctx, 15*time.Second)
		defer cancel()
		err := result.load(api, "/auth/me", nil)
		if err == nil {
			result.fetchTeam(api)
		}
		return func() {
			if gen != s.generation {
				return
			}
			s.checking = false
			if a.busy != "" {
				return
			}
			if err != nil {
				if !poll || expiredSession(err) {
					a.accountWarning(err)
				}
				return
			}
			if expiredSession(result.warning) {
				a.fail(result.warning)
				return
			}
			if poll && result.warning != nil && !a.changedIdentity(result.identity) {
				return
			}
			a.applyIdentity(result)
		}
	})
}

func (a *nativeApp) enterAccount() {
	a.clearAccountForms()
	switch a.route {
	case "account":
		a.account.nickname = str(a.user, "name")
	case "settings":
		if a.admin() {
			a.loadAccountTab("knowledge", 1)
		}
	case "notices":
		a.refreshNotices(false)
	}
}

func (a *nativeApp) refreshNotices(mark bool) {
	if a.team == nil {
		return
	}
	a.invalidateAccountReads()
	var notices []object
	api := a.api
	a.run("正在更新通知", func() error {
		if mark {
			if err := api.call("POST", "/notices/read", object{}, nil); err != nil {
				return err
			}
		}
		return api.call("GET", "/notices", nil, &notices)
	}, func() { a.account.notices = notices })
}

func accountDate(o object) string {
	raw := str(o, "created_at")
	if d, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return d.Local().Format("2006-01-02 15:04")
	}
	return raw
}

func accountRole(u object) string {
	if str(u, "role") != "admin" {
		return "普通成员"
	}
	if yes(u, "is_super_admin") {
		return "超级管理员"
	}
	return "团队管理员"
}

func (a *nativeApp) loadAccountTab(tab string, page int) {
	if !a.admin() || a.team == nil || (tab == "teams" && !yes(a.user, "is_super_admin")) {
		return
	}
	api := a.api
	var settings object
	var people, items []object
	teamID := str(a.team, "id")
	a.run("正在读取管理设置", func() error {
		if err := api.call("GET", "/settings", nil, &settings); err != nil {
			return err
		}
		if str(settings, "team_id") != teamID {
			return errors.New("团队已变更，请刷新团队列表")
		}
		if err := api.call("GET", "/users", nil, &people); err != nil {
			return err
		}
		path := map[string]string{"members": "/team/members", "invites": "/team/invites", "teams": "/teams", "audit": fmt.Sprintf("/audit?page=%d", page)}[tab]
		if path == "" {
			return nil
		}
		return api.call("GET", path, nil, &items)
	}, func() {
		a.settings, a.people = settings, people
		s := &a.account
		search := s.search
		a.clearAccountForms()
		s.tab = tab
		s.profile = str(settings, "profile")
		s.name = str(settings, "name")
		switch tab {
		case "members":
			s.members = items
			s.search = search
		case "invites":
			s.invites = items
		case "teams":
			s.managed = items
		case "audit":
			s.logs = items
			s.auditPage = page
		}
	})
}

func (a *nativeApp) updateAccountSetting(method, path string, body object, message string, verify func(teamAPI) error) {
	if !a.admin() || a.team == nil {
		return
	}
	a.invalidateAccountReads()
	api, tab := a.api, a.account.tab
	a.run("正在提交修改", func() error {
		if verify != nil {
			if err := verify(api); err != nil {
				return err
			}
		}
		return api.call(method, path, body, nil)
	}, func() {
		a.clearAccountForms()
		a.toast(message)
		if strings.HasPrefix(path, "/teams") || path == "/settings" {
			a.refreshManagedTeam(tab)
		} else {
			a.loadAccountTab(tab, 1)
		}
	})
}

func (a *nativeApp) refreshManagedTeam(tab string) {
	var result accountResponse
	api := a.api
	a.run("正在同步团队设置", func() error {
		if err := result.load(api, "/auth/me", nil); err != nil {
			return err
		}
		result.fetchTeam(api)
		return nil
	}, func() {
		a.applyIdentity(result)
		if a.route == "settings" && a.admin() {
			a.loadAccountTab(tab, 1)
		}
	})
}
