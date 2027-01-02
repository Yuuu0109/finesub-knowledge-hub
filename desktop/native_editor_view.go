package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"
)

// FineSub embeds private working notes and previous values in comments.
// Omit complete comments only for reading, keeping line numbers for jumps.
func editorPreview(text string) string {
	var result strings.Builder
	for {
		start := strings.Index(text, "<!--")
		if start < 0 {
			break
		}
		end := strings.Index(text[start+4:], "-->")
		if end < 0 {
			break
		}
		end += start + 7
		result.WriteString(text[:start])
		for i := start; i < end; i++ {
			if text[i] == '\r' || text[i] == '\n' {
				result.WriteByte(text[i])
			}
		}
		text = text[end:]
	}
	if result.Cap() == 0 {
		return text
	}
	result.WriteString(text)
	return result.String()
}

type editorSection struct {
	title string
	line  int
}

func editorSections(text string) []editorSection {
	source := editorPreview(text)
	doc := parser.Parse(source)
	var sections []editorSection
	prev, line := 0, 0
	for i := range doc.Children(0) {
		block := doc.Block(i)
		if block.Kind != parser.Heading {
			continue
		}
		title := strings.TrimSpace(doc.Lines(i))
		if title == "" {
			continue
		}
		line += strings.Count(source[prev:block.Start], "\n")
		prev = block.Start
		sections = append(sections, editorSection{title, line})
	}
	return sections
}

func (a *nativeApp) viewEditor(c *ui.Context) {
	e := &a.editor
	if librarySplit(c, &e.width, 232, "词条面板", "正文面板", func() {
		a.editorEntries(c)
	}, func() {
		if reason := e.library.ReadOnlyReason; reason != "" {
			ui.Text(c, reason).Padding(8, 12).FillWidth().Background(warningSoft).TextColor(c.Theme().Warning).MaxLines(2).Tooltip(reason)
		}
		if e.message != "" {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Padding(10).Gap(8).Children(func() {
				ui.Text(c, e.message).TextColor(c.Theme().Danger).Grow(1).Shrink(1).MaxLines(3).Tooltip(e.message)
				if action(c, "重试") {
					a.enterEditor()
				}
			})
		}
		if e.document != nil {
			a.editorBody(c)
			return
		}
		ui.Column(c).Grow(1).FillWidth().Center().Children(func() {
			switch {
			case a.busy != "":
				muted(c, "正在读取知识库…")
			case e.loadingID != "":
				muted(c, "正在读取词条…")
			case e.library.LibraryKey != "":
				muted(c, "当前知识库暂无词条")
			case len(e.slots) == 0:
				if action(c, "打开我的知识库") {
					a.goTo("local")
				}
			default:
				muted(c, "请选择要编辑的知识库")
			}
		})
	}) {
		e.widthAt = c.Now().Add(250 * time.Millisecond)
	}
	if !e.widthAt.IsZero() {
		if e.widthAt.After(c.Now()) {
			c.After(e.widthAt.Sub(c.Now()))
		} else {
			a.rememberEditorWidth()
		}
	}
	if e.create != nil {
		a.viewEditorCreate(c)
	}
}

func (a *nativeApp) editorPicker(c *ui.Context) {
	e := &a.editor
	name := e.library.Label
	if name == "" {
		name = "选择知识库"
	}
	menuButton(c, name, func(m *ui.Menu) {
		counts := make(map[string]int)
		for _, item := range e.slots {
			counts[item.Label]++
		}
		for _, item := range e.slots {
			title := item.Label
			if counts[title] > 1 {
				title += " · " + item.Name
			}
			selected := item.Name == e.slot && e.library.LibraryKey != ""
			if m.Item(title).Checked(selected).Disabled(selected).Chosen() {
				a.loadEditorLibrary(item.Name, false)
			}
		}
	}).Label("切换编辑的知识库").Tooltip(name + "（仅切换编辑对象）").
		Grow(1).MinWidth(0).Height(36).
		Disabled(a.busy != "" || len(e.slots) == 0)
	secondaryButton(c, "新建词条").Height(36).Shrink(0).
		Disabled(a.busy != "" || e.library.LibraryKey == "" || e.library.ReadOnlyReason != "").
		OnClick(a.openEditorCreate)
}

