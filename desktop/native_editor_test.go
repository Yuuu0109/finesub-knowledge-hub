package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestNativeEditorMarkdownSections(t *testing.T) {
	s := "# 称呼\n<!-- 注释\n## 隐藏 -->\n## 读音\n- 内容 <!-- 备注 -->"
	if got := editorPreview(s); got != "# 称呼\n\n\n## 读音\n- 内容 " {
		t.Fatal(got)
	}
	if got := editorPreview("<!-- 未写完"); got != "<!-- 未写完" {
		t.Fatal(got)
	}
	if got := editorSections(s); !slices.Equal(got, []editorSection{{"称呼", 0}, {"读音", 3}}) {
		t.Fatal(got)
	}
	s = "# 第一章\r\n𠮷\r\n\r\n~~~md\r\n## 代码内\r\n~~~\r\n\r\n   ### 第二节 ###\r\n\r\n> ## 引用内\r\n\r\n    # 代码缩进\r\n\r\n第三节\r\n-----\r\n\r\n###### 尾声\r\n#\r\n##没有空格"
	if got := editorSections(s); !slices.Equal(got, []editorSection{{"第一章", 0}, {"第二节", 7}, {"第三节", 13}, {"尾声", 16}}) {
		t.Fatal(got)
	}
}

func editorAppFixture(t *testing.T, content string) *nativeApp {
	t.Helper()
	if runtime.GOOS != "windows" {
		t.Skip("Windows DPAPI")
	}
	previous := localConfigDir
	localConfigDir = t.TempDir()
	t.Cleanup(func() { localConfigDir = previous })
	entry := LocalEntry{ID: "one", Name: "示例", Category: "common", Content: content, Version: "v1"}
	a := &nativeApp{svc: &shellService{}, route: "local/edit"}
	a.editor = editorState{
		library: LocalEntryList{LibraryKey: "B", Label: "副本 B", Entries: []LocalEntry{entry, {ID: "two", Name: "另一条", Intro: "日文 Test", Category: "style"}}},
		pending: make(map[string]bool),
	}
	a.showEditorDocument(newEditorDocument(entry, nil, editorPosition{}))
	return a
}

func editorTester(a *nativeApp, width int) *ui.Tester {
	return ui.NewTester(a.view, width, 640)
}

