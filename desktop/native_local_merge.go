package main

import (
	"fmt"
	"maps"
	"strings"

	"github.com/egoist/mygo/ui"
)

type localMergeForm struct {
	merge        bool
	team         *NonokaPackageInput
	base, source string
	includeLocal bool
	plan         *LocalKnowledgePreview
	choices      map[string]string
	selected     string
	conflict     *LocalConflict
	saved        string
}

func (a *nativeApp) openTeamMerge(input NonokaPackageInput) {
	a.openLocalMerge(true, &input)
}

func (a *nativeApp) openLocalMerge(merge bool, team *NonokaPackageInput) {
	if a.busy != "" {
		return
	}
	l := &a.local
	l.panel = localReplacePanel
	base := ""
	if merge {
		l.panel = localMergePanel
		base = originDB
		if l.status.HasLiveDB || team != nil {
			base = originLive
		}
	}
	l.merge = localMergeForm{merge: merge, team: team, base: base, source: originDB, includeLocal: team != nil}
}

func (f *localMergeForm) remaining() (int, string) {
	count := 0
	first := ""
	for _, path := range f.plan.Conflicts {
		if f.choices[path] == "" {
			count++
			if first == "" {
				first = path
			}
		}
	}
	return count, first
}

func (f *localMergeForm) canUseModel() bool {
	return f.merge && !f.includeLocal && f.plan != nil && f.plan.ModelEligible > 0 && len(f.choices) == 0 && len(f.plan.Conflicts) > 0
}

func (f *localMergeForm) choose(side string) {
	if f.choices[f.selected] == side {
		delete(f.choices, f.selected)
	} else {
		f.choices[f.selected] = side
	}
	f.saved = ""
}

func (a *nativeApp) selectLocalConflict(path string) {
	f := &a.local.merge
	f.selected = path
	f.conflict = nil
	// The service only looks up the immutable snapshot already held in memory.
	conflict, err := a.svc.LocalKnowledgeConflict(f.plan.ID, path)
	if err != nil {
		a.fail(err)
		return
	}
	f.conflict = &conflict
}

func (a *nativeApp) loadLocalPreview(title string, load func() (*LocalKnowledgePreview, error)) {
	var plan *LocalKnowledgePreview
	a.run(title, func() error {
		var err error
		plan, err = load()
		return err
	}, func() {
		// A cancelled picker must not invalidate an existing multi-source preview.
		if plan == nil {
			return
		}
		f := &a.local.merge
		f.plan = plan
		f.choices = make(map[string]string)
		f.saved = ""
		f.selected = ""
		f.conflict = nil
		if len(plan.Conflicts) > 0 {
			a.selectLocalConflict(plan.Conflicts[0])
		}
	})
}

func (a *nativeApp) viewLocalMerge(c *ui.Context) {
	f := &a.local.merge
	if f.plan == nil {
		a.viewLocalSources(c)
		return
	}
	p := f.plan
	busy := a.busy != ""
	remaining, next := f.remaining()
	ready := !busy && remaining == 0
	localPanelBody(c.Key(p.ID)).Label("预览知识库").Children(func() {
		a.localMergePreview(c, remaining, next, ready)
	})
	localPanelBody(c.Key("locations")).MaxHeight(80).Shrink(0).Gap(4).Children(func() {
		ui.Text(c, "应用位置  "+p.Target).FontSize(13).TextColor(c.Theme().TextMuted).Selectable()
		if f.saved != "" {
			paragraph(c, "已保存到 "+f.saved)
		}
	})
	a.localApplyActions(c, ready)
}