func (a *nativeApp) editorEntries(c *ui.Context) {
	e := &a.editor
	t := c.Theme()
	ui.Row(c).FillWidth().Shrink(0).Gap(6).Children(func() { a.editorPicker(c) })
	searched, _ := librarySearch(c, &e.query, "搜索名称或简介")
	changed := libraryTabs(c, &e.category, "分类筛选", "全部", "主播", "通用", "翻译风格")
	if searched || changed {
		e.filterEditorEntries()
		e.list.ScrollTo(0, ui.Start)
	}
	ui.Box(c).Height(1).FillWidth().Background(rule)
	row := func(i int) LocalEntry { return e.library.Entries[e.visible[i]] }
	e.list.Key = func(i int) any { return row(i).ID }
	e.list.Label = func(i int) string { return row(i).Name }
	selection := e.selected
	e.list.Selected = &selection
	// List uses Accent as the selected row's fill. Keep the draft dot
	// visible on that row as well as on unselected rows.
	listTheme := *t
	listTheme.Accent, listTheme.AccentText = accentSoft, t.Accent
	c.SetTheme(&listTheme)
	items := ui.List(c, &e.list, len(e.visible), func(i int) {
		entry := row(i)
		libraryItem(c, entry.Name, entry.Intro, i == selection, func() {
			dirty := e.pending[entry.ID]
			if e.document != nil && e.document.entry.ID == entry.ID {
				dirty = e.document.dirty()
			}
			if dirty {
				ui.Box(c).Size(6, 6).Shrink(0).Radius(3).Background(t.Accent).Label("有草稿").Tooltip("有草稿")
			}
		})
	}).FillWidth().Grow(1).Label("知识条目").Disabled(a.busy != "")
	c.SetTheme(t)
	if len(e.visible) == 0 && e.library.LibraryKey != "" {
		items.Children(func() { muted(c, "没有匹配的词条") })
	}
	if items.Changed() && selection >= 0 && selection < len(e.visible) && e.selected != selection {
		a.loadEditorEntry(row(selection).ID, false)
	}
	clear, refresh := libraryListFooter(c, len(e.visible), a.busy != "", e.category != 0 || e.query != "")
	if clear {
		e.query, e.category = "", 0
		e.filterEditorEntries()
		if e.selected >= 0 {
			e.list.ScrollIntoView(e.selected)
		}
	}
	if refresh {
		a.enterEditor()
	}
}

func (d *editorDocument) saveStatus(readOnly bool) string {
	switch {
	case d.stale():
		return "存在冲突"
	case d.restored:
		return "已恢复草稿"
	case d.dirty():
		return "未保存"
	case readOnly:
		return "只读"
	default:
		return "已保存"
	}
}

func (a *nativeApp) editorBody(c *ui.Context) {
	e := &a.editor
	d := e.document
	readOnly := e.library.ReadOnlyReason != ""
	loading := e.loadingID != ""
	t := c.Theme()
	libraryHeader(c, d.entry.Name, func() {
		statusText := d.saveStatus(readOnly)
		if loading {
			statusText = "正在读取词条…"
		}
		status := ui.Text(c, statusText).Role(ui.RoleStatus).SingleLine().Shrink(0).FontSize(12).TextColor(t.TextMuted)
		if !loading && d.dirty() {
			status.TextColor(t.Warning)
		}
		primaryButton(c, "保存").Shrink(0).Tooltip("保存到本机 (Ctrl+S)").Disabled(!d.dirty() || readOnly || !e.selectionMatchesDocument() || a.busy != "").OnClick(func() { a.saveEditor(false) })
	})
	if d.message != "" {
		ui.Text(c, d.message).TextColor(t.Danger).Padding(4, 12).MaxLines(2).Tooltip(d.message)
	}
	if d.stale() && !d.conflict {
		ui.Row(c).Wrap().FillWidth().Padding(6, 10).AlignItems(ui.Center).Gap(6).Background(warningSoft).Children(func() {
			ui.Text(c, "其他程序已修改此词条").FontSize(13).TextColor(t.Warning)
			ui.Spacer(c)
			if d.tab != 2 {
				if action(c, "查看差异") {
					d.tab = 2
				}
			} else if action(c, "已核对，继续编辑") {
				d.baseVersion, d.tab, d.restored = d.entry.Version, 0, false
				_ = a.persistEditorDraft()
			}
			if action(c, "重新加载") {
				a.reloadEditor()
			}
		})
	}
	libraryToolbar(c, &d.tab, []string{"编辑", "预览", "对比"}, func() {
		menuButton(c, "章节", func(m *ui.Menu) {
			sections := editorSections(d.content)
			if len(sections) == 0 {
				m.Item("暂无章节").Disabled(true)
			}
			for _, section := range sections {
				if m.Item(section.title).Chosen() {
					d.tab, d.focus = 0, true
					d.body.GoTo(editor.Pos{Line: section.line})
				}
			}
		}).Height(32).Padding(0, 9).Label("跳转章节")
		if secondaryButton(c, "查找").Height(32).Padding(0, 9).Tooltip("查找正文 (Ctrl+F)").Clicked() || c.Shortcut(ui.Cmd, ui.KeyF) {
			d.tab = 0
			d.body.Run(editor.Find)
		}
		menuButton(c, "更多", func(m *ui.Menu) {
			if m.Item("重新加载").Disabled(a.busy != "" || loading).Chosen() {
				a.reloadEditor()
			}
			if m.Item("格式说明").Chosen() {
				d.help = true
			}
		}).Height(32).Padding(0, 9).Label("更多操作")
	})
	switch d.tab {
	case 0:
		d.body.ReadOnly = readOnly || loading || a.busy != ""
		d.body.RenderFindBar = editorFindBar
		if d.body.Theme == nil {
			d.body.Theme = editor.DefaultTheme(t)
			d.body.Theme.Background = paper
		}
		body := editor.View(c.Key(d.body), d.body).Margin(12, 14).Grow(1).AlignSelf(ui.Stretch)
		if d.restoreY > 0 && body.Bounds().H > 0 {
			d.body.SetScrollY(d.restoreY)
			d.scrollY, d.restoreY = d.body.ScrollY(), 0
		}
		if d.focus {
			body.Focus()
			d.focus = false
		}
	case 1:
		if d.preview == "" {
			d.preview = editorPreview(d.content)
		}
		ui.Scroll(c.Key(d)).Grow(1).FillWidth().Padding(16).Children(func() {
			markdown.View(c, d.preview, &markdown.Options{Theme: entryTheme, WrapCode: true, OnLink: func(url string) {
				if err := a.svc.OpenExternal(url); err != nil {
					a.fail(err)
				}
			}})
		})
	case 2:
		if d.dirty() {
			ui.Text(c, "− 本机原文      + 当前草稿").FontSize(12).TextColor(t.TextMuted).Padding(8, 14)
			if d.diff == nil {
				colors := editor.DefaultTheme(t)
				colors.Background, colors.Text = paper, inkSecondary
				colors.Added, colors.Deleted, colors.Modified = t.Success, t.Danger, t.Warning
				d.diff = &editor.DiffState{
					Old: editor.NewBuffer(d.original), New: d.body.Buffer,
					Layout: editor.DiffUnified, Indicators: editor.DiffClassic, Wrap: true,
					Font: ui.Font{Family: monoFont, Size: diffSize}, LineHeight: diffLineHeight, TabSize: 4, Theme: colors,
				}
			}
			editor.DiffView(c.Key(d.diff), d.diff).FillWidth().Grow(1)
		} else {
			ui.Column(c).FillWidth().Grow(1).Center().Children(func() { muted(c, "正文没有改动") })
		}
	}
	a.tickEditor(c)
	libraryFooter(c, label(d.entry.Category), d.count)
	if c.Shortcut(ui.Cmd, ui.KeyS) && !d.help && !d.conflict {
		a.saveEditor(false)
	}
	ui.AlertDialog(c, &d.help, "编辑格式", editorFormatHelp(d.entry.Category), "知道了")
	switch ui.AlertDialog(c, &d.conflict, "词条已在其他地方修改", "本次修改尚未写入知识库，可以先对比最新内容和草稿。", "保留草稿", "重新加载", "查看差异") {
	case 1:
		a.reloadEditor()
	case 2:
		d.tab = 2
	}
}

