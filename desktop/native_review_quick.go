package main

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
)

type reviewChange struct{ Part, Before, After, Section string }
type reviewCard struct {
	reviewEntry
	reviewChange
	Topic, Context, Citation string
}
type reviewPrevious struct {
	ID   string
	Card reviewCard
}
type reviewDeck struct {
	Items       []reviewCard
	Done, Total int
	Previous    *reviewPrevious
	explain     bool
	reason      string
}

func reviewChoice(value string) string {
	switch value {
	case "ok":
		return "正确"
	case "issue":
		return "有问题"
	case "unsure":
		return "不确定"
	}
	return value
}

func reviewPair(c *ui.Context, row reviewChange) {
	kind := "修改"
	if row.After == "" {
		kind = "删除"
	} else if row.Before == "" {
		kind = "新增"
	}
	side := func(caption, text string, background, labelColor ui.Color) {
		ui.Column(c).Grow(1).Basis(0).Gap(6).Radius(8).Padding(12).Background(background).Children(func() {
			ui.Text(c, caption).FontSize(12).FontWeight(600).TextColor(labelColor)
			entryBody(ui.Text(c, text)).FillWidth().Selectable()
		})
	}
	ui.Column(c).Gap(6).Children(func() {
		ui.Text(c, reviewMeta(row.Section, kind)).FontWeight(600).TextColor(inkSecondary)
		ui.Row(c).Gap(10).AlignItems(ui.Stretch).Children(func() {
			if row.Before != "" {
				side("原内容", row.Before, surfaceSoft, c.Theme().TextMuted)
			}
			if row.After != "" {
				proposed := "拟改为"
				if row.Before == "" {
					proposed = "拟新增"
				}
				side(proposed, row.After, successSoft, c.Theme().Success)
			}
		})
	})
}

func (deck *reviewDeck) prioritize(card reviewCard) {
	for i, item := range deck.Items {
		if item.ID == card.ID && item.Part == card.Part {
			copy(deck.Items[1:i+1], deck.Items[:i])
			deck.Items[0] = item
			break
		}
	}
}

func (a *nativeApp) loadReviewDeck(first *reviewCard) {
	var d reviewDeck
	a.reviewRead(func(api teamAPI) error { return api.call("GET", "/quick/cards", nil, &d) }, func() {
		if first != nil {
			d.prioritize(*first)
		}
		a.review.deck = d
	})
}

func (a *nativeApp) answerReview(choice string) {
	r := &a.review
	d := &r.deck
	if a.admin() || r.request != nil || r.problem != "" || a.busy != "" || len(d.Items) == 0 {
		return
	}
	card := d.Items[0]
	if choice == "skip" {
		if len(d.Items) < 2 {
			return
		}
		d.Items = append(d.Items[1:], card)
		d.reason = ""
		d.explain = false
		return
	}
	reason := strings.TrimSpace(d.reason)
	if choice == "ok" {
		reason = ""
	}
	if utf8.RuneCountInString(reason) > 200 {
		a.toast("建议最多 200 字")
		return
	}
	api := a.api
	body := object{"revision_id": card.ID, "part": card.Part, "choice": choice, "reason": reason}
	var result struct{ ID string }
	a.task("提交审核", func() error { return api.call("POST", "/quick/vote", body, &result) }, func(err error) {
		if err != nil {
			r.problem = redactTeam(err.Error())
			a.fail(err)
			return
		}
		d.Previous = &reviewPrevious{ID: result.ID, Card: card}
		d.Items = d.Items[1:]
		d.Done++
		d.reason = ""
		d.explain = false
		if len(d.Items) == 0 {
			a.loadReviewDeck(nil)
		}
	})
}

func (a *nativeApp) undoReview() {
	r := &a.review
	last := r.deck.Previous
	if a.admin() || last == nil || r.request != nil || a.busy != "" {
		return
	}
	api := a.api
	a.task("撤回判断", func() error { return api.call("POST", "/quick/undo", object{"id": last.ID}, nil) }, func(err error) {
		if err != nil {
			if statusOf(err) == 404 || statusOf(err) == 409 {
				r.deck.Previous = nil
			}
			r.problem = redactTeam(err.Error())
			a.fail(err)
			return
		}
		r.deck.Previous = nil
		a.toast("已撤回上一题")
		a.loadReviewDeck(&last.Card)
	})
}

