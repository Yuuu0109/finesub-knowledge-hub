package main

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/egoist/mygo"
)

type nativeApp struct {
	svc                  *shellService
	win                  *mygo.Window
	api                  teamAPI
	cancel               context.CancelFunc
	user, team, settings object
	teams, people        []object
	csrf                 string

	route, param, query, search string
	searchFocused               bool
	busy, message               string
	messageUntil                time.Time
	problem                     bool
	dialog                      confirmation
	updates                     nativeUpdates
	resume                      resumeRoute
	local                       localState
	editor                      editorState
	review                      reviewState
	ingest                      ingestState
	account                     accountState
	releases                    releaseState
}

type confirmation struct {
	title, body string
	yes         func()
}

func newNativeApp(svc *shellService) *nativeApp {
	ctx, cancel := context.WithCancel(context.Background())
	return &nativeApp{svc: svc, api: teamAPI{client: svc.client, ctx: ctx, server: defaultServer}, cancel: cancel, route: "local"}
}

func (a *nativeApp) start() {
	a.win.OnClose(func(e *mygo.CloseEvent) {
		if !a.canLeave() {
			e.PreventDefault()
			a.win.Invalidate()
		}
	})
	stop := make(chan struct{})
	a.win.OnClosed(func() {
		close(stop)
		a.cancel()
		if jar, ok := a.api.client.Jar.(*reviewJar); ok {
			jar.mu.Lock()
			jar.clearRunnerLocked(a.api.server)
			jar.mu.Unlock()
		}
		a.leaveIngest()
		a.closeLocalOverlay()
	})
	reportUpdateProgress = func(p UpdateProgressInfo) { a.update(func() { a.updates.progress = p }) }
	a.restoreRoute()
	a.enterLocal()
	a.restoreAccount()
	a.checkUpdate(true)
	go func() {
		work := time.NewTicker(2 * time.Second)
		notices := time.NewTicker(30 * time.Second)
		defer work.Stop()
		defer notices.Stop()
		for {
			select {
			case <-stop:
				return
			case <-work.C:
				a.update(func() {
					if a.busy != "" || a.dialog.yes != nil || a.local.panel != "" || a.account.loginOpen {
						return
					}
					a.resumePage()
					if a.busy != "" {
						return
					}
					a.pollIngest()
					if a.route == "releases" && a.releases.processing() && !a.releases.publishing {
						a.refreshReleases()
					}
				})
			case <-notices.C:
				a.update(func() {
					if a.user != nil && a.busy == "" && !a.account.loginOpen {
						a.pollNotices()
					}
				})
			}
		}
	}()
}

func (a *nativeApp) admin() bool          { return str(a.user, "role") == "admin" }
func (a *nativeApp) setCSRF(token string) { a.csrf = token; a.api.csrf = token }
func (a *nativeApp) resetCloud() {
	if a.cancel != nil {
		a.cancel()
	}
	a.api.ctx, a.cancel = context.WithCancel(context.Background())
	a.user, a.team, a.settings, a.people, a.teams = nil, nil, nil, nil, nil
	a.setCSRF("")
	a.search = ""
	a.leaveIngest()
	a.review = reviewState{}
	a.releases = releaseState{}
	if a.route != "local" && a.route != "local/edit" && a.route != "config" {
		a.closeLocalOverlay()
		a.dialog = confirmation{}
	}
}
func (a *nativeApp) update(fn func()) {
	if a.win == nil {
		fn()
		return
	}
	a.win.Update(fn)
}

func (a *nativeApp) toast(s string) {
	a.message = redactTeam(s)
	a.problem = false
	a.messageUntil = time.Now().Add(5500 * time.Millisecond)
	if a.win != nil {
		a.win.Invalidate()
	}
}

