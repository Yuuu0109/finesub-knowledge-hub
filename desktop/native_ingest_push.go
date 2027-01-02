package main

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
)

func (a *nativeApp) loadReceipts(n int, show bool) {
	api := a.api
	s := &a.ingest.submission
	var incoming ingestReceipts
	a.task("正在读取发布回执", func() error {
		if err := api.call("GET", "/contributions/receipts?page="+strconv.Itoa(n), nil, &incoming); err != nil {
			return err
		}
		if incoming.Page != n || incoming.Items == nil || incoming.More == nil {
			return errors.New("服务器返回的发布回执格式不兼容")
		}
		return nil
	}, func(err error) {
		if err != nil {
			if statusOf(err) == 404 || statusOf(err) == 405 {
				s.pushAvailable = false
				if s.mode == "local" && s.preview == nil {
					a.chooseContributionMode("file")
				}
				a.toast("团队服务尚不支持发布回执，请升级服务端后再投稿本机词条")
			} else {
				a.fail(err)
			}
			return
		}
		s.pushAvailable = canShareProfile(s.profile)
		s.receipts = incoming
		s.receiptsOpen = show
	})
}

func (a *nativeApp) loadPushEntries() {
	s := &a.ingest.submission
	if !s.pushAvailable {
		return
	}
	a.discardIngestPush()
	svc := a.svc
	var next PushList
	a.run("正在读取可分享的本机词条", func() error {
		var err error
		next, err = svc.ListStructuredPush()
		return err
	}, func() { s.list = next })
}

func (a *nativeApp) viewPushPicker(c *ui.Context) {
	s := &a.ingest.submission
	bar(c, func() {
		textField(c, &s.filter).Grow(1).Label("搜索可分享词条").Placeholder("搜索词条或分类")
		muted(c, fmt.Sprintf("已选 %d / %d", len(s.picked), len(s.list.Entries)))
		if action(c, "清空选择") {
			clear(s.picked)
		}
		if action(c, "刷新词条") {
			a.loadPushEntries()
		}
	})
	if s.list.ID == "" {
		return
	}
	var visible []PushEntry
	term := strings.ToLower(strings.TrimSpace(s.filter))
	for _, entry := range s.list.Entries {
		if term == "" || strings.Contains(strings.ToLower(entry.Title), term) || strings.Contains(label(entry.Category), term) {
			visible = append(visible, entry)
		}
	}
	if len(visible) == 0 {
		muted(c, "没有符合条件的可分享词条")
	} else {
		ui.List(c.Key(term), nil, len(visible), func(i int) {
			row := visible[i]
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(12).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Children(func() {
					ingestCheck(c, s.picked, row.Key, row.Title, !s.picked[row.Key] && len(s.picked) >= sourceMaxFiles)
				})
				muted(c, label(row.Category))
			})
		}).Grow(1).MinHeight(0).Gap(14).Dividers(1, rule).Padding(6)
	}
	if len(s.picked) >= sourceMaxFiles {
		muted(c, "每次最多选 2,000 条。")
	}
	if s.list.SkippedLegacy+s.list.SkippedNodes+s.list.SkippedSubjects > 0 {
		muted(c, fmt.Sprintf("已跳过 %d 个词条、%d 个节点、%d 项旧版内容。", s.list.SkippedSubjects, s.list.SkippedNodes, s.list.SkippedLegacy))
	}
	muted(c, "预览只发送所选词条的可分享内容和证据摘要，私人资料与数据库留在本机。")
}

func receiptBindable(row object) bool {
	return str(row, "status") == "published" && str(row, "release_id") != "" && str(row, "id") != ""
}