func TestNativeEditorResponsiveLayout(t *testing.T) {
	for _, size := range []struct{ w, h int }{{900, 640}, {1280, 860}} {
		t.Run(fmt.Sprintf("%dx%d", size.w, size.h), func(t *testing.T) {
			const title = "第十六场线上活动与线下见面会嘉宾姓名、特别称呼及固定用语对照表"
			const draft = "# " + title + "\n\n## 称呼\n\n- 活动嘉宾沿用官方译名。\n- 敬称统一采用中文称呼。\n\n## 常用语\n\n原名 | 中文定名 | 别名 | 描述\nお疲れさま | 辛苦了 | | 节目结束时"
			a := editorAppFixture(t, strings.Replace(draft, "官方译名", "旧版译名", 1))
			a.user = object{"name": "成员", "role": "member"}
			a.team = object{"name": "测试团队", "can_manage": true}
			e := &a.editor
			e.library.Label = "字幕组活动与访谈资料库 · 春季专场内部校对副本"
			e.slot = "copy"
			e.slots = []NonokaSlotItem{{Label: e.library.Label, Name: e.slot}}
			e.width = 460
			entry := e.document.entry
			entry.Name = title
			a.showEditorDocument(newEditorDocument(entry, &editorDraft{Version: entry.Version, Content: draft}, editorPosition{}))
			tt := ui.NewTester(a.view, size.w, size.h)
			tt.SetLocale("zh-Hans")
			prefix := fmt.Sprintf("editor-%d", size.w)
			saveNativeImage(t, tt, prefix)
			bounds := func(label string) ui.Rect {
				t.Helper()
				r, ok := tt.Find(label)
				if !ok || r.X < 0 || r.Y < 0 || r.W <= 0 || r.H <= 0 || r.X+r.W > float32(size.w) || r.Y+r.H > float32(size.h) {
					t.Fatalf("%s missing or outside window: %+v", label, r)
				}
				return r
			}
			inRow := func(pane ui.Rect, labels ...string) {
				t.Helper()
				x, y, bottom := pane.X, pane.Y, pane.Y+pane.H
				for _, label := range labels {
					r := bounds(label)
					y, bottom = max(y, r.Y), min(bottom, r.Y+r.H)
					if r.X < x-0.5 || r.X+r.W > pane.X+pane.W+0.5 || bottom <= y {
						t.Fatalf("%s overlaps or wraps in %q: %+v in %+v", label, labels, r, pane)
					}
					x = r.X + r.W
				}
			}
			left, doc := bounds("词条面板"), bounds("正文面板")
			workspace := doc.X + doc.W - left.X
			if left.W > workspace*0.38 || doc.X-left.X-left.W < 15 || doc.W < 412 || bounds("词条正文").H < 300 || e.width != 460 {
				t.Fatalf("left %+v, document %+v, saved width %g", left, doc, e.width)
			}
			inRow(left, "切换编辑的知识库", "新建词条")
			if picker := bounds("切换编辑的知识库"); picker.W < 120 || picker.Y+picker.H > bounds("搜索词条").Y {
				t.Fatalf("长库名挤占列表操作区 %+v", picker)
			}
			inRow(left, "全部", "主播", "通用", "翻译风格")
			inRow(bounds("知识条目"), "有草稿")
			inRow(doc, "词条标题 "+title, "已恢复草稿", "保存")
			inRow(doc, "正文视图", "跳转章节", "查找", "更多操作")
			if err := tt.Click("查找"); err != nil {
				t.Fatal(err)
			}
			tt.Type("称呼")
			saveNativeImage(t, tt, prefix+"-find")
			inRow(bounds("词条正文"), "查找正文", "1 / 3", "上一处", "下一处", "关闭查找")
			tt.Key(0, ui.KeyEscape)
			tt.Move(0, 0)
			e.document.baseVersion = "v0"
			e.document.tab = 2
			tt.Frame()
			saveNativeImage(t, tt, prefix+"-conflict")
			inRow(doc, "其他程序已修改此词条", "已核对，继续编辑", "重新加载")
			e.width = 232
			tt.Frame()
			inRow(bounds("词条面板"), "全部", "主播", "通用", "翻译风格")

			e.width = 0
			e.library.Label = "活动资料库"
			e.slots[0].Label = e.library.Label
			entry.Name = "嘉宾称呼与常用语"
			entry.Content = strings.Replace(draft, title, entry.Name, 1)
			e.library.Entries = []LocalEntry{entry, {ID: "two", Name: "活动日程"}, {ID: "three", Name: "标点规范"}}
			a.showEditorDocument(newEditorDocument(entry, nil, editorPosition{}))
			tt.Frame()
			saveNativeImage(t, tt, prefix+"-default")
			inRow(bounds("正文面板"), "词条标题 "+entry.Name, "已保存", "保存")
			if e.width != 276 || bounds("词条面板").W > 276 {
				t.Fatal("unexpected initial split", e.width, bounds("词条面板"))
			}
		})
	}
}

func TestNativeEditorLoginBlocksShortcuts(t *testing.T) {
	a := editorAppFixture(t, "原文")
	d := newEditorDocument(a.editor.document.entry, &editorDraft{Version: "v0", Content: "草稿"}, editorPosition{})
	d.conflict = false // the user has already dismissed the conflict dialog
	a.showEditorDocument(d)
	a.account.ready = true
	tt := editorTester(a, 900)
	localClick(t, tt, "用户菜单")
	if err := tt.Click("登录"); err != nil || !a.account.loginOpen {
		t.Fatal("login dialog", err)
	}
	tt.Key(ui.Cmd, ui.KeyK)
	tt.Key(ui.Cmd, ui.KeyF)
	tt.Key(ui.Cmd, ui.KeyS)
	if !a.account.loginOpen || tt.Focused("搜索词条") || tt.HasText("查找正文") || d.conflict {
		t.Fatalf("editor handled a shortcut behind the login dialog: %q", tt.Texts())
	}
}

