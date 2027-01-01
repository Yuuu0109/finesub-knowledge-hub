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
		ui.TextInput(c, &m.name).Grow(1).Label("任务名称").Placeholder("任务名称")
		ui.PrimaryButton(c, "新建").Disabled(strings.TrimSpace(m.name) == "").OnClick(func() {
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
	ui.Row(c).Grow(1).Gap(14).AlignItems(ui.Stretch).Children(func() {
		ui.Scroll(c).Width(172).Gap(8).Children(func() {
			if len(m.sessions) == 0 {
				muted(c, "暂无汇总任务")
			}
			for _, session := range m.sessions {
				id := str(session, "id")
				btn := ui.Button(c.Key(id), "").Padding(10).Justify(ui.Start)
				if str(m.session, "id") == id {
					btn.Border(1, c.Theme().Accent)
				}
				btn.Children(func() {
					ui.Column(c).Gap(5).Grow(1).Children(func() {
						ui.Text(c, str(session, "name")).MaxLines(2).Bold()
						status := label(str(session, "status"))
						if str(session, "status") == "ready" {
							status = "待提交"
						}
						muted(c, fmt.Sprintf("%s · %d 份资料", status, len(rows(session, "sources"))))
					})
				}).OnClick(func() { a.openMergeSession(id) })
			}
		})
		ui.Scroll(c.Key(str(m.session, "id"))).Grow(1).Gap(12).Children(func() {
			if m.session == nil {
				muted(c, "选择或新建汇总任务")
				return
			}
			card(c, func() { a.viewMergeSource(c) })
			a.viewIngestRunner(c)
			if len(m.units) > 0 {
				card(c, func() { a.viewMergeResults(c) })
			}
		})
	})
}

func (a *nativeApp) viewMergeSource(c *ui.Context) {
	m := &a.ingest.merge
	ui.Text(c, str(m.session, "name")).Bold()
	var labels []string
	for _, source := range rows(m.session, "sources") {
		labels = append(labels, str(source, "label"))
	}
	if len(labels) > 0 {
		muted(c, strings.Join(labels, " · "))
	}
	if str(m.session, "status") == "committed" {
		return
	}
	running := m.runner.Running && m.runner.SessionID == str(m.session, "id")
	ui.Row(c).Gap(8).Wrap().Children(func() {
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
			ui.Button(c, "重新整理").Disabled(running).OnClick(func() { a.reindexMerge(false) })
		}
	})
	if m.file.Name != "" {
		bar(c, func() {
			ui.Text(c, m.file.Name).Grow(1)
			ui.Button(c, "移除").OnClick(m.clearSource)
		})
		bar(c, func() {
			ui.TextInput(c, &m.label).Grow(1).Placeholder("来源名称").Label("来源名称")
			ingestSelect(c, "资料来源", &m.trust, []string{"member_library", "team_package", "untrusted_external"}, []string{"个人知识库", "团队知识库", "外部资料"})
		})
		bar(c, func() {
			ui.TextInput(c, &m.contributor).Grow(1).Placeholder("提供者（选填）").Label("提供者")
			ingestCategory(c, &m.category, false)
		})
		ui.PrimaryButton(c, "上传到团队").Disabled(running || strings.TrimSpace(m.label) == "").OnClick(func() { a.reindexMerge(true) })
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
	card(c, func() {
		ui.Text(c, fmt.Sprintf("本机模型汇总 · 待处理 %d 项", pending)).Bold()
		if m.model != "" {
			muted(c, m.model)
		}
		bar(c, func() {
			ui.Button(c, "模型设置").Disabled(state.Running).OnClick(a.openLocalConfig)
			if here && state.Running {
				ui.Button(c, "停止汇总").Disabled(m.stopping).OnClick(func() {
					m.runner = a.svc.StopMergeRunner(a.api.server, state.SessionID, str(a.team, "id"), str(a.user, "id"))
					m.stopping = true
				})
			} else {
				ui.PrimaryButton(c, "开始本机汇总").Disabled(pending == 0 || state.Running).OnClick(a.startIngestRunner)
			}
		})
		if here {
			muted(c, fmt.Sprintf("%s · 完成 %d · 修正 %d · 失败 %d", redactTeam(state.Message), state.Completed, state.Repaired, state.Failed))
			if state.Error != "" {
				paragraph(c, redactTeam(state.Error))
			}
		} else if state.Running {
			muted(c, "正在处理其他任务")
		}
	})
}

func (a *nativeApp) viewMergeResults(c *ui.Context) {
	m := &a.ingest.merge
	path := "/merge-sessions/" + url.PathEscape(str(m.session, "id")) + "/commit"
	buckets := obj(obj(m.session, "stats"), "buckets")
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
	})
	filtered := m.filtered()
	if len(filtered) == 0 {
		muted(c, "此分类下暂无内容")
		return
	}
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
	if !locked && len(ready) > 0 {
		done := func() { m.units = nil; a.openMergeSession(str(m.session, "id")) }
		bar(c, func() {
			ui.Button(c, fmt.Sprintf("提交审核（%d）", len(ready))).OnClick(func() { a.ingestCommit(path, "unit_ids", ready, false, done) })
			if len(direct) > 0 {
				ui.PrimaryButton(c, fmt.Sprintf("直接入库（%d）", len(direct))).OnClick(func() { a.ingestCommit(path, "unit_ids", direct, true, done) })
			}
		})
	}
	ui.List(c.Key(m.stage+"/"+m.bucket), nil, len(filtered), func(i int) {
		unit := filtered[i]
		ui.Column(c.Key(str(unit, "id"))).Gap(6).Children(func() {
			ingestCardTitle(c, str(unit, "target_path"), label(str(unit, "bucket"))+" · "+mergeStageLabel(unit))
			if !locked && str(unit, "status") != "committed" {
				ui.Row(c).Wrap().Gap(8).Children(func() {
					ui.Button(c, "查看 / 编辑").OnClick(func() {
						m.editing = unit
						m.titles = nil
						m.draft = str(unit, "final_content")
						if m.draft == "" {
							m.draft = str(unit, "deterministic_draft")
						}
					})
					if sources := mergeSplitSources(unit); len(sources) > 0 {
						ui.Button(c, "按来源拆分").OnClick(func() {
							m.editing = unit
							m.titles = map[string]string{}
							for _, src := range sources {
								m.titles[str(src, "source_id")] = str(src, "title")
							}
						})
					}
					if str(unit, "status") != "skipped" {
						ui.Button(c, "跳过").OnClick(func() { a.resolveMergeUnit(unit, "skip") })
					}
				})
			}
			if stage := mergeStage(unit); stage == "manual" || stage == "model" {
				mergeConflicts(c, unit)
			}
		})
	}).MaxHeight(462).Gap(14)
}