func (a *nativeApp) bindReceipt(row object) {
	if !receiptBindable(row) {
		return
	}
	id := str(row, "id")
	a.confirm("绑定到本机", "请先退出 Nonoka X。将把「"+str(row, "path")+"」的团队节点编号绑定到本机词条。有新绑定时会切换到副本，保留原库和本机改动。", func() {
		var result ReceiptResult
		svc, server := a.svc, a.api.server
		a.run("正在绑定发布回执", func() error {
			var err error
			result, err = svc.BindStructuredReceipt(server, id)
			return err
		}, func() {
			s := &a.ingest.submission
			msg := "没有新绑定，当前库未切换。"
			if !result.Unchanged {
				msg = fmt.Sprintf("已绑定 %d 个节点、%d 项内容，已切换到副本。", result.Nodes, result.Items)
				a.discardIngestPush()
				if s.mode == "local" {
					s.preview, s.frozen, s.uncertain = nil, uploadForm{}, false
				}
			}
			if result.Changed > 0 {
				msg += fmt.Sprintf("保留了 %d 处本机改动。", result.Changed)
			}
			s.bound[id] = msg
		})
	})
}

func (a *nativeApp) viewReceipts(c *ui.Context) {
	s := &a.ingest.submission
	receipts := s.receipts
	bar(c, func() {
		heading(c, "发布回执")
		ui.Spacer(c)
		if action(c, "刷新") {
			a.loadReceipts(1, true)
		}
		if action(c, "返回提交") {
			s.receiptsOpen = false
			if s.mode == "local" && s.list.ID == "" && s.preview == nil {
				a.loadPushEntries()
			}
		}
	})
	if len(receipts.Items) == 0 {
		muted(c, "暂无投稿记录")
	}
	ui.List(c.Key(receipts.Page), nil, len(receipts.Items), func(i int) {
		row := receipts.Items[i]
		card(c, func() {
			message := s.bound[str(row, "id")]
			bar(c, func() {
				ingestPath(c, str(row, "path")).FontWeight(600)
				if receiptBindable(row) && message == "" {
					secondaryButton(c, "绑定到本机").OnClick(func() { a.bindReceipt(row) })
				}
			})
			status := label(str(row, "status"))
			switch str(row, "status") {
			case "published":
				status = "已发布"
			case "approved":
				status = "已通过，待发布"
			case "superseded":
				status = "已被新修订替代"
			}
			if id := str(row, "release_id"); id != "" {
				status += " · 版本 " + ingestShort(id)
			}
			muted(c, str(row, "created_at")+" · "+status)
			if message != "" {
				paragraph(c, message)
			}
		})
	}).Grow(1).Gap(10)
	ingestPager(c, receipts.Page, receipts.More != nil && *receipts.More, func(n int) { a.loadReceipts(n, true) })
}

// Keep the wire labels indexed: many thousands of links can refer to one long
// node name. Both the review page and the contribution preview use this view.
func ingestSummary(c *ui.Context, summary object) {
	if summary == nil {
		return
	}
	muted(c, fmt.Sprintf("%d 个节点 · %d 项内容 · %d 条证据摘要", num(summary, "nodes"), num(summary, "items"), num(summary, "claims")))
	words, links := rows(summary, "misheard"), rows(summary, "links")
	total := len(words) + len(links)
	if total == 0 {
		return
	}
	panel := ui.Column(c)
	expanded := ui.Local(panel, "expanded", func() bool { return total <= 6 })
	n := ui.Local(panel, "page", func() int { return 1 })
	panel.Children(func() {
		ui.Collapsible(c, fmt.Sprintf("误听词 %d 条 · 内部关系 %d 条", len(words), len(links)), expanded, func() {
			muted(c, "只增补缺少的内容，保留已有设置。新增误听词默认关闭模糊匹配。")
			name := func(id string) string { return strings.TrimSpace("#" + id + " " + str(obj(summary, "labels"), id)) }
			for i := (*n - 1) * 25; i < min(*n*25, total); i++ {
				if i < len(words) {
					row := words[i]
					paragraph(c, name(str(row, "node"))+"  误听词  "+str(row, "value"))
				} else {
					row := links[i-len(words)]
					rel := str(row, "rel")
					switch rel {
					case "see_also":
						rel = "另见"
					case "supersedes":
						rel = "取代"
					case "part_of":
						rel = "属于"
					}
					paragraph(c, name(str(row, "source"))+"  "+rel+"  "+name(str(row, "target")))
				}
			}
			ingestPager(c, *n, *n*25 < total, func(page int) { *n = page })
		})
	})
}

