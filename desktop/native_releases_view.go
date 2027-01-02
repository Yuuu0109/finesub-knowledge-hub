package main

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/egoist/mygo/ui"
)

func (a *nativeApp) viewReleases(c *ui.Context) {
	r := &a.releases
	page(c, func() {
		bar(c, func() {
			pageTitle(c, "团队版本")
			ui.Spacer(c)
			if r.processing() {
				if r.paused {
					muted(c, "状态读取失败，点击刷新继续。")
				} else {
					muted(c, "正在生成发布包…")
				}
			}
			if buttonIcon(c, standardControl(secondaryButton(c, "")), "rotate-cw", "刷新").Clicked() {
				a.refreshReleases()
			}
		})
		if r.problem != "" {
			ui.Text(c, r.problem).TextColor(c.Theme().Danger)
		}
		for _, item := range r.history {
			if yes(item, "current") {
				card(c, func() {
					heading(c, "当前版本 · "+str(item, "name"))
					muted(c, fmt.Sprintf("%d 个词条 · %d 项变化", num(item, "count"), len(rows(obj(item, "report"), "delta"))))
					a.releaseActions(c, item, true)
					if releasePackage(item, a.team).Independent {
						if action(c, "核对手上的团队包") {
							a.checkPackage()
						}
						if r.checked != "" {
							paragraph(c, r.packageMatch())
						}
					}
				})
			}
		}
		ui.Row(c).FillWidth().Gap(10).Children(func() {
			title := r.local.ActiveLabel
			if title == "" {
				title = "未找到知识库"
			}
			ui.Text(c, "本机 Nonoka · "+title).FontSize(13).TextColor(c.Theme().TextMuted).Grow(1).SingleLine().Tooltip(title)
			if r.local.HasUnsavedEdits {
				localTag(c, "有未同步改动", true)
			}
			for _, s := range r.local.Slots {
				if s.Name == "personal" && !s.Active && action(c, "切回个人库") {
					a.applyRelease(nil)
				}
			}
			if action(c, "管理知识库") {
				a.goTo("local")
			}
		})
		if a.admin() {
			a.viewCandidates(c)
		}
		heading(c, fmt.Sprintf("历史发布  ·  %d", len(r.history)))
		if len(r.history) == 0 && a.busy == "" {
			muted(c, "还没有发布版本")
		}
		for _, item := range r.history {
			card(c.Key(str(item, "id")), func() { a.releaseHistory(c, item) })
		}
	})
	if r.publishing && a.admin() {
		a.publishDialog(c)
	}
}
func (a *nativeApp) releaseActions(c *ui.Context, item object, latest bool) {
	r := &a.releases
	report := obj(item, "report")
	block := releaseBlocker(item)
	if str(item, "status") == "ready" {
		bar(c, func() {
			// The current release uses full-size actions, history rows are compact.
			releaseAction := func(icon, title string) bool {
				b := secondaryButton(c, "")
				if latest {
					standardControl(b)
				}
				return buttonIcon(c, b, icon, title).Clicked()
			}
			var b ui.Element
			if latest {
				b = buttonIcon(c, standardControl(primaryButton(c, "")), "download", "一键替换到本机 Nonoka")
			} else {
				b = secondaryButton(c, "替换到本机 Nonoka")
			}
			if b.Disabled(block != "").Clicked() {
				a.applyRelease(item)
			}
			if r.local.HasLiveDB && num(item, "count") > 0 && !yes(report, "native_import_requires_compat_tool") && releaseHash.MatchString(str(report, "sha256")) && releaseAction("merge", "合并到本机") {
				a.openTeamMerge(releasePackage(item, a.team))
			}
			text := "下载知识库包"
			if yes(report, "native_import_requires_compat_tool") {
				text = "下载兼容知识库包"
			} else if str(report, "distribution") == "independent-package" {
				text = "校验并下载独立包"
			}
			if releaseAction("download", text) {
				a.downloadRelease(item, false)
			}
			if yes(report, "nonoka_ready") && releaseAction("download", "下载 Nonoka 包") {
				a.downloadRelease(item, true)
			}
			if a.admin() && !latest {
				if action(c, "下载归档") {
					api, id, svc := a.api, str(item, "id"), a.svc
					a.run("正在下载归档", func() error {
						data, name, err := api.download("/releases/" + url.PathEscape(id) + "/download?archive=true")
						if err != nil {
							return err
						}
						_, err = svc.SaveDownload(name, data)
						return err
					}, nil)
				}
				if !yes(item, "current") && secondaryButton(c, "回退到此版本").Disabled(r.processing() || r.problem != "").Clicked() {
					a.startPublish(item)
				}
			}
		})
		if block != "" {
			muted(c, block)
		}
	}
	if a.admin() && str(item, "status") == "failed" && str(item, "job_id") != "" && action(c, "重试生成") {
		a.post("/jobs/"+url.PathEscape(str(item, "job_id"))+"/retry", object{}, nil, a.refreshReleases)
	}
}

