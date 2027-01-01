package main

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/egoist/mygo/ui"
)

func (a *nativeApp) viewMerge(c *ui.Context) {
	m := &a.ingest.merge
	if m.editing != nil {
		a.viewMergeUnit(c)
		return
	}
	bar(c, func() {
		if ingestCompact(c) {
			ingestPicker(c, "汇总任务", m.sessions, m.session, a.openMergeSession)
		}
		textField(c, &m.name).Grow(1).MinWidth(0).Label("任务名称").Placeholder("任务名称")
		primaryButton(c, "新建").Disabled(strings.TrimSpace(m.name) == "").OnClick(func() {
			var result object
			a.post("/merge-sessions", object{"name": strings.TrimSpace(m.name)}, &result, func() {
				m.name = ""
				m.sessions = append([]object{result}, m.sessions...)
				a.openMergeSession(str(result, "id"))
			})
		})
		if action(c, "刷新") {
			a.loadMergeSessions()
		}
		if action(c, "待审核") {
			a.goTo("quick")
		}
		if action(c, "发布版本") {
			a.goTo("releases")
		}
	})
	ui.Row(c).FillWidth().Grow(1).MinHeight(0).Gap(14).AlignItems(ui.Stretch).Children(func() {
		ingestSidebar(c, m.sessions, m.session, a.openMergeSession)
		ingestPanel(c.Key(str(m.session, "id")), func() {
			if m.session == nil {
				muted(c, "选择或新建汇总任务")
				return
			}
			filtered := m.filtered()
			// The source form, model controls and filtered rows share one scroll position.
			ui.List(c.Key(m.stage+"/"+m.bucket), nil, len(filtered)+1, func(i int) {
				if i == 0 {
					ui.Column(c).FillWidth().Gap(10).Children(func() {
						a.viewMergeSource(c)
						a.viewIngestRunner(c)
						if len(m.units) > 0 {
							a.viewMergeControls(c, filtered)
						}
					})
					return
				}
				a.viewMergeResult(c, filtered[i-1])
			}).Grow(1).Padding(0, 8, 0, 0).Gap(20).Dividers(1, rule)
		})
	})
}

func (a *nativeApp) viewMergeSource(c *ui.Context) {
	m := &a.ingest.merge
	name := str(m.session, "name")
	var labels []string
	for _, source := range rows(m.session, "sources") {
		labels = append(labels, str(source, "label"))
	}
	running := m.runner.Running && m.runner.SessionID == str(m.session, "id")
	locked := str(m.session, "status") == "committed"
	bar(c, func() {
		ui.Text(c, name).Grow(1).MinWidth(0).SingleLine().Tooltip(name).FontWeight(600)
		if locked {
			return
		}
		if action(c, "选择文件") {
			a.pickIngestFiles("选择汇总来源", false, false, mergeSourceExt, func(f ingestFiles) { m.pickSource(f.files[0]) })
		}
		if action(c, "提取知识库") {
			a.openLocalExtract(func(data []byte) {
				m.pickSource(uploadFile{Field: "file", Name: "知识库提取.zip", Data: data})
				m.label = "本机知识库"
				a.toast("已选好文件，尚未上传")
			})
		}
		if len(labels) > 0 {
			secondaryButton(c, "重新整理").Disabled(running).OnClick(func() { a.reindexMerge(false) })
		}
	})
	if len(labels) > 0 {
		sources := strings.Join(labels, " · ")
		ui.Text(c, sources).SingleLine().Tooltip(sources).TextColor(c.Theme().TextMuted).FontSize(13)
	}
	if locked {
		return
	}
	if m.file.Name != "" {
		bar(c, func() {
			ingestPath(c, m.file.Name)
			secondaryButton(c, "移除").OnClick(m.clearSource)
		})
		bar(c, func() {
			textField(c, &m.label).Grow(1).Placeholder("来源名称").Label("来源名称")
			ingestSelect(c, "资料来源", &m.trust, []string{"member_library", "team_package", "untrusted_external"}, []string{"个人知识库", "团队知识库", "外部资料"})
		})
		bar(c, func() {
			textField(c, &m.contributor).Grow(1).Placeholder("提供者（选填）").Label("提供者")
			ingestCategory(c, &m.category, false)
		})
		primaryButton(c, "上传到团队").Disabled(running || strings.TrimSpace(m.label) == "").OnClick(func() { a.reindexMerge(true) })
	}
}