func TestNativeEditorMinimumWindowAndComposition(t *testing.T) {
	a := editorAppFixture(t, "中文")
	a.user = object{"name": "成员", "role": "member"}
	a.team = object{"name": "测试团队", "can_manage": true}
	tt := editorTester(a, 900)
	for _, scale := range []float32{1, 1.25, 1.5} {
		tt.SetScale(scale)
		for _, name := range []string{"切换编辑的知识库", "新建词条", "翻译风格", "词条正文", "查找", "更多操作", "保存"} {
			rect, ok := tt.Find(name)
			if !ok || rect.X < 0 || rect.Y < 0 || rect.W <= 0 || rect.H <= 0 || rect.X+rect.W > 900 || rect.Y+rect.H > 640 {
				t.Fatalf("%s outside %g scale at %+v", name, scale, rect)
			}
		}
	}
	if err := tt.Click("词条正文"); err != nil {
		t.Fatal(err)
	}
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Compose("に", 1)
	tt.Compose("にほ", 2)
	tt.Type("日本語")
	if got := a.editor.document.content; got != "日本語" {
		t.Fatalf("composition: %q", got)
	}
	tt.Key(ui.Cmd, ui.KeyZ)
	if got := a.editor.document.content; got != "中文" {
		t.Fatalf("undo: %q", got)
	}
	tt.Key(ui.Cmd|ui.Shift, ui.KeyZ)
	if got := a.editor.document.content; got != "日本語" {
		t.Fatalf("redo: %q", got)
	}
}

func TestNativeEditorInputPreviewDiffAndFind(t *testing.T) {
	a := editorAppFixture(t, "# 示例\n原文")
	d := a.editor.document
	tt := editorTester(a, 900)
	click := func(s string) {
		t.Helper()
		if err := tt.Click(s); err != nil {
			t.Fatalf("%v %q", err, tt.Texts())
		}
	}
	click("词条正文")
	tt.Key(ui.Cmd, ui.KeyA)
	body := "# 示例\n𠮷İ字 A+[b].*\\ 日本語 a+[B].*\\\n<!-- 仅供编辑 -->\n## 读音"
	tt.Type(body)
	if d.content != body || !d.dirty() {
		t.Fatalf("typing: %q %q", d.content, tt.Texts())
	}
	tt.Advance(200 * time.Millisecond)
	if d.stored != nil {
		t.Fatal("draft persisted before debounce interval")
	}
	tt.Advance(150 * time.Millisecond)
	if d.stored == nil || d.stored.Content != body || d.message != "" {
		t.Fatalf("missing draft: %+v %s", d.stored, d.message)
	}
	tt.Key(ui.Cmd, ui.KeyF)
	tt.Type("a+[b].*\\")
	if total, _ := d.body.FindMatches(); total != 2 {
		t.Fatalf("literal search, got %d %q", total, tt.Texts())
	}
	before := d.body.Selection()
	tt.Key(0, ui.KeyF3)
	if d.body.Selection() == before {
		t.Fatal("F3 failed to advance")
	}
	tt.Key(ui.Shift, ui.KeyF3)
	if d.body.Selection() != before {
		t.Fatal("Shift F3 failed to return")
	}
	tt.Key(0, ui.KeyEscape)
	click("预览")
	if d.tab != 1 || strings.Contains(d.preview, "仅供编辑") {
		t.Fatalf("preview %d %q", d.tab, d.preview)
	}
	click("对比")
	if d.tab != 2 || d.diff == nil || len(d.diff.Hunks()) == 0 || d.diff.New != d.body.Buffer || d.diff.Editable {
		t.Fatal("comparison did not follow the edited document")
	}
	click("章节")
	if err := tt.ChooseMenuItem("读音"); err != nil {
		t.Fatal(err)
	}
	if d.tab != 0 || d.body.CursorPos().Line != 3 {
		t.Fatal(d.tab, d.body.CursorPos())
	}
	click("翻译风格")
	if len(a.editor.visible) != 1 || a.editor.visible[0] != 1 {
		t.Fatalf("category filter %v", a.editor.visible)
	}
	click("全部")
	click("搜索词条")
	tt.Type("test")
	if len(a.editor.visible) != 1 || a.editor.visible[0] != 1 {
		t.Fatalf("intro search %q %v", a.editor.query, a.editor.visible)
	}
}