// A compact finder also fits the document pane at minimum window width.
// MyGo keeps the search selection, Enter, Escape and F3/Shift+F3 bindings.
func editorFindBar(c *ui.Context, panel ui.Element, f *editor.FindBar) {
	t := c.Theme()
	panel.Row().Padding(5).AlignItems(ui.Center).Gap(4).Background(t.Surface).Border(1, t.Border).Radius(6).Children(func() {
		f.QueryInput(textField(c, f.Query()).Width(122).Label("查找正文").Placeholder("查找正文"))
		count, current := f.Matches()
		full := f.Status()
		status := full
		if count > 0 {
			status = fmt.Sprintf("%d / %d", current+1, count)
		}
		ui.Text(c, status).Role(ui.RoleStatus).FontSize(12).SingleLine().MaxWidth(110).Tooltip(full)
		for _, b := range []struct {
			name, key string
			run       func()
		}{{"上一处", "↑", f.Previous}, {"下一处", "↓", f.Next}, {"关闭查找", "×", f.Close}} {
			if secondaryButton(c, b.key).Label(b.name).Tooltip(b.name).Padding(4, 7).KeepFocus().Clicked() {
				b.run()
			}
		}
	})
}

func (a *nativeApp) reloadEditor() {
	d := a.editor.document
	if d.dirty() {
		a.confirm("放弃草稿并重新加载？", "将从本机重新读取「"+d.entry.Name+"」，当前草稿会被清除。", func() {
			if d == a.editor.document {
				a.loadEditorEntry(d.entry.ID, true)
			}
		})
	} else {
		a.loadEditorEntry(d.entry.ID, false)
	}
}

func (a *nativeApp) tickEditor(c *ui.Context) {
	d := a.editor.document
	now := c.Now()
	if d.collect() {
		d.draftAt = now.Add(300 * time.Millisecond)
		a.editor.message = ""
	}
	if y := d.body.ScrollY(); y != d.scrollY && d.restoreY == 0 {
		d.scrollY = y
		d.positionAt = now.Add(250 * time.Millisecond)
	}
	if !d.draftAt.IsZero() {
		if d.draftAt.After(now) {
			c.After(d.draftAt.Sub(now))
		} else {
			_ = a.persistEditorDraft()
		}
	}
	if !d.positionAt.IsZero() {
		if d.positionAt.After(now) {
			c.After(d.positionAt.Sub(now))
		} else {
			a.rememberEditorPosition()
		}
	}
}