func (a *nativeApp) viewIngestRunner(c *ui.Context) {
	m := &a.ingest.merge
	pending := 0
	for _, unit := range m.units {
		if str(unit, "status") != "open" {
			continue
		}
		switch str(unit, "ai_status") {
		case "pending", "leased", "failed":
			pending++
		}
	}
	state := m.runner
	here := state.SessionID == str(m.session, "id")
	if pending == 0 && !here {
		return
	}
	bar(c, func() {
		ui.Text(c, fmt.Sprintf("本机模型汇总 · 待处理 %d 项", pending)).FontWeight(600)
		if m.model != "" {
			ui.Text(c, m.model).Grow(1).MinWidth(0).SingleLine().Tooltip(m.model).FontSize(13).TextColor(c.Theme().TextMuted)
		} else {
			ui.Spacer(c)
		}
		secondaryButton(c, "模型设置").Disabled(state.Running).OnClick(a.openLocalConfig)
		if here && state.Running {
			secondaryButton(c, "停止汇总").Disabled(m.stopping).OnClick(func() {
				m.runner = a.svc.StopMergeRunner(a.api.server, state.SessionID, str(a.team, "id"), str(a.user, "id"))
				m.stopping = true
			})
		} else {
			secondaryButton(c, "开始本机汇总").Disabled(pending == 0 || state.Running).OnClick(a.startIngestRunner)
		}
	})
	if here {
		muted(c, fmt.Sprintf("%s · 完成 %d · 修正 %d · 失败 %d", redactTeam(state.Message), state.Completed, state.Repaired, state.Failed))
		if state.Error != "" {
			ui.Text(c, redactTeam(state.Error)).FillWidth().Selectable().TextColor(c.Theme().Danger)
		}
	} else if state.Running {
		muted(c, "正在处理其他任务")
	}
}

func (a *nativeApp) viewMergeControls(c *ui.Context, filtered []object) {
	m := &a.ingest.merge
	path := "/merge-sessions/" + url.PathEscape(str(m.session, "id")) + "/commit"
	buckets := obj(obj(m.session, "stats"), "buckets")
	var ready, direct []string
	for _, unit := range filtered {
		if mergeStage(unit) == "ready" {
			ready = append(ready, str(unit, "id"))
		}
		if mergeDirect(unit) {
			direct = append(direct, str(unit, "id"))
		}
	}
	locked := str(m.session, "status") == "committed"
	bar(c, func() {
		ingestSelect(c, "汇总状态", &m.stage, []string{"all", "manual", "model", "ready", "done"}, []string{"全部状态", "待确认", "待模型处理", "已就绪", "已处理"})
		ids, names := []string{"all"}, []string{"全部分类"}
		for _, key := range []string{"pure_new", "additive_clean", "field_conflict", "entity_ambiguity", "unstructured_note"} {
			if n := num(buckets, key); n > 0 {
				ids = append(ids, key)
				names = append(names, fmt.Sprintf("%s（%d）", label(key), n))
			}
		}
		if ingestSelect(c, "汇总分类", &m.bucket, ids, names) {
			m.stage = "all"
		}
		if !locked && len(ready) > 0 {
			done := func() { m.units = nil; a.openMergeSession(str(m.session, "id")) }
			ui.Spacer(c)
			secondaryButton(c, fmt.Sprintf("提交审核（%d）", len(ready))).OnClick(func() { a.ingestCommit(path, "unit_ids", ready, false, done) })
			if len(direct) > 0 {
				primaryButton(c, fmt.Sprintf("直接入库（%d）", len(direct))).OnClick(func() { a.ingestCommit(path, "unit_ids", direct, true, done) })
			}
		}
	})
	if len(filtered) == 0 {
		muted(c, "此分类下暂无内容")
	}
}