func (a *nativeApp) reviewDeckView(c *ui.Context) {
	r := &a.review
	deck := &r.deck
	disabled := r.request != nil || a.busy != "" || r.problem != ""
	ui.Column(c).Grow(1).Gap(12).MaxWidth(850).FillWidth().AlignSelf(ui.Center).Disabled(a.busy != "").Children(func() {
		bar(c, func() {
			heading(c, "快速审核")
			muted(c, fmt.Sprintf("已答 %d / %d", deck.Done, deck.Total))
			ui.Spacer(c)
			if secondaryButton(c, "撤回上一题   Z").Disabled(disabled || deck.Previous == nil).Clicked() {
				a.undoReview()
			}
			if action(c, "返回团队库") {
				a.goTo("entries")
			}
			if action(c, "刷新") {
				a.loadReviewDeck(nil)
			}
		})
		// Register the plain-key commands only while no text field handles input.
		// Native modal focus blocks shortcuts on the underlying context.
		typing := false
		if len(deck.Items) > 0 {
			card := deck.Items[0]
			ui.Scroll(c.Key(card.ID + "/" + card.Part)).Shrink(1).MinHeight(100).Children(func() {
				reviewPaper(c).Children(func() {
					topic := card.Topic
					if topic == "" {
						topic = label(card.Category)
					}
					ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
						ui.Column(c).Grow(1).Shrink(1).Gap(4).Children(func() {
							reviewCaption(c, reviewMeta(topic, card.versionLabel()))
							ui.Text(c, card.Title).FontSize(17).FontWeight(600).MaxLines(2).Tooltip(card.Title)
						})
						if action(c, "查看全文") {
							a.goTo("review", card.EntryID)
						}
					})
					if card.Context != "" {
						muted(c, card.Context)
					}
					reviewPair(c, card.reviewChange)
					if card.Citation != "" {
						paragraph(c, card.Citation)
					}
					if card.Source != "" {
						paragraph(c, "来源 · "+card.Source)
					} else {
						muted(c, "未附证据")
					}
				})
			})
			prompt := "有疑问？选填原因或建议"
			if deck.explain {
				prompt = "收起说明"
			}
			bar(c, func() {
				if action(c, prompt) {
					deck.explain = !deck.explain
				}
				ui.Spacer(c)
				if secondaryButton(c, "跳过   S").Disabled(disabled || len(deck.Items) < 2).Clicked() {
					a.answerReview("skip")
				}
			})
			if deck.explain {
				bar(c, func() {
					for _, tag := range []string{"译名不一致", "需要出处", "语境不符"} {
						if action(c, tag) {
							deck.reason = tag
						}
					}
				})
				field := textField(c, &deck.reason).Label("原因或修改建议").Placeholder("也可以直接写建议（选填）")
				typing = field.Focused() || field.Composing()
			}
			ui.Row(c).Gap(8).Children(func() {
				for i, choice := range []string{"ok", "issue", "unsure"} {
					title := fmt.Sprintf("%s   %d", reviewChoice(choice), i+1)
					if secondaryButton(c, title).Grow(1).Basis(0).Height(44).Disabled(disabled).Clicked() {
						a.answerReview(choice)
					}
				}
			})
		} else if !disabled {
			heading(c, "暂无待审内容")
			if action(c, "提交改动") {
				a.goTo("contribute")
			}
			if action(c, "发布版本") {
				a.goTo("releases")
			}
		}
		if !disabled && !typing && a.dialog.yes == nil {
			switch {
			case c.Shortcut(0, ui.Key1):
				a.answerReview("ok")
			case c.Shortcut(0, ui.Key2):
				a.answerReview("issue")
			case c.Shortcut(0, ui.Key3):
				a.answerReview("unsure")
			case c.Shortcut(0, ui.KeyS):
				a.answerReview("skip")
			case c.Shortcut(0, ui.KeyZ):
				a.undoReview()
			}
		}
	})
}