func TestNativeEditorProtectsConcurrentDraftAndStaleEntry(t *testing.T) {
	a := editorAppFixture(t, "原文")
	d := a.editor.document
	d.body.Buffer.Set("本机草稿")
	if err := a.flushEditor(); err != nil {
		t.Fatal(err)
	}
	key := a.editor.key("draft")
	var saved *editorDraft
	if err := a.readState(key, &saved); err != nil || saved == nil || saved.Content != "本机草稿" {
		t.Fatal(saved, err)
	}
	entry := d.entry
	entry.Content, entry.Version = "外部改动", "v2"
	d = newEditorDocument(entry, saved, editorPosition{})
	a.showEditorDocument(d)
	if !d.restored || !d.stale() || !d.conflict {
		t.Fatal("failed to detect an on-disk change")
	}
	tt := editorTester(a, 900)
	if err := tt.Click("查看差异"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	if d.diff == nil || d.diff.Old.String() != entry.Content || d.diff.New.String() != saved.Content {
		t.Fatalf("comparison missing, tab %d, conflict %t, visible %q", d.tab, d.conflict, tt.Texts())
	}
	if err := tt.Click("已核对，继续编辑"); err != nil {
		t.Fatal(err)
	}
	if d.stale() || d.baseVersion != "v2" || d.stored.Version != "v2" {
		t.Fatal("missing new baseline")
	}
	other := editorDraft{Version: "v2", Content: "另一窗口"}
	if err := a.writeState(key, other); err != nil {
		t.Fatal(err)
	}
	d.body.Buffer.Set("新输入")
	if err := a.flushEditor(); err == nil || d.message == "" {
		t.Fatal("close must be blocked")
	}
	var got editorDraft
	if err := a.readState(key, &got); err != nil || got != other || d.content != "新输入" {
		t.Fatal("overwrote a draft", err)
	}
}

func TestNativeEditorVirtualListAndReadOnly(t *testing.T) {
	a := editorAppFixture(t, strings.Repeat("中文 日本語 𠮷\n", 4000))
	e := &a.editor
	for i := 0; i < 10000; i++ {
		e.library.Entries = append(e.library.Entries, LocalEntry{ID: fmt.Sprint(i), Name: fmt.Sprintf("词条 %d", i)})
	}
	e.library.ReadOnlyReason = "只读示例"
	e.filterEditorEntries()
	tt := editorTester(a, 900)
	if len(tt.Texts()) > 120 || !tt.HasText("只读示例") {
		t.Fatalf("list was not virtualized: %d", len(tt.Texts()))
	}
	if err := tt.Click("词条正文"); err != nil {
		t.Fatal(err)
	}
	tt.Type("不可写入")
	if e.document.dirty() {
		t.Fatal("read-only document accepted input")
	}
	e.document.body.SetScrollY(2140)
	tt.Frame()
	tt.Advance(400 * time.Millisecond)
	var pos editorPosition
	if err := a.readState(e.key("position"), &pos); err != nil || pos.ScrollTop < 1000 {
		t.Fatal(pos, err)
	}
	a.showEditorDocument(newEditorDocument(e.document.entry, nil, pos))
	tt.Frame()
	tt.Frame()
	if y := e.document.body.ScrollY(); y < 1000 {
		t.Fatal("lost scroll position", y)
	}
}

func TestNativeEditorSelectCopySaveAndRestore(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows DPAPI")
	}
	lib, work, st := savedEditorFixture(t)
	before, err := inventoryKnowledge(work)
	if err != nil {
		t.Fatal(err)
	}
	old := runLocalEditorAdapter
	t.Cleanup(func() { runLocalEditorAdapter = old })
	entry := LocalEntry{ID: "one", Name: "示例", Category: "common", Content: "# 示例\n原文"}
	entry.Version = sha256Hex([]byte(entry.Content))
	failRead := false
	runLocalEditorAdapter = func(_, tmp, _ string, input any) error {
		req := input.(map[string]any)
		reply := localEditorReply{LibraryID: "db"}
		switch req["operation"] {
		case "editor_list":
			reply.Entries = []LocalEntry{entry}
		case "editor_read":
			if failRead {
				return fmt.Errorf("模拟读取失败")
			}
			reply.LocalEntry = entry
		case "editor_save":
			if req["version"] != entry.Version {
				return fmt.Errorf("未校验版本")
			}
			entry.Content = strings.TrimSpace(req["content"].(string))
			entry.Version = sha256Hex([]byte(entry.Content))
			reply.State, reply.Entry = "saved", entry
			writeLocalFixture(t, tmp, "knowledge/knowledge.sqlite", []byte(sqliteHeaderMagic+"edited"))
			writeLocalFixture(t, tmp, "knowledge/rendered/common/示例.md", []byte(entry.Content))
		default:
			return fmt.Errorf("unexpected operation: %v", req["operation"])
		}
		data, err := json.Marshal(reply)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(tmp, "editor.json"), data, 0600)
	}
	a := &nativeApp{svc: &shellService{}, route: "local/edit"}
	a.enterEditor()
	e := &a.editor
	if e.slot != st.Active || e.document == nil {
		t.Fatal(e.slot, e.message)
	}
	tt := editorTester(a, 1050)
	if err := tt.Click("切换编辑的知识库"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("测试库"); err != nil {
		t.Fatal(err)
	}
	if e.slot != lib.slotName || e.library.LibraryKey != lib.key("db") {
		t.Fatalf("wrong copy %q %s", e.slot, e.message)
	}
	changed := "# 示例\n独立编辑 日本語"
	e.document.body.Buffer.Set(changed + "  ")
	failRead = true
	a.loadEditorLibrary(st.Active, false)
	if e.slot != lib.slotName || e.document.content != changed+"  " || e.message == "" {
		t.Fatal("failed selection changed the editor")
	}
	failRead = false
	a.loadEditorLibrary(st.Active, false)
	if e.document.dirty() {
		t.Fatal("draft crossed libraries")
	}
	a.loadEditorLibrary(lib.slotName, false)
	if !e.document.restored || e.document.content != changed+"  " {
		t.Fatal("draft did not follow the selected copy")
	}
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyS)
	if e.message != "" || e.document.dirty() || e.document.content != changed || e.document.stored != nil {
		t.Fatal("normalized result not adopted", e.message, e.document.content)
	}
	if actual, err := inventoryKnowledge(work); err != nil || actual != before {
		t.Fatal("active library modified", err)
	}
	after, err := readNonokaState(lib.slots)
	if err != nil || after.Active != st.Active || after.Previous != st.Previous || after.Slots[lib.slotName].Inventory == lib.inventory {
		t.Fatal("wrong slot state", err)
	}
	if got, err := os.ReadFile(filepath.Join(lib.dir, "rendered", "common", "示例.md")); err != nil || string(got) != changed {
		t.Fatal("copy not updated", err)
	}
	tests, err := a.stateKeys(editorScope(lib.key("db")) + ":draft:")
	if err != nil || len(tests) != 0 {
		t.Fatal("saved draft not cleared", tests, err)
	}
}