func mergeConflicts(c *ui.Context, unit object) {
	conflicts := rows(unit, "conflicts")
	if choices := rows(obj(unit, "ai_proposal"), "unresolved_choices"); len(choices) > 0 && mergeStage(unit) == "manual" {
		conflicts = choices
	}
	for _, conflict := range conflicts {
		ui.Text(c, str(conflict, "section")+" · "+str(conflict, "key")).Bold()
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
	page(c, func() {
		card(c, func() {
			ui.Text(c, str(m.editing, "target_path")).Bold()
			actionName, button := "edit", "保存并确认"
			disabled := false
			if m.titles != nil {
				actionName, button = "split", "确认拆分"
				paragraph(c, "拆分将按各来源原文重建词条，不会保留手动编辑的内容。")
				for _, source := range mergeSplitSources(m.editing) {
					id := str(source, "source_id")
					title := m.titles[id]
					muted(c, str(source, "code")+" · "+str(source, "label"))
					if ui.TextInput(c.Key(id), &title).Label(str(source, "label")).Changed() {
						m.titles[id] = title
					}
				}
				if _, err := mergeTitles(m.titles); err != nil {
					disabled = true
					muted(c, err.Error())
				}
			} else {
				mergeConflicts(c, m.editing)
				ui.TextArea(c, &m.draft).Height(300).Label("汇总正文")
				disabled = strings.TrimSpace(m.draft) == ""
			}
			bar(c, func() {
				ui.Button(c, "取消").OnClick(func() { m.editing = nil; m.titles = nil; m.draft = "" })
				ui.PrimaryButton(c, button).Disabled(disabled).OnClick(func() { a.resolveMergeUnit(m.editing, actionName) })
			})
		})
	})
}