type reviewTriageRow struct {
	reviewEntry
	Stamp              string
	Risks, Errors      []string
	OK, Issue, Unsure  int
	Rows               []reviewChange
	Comments           []reviewVote
	expanded, selected bool
}
type reviewTriage struct {
	Total, Risk, Count int
	Items              []reviewTriageRow
	scope              string
	page               int
	returning, reason  string
	editing            *reviewTriageRow
}

func (row *reviewTriageRow) approvable() bool {
	return row.ID != "" && row.Stamp != "" && len(row.Errors) == 0 && !slices.Contains(row.Risks, "发布基线冲突")
}
func (row *reviewTriageRow) selectable() bool { return row.approvable() && len(row.Risks) == 0 }
func (row *reviewTriageRow) target() object   { return object{"id": row.ID, "stamp": row.Stamp} }
func (t *reviewTriage) chosen() ([]object, int) {
	var chosen []object
	count := 0
	for _, row := range t.Items {
		if row.selectable() {
			count++
			if row.selected {
				chosen = append(chosen, row.target())
			}
		}
	}
	return chosen, count
}

func (a *nativeApp) loadTriage(scope string, page int) {
	if !a.admin() {
		return
	}
	t := &a.review.triage
	data := reviewTriage{scope: scope, page: max(1, page)}
	if t.scope == "" {
		t.scope = scope
		t.page = data.page
	}
	a.reviewRead(func(api teamAPI) error {
		return api.call("GET", fmt.Sprintf("/quick/queue?scope=%s&page=%d", scope, data.page), nil, &data)
	}, func() {
		if data.page > 1 && len(data.Items) == 0 {
			a.loadTriage(scope, 1)
			return
		}
		// Retrying after a failed bulk request refreshes the queue. Keep
		// the pending explanation only on its original revision.
		if t.returning != "" && slices.ContainsFunc(data.Items, func(row reviewTriageRow) bool { return row.ID == t.returning }) {
			data.returning, data.reason = t.returning, t.reason
		}
		*t = data
	})
}

func (a *nativeApp) startTriageEdit(row reviewTriageRow) {
	if !a.admin() || row.Operation == "delete" || row.Group != "" {
		return
	}
	var detail reviewDetail
	a.reviewRead(func(api teamAPI) error {
		if err := api.call("GET", reviewDetailPath(row.EntryID, row.ID, "previous"), nil, &detail); err != nil {
			return err
		}
		if detail.Entry.ID != row.ID || detail.Entry.Current != row.ID || detail.Entry.EntryID != row.EntryID {
			return fmt.Errorf("已有新修订，请刷新")
		}
		return nil
	}, func() {
		a.startReviewEdit(detail.Entry, true)
		if a.review.edit.blocked || a.review.edit.key == "" {
			return
		}
		row.Push = detail.Entry.Push
		a.review.triage.editing = &row
		a.review.triage.reason = ""
	})
}

func (a *nativeApp) decideTriage(row reviewTriageRow, approve, edit bool) {
	r := &a.review
	t := &r.triage
	if !a.admin() || a.busy != "" || r.request != nil || r.problem != "" {
		return
	}
	body := row.target()
	body["action"] = "needs_changes"
	body["reason"] = strings.TrimSpace(t.reason)
	if approve {
		body["action"] = "approved"
		if !edit {
			if !row.approvable() {
				return
			}
			body["reason"] = ""
		}
	}
	if edit {
		if !approve || t.editing == nil || t.editing.ID != row.ID || r.edit.BaseRevision != row.ID || strings.TrimSpace(r.edit.Content) == "" {
			return
		}
		if err := a.flushReview(); err != nil {
			a.fail(err)
			return
		}
		body["content"] = r.edit.Content
	}
	api := a.api
	submit := func() {
		a.task("提交裁决", func() error { return api.call("POST", "/quick/final", body, nil) }, func(err error) {
			if err != nil {
				if !edit {
					r.problem = redactTeam(err.Error())
				}
				a.fail(err)
				return
			}
			if edit {
				a.clearReviewEdit()
				t.editing = nil
			}
			if approve {
				a.toast("已通过，待发布")
			} else {
				a.toast("已退回")
			}
			a.loadTriage(t.scope, t.page)
		})
	}
	if edit && row.Push != nil && r.edit.dirty() {
		a.confirm("保存并通过", reviewPushWarning, submit)
	} else {
		submit()
	}
}

