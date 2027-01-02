package main

import (
	"fmt"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestNativeEditorCreateDialog(t *testing.T) {
	for _, size := range [][2]int{{900, 640}, {1280, 860}} {
		t.Run(fmt.Sprint(size[0]), func(t *testing.T) {
			a := editorAppFixture(t, "# 示例\n原文")
			e := &a.editor
			e.library.Label = "字幕组活动与访谈资料库 · 春季专场内部校对副本"
			a.user, a.team = object{"name": "成员"}, object{"can_manage": true}
			tt := ui.NewTester(a.view, size[0], size[1])
			tt.SetLocale("zh-Hans")
			click := func(name string) { t.Helper(); clickReviewTest(t, tt, name) }
			picker := reviewVisible(t, tt, "切换编辑的知识库")
			add := reviewVisible(t, tt, "新建词条")
			list := reviewVisible(t, tt, "词条面板")
			search := reviewVisible(t, tt, "搜索词条")
			if picker.X < list.X || picker.X+picker.W > add.X || add.X+add.W > list.X+list.W || add.Y+add.H > search.Y {
				t.Fatalf("切库与新建词条应并排显示在搜索框上方 %+v %+v", picker, add)
			}
			doc := e.document
			doc.body.Buffer.Set("# 示例\n修改中的草稿")
			click("新建词条")
			if e.create == nil || !tt.Focused("词条名称") || doc.stored == nil || doc.stored.Content != doc.content {
				t.Fatalf("lost draft or missing form: %q", tt.Texts())
			}
			for _, field := range []string{"词条分类", "词条名称", "知识类型", "简介", "取消", "创建并编辑"} {
				reviewVisible(t, tt, field)
			}
			kind, intro := reviewVisible(t, tt, "知识类型"), reviewVisible(t, tt, "简介")
			if kind.X+kind.W > intro.X+intro.W+1 {
				t.Fatal("type picker exceeds form width", kind, intro)
			}
			saveNativeImage(t, tt, fmt.Sprintf("create-common-%d", size[0]))
			click("知识类型")
			click("游戏")
			if e.create.kind != "游戏" {
				t.Fatal("failed to choose common entry type", tt.Texts())
			}
			click("词条名称")
			tt.Type("不合法|名称")
			tt.Key(0, ui.KeyEnter)
			tt.Type("一句简介")
			click("创建并编辑")
			if e.create == nil || !strings.Contains(e.create.message, "竖线") {
				t.Fatal("invalid name accepted", tt.Texts())
			}
			click("主播档案")
			if e.create.message != "" || e.create.intro != "一句简介" || tt.HasText("知识类型") {
				t.Fatal("switching categories lost input or kept stale state", tt.Texts())
			}
			tt.Key(ui.Cmd, ui.KeyK)
			tt.Key(ui.Cmd, ui.KeyF)
			tt.Key(ui.Cmd, ui.KeyS)
			if tt.Focused("搜索词条") || tt.HasText("查找正文") || e.message != "" {
				t.Fatal("background editor handled a shortcut", tt.Texts())
			}
			tt.Key(0, ui.KeyEscape)
			if e.create == nil || a.dialog.yes == nil {
				t.Fatal("escape discarded unsaved create form without confirmation")
			}
			tt.Key(0, ui.KeyEscape)
			if e.create == nil || a.dialog.yes != nil {
				t.Fatal("canceling discard confirmation should keep create form open")
			}
			tt.Key(0, ui.KeyEscape)
			click("确认")
			if e.create != nil || e.document != doc || !doc.dirty() {
				t.Fatal("cancel changed the document")
			}
			click("翻译风格")
			click("新建词条")
			if e.create == nil || !e.create.seedStyle || !tt.HasText("带入 FineSub 出厂约定和正反例") {
				t.Fatal("category filter did not select the style template", tt.Texts())
			}
			// An untouched form still closes immediately on Escape.
			tt.Key(0, ui.KeyEscape)
			if e.create != nil || a.dialog.yes != nil {
				t.Fatal("empty create form should close without confirmation")
			}
			click("新建词条")
			tt.Type("日常口语")
			click("简介")
			tt.Type("适用于日常对话和直播闲聊的中文字幕。")
			saveNativeImage(t, tt, fmt.Sprintf("create-style-%d", size[0]))
			click("带入 FineSub 出厂约定和正反例")
			if e.create.seedStyle {
				t.Fatal("could not select blank style")
			}
			click("取消")
			click("确认")
			e.library.ReadOnlyReason = "只读"
			tt.Frame()
			click("新建词条")
			if e.create != nil {
				t.Fatal("creation allowed on a read-only library")
			}
		})
	}
}

func TestNativeEditorCreateEngineRoundTrip(t *testing.T) {
	nativeEmptyEditorLibrary(t)
	a := newNativeApp(&shellService{})
	t.Cleanup(a.cancel)
	tt := editorTester(a, 900)
	click := func(name string) { t.Helper(); clickReviewTest(t, tt, name) }
	click("编辑知识库")
	e := &a.editor
	if !tt.HasText("当前知识库暂无词条") {
		t.Fatal("expected empty library", tt.Texts())
	}
	create := func(name, intro string) {
		t.Helper()
		click("新建词条")
		click("词条名称")
		tt.Type(name)
		click("简介")
		tt.Type(intro)
		click("创建并编辑")
		if e.create != nil || e.document == nil || e.document.entry.Name != name || e.document.dirty() || e.selected < 0 {
			t.Fatalf("failed to select created entry %q: %q", name, tt.Texts())
		}
	}
	click("主播")
	create("测试电台", "日语直播。")
	if !strings.Contains(e.document.content, "## 频道用语") {
		t.Fatal("missing streamer template", e.document.content)
	}
	first := e.document.entry.ID
	draft := strings.Replace(e.document.content, "日语直播。", "待保存的简介。", 1)
	e.document.body.Buffer.Set(draft)
	click("通用")
	create("节目资料", "节目中的专有名词。")
	if !e.pending[first] || !strings.Contains(e.document.content, "[收录范围]") {
		t.Fatal("missing draft or common template", e.document.content)
	}
	click("翻译风格")
	click("搜索词条")
	tt.Type("不匹配的搜索")
	create("测试电台", "日常对话风格。")
	style := e.document
	if e.query != "" || style.entry.Category != "style" || !strings.Contains(style.content, "## 正例") ||
		!strings.Contains(editorPreview(style.content), "→") {
		t.Fatal("missing factory style", style.content)
	}
	click("更多操作")
	if err := tt.ChooseMenuItem("格式说明"); err != nil {
		t.Fatal(err)
	}
	saveNativeImage(t, tt, "create-style-help")
	click("知道了")
	click("新建词条")
	tt.Type("测试电台")
	click("简介")
	tt.Type("重复风格。")
	click("创建并编辑")
	if e.create == nil || !strings.Contains(e.create.message, "重复") || e.create.intro != "重复风格。" || e.document != style {
		t.Fatal("duplicate name lost form values or changed active document", tt.Texts())
	}
	click("取消")
	if e.create == nil || a.dialog.yes == nil {
		t.Fatal("duplicate entry form was discarded without confirmation")
	}
	click("确认")
	if e.create != nil || a.dialog.yes != nil || e.document != style {
		t.Fatal("discarding the duplicate entry did not return to the original document")
	}
	changed := strings.Replace(style.content, "日常对话风格。", "修改后的风格。", 1)
	style.body.Buffer.Set(changed)
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyS)
	click("刷新词条列表")
	if e.document.entry.ID != style.entry.ID || e.document.dirty() || e.document.entry.Intro != "修改后的风格。" ||
		e.message != "" || len(e.library.Entries) != 3 {
		t.Fatal("saved entry did not survive refresh", tt.Texts())
	}
	click("主播")
	click("测试电台")
	if !e.document.restored || e.document.entry.ID != first || e.document.content != draft {
		t.Fatal("old draft was not preserved", tt.Texts())
	}

	// Interrupt a switch while this restored draft is still on screen.
	click("全部")
	if len(e.visible) < 2 || e.selected < 0 {
		t.Fatal("missing entries after removing the category filter")
	}
	current, original := e.selected, e.document.entry
	other := (current + 1) % len(e.visible)
	e.selected, e.loadingID = other, e.library.Entries[e.visible[other]].ID
	a.loadEditorLibrary("team-removed", false)
	if e.message == "" || e.selected != current || e.loadingID != "" {
		t.Fatal("failed switch left the wrong entry selected")
	}
	// Even a stale selection reaching the shortcut must not write the draft.
	e.selected = other
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyS)
	reopened, err := a.svc.ReadLocalEntry(e.slot, e.library.LibraryKey, first)
	if err != nil || reopened != original || !e.document.dirty() {
		t.Fatal("saved the previous document under a different selection", err)
	}
}
