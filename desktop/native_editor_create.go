package main

import (
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
)

type editorCreateForm struct {
	tab               int
	name, intro, kind string
	seedStyle         bool
	message           string
	ai                *editorGeneration
}

func (f *editorCreateForm) hasUnsaved() bool {
	if f == nil {
		return false
	}
	if strings.TrimSpace(f.name) != "" || strings.TrimSpace(f.intro) != "" {
		return true
	}
	if f.ai != nil {
		if f.ai.request != nil || strings.TrimSpace(f.ai.description) != "" ||
			strings.TrimSpace(f.ai.draft.Body) != "" || strings.TrimSpace(f.ai.draft.Name) != "" ||
			strings.TrimSpace(f.ai.draft.Intro) != "" {
			return true
		}
	}
	return false
}

func (a *nativeApp) requestCloseEditorCreate() {
	f := a.editor.create
	if f == nil || a.busy != "" {
		return
	}
	closeNow := func() {
		if a.editor.create != nil {
			if a.editor.create.ai != nil {
				a.editor.create.ai.stop()
			}
			a.editor.create = nil
		}
	}
	if !f.hasUnsaved() {
		closeNow()
		return
	}
	body := "关闭后已填写的词条内容或 AI 草稿将丢失。"
	if f.ai != nil && f.ai.request != nil {
		body = "关闭将停止正在进行的 AI 生成，并丢弃已填写的内容。"
	}
	a.confirm("放弃未创建的内容？", body, closeNow)
}

func (a *nativeApp) openEditorCreate() {
	e := &a.editor
	if a.busy != "" || e.create != nil || e.library.LibraryKey == "" || e.library.ReadOnlyReason != "" {
		return
	}
	if a.flushEditor() != nil {
		return
	}
	tab := e.category - 1
	if e.category == 0 {
		tab = 1 // General knowledge when no category is selected.
	}
	e.create = &editorCreateForm{tab: tab, kind: "其他", seedStyle: true}
}

func (a *nativeApp) viewEditorCreate(c *ui.Context) {
	e := &a.editor
	f := e.create
	if f.ai != nil && f.ai.active {
		a.viewEditorGeneration(c, f)
		return
	}
	busy := a.busy != ""
	var closeForm func()
	if !busy && a.dialog.yes == nil {
		closeForm = a.requestCloseEditorCreate
	}
	nativeDialog(c, "新建词条", 550, closeForm, func() {
		if dialogTabs(c, &f.tab, "词条分类", busy, "主播档案", "通用知识", "翻译风格") {
			f.message = ""
		}
		category := editorCategories[f.tab+1]
		changed, submitted := editorCreateFields(c, category, &f.name, &f.intro, &f.kind)
		if changed {
			f.message = ""
		}
		if category == "style" {
			if ui.Checkbox(c, &f.seedStyle, "带入 FineSub 出厂约定和正反例").Changed() {
				f.message = ""
			}
		}
		editorCreateMessage(c, f.message)
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
			editorDestination(c, e.library.Label)
			if standardControl(secondaryButton(c, "AI 生成")).Disabled(busy).Clicked() {
				f.openGeneration()
				return
			}
			if standardControl(secondaryButton(c, "取消")).Disabled(busy).Clicked() {
				a.requestCloseEditorCreate()
				return
			}
			ready := !busy && strings.TrimSpace(f.name) != "" && strings.TrimSpace(f.intro) != ""
			if standardControl(primaryButton(c, "创建并编辑")).Disabled(!ready).Clicked() || ready && submitted {
				a.createEditorEntry()
			}
		})
	})
}

func editorCreateMessage(c *ui.Context, message string) {
	if message != "" {
		ui.Text(c, message).FillWidth().MaxLines(3).TextColor(c.Theme().Danger).Tooltip(message).Selectable()
	}
}

func editorDestination(c *ui.Context, name string) {
	ui.Text(c, "保存到 "+name).SingleLine().MinWidth(0).Grow(1).
		FontSize(13).TextColor(c.Theme().TextMuted).Tooltip(name)
}