func (a *nativeApp) releaseHistory(c *ui.Context, item object) {
	r := &a.releases
	report, id := obj(item, "report"), str(item, "id")
	ui.Row(c).FillWidth().Gap(10).Children(func() {
		name := str(item, "name")
		ui.Text(c, name).FontSize(16).FontWeight(600).MaxLines(2).Shrink(1).Tooltip(name)
		if yes(item, "current") {
			localTag(c, "当前正式版本", false)
		} else {
			muted(c, label(str(item, "status")))
		}
		if str(item, "rollback_of") != "" {
			muted(c, "回退版本")
		}
		muted(c, id[:min(len(id), 8)])
		ui.Spacer(c)
		if action(c, "版本详情") {
			if r.expanded == id {
				r.expanded = ""
			} else {
				r.expanded = id
			}
		}
	})
	meta := fmt.Sprintf("%d 条知识 · %d 项变更", num(item, "count"), len(rows(report, "delta")))
	if date := localTimestamp(str(item, "created_at")); date != "" {
		meta = date + " · " + meta
	}
	muted(c, meta)
	if notes := str(item, "notes"); notes != "" {
		paragraph(c, notes)
	}
	for _, msg := range releaseReasons(report, "errors") {
		ui.Text(c, msg).TextColor(c.Theme().Danger)
	}
	if r.expanded == id {
		paragraph(c, "版本号  "+id+"\n上一版本  "+str(item, "parent_id")+"\n"+str(item, "profile")+"  "+str(obj(report, "native"), "engine"))
		for _, field := range []string{"sha256", "nonoka_bundle_sha256"} {
			if hash := str(report, field); hash != "" {
				paragraph(c, field+"   "+hash)
			}
		}
		for _, file := range releaseReasons(obj(report, "native"), "style_migrations") {
			ui.Text(c, "需人工核对风格迁移 · "+file).TextColor(c.Theme().Warning)
		}
		for _, msg := range releaseReasons(report, "warnings") {
			ui.Text(c, msg).TextColor(c.Theme().Warning)
		}
		for _, delta := range rows(report, "delta") {
			muted(c, label(str(delta, "operation"))+"  "+str(delta, "path"))
		}
	}
	a.releaseActions(c, item, false)
}