// Opt-in integration against the installed engine, with generated libraries
// and all user data, preferences, drafts and locks confined to t.TempDir.
func TestNativeEditorEngineRoundTrip(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows DPAPI")
	}
	app, work := nativeEditorFixture(t)
	for _, slug := range []string{"b", "a"} {
		plan := localKnowledgePlan{docs: []sourceDocument{{
			Path: "common/同名词条.md", Kind: "游戏",
			Body: "# 同名词条\n\n来自" + slug + "。\n\n## 档案\n- [本名] 同名词条\n\n## 背景\n- 初始内容\n",
		}}}
		raw, err := plan.release(nil)
		if err != nil {
			t.Fatal(err)
		}
		bundle, err := buildLocalNonokaBundle(app, raw, NonokaPackageInput{
			TeamSlug: slug, TeamName: "测试团队" + slug, Subjects: 1, SHA256: sha256Hex(raw),
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := applyNonokaBundleBytes(work, nonokaSlotsDirOv, bundle, "", ""); err != nil {
			t.Fatal(err)
		}
	}
	before, err := readNonokaState(nonokaSlotsDirOv)
	if err != nil {
		t.Fatal(err)
	}
	current := editorInventory(t, work)
	openCopy := func() (*nativeApp, *ui.Tester) {
		t.Helper()
		a := newNativeApp(&shellService{})
		t.Cleanup(a.cancel)
		tt := ui.NewTester(a.view, 900, 640)
		if err := tt.Click("编辑知识库"); err != nil {
			t.Fatal(err, tt.Texts())
		}
		if a.editor.slot != "team-a" || a.editor.document == nil {
			t.Fatal("active", a.editor.message, tt.Texts())
		}
		if err := tt.Click("切换编辑的知识库"); err != nil {
			t.Fatal(err)
		}
		if err := tt.ChooseMenuItem(before.Slots["team-b"].Label); err != nil {
			t.Fatal(err)
		}
		if a.editor.slot != "team-b" || a.editor.document == nil {
			t.Fatal("copy", a.editor.message, tt.Texts())
		}
		return a, tt
	}
	a, tt := openCopy()
	next := strings.Replace(a.editor.document.content, "初始内容", "日本語和中文修改", 1)
	if err := tt.Click("词条正文"); err != nil {
		t.Fatal(err)
	}
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type(next)
	if !a.editor.document.dirty() || !a.canLeave() {
		t.Fatal("flush", a.editor.document.message)
	}
	if err := a.writeState(updateRouteKey, a.routeForRestart()); err != nil {
		t.Fatal(err)
	}
	reopened := newNativeApp(&shellService{})
	t.Cleanup(reopened.cancel)
	reopened.restoreRoute()
	reopened.resumePage()
	if reopened.route != "local/edit" || reopened.editor.slot != "team-b" || reopened.editor.document == nil {
		t.Fatalf("failed to restore editor after update: %q %q %s", reopened.route, reopened.editor.slot, reopened.editor.message)
	}
	tt = ui.NewTester(reopened.view, 900, 640)
	d := reopened.editor.document
	if !d.restored || d.stale() || d.content != next {
		t.Fatal("draft did not survive reopening")
	}
	tt.Key(ui.Cmd, ui.KeyS)
	if e := &reopened.editor; e.document.dirty() || e.message != "" || e.document.message != "" {
		t.Fatal("save failed", e.message, e.document.message)
	}
	verified, err := reopened.svc.ReadLocalEntry("team-b", reopened.editor.library.LibraryKey, d.entry.ID)
	if err != nil || !strings.Contains(verified.Content, "日本語和中文修改") {
		t.Fatal("read back", err)
	}
	after, err := readNonokaState(nonokaSlotsDirOv)
	if err != nil || after.Active != before.Active || after.Previous != before.Previous || editorInventory(t, work) != current {
		t.Fatal("changed active state", err)
	}
	for _, s := range []string{"team-a", "team-b"} {
		r := before.Slots[s]
		if editorInventory(t, r.BasePath) != r.Inventory {
			t.Fatal("changed original archive", s)
		}
	}
}

func TestNativeEditorSwitchEntryShowsDetailLoadingWithoutFullScreenModal(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows DPAPI")
	}
	a := editorAppFixture(t, "# 示例\n原文")
	a.editor.loadingID = "two"
	tt := editorTester(a, 1000)
	if a.busy != "" {
		t.Fatal("entry loading should not set full-window busy state")
	}
	if !tt.HasText("正在读取词条…") {
		t.Fatalf("detail pane should display inline loading state: %q", tt.Texts())
	}
	if _, blocked := tt.Find("working"); blocked {
		t.Fatal("full-screen modal overlay should not appear when switching entries")
	}
}

