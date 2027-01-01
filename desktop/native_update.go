package main

import (
	"fmt"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type nativeUpdates struct {
	info                       *UpdateInfo
	open, checking, installing bool
	message                    string
	progress                   UpdateProgressInfo
}
type resumeRoute struct {
	Route, Param, Query, User, Team string
	Slot, LibraryKey                string
	Saved                           time.Time
}

const updateRouteKey = "update-route"

func (a *nativeApp) restoreRoute() {
	r, err := takeUpdateRoute()
	if err != nil {
		a.fail(err)
		return
	}
	if r.Route == "" {
		return
	}
	if time.Since(r.Saved) > 24*time.Hour || routeTitles[r.Route] == "" {
		return
	}
	a.resume = r
}
func (a *nativeApp) resumePage() {
	r := a.resume
	if r.Route == "" || a.route != "local" || !a.canOpen(r.Route) {
		return
	}
	if r.Route != "local/edit" && (r.User != str(a.user, "id") || r.Team != str(a.team, "id")) {
		return
	}
	a.resume = resumeRoute{}
	if r.Route == "local/edit" && r.LibraryKey != "" {
		a.route = r.Route
		a.openEditorLibrary(r.Slot, false, r.LibraryKey)
		return
	}
	if r.Route != "local" {
		a.goTo(r.Route, r.Param, r.Query)
	}
}
func (a *nativeApp) checkUpdate(startup bool) {
	u := &a.updates
	if u.checking || u.installing || u.info != nil && u.info.Prepared {
		return
	}
	if !mygo.Updater.Enabled() {
		u.message = errUpdatesDisabled.Error()
		return
	}
	u.checking = true
	u.message = ""
	check := a.svc.CheckUpdate
	if startup {
		check = a.svc.CheckUpdateStartup
	}
	go func() {
		info, err := check()
		a.update(func() {
			u.checking = false
			u.info = info
			switch {
			case err != nil:
				u.message = err.Error()
			case info == nil:
				u.message = "已是最新版本"
			}
		})
	}()
}

func (a *nativeApp) sidebarUpdate(c *ui.Context) {
	u := &a.updates
	if u.info == nil {
		return
	}
	icon, label, hint := "download", "发现新版本", "下载并安装 "+u.info.Version
	switch {
	case u.installing:
		label, hint = "正在安装", "正在安装 "+u.info.Version
	case u.info.Prepared:
		icon, label, hint = "rotate-cw", "重启生效", "重启以应用 "+u.info.Version
	}
	primaryButton(c, "").Label(label).Tooltip(hint).Size(34, 34).Radius(17).Padding(0).Center().Shrink(0).
		Disabled(a.busy != "" || u.checking || u.installing).
		Children(func() { symbol(c, icon, 18) }).
		OnClick(func() {
			if u.info != nil && u.info.Prepared {
				a.restartUpdated()
			} else {
				a.installUpdate(true)
			}
		})
}

func (a *nativeApp) installUpdate(showDialog bool) {
	u := &a.updates
	if u.info == nil || u.info.Prepared || u.checking || u.installing || !a.canLeave() {
		return
	}
	if showDialog {
		u.open = true
	}
	version := u.info.Version
	u.installing = true
	u.progress = UpdateProgressInfo{}
	u.message = ""
	a.task("正在下载并安装更新", func() error { return a.svc.DownloadUpdate(version) }, func(err error) {
		u.installing = false
		if err != nil {
			u.info = nil
			u.message = err.Error()
			return
		}
		u.info.Prepared = true
	})
}
func (a *nativeApp) restartUpdated() {
	if !a.canLeave() {
		return
	}
	r := a.routeForRestart()
	if err := a.writeState(updateRouteKey, r); err != nil {
		a.fail(err)
		return
	}
	if err := a.svc.ApplyUpdate(); err != nil {
		a.fail(err)
	}
}
func (a *nativeApp) routeForRestart() resumeRoute {
	r := resumeRoute{Route: a.route, Param: a.param, Query: a.query, User: str(a.user, "id"), Team: str(a.team, "id"), Saved: time.Now()}
	if a.route == "local/edit" {
		r.Slot, r.LibraryKey = a.editor.slot, a.editor.library.LibraryKey
	}
	return r
}

// About shares update state with the sidebar notification and shows
// check results inline.
func (a *nativeApp) viewAbout(c *ui.Context) {
	const projectURL = "https://github.com/Yuuu0109/finesub-knowledge-hub"
	ui.Column(c).FillWidth().Grow(1).Center().Gap(12).Children(func() {
		if logoErr == nil {
			ui.Image(c, logo).Size(64, 64).Shrink(0)
		}
		heading(c, appName)
		muted(c, "当前版本  "+version)
		a.updateStatus(c)
		u := &a.updates
		if !u.checking && !u.installing {
			ui.Row(c).Shrink(0).Gap(8).Children(func() {
				// A startup result can be cached. Keep a manual refresh available.
				if u.info != nil && !u.info.Prepared && action(c, "重新检查") {
					a.checkUpdate(false)
				}
				a.updateAction(c, "检查更新")
			})
		}
	})
	localPanelBar(c, func() {
		ui.Spacer(c)
		a.fontLicenseButton(c)
		a.aboutIconButton(c, "github", "GitHub 项目主页", "在 GitHub 打开项目主页").Role(ui.RoleLink).
			OnClick(func() { c.OpenURL(projectURL) })
	})
}

func (a *nativeApp) aboutIconButton(c *ui.Context, icon, label, hint string) ui.Element {
	return flatButton(c, label).Tooltip(hint).Size(34, 34).Center().Cursor(ui.CursorPointer).
		Disabled(a.busy != "").Children(func() { symbol(c, icon, 22) })
}

func (a *nativeApp) viewUpdate(c *ui.Context) {
	u := &a.updates
	if !u.open {
		return
	}
	var close func()
	if !u.installing {
		close = func() { u.open = false }
	}
	nativeDialog(c, "桌面更新", 500, close, func() {
		muted(c, "当前版本  "+version)
		a.updateStatus(c)
		if u.installing {
			return
		}
		bar(c, func() {
			ui.Spacer(c)
			if action(c, "关闭") {
				u.open = false
			}
			a.updateAction(c, "重新检查")
		})
	})
}

func (a *nativeApp) updateStatus(c *ui.Context) {
	u := &a.updates
	switch {
	case u.checking:
		ui.Text(c, "正在检查更新…")
	case u.installing:
		ui.Text(c, "正在下载并安装 "+u.info.Version)
		text := fmt.Sprintf("已下载 %.1f MB", float64(u.progress.Downloaded)/(1<<20))
		if u.progress.Total > 0 {
			text += fmt.Sprintf(" / %.1f MB", float64(u.progress.Total)/(1<<20))
		}
		ui.Text(c, text)
	case u.info != nil && u.info.Prepared:
		ui.Text(c, "已安装 "+u.info.Version+"，重启生效。关闭此窗口不会撤销安装。")
	case u.info != nil:
		heading(c, "新版本  "+u.info.Version)
		if u.info.Notes != "" {
			localPanelBody(c).FillWidth().MaxHeight(260).Children(func() { paragraph(c, u.info.Notes) })
		}
		muted(c, "下载完成后将校验签名并替换当前程序。")
	case u.message != "":
		ui.Scroll(c).MaxHeight(160).Shrink(1).Children(func() {
			ui.Text(c, u.message).Selectable()
		})
	}
}

func (a *nativeApp) updateAction(c *ui.Context, checkLabel string) {
	u := &a.updates
	switch {
	case u.checking || u.installing:
		return
	case u.info == nil:
		if primary(c, checkLabel) {
			a.checkUpdate(false)
		}
	case u.info.Prepared:
		if primary(c, "立即重启") {
			a.restartUpdated()
		}
	default:
		if primary(c, "下载并安装") {
			a.installUpdate(false)
		}
	}
}