func (a *nativeApp) viewCandidates(c *ui.Context) {
	r := &a.releases
	card(c, func() {
		available := 0
		for _, item := range r.candidates {
			if len(releaseReasons(item, "blockers")) == 0 {
				available++
			}
		}
		bar(c, func() {
			heading(c, fmt.Sprintf("待发布变更  ·  %d", len(r.candidates)))
			all := available > 0 && len(r.selected) == available
			if ui.Checkbox(c, &all, "全选可发布项").Disabled(available == 0).Changed() {
				r.selectGroup(nil, all)
			}
			ui.Spacer(c)
			if secondaryButton(c, fmt.Sprintf("创建发布 · %d", len(r.selected))).Disabled(r.processing() || len(r.selected) == 0 || r.problem != "").Clicked() {
				a.startPublish(nil)
			}
		})
		if len(r.candidates) == 0 && action(c, "前往审核") {
			a.goTo("entries", "pending")
		}
		ui.Column(c).FillWidth().Dividers(1, rule).Gap(1).Children(func() {
			for _, item := range r.candidates {
				id, group := str(item, "id"), str(item, "group_id")
				reasons := releaseReasons(item, "blockers")
				checked := r.selected[id]
				ui.Column(c.Key(id)).FillWidth().Gap(6).Padding(8, 0).Children(func() {
					ui.Row(c).FillWidth().Gap(12).Children(func() {
						title := str(item, "title")
						if ui.Checkbox(c, &checked, title).Grow(1).Tooltip(title).Disabled(len(reasons) > 0).Changed() {
							r.selectGroup(item, checked)
						}
						var details []string
						if category := str(item, "category"); category != "" {
							details = append(details, label(category))
						}
						if n := num(item, "number"); n > 0 {
							details = append(details, fmt.Sprintf("v%d", n))
						}
						if group != "" {
							details = append(details, "关联变更组")
						}
						if len(details) > 0 {
							muted(c, strings.Join(details, " · "))
						}
						if str(item, "operation") == "delete" {
							ui.Text(c, "拟删除").TextColor(c.Theme().Danger)
						}
					})
					if summary := obj(item, "push_summary"); summary != nil {
						muted(c, fmt.Sprintf("结构化投稿 · %d 项 · %d 个误听词 · %d 条关联", num(summary, "items"), num(summary, "misheard_count"), num(summary, "links_count")))
					}
					if len(reasons) > 0 {
						bar(c, func() {
							ui.Text(c, strings.Join(reasons, "、")).Grow(1).MinWidth(150).TextColor(c.Theme().Warning)
							query := "group_id=" + url.QueryEscape(group)
							if action(c, "处理此项") {
								a.goTo("review", str(item, "entry_id"), query)
							}
							for _, link := range rows(item, "related") {
								title := "审核 " + str(link, "title")
								if str(link, "status") != "approved" && secondaryButton(c, title).MaxWidth(230).Tooltip(title).Clicked() {
									a.goTo("review", str(link, "entry_id"), query)
								}
							}
						})
					}
				})
			}
		})
	})
}

func (a *nativeApp) publishDialog(c *ui.Context) {
	r := &a.releases
	close := func() {
		if a.busy == "" {
			r.publishing = false
		}
	}
	title, button := "创建发布", "确认发布"
	if r.rollback != nil {
		title, button = "回退预览", "确认回退"
	}
	_, h := c.Size()
	nativeDialog(c, title, 660, close, func() {
		ui.Scroll(c).Gap(10).MaxHeight(h - 220).Shrink(1).Children(func() {
			if r.rollback != nil {
				if yes(r.preview, "compensating") {
					paragraph(c, "回退将生成补偿修订并保留历史版本。")
				}
				for _, change := range rows(r.preview, "items") {
					heading(c, label(str(change, "operation"))+"  "+str(change, "path"))
					if yes(change, "native_extras_changed") {
						muted(c, "内部关系或误听词发生变化")
					}
					paragraph(c, "回退前\n"+str(change, "before")+"\n回退后\n"+str(change, "after"))
				}
			} else {
				paragraph(c, fmt.Sprintf("已选择 %d 项变更", len(r.selected)))
				for _, item := range r.candidates {
					if !r.selected[str(item, "id")] {
						continue
					}
					title := fmt.Sprintf("%s  ·  v%d", str(item, "path"), num(item, "number"))
					if str(item, "operation") == "delete" {
						title = "拟删除  " + title
					}
					paragraph(c, title)
					if summary := obj(item, "push_summary"); summary != nil {
						ingestSummary(c, summary)
					}
				}
			}
			textField(c, &r.name).Label("版本名称").Placeholder("版本名称").FillWidth()
			notesLabel := "发布说明"
			if r.rollback != nil {
				notesLabel = "回退原因"
			}
			ui.TextArea(c, &r.notes).Label(notesLabel).Placeholder(notesLabel).Height(95).FillWidth()
			if r.rollback == nil && r.hasPush() {
				ui.Checkbox(c, &r.exception, "为结构化投稿记录共享例外")
				if r.exception {
					textField(c, &r.reason).Placeholder("填写允许本次共享的理由").FillWidth()
				}
			}
		})
		bar(c, func() {
			ui.Spacer(c)
			if action(c, "取消") {
				close()
			}
			if primary(c, button) {
				a.publishRelease()
			}
		})
	})
}