func TestNativeEditorSaveShortcutDuringEntrySwitch(t *testing.T) {
	a := editorAppFixture(t, "原文")
	savedEditorFixture(t)
	e := &a.editor
	e.document.body.Buffer.Set("第一条未保存的修改")
	if err := a.flushEditor(); err != nil {
		t.Fatal(err)
	}
	e.loadingID, e.selected, e.readGen = "two", 1, 7
	tt := editorTester(a, 1000)
	tt.Key(ui.Cmd, ui.KeyS)
	if e.loadingID != "two" || e.readGen != 7 || e.selected != 1 || e.message != "" {
		t.Fatalf("save interrupted the pending selection: loading=%q gen=%d selected=%d message=%q", e.loadingID, e.readGen, e.selected, e.message)
	}
	if e.document.entry.ID != "one" || !e.document.dirty() || e.document.stored == nil || e.document.stored.Content != "第一条未保存的修改" {
		t.Fatal("the previous entry's draft was not preserved")
	}
}

func TestNativeEditorInterruptedSelection(t *testing.T) {
	for _, op := range []string{"refresh", "switch", "create"} {
		t.Run(op, func(t *testing.T) {
			a := editorAppFixture(t, "原文")
			savedEditorFixture(t)
			e := &a.editor
			e.document.body.Buffer.Set("第一条草稿")
			if err := a.flushEditor(); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			e.loadingID, e.selected, e.cancelRead = "two", 1, cancel
			switch op {
			case "refresh":
				a.enterEditor() // Active slot changed since the library was opened.
			case "switch":
				a.loadEditorLibrary("team-removed", false)
			case "create":
				e.slot = "team-removed"
				a.openEditorCreate()
				e.create.name, e.create.intro = "新建", "简介"
				a.createEditorEntry()
				if e.create == nil || e.create.message == "" {
					t.Fatal("failed creation did not preserve the form")
				}
			}
			if op != "create" && e.message == "" {
				t.Fatal("expected a library read failure")
			}
			if ctx.Err() == nil || e.loadingID != "" || e.selected != 0 || e.document.entry.ID != "one" {
				t.Fatalf("interrupted selection was not restored: %d %s", e.selected, e.loadingID)
			}
			if e.document.stored == nil || e.document.stored.Content != "第一条草稿" {
				t.Fatal("lost the previous document's draft")
			}
		})
	}
}