func (a *nativeApp) fail(err error) {
	if err == nil || errors.Is(err, context.Canceled) {
		return
	}
	if expiredSession(err) && a.user != nil {
		if saveErr := a.flushReview(); saveErr != nil {
			err = errors.Join(err, saveErr)
		} else {
			a.expireAccount()
			return
		}
	}
	a.toast(err.Error())
	a.problem = true
	if !expiredSession(err) && a.user != nil && (statusOf(err) == 403 || statusOf(err) == 409) {
		a.revalidateAccount()
	}
}

func (a *nativeApp) confirm(title, body string, yes func()) {
	a.dialog = confirmation{title, body, yes}
}

// Mutations have a single owner. Read-only background refreshes that can
// overlap navigation carry their own request identity in their page state.
func (a *nativeApp) task(title string, worker func() error, finish func(error)) {
	if a.busy != "" {
		return
	}
	a.busy = title
	window := a.win
	finishOnUI := func(err error) {
		a.busy = ""
		if finish != nil {
			finish(err)
		} else if err != nil {
			a.fail(err)
		}
	}
	if window == nil {
		finishOnUI(worker())
		return
	}
	go func() {
		err := worker()
		window.Update(func() { finishOnUI(err) })
	}()
}

func (a *nativeApp) run(title string, worker func() error, done func()) {
	a.task(title, worker, func(err error) {
		if err != nil {
			a.fail(err)
			return
		}
		if done != nil {
			done()
		}
	})
}

func (a *nativeApp) canLeave() bool {
	if a.busy != "" {
		a.toast(a.busy + "，请稍候")
		return false
	}
	if a.ingest.merge.unsaved() {
		a.toast("汇总内容尚未保存，请先保存或取消编辑")
		return false
	}
	if err := a.flushEditor(); err != nil {
		a.fail(err)
		return false
	}
	if err := a.flushReview(); err != nil {
		a.fail(err)
		return false
	}
	return true
}

var routeTitles = map[string]string{
	"local": "我的知识库", "local/edit": "编辑知识库", "config": localConfigPanel,
	"account": "账号设置", "teams": "我的团队", "notices": "通知", "settings": "管理设置",
	"entries": "团队知识库", "mine": "我的记录", "streamer": "主播档案", "quick": "改动审核", "review": "词条详情",
	"contribute": "整理与合并", "merge": "整理与合并", "imports": "整理与合并", "releases": "共享与同步",
}

func (a *nativeApp) canOpen(route string) bool {
	switch route {
	case "local", "local/edit", "config":
		return true
	case "account", "teams":
		return a.user != nil
	case "settings", "merge", "imports":
		return a.team != nil && a.admin()
	default:
		return routeTitles[route] != "" && a.user != nil && a.team != nil
	}
}
func (a *nativeApp) goTo(route string, args ...string) {
	if !a.canLeave() {
		return
	}
	if a.account.loginOpen {
		a.closeLogin()
	}
	a.review.cancelRead()
	switch route {
	case "dashboard":
		route = "quick"
	case "ingest":
		route = "contribute"
	}
	if !a.canOpen(route) {
		route = "local"
		args = nil
	}
	switch a.route {
	case "account", "settings", "teams":
		a.clearAccountForms()
	case "contribute", "merge", "imports":
		a.leaveIngest()
	case "config":
		a.closeLocalOverlay()
	}
	a.resume = resumeRoute{}
	a.dialog = confirmation{}
	a.route, a.param, a.query = route, "", ""
	if len(args) > 0 {
		a.param = args[0]
	}
	if len(args) > 1 {
		a.query = args[1]
	}
	switch route {
	case "local", "config":
		a.enterLocal()
	case "local/edit":
		a.enterEditor()
	case "entries", "mine", "review", "streamer", "quick":
		a.enterReview()
	case "contribute", "merge", "imports":
		a.enterIngest()
	case "releases":
		a.refreshReleases()
	default:
		a.enterAccount()
	}
}
func (a *nativeApp) searchTeam() {
	a.goTo("entries", "", "q="+url.QueryEscape(strings.TrimSpace(a.search)))
}