func (a *nativeApp) localMergePreview(c *ui.Context, remaining int, next string, ready bool) {
	f := &a.local.merge
	p := f.plan
	busy := a.busy != ""
	svc := a.svc
	title := p.Source
	if f.merge {
		title = p.Base + " ＋ " + p.Source
	}
	bar(c, func() {
		ui.Text(c, title).FontWeight(600).Grow(1).Selectable()
		if f.merge && f.team == nil {
			selectField(c, &f.source, []string{originDB, originFolder}).Label("继续合入的来源").Disabled(!ready)
			if secondaryButton(c, "继续合入").Disabled(!ready).Clicked() {
				source, choices := localSourceKey(f.source), maps.Clone(f.choices)
				a.loadLocalPreview("正在合入下一份知识库", func() (*LocalKnowledgePreview, error) { return svc.AppendLocalMerge(p.ID, choices, source) })
			}
		}
	})
	summary := fmt.Sprintf("共 %d 个词条", p.Subjects)
	if f.merge {
		summary += fmt.Sprintf(" · 新增 %d · 去重 %d · 自动整理 %d · 模型处理 %d · 待选择 %d", p.Added, p.Identical, p.Merged, p.ModelResolved, remaining)
	}
	paragraph(c, summary)
	details := ""
	if f.merge {
		history := "基础库没有可保留的历史。"
		if p.PreservesHistory {
			history = "合并并应用会保留基础库历史。"
			if h := p.History; h != nil {
				history += fmt.Sprintf("修订 %d · 学习事件 %d · 证据 %d · 人工认可 %d。", h.Revisions, h.Events, h.Evidence, h.Acks)
			}
		}
		details = history + "正文 ZIP 不含历史。"
	}
	if p.SkippedPrivate > 0 {
		details += fmt.Sprintf(" 已跳过 %d 项仅自己可见的内容。", p.SkippedPrivate)
	}
	if details != "" {
		muted(c, strings.TrimSpace(details))
	}
	if f.includeLocal {
		paragraph(c, "ZIP 可能包含私人内容，分享前请检查。")
	}
	for _, warning := range p.Warnings {
		paragraph(c, warning)
	}
	if f.canUseModel() {
		bar(c, func() {
			ui.Text(c, fmt.Sprintf("将把 %d 项冲突正文交给本机配置的模型，可能使用外部服务。请确认没有私人信息。", p.ModelEligible)).Grow(1)
			if secondaryButton(c, "用模型处理").Disabled(busy).Clicked() {
				a.loadLocalPreview("模型正在处理冲突", func() (*LocalKnowledgePreview, error) { return svc.ResolveLocalMerge(p.ID) })
			}
		})
	}
	if len(p.Conflicts) > 0 {
		a.viewLocalConflict(c, next)
	}
}

func (a *nativeApp) localApplyActions(c *ui.Context, ready bool) {
	f := &a.local.merge
	p := f.plan
	busy := a.busy != ""
	svc := a.svc
	localPanelBar(c, func() {
		secondaryButton(c, "重新选择").Disabled(busy).OnClick(func() {
			svc.DiscardLocalKnowledge(p.ID)
			f.plan = nil
			f.conflict = nil
			f.saved = ""
			f.choices = nil
		})
		prompt := "应用前请退出 Nonoka X。"
		if a.local.status.HasLiveDB {
			prompt += "原库会自动保存，可随时切回。"
		}
		ui.Text(c, prompt).Grow(1).FontSize(13).TextColor(c.Theme().TextMuted)
		apply := "确认替换"
		if f.merge {
			apply = "合并并应用"
			if secondaryButton(c, "另存正文 ZIP").Disabled(!ready).Clicked() {
				choices := maps.Clone(f.choices)
				a.saveLocalFile(func() (string, error) { return svc.SaveLocalMerge(p.ID, choices) }, &f.saved)
			}
			if p.PreservesHistory && secondaryButton(c, "另存完整库").Disabled(!ready).Clicked() {
				choices := maps.Clone(f.choices)
				a.confirm("另存完整库", "完整库 ZIP 包含数据库和正文。即使未勾选「包含仅自己可见的内容」，也会保存基础库的全部历史和私人内容。请妥善保管，勿上传或分享。", func() {
					a.saveLocalFile(func() (string, error) { return svc.SaveLocalMergeBackup(p.ID, choices) }, &f.saved)
				})
			}
		}
		if primaryButton(c, apply).Disabled(!ready).Clicked() {
			choices := maps.Clone(f.choices)
			var result NonokaApplyResult
			a.run("正在应用知识库", func() error {
				var err error
				result, err = svc.ApplyLocalKnowledge(p.ID, choices)
				return err
			}, func() {
				a.showLocalResult(result)
				a.closeLocalOverlay()
			})
		}
	})
}