func (a *nativeApp) bulkTriage(publish bool) {
	r := &a.review
	t := &r.triage
	items, _ := t.chosen()
	if !a.admin() || len(items) == 0 || t.editing != nil || a.busy != "" || r.request != nil || r.problem != "" {
		return
	}
	title := "批量通过"
	if publish {
		title = "通过并发布"
	}
	prompt := fmt.Sprintf("确认%s所选的 %d 项改动？", title, len(items))
	if strings.TrimSpace(t.reason) != "" {
		prompt += "操作成功后将放弃未提交的退回说明。"
	}
	api := a.api
	a.confirm(title, prompt, func() {
		var result struct {
			Approved int
			Release  string `json:"release_id"`
		}
		a.task(title, func() error {
			return api.call("POST", "/quick/bulk", object{"items": items, "allow_risks": false, "publish": publish}, &result)
		}, func(err error) {
			if err != nil {
				r.problem = redactTeam(err.Error())
				a.fail(err)
				return
			}
			// The server has accepted this selection. Retire it before
			// navigation or any new read, even if the follow-up read fails.
			*t = reviewTriage{scope: t.scope, page: t.page}
			a.toast(fmt.Sprintf("已通过 %d 项", result.Approved))
			if publish && result.Release != "" {
				a.goTo("releases")
				return
			}
			a.loadTriage(t.scope, t.page)
		})
	})
}