func (a *nativeApp) viewMergeResult(c *ui.Context, unit object) {
	m := &a.ingest.merge
	locked := str(m.session, "status") == "committed"
	ui.Column(c.Key(str(unit, "id"))).Gap(6).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
				ingestCardTitle(c, str(unit, "target_path"), label(str(unit, "bucket"))+" · "+mergeStageLabel(unit))
			})
			if !locked && str(unit, "status") != "committed" {
				secondaryButton(c, "查看 / 编辑").OnClick(func() {
					m.editing = unit
					m.titles = nil
					m.draft = str(unit, "final_content")
					if m.draft == "" {
						m.draft = str(unit, "deterministic_draft")
					}
				})
				if sources := mergeSplitSources(unit); len(sources) > 0 {
					secondaryButton(c, "按来源拆分").OnClick(func() {
						m.editing = unit
						m.titles = map[string]string{}
						for _, src := range sources {
							m.titles[str(src, "source_id")] = str(src, "title")
						}
					})
				}
				if str(unit, "status") != "skipped" {
					secondaryButton(c, "跳过").OnClick(func() { a.resolveMergeUnit(unit, "skip") })
				}
			}
		})
		if stage := mergeStage(unit); stage == "manual" || stage == "model" {
			if len(mergeConflictOptions(unit)) > 0 || mergeHasReasons(unit) {
				panel := ui.Column(c)
				expanded := ui.Local(panel, "conflicts", func() bool { return false })
				panel.Children(func() { ui.Collapsible(c, "冲突与来源", expanded, func() { mergeConflicts(c, unit) }) })
			}
		}
	})
}

func mergeHasReasons(unit object) bool {
	for _, candidate := range rows(unit, "candidates") {
		if len(ingestStrings(candidate["reasons"])) > 0 {
			return true
		}
	}
	return false
}

func mergeConflictOptions(unit object) []object {
	conflicts := rows(unit, "conflicts")
	if choices := rows(obj(unit, "ai_proposal"), "unresolved_choices"); len(choices) > 0 && mergeStage(unit) == "manual" {
		conflicts = choices
	}
	return conflicts
}

func mergeConflicts(c *ui.Context, unit object) {
	for _, conflict := range mergeConflictOptions(unit) {
		ui.Text(c, str(conflict, "section")+" · "+str(conflict, "key")).FontWeight(600)
		ingestMessages(c, conflict)
		for _, option := range rows(conflict, "options") {
			paragraph(c, str(option, "body"))
		}
	}
	for _, candidate := range rows(unit, "candidates") {
		for _, reason := range ingestStrings(candidate["reasons"]) {
			muted(c, reason)
		}
	}
}

func (a *nativeApp) viewMergeUnit(c *ui.Context) {
	m := &a.ingest.merge
	ingestPanel(c, func() {
		path := str(m.editing, "target_path")
		ui.Text(c, path).MaxLines(2).Tooltip(path).FontWeight(600)
		actionName, button := "edit", "保存并确认"
		disabled := false
		if m.titles != nil {
			actionName, button = "split", "确认拆分"
			paragraph(c, "拆分将按各来源原文重建词条，不会保留手动编辑的内容。")
			page(c, func() {
				for _, source := range mergeSplitSources(m.editing) {
					id := str(source, "source_id")
					title := m.titles[id]
					muted(c, str(source, "code")+" · "+str(source, "label"))
					if textField(c.Key(id), &title).Label(str(source, "label")).Changed() {
						m.titles[id] = title
					}
				}
			})
			if _, err := mergeTitles(m.titles); err != nil {
				disabled = true
				muted(c, err.Error())
			}
		} else {
			if len(mergeConflictOptions(m.editing)) > 0 || mergeHasReasons(m.editing) {
				_, h := c.Size()
				ui.Scroll(c).MaxHeight(h*0.26).Padding(0, 8, 0, 0).Gap(6).Children(func() { mergeConflicts(c, m.editing) })
			}
			ui.TextArea(c, &m.draft).Grow(1).MinHeight(0).Label("汇总正文")
			disabled = strings.TrimSpace(m.draft) == ""
		}
		bar(c, func() {
			ui.Spacer(c)
			secondaryButton(c, "取消").OnClick(func() { m.editing = nil; m.titles = nil; m.draft = "" })
			primaryButton(c, button).Disabled(disabled).OnClick(func() { a.resolveMergeUnit(m.editing, actionName) })
		})
	})
}