func (a *nativeApp) viewLocalSources(c *ui.Context) {
	f := &a.local.merge
	busy := a.busy != ""
	run := "选择并预览"
	localPanelBody(c.Key("sources")).Children(func() {
		if f.team != nil {
			ui.Text(c, "当前知识库 ＋ "+f.team.ReleaseName).FontWeight(600)
			run = "预览合并"
		} else {
			files := []string{originDB, originFolder}
			title := "新知识库"
			if f.merge {
				options := files
				if a.local.status.HasLiveDB {
					options = []string{originLive, originDB, originFolder}
				}
				ui.Field(c, "基础知识库", func() { selectField(c, &f.base, options).Disabled(busy) })
				title = "要合入的知识库"
			}
			ui.Field(c, title, func() { selectField(c, &f.source, files).Disabled(busy) })
			muted(c, "可选择 ZIP、SQLite 文件或 knowledge、rendered 文件夹。")
		}
		if f.merge {
			ui.Checkbox(c, &f.includeLocal, "包含仅自己可见的内容").Disabled(busy)
			if f.includeLocal {
				if f.team != nil {
					muted(c, "只在本机合并，不上传私人内容，不使用模型。")
				} else {
					muted(c, "合入 SQLite 时将导入匹配的学习记录，未匹配记录和完整来源库保存在本机学习归档中。本次不使用模型。")
				}
			}
		}
	})
	if primaryButton(c, run).Shrink(0).Disabled(busy).Clicked() {
		base, source, include := localSourceKey(f.base), localSourceKey(f.source), f.includeLocal
		svc := a.svc
		if f.team != nil {
			input, server := *f.team, a.api.server
			a.loadLocalPreview("正在下载并核对团队版本", func() (*LocalKnowledgePreview, error) { return svc.PreviewTeamMerge(server, input, include) })
		} else {
			a.loadLocalPreview("正在读取知识库", func() (*LocalKnowledgePreview, error) { return svc.PreviewLocalKnowledge(base, source, include) })
		}
	}
}

func (a *nativeApp) viewLocalConflict(c *ui.Context, next string) {
	f := &a.local.merge
	busy := a.busy != ""
	options := make([]string, len(f.plan.Conflicts))
	selected := ""
	for i, path := range f.plan.Conflicts {
		mark := "待选 · "
		if f.choices[path] != "" {
			mark = "已选 · "
		}
		options[i] = mark + path
		if path == f.selected {
			selected = options[i]
		}
	}
	bar(c, func() {
		if ui.Combobox(c, &selected, options).Label("同名词条").Tooltip(f.selected).Grow(1).Disabled(busy).Changed() {
			if _, path, ok := strings.Cut(selected, " · "); ok {
				a.selectLocalConflict(path)
			}
		}
		if next != "" && f.choices[f.selected] != "" && secondaryButton(c, "下一个待选").Disabled(busy).Clicked() {
			a.selectLocalConflict(next)
		}
	})
	details := f.conflict
	if details == nil {
		if secondaryButton(c, "重新读取词条").Disabled(busy).Clicked() {
			a.selectLocalConflict(f.selected)
		}
		return
	}
	if details.Reason != "" {
		muted(c, details.Reason)
	}
	_, h := c.Size()
	bodyHeight := min(float32(184), max(114, h-526))
	ui.Row(c.Key(f.selected)).Gap(12).AlignItems(ui.Stretch).Children(func() {
		for _, side := range []struct {
			id, title, accept string
			doc               *sourceDocument
		}{
			{"base", "基础库", "保留基础库", &details.Base}, {"incoming", "导入库", "采用导入库", &details.Incoming}, {"suggested", "合并建议", "采用建议", details.Suggested},
		} {
			if side.doc == nil {
				continue
			}
			active := f.choices[f.selected] == side.id
			border := c.Theme().Border
			if active {
				border = c.Theme().Accent
				side.accept = "取消选择"
			}
			ui.Column(c.Key(side.id)).Grow(1).Gap(6).Padding(10).Radius(8).Border(1, border).Children(func() {
				bar(c, func() {
					ui.Text(c, strings.TrimSpace(side.title+" "+side.doc.Kind)).Grow(1).FontWeight(600)
					if secondaryButton(c, side.accept).Disabled(busy).Clicked() {
						f.choose(side.id)
					}
				})
				// A read-only TextArea initializes its caret at the end. Start
				// every comparison at the first line, with a separate scrollbar.
				ui.Scroll(c).Height(bodyHeight).Gap(4).Padding(8, 12, 8, 8).Border(1, c.Theme().Border).Radius(6).Label(side.title + "正文").Children(func() {
					paragraph(c, side.doc.Body)
				})
			})
		}
	})
}
