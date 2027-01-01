package main

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestNativeSidebarUpdate(t *testing.T) {
	resetUpdateState(t)
	oldDir := updateCacheDir
	updateCacheDir = t.TempDir()
	t.Cleanup(func() { updateCacheDir = oldDir })
	const next = "0.6.0"
	installs := 0
	pending = &pendingUpdate{version: next, install: func(context.Context, func(int64, int64)) error {
		installs++
		return nil
	}}
	a := nativeFixture(t)
	a.local.loaded = true
	tt := ui.NewTester(a.view, 900, 640)
	if _, ok := tt.Find("发现新版本"); ok {
		t.Fatal("unexpected update without a new version")
	}
	a.updates.info = &UpdateInfo{Version: next}
	checkIcon := func() {
		t.Helper()
		profile := reviewVisible(t, tt, "用户菜单")
		icon := reviewVisible(t, tt, "发现新版本")
		nav := reviewVisible(t, tt, "编辑知识库")
		if icon.X < profile.X+profile.W || icon.X+icon.W > nav.X+nav.W+1 ||
			icon.Y < profile.Y || icon.Y+icon.H > profile.Y+profile.H {
			t.Fatal("update action must be next to the profile button", profile, icon)
		}
		if _, found := tt.Find("设置"); found {
			t.Fatal("update should be available with the menu closed")
		}
	}
	for _, size := range [][2]int{{900, 640}, {1280, 860}} {
		tt.SetSize(size[0], size[1])
		tt.Frame()
		checkIcon()
		saveNativeImage(t, tt, fmt.Sprintf("sidebar-update-%d", size[0]))
	}
	a.user = object{"name": "测试用户", "role": "member"}
	a.team = object{"name": "翻译与校对组", "can_manage": true}
	tt.SetSize(900, 640)
	checkIcon()
	localClick(t, tt, "用户菜单")
	if installs != 0 || !tt.HasText("退出账号") {
		t.Fatal("opening the user menu should not install the update")
	}
	saveNativeImage(t, tt, "user-menu-with-update")
	tt.Key(0, ui.KeyEscape)
	checkIcon()
	// A click must follow the same draft guard as an update from About.
	a.ingest.merge.editing = object{"deterministic_draft": "原文"}
	a.ingest.merge.draft = "未保存修改"
	localClick(t, tt, "发现新版本")
	if installs != 0 || a.updates.open || !tt.HasText("汇总内容尚未保存") {
		t.Fatal("update bypassed unsaved changes")
	}
	a.ingest.merge.draft = "原文"
	a.message = ""
	localClick(t, tt, "用户菜单")
	localClick(t, tt, "发现新版本")
	if installs != 1 || !a.updates.open || !a.updates.info.Prepared || !tt.HasText("立即重启") || tt.HasText("退出账号") {
		t.Fatal("one click must install and offer a restart", installs, a.updates)
	}
	tt.Key(0, ui.KeyEscape)
	if !tt.HasText("重启生效") || a.updates.open || installs != 1 {
		t.Fatal("closing the dialog must leave the restart action available")
	}
	// Disarm the real relaunch path even if the draft guard regresses.
	resetUpdateState(t)
	a.ingest.merge.draft = "重启前的新修改"
	localClick(t, tt, "重启生效")
	if installs != 1 || !tt.HasText("汇总内容尚未保存") || !a.updates.info.Prepared {
		t.Fatal("restart must preserve unsaved work without reinstalling")
	}
}

func TestNativeSidebarUpdateFailure(t *testing.T) {
	resetUpdateState(t)
	attempts := 0
	pending = &pendingUpdate{version: "0.6.0", install: func(context.Context, func(int64, int64)) error {
		attempts++
		return errors.New("invalid size")
	}}
	a := nativeFixture(t)
	a.local.loaded = true
	a.user = object{"name": "测试用户", "role": "member"}
	a.team = object{"name": "翻译与校对组", "can_manage": true}
	a.updates.info = &UpdateInfo{Version: pending.version}
	tt := ui.NewTester(a.view, 900, 640)
	saveNativeImage(t, tt, "sidebar-member-update")
	icon := reviewVisible(t, tt, "发现新版本")
	a.updates.checking = true
	tt.Frame()
	tt.ClickAt(icon.X+icon.W/2, icon.Y+icon.H/2)
	if attempts != 0 || a.updates.open {
		t.Fatal("installation started during a check")
	}
	a.updates.checking = false
	a.busy = "正在下载并安装更新"
	a.updates.installing = true
	a.updates.progress = UpdateProgressInfo{Downloaded: 1 << 20, Total: 2 << 20}
	a.updates.open = true
	tt.Frame()
	saveNativeImage(t, tt, "sidebar-update-progress")
	tt.ClickAt(icon.X+icon.W/2, icon.Y+icon.H/2)
	tt.Key(0, ui.KeyEscape)
	if attempts != 0 || !a.updates.open || !tt.HasText("已下载 1.0 MB / 2.0 MB") || tt.HasText(a.busy+"…") {
		t.Fatal("installation progress missing or dismissible")
	}
	a.busy = ""
	a.updates.installing, a.updates.open = false, false
	tt.Frame()
	localClick(t, tt, "发现新版本")
	if attempts != 1 || a.updates.info != nil || !a.updates.open || !tt.HasText("重新检查") || !tt.HasText("未安装") {
		t.Fatal("install failure should be visible and retryable", a.updates, tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	if tt.HasText("发现新版本") || tt.HasText("重启生效") {
		t.Fatal("failed install left a stale action")
	}
}