func (a *nativeApp) triageView(c *ui.Context) {
	r := &a.review
	t := &r.triage
	if row := t.editing; row != nil {
		ui.Text(c, row.Title).FontWeight(600).FontSize(18).MaxLines(2).Tooltip(row.Title)
		if row.Push != nil {
			ui.Text(c, reviewPushWarning).TextColor(c.Theme().Danger)
		}
		if entryBody(ui.TextArea(c.Key(row.ID), &r.edit.Content)).Label("修改正文").Disabled(a.busy != "").Grow(1).Changed() {
			r.edit.mark(c)
		}
		textField(c, &t.reason).Disabled(a.busy != "").Placeholder("修改备注（选填）")
		bar(c, func() {
			ui.Spacer(c)
			if secondaryButton(c, "取消").Disabled(a.busy != "").Clicked() {
				cancel := func() {
					if a.clearReviewEdit() {
						t.editing = nil
						t.reason = ""
						r.edit = reviewEdit{}
					}
				}
				if r.edit.dirty() {
					a.confirm("丢弃修改", "此项尚未提交的修改将被清除。", cancel)
				} else {
					cancel()
				}
			}
			if primaryButton(c, "保存并通过").Disabled(a.busy != "" || strings.TrimSpace(r.edit.Content) == "").Clicked() {
				a.decideTriage(*row, true, true)
			}
		})
		return
	}
	bar(c, func() {
		heading(c, "待审核")
		ui.Spacer(c)
		if action(c, "返回团队库") {
			a.goTo("entries")
		}
		if action(c, "刷新") {
			a.loadTriage(t.scope, t.page)
		}
		if action(c, "整理与合并") {
			a.goTo("contribute")
		}
		if primary(c, "发布版本") {
			a.goTo("releases")
		}
	})
	bar(c, func() {
		scopes := []string{"all", "risk", "normal"}
		scope := max(0, slices.Index(scopes, t.scope))
		for i, title := range []string{fmt.Sprintf("全部 %d", t.Total), fmt.Sprintf("需逐项确认 %d", t.Risk), fmt.Sprintf("可批量通过 %d", t.Total-t.Risk)} {
			if sectionTab(c, title, i == scope) {
				a.loadTriage(scopes[i], 1)
			}
		}
		if t.Count > 20 {
			ui.Spacer(c)
			if secondaryButton(c, "上一页").Disabled(t.page <= 1).Clicked() {
				a.loadTriage(t.scope, t.page-1)
			}
			ui.Textf(c, "%d / %d", t.page, (t.Count+19)/20)
			if secondaryButton(c, "下一页").Disabled(t.page*20 >= t.Count).Clicked() {
				a.loadTriage(t.scope, t.page+1)
			}
		}
	})
	disabled := r.request != nil || r.problem != "" || a.busy != ""
	if items, count := t.chosen(); count > 0 {
		bar(c, func() {
			checked := count == len(items)
			if ui.Checkbox(c, &checked, fmt.Sprintf("全选本页可批量通过项（%d/%d）", len(items), count)).Changed() {
				for i := range t.Items {
					row := &t.Items[i]
					row.selected = checked && row.selectable()
				}
			}
			ui.Spacer(c)
			if secondaryButton(c, "批量通过").Disabled(disabled || len(items) == 0).Clicked() {
				a.bulkTriage(false)
			}
			if primaryButton(c, "通过并发布").Disabled(disabled || len(items) == 0).Clicked() {
				a.bulkTriage(true)
			}
		})
	}
	if len(t.Items) == 0 && !disabled {
		muted(c, "暂无待审核内容")
	}
	ui.Scroll(c.Key(fmt.Sprint(t.scope, t.page))).Grow(1).Gap(12).Padding(0, 8, 0, 0).Children(func() {
		for i := range t.Items {
			row := &t.Items[i]
			ui.Column(c.Key(row.ID)).Disabled(disabled).Children(func() {
				card(c, func() {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						if row.selectable() {
							ui.Checkbox(c, &row.selected, "").Label("选择 " + row.Title)
						}
						ui.Text(c, row.Title).FontWeight(600).FontSize(17).Grow(1).Shrink(1).MaxLines(2).Tooltip(row.Title)
						reviewCaption(c, reviewMeta(label(row.Category), row.versionLabel()))
						if row.Operation == "delete" {
							ui.Text(c, "拟删除").TextColor(c.Theme().Danger)
						}
						if action(c, "详情") {
							a.goTo("review", row.EntryID)
						}
					})
					if len(row.Risks) > 0 {
						paragraph(c, strings.Join(row.Risks, " · "))
					}
					for _, issue := range row.Errors {
						ui.Text(c, issue).TextColor(c.Theme().Danger)
					}
					if row.Push != nil {
						ingestSummary(c, row.Push)
					}
					for index, part := range row.Rows {
						if !row.expanded && index >= 4 {
							break
						}
						reviewPair(c, part)
					}
					if len(row.Rows) > 4 {
						ui.Checkbox(c, &row.expanded, fmt.Sprintf("展开其余 %d 处改动", len(row.Rows)-4))
					}
					if row.Source != "" {
						paragraph(c, "来源 · "+row.Source)
					}
					for _, v := range row.Comments {
						section := ""
						for _, part := range row.Rows {
							if part.Part == v.Part {
								section = part.Section
								break
							}
						}
						paragraph(c, reviewMeta(section, reviewChoice(v.Choice)+" "+v.Reason))
					}
					if t.returning == row.ID {
						bar(c, func() {
							reason := textField(c, &t.reason).Grow(1).Placeholder("退回说明（选填）")
							if action(c, "取消") {
								t.returning = ""
								t.reason = ""
							}
							if primary(c, "确认退回") || reason.Submitted() {
								a.decideTriage(*row, false, false)
							}
						})
					}
					bar(c, func() {
						if row.OK+row.Issue+row.Unsure > 0 {
							muted(c, fmt.Sprintf("反馈 · 正确 %d / 有问题 %d / 不确定 %d", row.OK, row.Issue, row.Unsure))
						}
						ui.Spacer(c)
						if action(c, "退回") {
							t.returning = row.ID
							t.reason = ""
						}
						if row.Operation != "delete" && row.Group == "" && action(c, "编辑") {
							a.startTriageEdit(*row)
						}
						if primaryButton(c, "通过").Disabled(!row.approvable()).Clicked() {
							a.decideTriage(*row, true, false)
						}
					})
				})
			})
		}
	})
}
