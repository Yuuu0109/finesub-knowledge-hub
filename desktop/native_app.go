package main

import (
	"context"
	"errors"
	"time"

	"github.com/egoist/mygo"
)

type nativeApp struct {
	svc                  *shellService
	win                  *mygo.Window
	api                  teamAPI
	cancel               context.CancelFunc
	appCtx               context.Context
	appCancel            context.CancelFunc
	user, team, settings object
	teams, people        []object
	csrf                 string

	route, param, query string
	busy, message       string
	cancelLibraryRead   context.CancelFunc
	messageUntil        time.Time
	problem             bool
	dialog              confirmation
	updates             nativeUpdates
	resume              resumeRoute
	local               localState
	editor              editorState
	review              reviewState
	reviewAutoNextOff   bool
	pendingReviewSeen   reviewVisits
	ingest              ingestState
	account             accountState
	releases            releaseState
}

type confirmation struct {
	title, body string
	yes         func()
}

func newNativeApp(svc *shellService) *nativeApp {
	appCtx, appCancel := context.WithCancel(context.Background())
	ctx, cancel := context.WithCancel(appCtx)
	return &nativeApp{svc: svc, api: teamAPI{client: svc.client, ctx: ctx, server: defaultServer}, cancel: cancel, appCtx: appCtx, appCancel: appCancel, route: "local"}
}

func (a *nativeApp) start() {
	a.win.OnClose(func(e *mygo.CloseEvent) {
		if !a.canClose() {
			e.PreventDefault()
			if a.busy == "" {
				if reason := a.unsavedFormReason(); reason != "" {
					a.confirm("放弃未保存内容并关闭？", reason, func() {
						a.clearUnsavedForms()
						if a.win != nil {
							a.win.Close()
						}
					})
				}
			}
			a.win.Invalidate()
		}
	})
	stop := make(chan struct{})
	a.win.OnClosed(func() {
		close(stop)
		a.cancel()
		if a.appCancel != nil {
			a.appCancel()
		}
		if jar, ok := a.api.client.Jar.(*reviewJar); ok {
			jar.mu.Lock()
			jar.clearRunnerLocked(a.api.server)
			jar.mu.Unlock()
		}
		a.leaveIngest()
		a.closeLocalOverlay()
		closeEditorDaemon()
	})
	reportUpdateProgress = func(p UpdateProgressInfo) { a.update(func() { a.updates.progress = p }) }
	a.restoreRoute()
	a.enterLocal()
	a.restoreAccount()
	a.checkUpdate(true)
	go func() {
		work := time.NewTicker(2 * time.Second)
		account := time.NewTicker(30 * time.Second)
		defer work.Stop()
		defer account.Stop()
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
					a.pollReleases()
				})
			case <-account.C:
				a.update(func() {
					if a.user != nil && a.busy == "" && !a.account.loginOpen {
						a.checkAccount(true)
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
	parent := a.appCtx
	if parent == nil {
		parent = context.Background()
	}
	a.api.ctx, a.cancel = context.WithCancel(parent)
	a.user, a.team, a.settings, a.people, a.teams = nil, nil, nil, nil, nil
	a.setCSRF("")
	a.leaveIngest()
	a.review = reviewState{}
	a.pendingReviewSeen = nil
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

func (a *nativeApp) unsavedFormReason() string {
	if a.ingest.merge.unsaved() || (a.route == "merge" && a.ingest.merge.file.Name != "") {
		return "汇总内容尚未保存，离开后修改将丢失。"
	}
	switch a.route {
	case "contribute":
		if a.ingest.submission.unsaved() {
			return "投稿表单有未提交的内容，离开后将丢失。"
		}
	case "imports":
		if a.ingest.batch.unsaved() {
			return "导入表单有未上传的内容，离开后将丢失。"
		}
	case "review":
		if a.review.unsavedDetail() {
			return "审核备注或裁决理由尚未提交，离开后将丢失。"
		}
	case "quick":
		if a.review.unsavedQuick() {
			return "审核说明或编辑内容尚未提交，离开后将丢失。"
		}
	case "local/edit":
		if a.editor.create != nil && a.editor.create.hasUnsaved() {
			return "新建词条或 AI 草稿尚未创建，离开后将丢失。"
		}
	}
	return ""
}

func (a *nativeApp) clearUnsavedForms() {
	if a.ingest.merge.unsaved() || a.route == "merge" {
		a.ingest.merge.editing = nil
		a.ingest.merge.titles = nil
		a.ingest.merge.draft = ""
		a.ingest.merge.clearSource()
	}
	switch a.route {
	case "contribute":
		a.discardIngestPush()
		a.ingest.submission = contributionState{}
	case "imports":
		a.ingest.batch.upload = false
		a.ingest.batch.name, a.ingest.batch.source = "", ""
		a.ingest.batch.files = ingestFiles{}
	case "review":
		a.review.note, a.review.reason = "", ""
	case "quick":
		a.review.deck.reason = ""
		a.review.triage.reason = ""
		a.review.triage.returning = ""
		if a.review.triage.editing != nil {
			a.clearReviewEdit()
			a.review.triage.editing = nil
		}
	case "local/edit":
		if a.editor.create != nil {
			if a.editor.create.ai != nil {
				a.editor.create.ai.stop()
			}
			a.editor.create = nil
		}
	}
}

func (a *nativeApp) canLeave() bool {
	if a.busy != "" {
		a.toast(a.busy + "，请稍候")
		return false
	}
	return a.prepareLeave()
}

// Only local reads may be interrupted by closing the window. Writes and
// updates must finish, and unsaved forms and drafts still take precedence.
func (a *nativeApp) canClose() bool {
	if a.cancelLibraryRead == nil {
		if !a.canLeave() {
			return false
		}
	} else {
		if !a.prepareLeave() {
			return false
		}
		a.cancelLibraryRead()
	}
	a.editor.cancelEntryRead()
	return true
}

func (a *nativeApp) prepareLeave() bool {
	if reason := a.unsavedFormReason(); reason != "" {
		a.toast(reason)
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

var knownRoutes = map[string]bool{
	"local": true, "local/edit": true, "config": true,
	"account": true, "teams": true, "settings": true,
	"entries": true, "mine": true, "streamer": true, "quick": true, "review": true,
	"contribute": true, "merge": true, "imports": true, "releases": true,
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
		return knownRoutes[route] && a.user != nil && a.team != nil
	}
}
func (a *nativeApp) goTo(route string, args ...string) {
	if a.busy != "" {
		a.toast(a.busy + "，请稍候")
		return
	}
	if reason := a.unsavedFormReason(); reason != "" {
		nextArgs := append([]string(nil), args...)
		a.confirm("放弃未保存的内容？", reason, func() {
			a.clearUnsavedForms()
			a.goTo(route, nextArgs...)
		})
		return
	}
	if !a.canLeave() {
		return
	}
	if a.account.loginOpen {
		a.closeLogin()
	}
	a.review.cancelRead()
	a.editor.cancelEntryRead()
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