func TestNativeEditorCloseAndNavigationCancelBlockedReads(t *testing.T) {
	for _, op := range []string{"refresh", "home", "closeEntry", "closeLibrary"} {
		t.Run(op, func(t *testing.T) {
			_, _, st := savedEditorFixture(t)
			a := newNativeApp(&shellService{})
			defer a.appCancel()
			a.route, a.editor.slot, a.editor.library.LibraryKey = "local/edit", st.Active, "test-library"
			input := blockedEditorDaemon(t)
			done := make(chan struct{})
			go func() {
				defer close(done)
				if op == "closeLibrary" {
					a.enterEditor()
				} else {
					a.loadEditorEntry("two", false)
				}
			}()
			started := make(chan error, 1)
			go func() {
				_, err := bufio.NewReader(input).ReadBytes('\n')
				started <- err
			}()
			select {
			case err := <-started:
				if err != nil {
					t.Fatal(err)
				}
			case <-done:
				t.Fatal("read failed before reaching the daemon", a.editor.message)
			case <-time.After(3 * time.Second):
				t.Fatal("daemon did not receive request")
			}
			if op == "closeLibrary" && (a.busy == "" || a.canLeave()) {
				t.Fatal("library refresh must still block ordinary navigation")
			}
			// Without cancelling the read, both refresh and home wait on
			// NonokaStatus, so the window never processes OnClosed.
			closed := make(chan bool, 1)
			go func() {
				switch op {
				case "refresh":
					a.enterEditor()
				case "home":
					a.goTo("local")
				}
				closed <- a.canClose()
			}()
			select {
			case ok := <-closed:
				if !ok {
					t.Fatal("read-only task prevented window close")
				}
			case <-time.After(3 * time.Second):
				a.appCancel()
				<-closed
				t.Error("navigation blocked on the previous read")
			}
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Fatal("window close did not cancel daemon read")
			}
			if a.busy != "" || a.editor.loadingID != "" || a.cancelLibraryRead != nil || op == "home" && a.route != "local" {
				t.Fatal("stale read survived", a.busy, a.editor.loadingID, a.route)
			}
			a.task("正在保存词条", func() error {
				if a.canClose() {
					t.Fatal("window closed during write")
				}
				return nil
			}, nil)
		})
	}
}