func (a *nativeApp) viewContributionPreview(c *ui.Context) {
	s := &a.ingest.submission
	data := s.preview
	items := rows(data, "items")
	bar(c, func() {
		heading(c, "核对差异")
		ui.Spacer(c)
		secondaryButton(c, "调整提交").OnClick(func() {
			s.preview = nil
			s.frozen = uploadForm{}
			s.seed = false
			s.checksum = ""
			s.uncertain = false
		})
	})
	origin, summary := obj(data, "origin"), obj(data, "summary")
	muted(c, fmt.Sprintf("%s  %s  ·  新增 %d  ·  修改 %d  ·  删除 %d  ·  已跳过 %d 项重复内容", str(origin, "format"), str(origin, "profile"), num(summary, "new"), num(summary, "changed"), num(summary, "deleted"), num(data, "duplicates")))
	if len(items) == 0 {
		muted(c, "没有新变化，无需提交。")
	}
	if s.grouped() {
		muted(c, "关联提案须整组提交，每项均须通过预检。")
	}
	ui.List(c, nil, len(items)+1, func(i int) {
		if i == 0 {
			if evidence := str(data, "evidence"); evidence != "" {
				paragraph(c, evidence)
			} else if s.source != "" {
				paragraph(c, s.source)
			}
			ingestMessages(c, data)
			return
		}
		item := items[i-1]
		card(c, func() {
			ingestCheck(c, s.chosen, str(item, "stamp"), label(str(item, "action"))+" · "+str(item, "path"), s.grouped() || len(ingestStrings(item["errors"])) > 0 || s.uncertain)
			ingestMessages(c, item)
			ingestSummary(c, obj(item, "push_summary"))
			diffs := rows(item, "rows")
			panel := ui.Column(c)
			expanded := ui.Local(panel, "diff", func() bool { return len(items) <= 3 })
			panel.Children(func() {
				ui.Collapsible(c, fmt.Sprintf("%d 处变化", len(diffs)), expanded, func() {
					for _, row := range diffs {
						muted(c, str(row, "section"))
						if old := str(row, "before"); old != "" {
							ui.Text(c, "− "+old).TextColor(c.Theme().Danger).Selectable()
						}
						if updated := str(row, "after"); updated != "" {
							ui.Text(c, "+ "+updated).TextColor(c.Theme().Success).Selectable()
						}
					}
				})
			})
		})
	}).Grow(1).Gap(10)
	if a.admin() && yes(data, "can_seed") {
		if strings.TrimSpace(s.source) == "" {
			muted(c, "接入历史基准前，请点“调整提交”填写历史版本出处。")
		}
		ui.Checkbox(c, &s.seed, "我确认历史正式包已经团队审核，接入后免于逐条重审").Disabled(strings.TrimSpace(s.source) == "" || s.uncertain)
		if s.seed {
			textField(c, &s.checksum).Placeholder("历史发布记录中独立保存的 SHA-256")
		}
	}
	if s.uncertain {
		muted(c, "请先查询提交结果。若未收到，调整后重新预览。结构化投稿可用原标识重试。")
	}
	if ids := s.eligible(); len(ids) > 0 {
		bar(c, func() {
			if !s.uncertain {
				ingestToggleAll(c, "全选可提交项", s.chosen, ids)
			}
			ui.Spacer(c)
			title := "提交审核"
			if s.seed {
				title = "校验并接入历史基准"
			}
			if s.uncertain && s.mode == "local" {
				if action(c, "查询回执") {
					a.loadReceipts(1, true)
				}
				title = "重试原投稿"
			}
			disabled := len(s.chosen) == 0 || s.uncertain && s.mode != "local" || s.seed && (len(s.chosen) != len(items) || len(strings.TrimSpace(s.checksum)) != 64)
			primaryButton(c, fmt.Sprintf("%s · %d", title, len(s.chosen))).Disabled(disabled).OnClick(a.submitContribution)
		})
	}
}