func editorCreateFields(c *ui.Context, category string, title, summary, kind *string) (changed, submitted bool) {
	nameHint, introHint := "作品或主题名称", "用一句话说明收录范围"
	switch category {
	case "streamer":
		nameHint, introHint = "主播的原文名", "用一句话介绍主播和直播内容"
	case "style":
		nameHint, introHint = "例如「日常口语」", "说明适用的素材和翻译口吻"
	}
	var name, intro ui.Element
	ui.Row(c).FillWidth().Gap(12).Children(func() {
		ui.Field(c, "词条名称", func() {
			name = textField(c, title).Label("词条名称").Placeholder(nameHint).Height(38).FillWidth().AutoFocus()
		}).Grow(1).MinWidth(0)
		if category == "common" {
			ui.Field(c, "知识类型", func() {
				changed = selectField(c, kind, []string{"游戏", "动画", "社区", "其他"}).
					Label("知识类型").Height(38).MinWidth(0).FillWidth().Changed()
			}).Width(118).Shrink(0)
		}
	})
	ui.Field(c, "简介", func() {
		intro = textField(c, summary).Label("简介").Placeholder(introHint).Height(38).FillWidth()
	}).FillWidth()
	if name.Submitted() {
		intro.Focus()
	}
	return changed || name.Changed() || intro.Changed(), intro.Submitted()
}

func (a *nativeApp) createEditorEntry() {
	e := &a.editor
	f := e.create
	if f == nil || a.busy != "" || e.library.LibraryKey == "" || e.library.ReadOnlyReason != "" {
		return
	}
	input := LocalEntryCreateInput{Category: editorCategories[f.tab+1], Name: f.name, Intro: f.intro}
	if g := f.ai; g != nil && g.active {
		if !g.review || g.request != nil || g.draft.Category != input.Category || strings.TrimSpace(g.draft.Body) == "" {
			return
		}
		input = g.draft
	} else if input.Category == "common" {
		input.Kind = f.kind
	} else if input.Category == "style" {
		input.SeedStyle = f.seedStyle
	}
	input.SlotName, input.LibraryKey = e.slot, e.library.LibraryKey
	input.Name, input.Intro = strings.TrimSpace(input.Name), strings.TrimSpace(input.Intro)
	switch {
	case utf8.RuneCountInString(input.Name) > 100:
		f.message = "词条名称最多 100 字"
		return
	case strings.ContainsAny(input.Name, "|\r\n"):
		f.message = "词条名称不能包含竖线或换行"
		return
	case strings.HasPrefix(input.Intro, "#") || strings.ContainsAny(input.Intro, "\r\n"):
		f.message = "简介请写在一行内，不能以 # 开头"
		return
	}
	svc := a.svc
	e.readGen++
	e.loadingID = ""
	var result LocalEntryCreateResult
	a.task("正在新建词条", func() error {
		var err error
		result, err = svc.CreateLocalEntry(input)
		return err
	}, func(err error) {
		if err != nil {
			f.message = err.Error()
			return
		}
		e.create, e.message = nil, ""
		e.library.LibraryKey = result.LibraryKey
		e.library.Entries = append(e.library.Entries, result.Entry)
		if e.category != 0 {
			e.category = f.tab + 1
		}
		if !entryMatchesQuery(result.Entry, strings.ToLower(strings.TrimSpace(e.query))) {
			e.query = ""
		}
		doc := newEditorDocument(result.Entry, nil, editorPosition{})
		doc.focus = true
		a.showEditorDocument(doc)
		a.toast("已在本机创建词条")
	})
}

func editorFormatHelp(category string) string {
	const common = "修改一级标题会更改词条名称，移除整章会一并移除该章内容。同一章内的标记不可重复。\n\n"
	const term = "术语行按四列填写，空列也要保留竖线。\n原名 | 中文定名 | 别名 | 描述"
	switch category {
	case "style":
		return common + "在「档案」填写适用范围。可选档位如下。\n[字幕长度] 偏短 / 标准 / 偏长\n[语气词] 保留 / 标准 / 精简\n[背景媒体台词] 显示 / 不显示\n\n「约定」「正例」「反例」每章最多 20 行，每行含标记最多 200 字。带标记的例子须与约定对应。\n约定　[口吻] 用自然短句。\n正例　[口吻] ちょっと待って → 等一下。"
	case "streamer":
		return common + "保留模板中的固定章节。「频道用语」和「人际关系」使用术语行，其他内容可按原有标记填写。\n" + term
	default:
		return common + "通用知识可新建二级标题，例如「## 角色」。章节内可以写简短说明或术语行。\n" + term
	}
}
