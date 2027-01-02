package main

import (
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

const reviewPushWarning = "修改正文会生成新修订，不继承原投稿的误听词、内部关系和发布回执。"

type reviewDraft struct {
	Content      string `json:"content"`
	Source       string `json:"source"`
	BaseRevision string `json:"baseRevision"`
	Delete       bool   `json:"deleteEntry"`
}

type reviewEdit struct {
	reviewDraft
	key             string
	original        reviewDraft
	stored          *reviewDraft
	due             time.Time
	failed, blocked bool
}

func (e reviewEntry) draft() reviewDraft {
	return reviewDraft{Content: e.Content, Source: e.Source, BaseRevision: e.ID, Delete: e.Operation == "delete"}
}
func (e *reviewEdit) dirty() bool { return e.key != "" && e.reviewDraft != e.original }
func (e *reviewEdit) mark(c *ui.Context) {
	e.due = c.Now().Add(400 * time.Millisecond)
}
func (a *nativeApp) flushReview() error {
	a.saveReviewWidth()
	e := &a.review.edit
	if e.key == "" || e.blocked || e.due.IsZero() && !e.failed {
		return nil
	}
	e.due = time.Time{}
	var value *reviewDraft
	if e.dirty() {
		copy := e.reviewDraft
		value = &copy
	}
	err := a.swapState(e.key, e.stored, value)
	if err == nil {
		e.stored = value
	}
	e.failed = err != nil
	return err
}

func (a *nativeApp) startReviewEdit(entry reviewEntry, quick bool) {
	base := entry.draft()
	e := reviewEdit{reviewDraft: base, original: base}
	if a.admin() && entry.ID == entry.Current && entry.ID != "" && str(a.user, "id") != "" && str(a.team, "id") != "" {
		e.key = a.api.server + ":finesub-edit:" + str(a.team, "id") + ":" + str(a.user, "id") + ":" + entry.EntryID
		if quick {
			e.key += ":quick:" + entry.ID
		}
		var draft *reviewDraft
		if err := a.readState(e.key, &draft); err != nil {
			// Never overwrite a draft which couldn't be decrypted/read.
			e.blocked = true
			a.fail(err)
		} else if draft != nil {
			e.reviewDraft = *draft
			e.stored = draft
		}
	}
	a.review.edit = e
}

func (a *nativeApp) clearReviewEdit() bool {
	e := &a.review.edit
	if e.key != "" {
		if err := a.swapState(e.key, e.stored, nil); err != nil {
			a.fail(err)
			return false
		}
	}
	*e = reviewEdit{reviewDraft: e.original, original: e.original, key: e.key}
	return true
}

func (a *nativeApp) loadReviewDetail(revision, compare string) {
	if err := a.flushReview(); err != nil {
		a.fail(err)
		return
	}
	r := &a.review
	id := a.param
	var d reviewDetail
	a.reviewRead(func(api teamAPI) error {
		if err := api.call("GET", reviewDetailPath(id, revision, compare), nil, &d); err != nil {
			return err
		}
		if d.Entry.ID == "" || d.Entry.EntryID != id || revision != "" && d.Entry.ID != revision {
			return fmt.Errorf("读取的版本与选择不符")
		}
		d.preparePreview()
		return nil
	}, func() {
		// Only discard input after the new version has loaded. A refresh,
		// retry or conflict can change revisions just like the version picker.
		changed := r.detail != nil && r.detail.Entry.ID != d.Entry.ID
		show := func() {
			if changed && revision != "" {
				r.tab = 0
			}
			a.showReviewDetail(&d)
		}
		if changed && r.unsavedDetail() {
			a.confirm("切换修订并放弃未提交内容？", "切换后，原修订的备注和裁决理由将丢失。", show)
			return
		}
		show()
	})
}

func (a *nativeApp) showReviewDetail(d *reviewDetail) {
	r := &a.review
	if r.anchor == "" {
		r.anchor = d.Entry.ID
		if d.Entry.Number > 1 && r.filters.reviewing() {
			r.tab = 2
		}
	}
	if r.seen == nil {
		r.seen = reviewVisits{}
	}
	if r.detail != nil && !r.seen.visited(d.Entry, r.filters.Status) {
		r.finished = false
	}
	r.seen[d.Entry.ID] = reviewVisit{d.Entry.Status, d.Entry.DecisionCount}
	if r.detail == nil || r.detail.Entry.ID != d.Entry.ID {
		r.reason, r.note = "", ""
	}
	r.detail = d
	a.startReviewEdit(d.Entry, false)
	if r.edit.key == "" && r.tab == 3 {
		r.tab = 0
	}
}

func (a *nativeApp) nextReview() {
	r := &a.review
	if r.anchor == "" || r.request != nil {
		return
	}
	if reason := a.unsavedFormReason(); reason != "" {
		a.confirm("放弃未保存的内容？", reason, func() {
			a.clearUnsavedForms()
			a.nextReview()
		})
		return
	}
	if err := a.flushReview(); err != nil {
		a.fail(err)
		return
	}
	seen := maps.Clone(r.seen)
	// Keep the original cursor for ordering, even after saving a new revision.
	// A decision can update the displayed status without a detail reload.
	if r.detail != nil {
		e := r.detail.Entry
		seen[e.ID] = reviewVisit{e.Status, e.DecisionCount}
	}
	filters, anchor := r.filters, r.anchor
	var next string
	var wrapped bool
	a.reviewRead(func(api teamAPI) error {
		// Usually one row is enough. Scan in batches when the queue has
		// changed or wrapped, stopping after one pass even if the anchor left.
		cursor, limit := anchor, 1
		scanned := map[string]bool{anchor: true}
		for {
			var list reviewList
			if err := api.call("GET", filters.nextPath(cursor, limit), nil, &list); err != nil {
				return err
			}
			for _, item := range list.Items {
				if !seen.visited(item, filters.Status) {
					next = item.EntryID
					return nil
				}
				if scanned[item.ID] {
					return nil
				}
				scanned[item.ID] = true
				cursor = item.ID
			}
			if len(list.Items) == 0 || len(list.Items) >= list.Total {
				if wrapped {
					return nil
				}
				cursor, wrapped = "", true
			}
			limit = 100
		}
	}, func() {
		if next == "" {
			r.seen = seen
			r.finished = true
			a.loadReviewDetail("", "previous")
			return
		}
		a.pendingReviewSeen = seen
		a.goTo("review", next, filters.values().Encode())
		if wrapped {
			a.toast("已回到队列开头继续审核")
		}
	})
}

func (a *nativeApp) returnToReviewList() {
	if a.query == "" {
		a.goTo("quick")
		return
	}
	q := a.review.filters.values()
	q.Set("selected", a.param)
	a.goTo("entries", "", q.Encode())
}

func (a *nativeApp) reviewPost(operation string, body object, done func()) {
	a.reviewPostOut(operation, body, nil, done)
}

func (a *nativeApp) reviewPostOut(operation string, body object, out any, done func()) {
	r := &a.review
	if r.request != nil || r.detail == nil || a.busy != "" {
		return
	}
	if err := a.flushReview(); err != nil {
		a.fail(err)
		return
	}
	api, path := a.api, "/entries/"+url.PathEscape(a.param)+"/"+operation
	a.task("提交词条改动", func() error { return api.call("POST", path, body, out) }, func(err error) {
		if err != nil {
			a.fail(err)
			if statusOf(err) == 409 {
				// Fetch the latest without changing the draft's baseline. Explicit
				// confirmation is required before the stale text can be submitted.
				a.loadReviewDetail("", "previous")
			}
			return
		}
		done()
	})
}

func (a *nativeApp) saveReviewRevision() {
	r := &a.review
	e := r.edit
	if !a.admin() || !e.dirty() || e.blocked || e.BaseRevision != r.detail.Entry.ID || e.BaseRevision != r.detail.Entry.Current {
		return
	}
	operation := "upsert"
	if e.Delete {
		operation = "delete"
	}
	discardInputs := r.unsavedDetail()
	save := func() {
		a.reviewPost("revisions", object{"base_revision": e.BaseRevision, "content": e.Content, "source": e.Source, "operation": operation}, func() {
			a.clearReviewEdit()
			if discardInputs {
				r.note, r.reason = "", ""
			}
			r.tab = 2
			a.toast("新版本已保存")
			a.loadReviewDetail("", "previous")
		})
	}
	if e.Delete || r.detail.Entry.Push != nil || discardInputs {
		warning := ""
		if e.Delete {
			warning = "此修订将提议删除整个词条。"
		}
		if r.detail.Entry.Push != nil {
			warning += reviewPushWarning
		}
		if discardInputs {
			warning += "保存成功后将放弃原修订未提交的备注和裁决理由。"
		}
		a.confirm("保存新版本", warning, save)
	} else {
		save()
	}
}

func (a *nativeApp) decideReview(status string) {
	r := &a.review
	d := r.detail
	if !a.admin() || d == nil || r.edit.dirty() || d.Entry.Published || d.Entry.ID != d.Entry.Current || status == "approved" && len(d.Errors) > 0 {
		return
	}
	submit := func() {
		a.reviewPost("decision", object{"revision_id": d.Entry.ID, "status": status, "reason": strings.TrimSpace(r.reason)}, func() {
			d.Entry.Status = status
			r.reason = ""
			a.toast(label(status))
			if r.autoNext {
				r.note = ""
				a.nextReview()
			} else {
				a.loadReviewDetail(d.Entry.ID, "previous")
			}
		})
	}
	if r.autoNext && strings.TrimSpace(r.note) != "" {
		a.confirm("提交裁决并放弃备注？", "确认后将提交裁决并进入下一条，未提交的备注将丢失。", submit)
		return
	}
	submit()
}

func (a *nativeApp) reviewDetailView(c *ui.Context) {
	r := &a.review
	d := r.detail
	bar(c, func() {
		if action(c, "返回") {
			a.returnToReviewList()
		}
		if d == nil {
			return
		}
		ui.Spacer(c)
		if len(d.Versions) > 1 {
			options := make([]string, len(d.Versions))
			for i, v := range d.Versions {
				options[i] = reviewMeta(v.versionLabel(), label(v.Status))
			}
			idx := slices.IndexFunc(d.Versions, func(v reviewEntry) bool { return v.ID == d.Entry.ID })
			choice := options[max(idx, 0)]
			if selectField(c, &choice, options).Label("切换版本").Disabled(a.busy != "" || r.request != nil).Changed() {
				nextRev := d.Versions[slices.Index(options, choice)].ID
				a.loadReviewDetail(nextRev, d.Comparison.Kind)
			}
		}
		if secondaryButton(c, "刷新").Disabled(a.busy != "" || r.request != nil).Clicked() {
			r.finished = false
			a.loadReviewDetail("", "previous")
		}
		if secondaryButton(c, "下一条").Disabled(a.busy != "" || r.request != nil || r.finished).Clicked() {
			a.nextReview()
		}
	})
	if d == nil {
		return
	}
	e := d.Entry
	ui.Row(c).Gap(10).Children(func() {
		entryTitle(c, e.Title).Shrink(1).MaxLines(2)
		reviewCaption(c, reviewMeta(label(e.Category), e.versionLabel(), reviewBadge(e)))
		if e.Current != e.ID {
			muted(c, "历史版本")
		}
	})
	if r.finished {
		muted(c, "已处理完当前队列")
	}
	side := max(float32(238), min(float32(320), contentWidth(c)*0.31))
	ui.Row(c).Grow(1).FillWidth().Gap(12).AlignItems(ui.Stretch).Disabled(r.request != nil || a.busy != "").Children(func() {
		reviewPaper(c).Grow(1).MinWidth(0).Shrink(1).Children(func() {
			reviewDocumentTabs(c, &r.tab, r.edit.key != "")
			if r.edit.dirty() && r.tab != 3 {
				muted(c, "修改未保存，切换到编辑可继续修改。")
			}
			if r.tab == 2 {
				a.reviewComparisonPicker(c, d)
			}
			if r.tab == 3 {
				a.reviewEditorView(c, d)
				return
			}
			ui.Scroll(c.Key(fmt.Sprint(e.ID, r.tab))).Grow(1).Gap(6).Children(func() {
				if e.Source != "" {
					paragraph(c, "来源 · "+e.Source)
				}
				r.document(c, d)
			})
		})
		ui.Scroll(c.Key(e.ID)).Width(side).Gap(10).Padding(0, 5, 0, 0).Children(func() {
			a.reviewDecisionView(c, d)
			a.reviewNotesView(c, d)
		})
	})
}

func (a *nativeApp) reviewComparisonPicker(c *ui.Context, d *reviewDetail) {
	plus, minus := 0, 0
	for i, line := range d.Diff {
		if i >= 2 && strings.HasPrefix(line, "+") {
			plus++
		} else if i >= 2 && strings.HasPrefix(line, "-") {
			minus++
		}
	}
	previous := "无基线"
	if d.Comparison.Number > 0 {
		previous = fmt.Sprintf("v%d", d.Comparison.Number)
	}
	compare := d.Comparison.Kind
	bar(c, func() {
		if reviewPick(c, &compare, []string{"previous", "published"}, []string{"上一版本", "当前正式版本"}) {
			a.loadReviewDetail(d.Entry.ID, compare)
		}
		baseline := previous
		if current := d.Entry.versionLabel(); current != "" {
			baseline += " → " + current
		}
		muted(c, fmt.Sprintf("%s   +%d   −%d", baseline, plus, minus))
	})
}

func (a *nativeApp) reviewEditorView(c *ui.Context, d *reviewDetail) {
	e := &a.review.edit
	if e.blocked {
		muted(c, "原有草稿读取失败，暂时不能编辑，请刷新。")
		return
	}
	if d.Entry.Push != nil {
		ui.Text(c, reviewPushWarning).FontSize(13).TextColor(c.Theme().Danger)
	}
	stale := e.BaseRevision != d.Entry.ID
	if stale {
		ui.Row(c).Gap(8).Children(func() {
			ui.Text(c, "草稿已过期，请核对最新正文。").FontSize(13).Grow(1).TextColor(c.Theme().Danger)
			if action(c, "覆盖继续") {
				a.confirm("改用最新版本为基线", "请先对照最新正文。下次保存时将用草稿生成新修订。", func() {
					e.BaseRevision = d.Entry.ID
					e.due = time.Now()
					if err := a.flushReview(); err != nil {
						a.fail(err)
					}
				})
			}
		})
	}
	if entryBody(ui.TextArea(c.Key(d.Entry.ID), &e.Content)).Label("Markdown 正文").Grow(1).MinHeight(64).Changed() {
		e.mark(c)
	}
	if textField(c, &e.Source).Label("来源").Placeholder("来源（选填）").Changed() {
		e.mark(c)
	}
	bar(c, func() {
		if ui.Checkbox(c, &e.Delete, "删除此词条").Changed() {
			e.mark(c)
		}
		ui.Spacer(c)
		if secondaryButton(c, "丢弃").Disabled(!e.dirty()).Clicked() {
			a.confirm("丢弃未保存的修改？", "正文和来源将恢复到当前版本，草稿将被清除。", func() { a.clearReviewEdit() })
		}
		if primaryButton(c, "保存新版本").Disabled(stale || !e.dirty()).Clicked() {
			a.saveReviewRevision()
		}
	})
}

func (a *nativeApp) reviewDecisionView(c *ui.Context, d *reviewDetail) {
	r := &a.review
	e := d.Entry
	reviewPaper(c).Children(func() {
		ui.Text(c, reviewMeta("词条状态", label(e.Status))).FontWeight(600)
		reviewCaption(c, reviewDate(e.Created))
		for _, record := range d.Decisions {
			if record.Revision == e.ID {
				if record.Reason != "" {
					paragraph(c, record.Reason)
				}
				reviewCaption(c, reviewMeta(record.Author, reviewDate(record.Created)))
				break
			}
		}
		for _, issue := range d.Errors {
			ui.Text(c, issue).TextColor(c.Theme().Danger).Selectable()
		}
		for _, issue := range d.Warnings {
			muted(c, issue)
		}
		if a.admin() && e.Push != nil {
			ingestSummary(c, e.Push)
		}
		if a.admin() && e.ID == e.Current && !e.Published {
			textField(c, &r.reason).Label("审核备注").Placeholder("简短备注（选填）")
			disabled := r.edit.dirty() || r.edit.blocked
			ui.Row(c).Gap(6).Children(func() {
				if primaryButton(c, "通过").Grow(1).Disabled(disabled || len(d.Errors) > 0).Clicked() {
					a.decideReview("approved")
				}
				if secondaryButton(c, "退回").Grow(1).Disabled(disabled).Clicked() {
					a.decideReview("needs_changes")
				}
				if secondaryButton(c, "驳回").Grow(1).Disabled(disabled).Clicked() {
					a.decideReview("rejected")
				}
			})
			if ui.Checkbox(c, &r.autoNext, "处理后自动下一条").Changed() {
				a.reviewAutoNextOff = !r.autoNext
			}
			if e.Status == "approved" && action(c, "前往发布") {
				a.goTo("releases")
			}
		}
		if len(d.Related) > 0 {
			ui.Text(c, "关联词条").FontWeight(600)
			for _, entry := range d.Related {
				if flatButton(c.Key(entry.ID), entry.Title).FillWidth().Padding(6).Tooltip(reviewMeta(entry.Title, label(entry.Status))).Children(func() {
					ui.Text(c, entry.Title).Grow(1).Shrink(1).SingleLine().TextColor(c.Theme().Accent)
				}).Clicked() {
					a.goTo("review", entry.EntryID, url.Values{"group_id": {e.Group}}.Encode())
				}
			}
		}
	})
}

func (a *nativeApp) reviewNotesView(c *ui.Context, d *reviewDetail) {
	r := &a.review
	reviewPaper(c).Children(func() {
		ui.Text(c, "备注").FontWeight(600)
		for _, v := range d.Quick {
			paragraph(c, reviewChoice(v.Choice)+" "+v.Reason)
		}
		for _, note := range d.Reviews {
			if note.Revision != d.Entry.ID {
				continue
			}
			reviewCaption(c, reviewMeta(note.Author, reviewDate(note.Created)))
			paragraph(c, note.Body)
		}
		ui.TextArea(c, &r.note).Label("备注").Placeholder("补充备注或依据").Lines(3, 6)
		body := strings.TrimSpace(r.note)
		if secondaryButton(c, "提交备注").Disabled(body == "").Clicked() {
			id := d.Entry.ID
			prevStatus := d.Entry.Status
			var result struct {
				Status string `json:"status"`
			}
			a.reviewPostOut("reviews", object{"revision_id": id, "verdict": "note", "body": body}, &result, func() {
				r.note = ""
				if prevStatus == "approved" && result.Status == "pending" {
					a.toast("备注已提交，词条已退回待审")
				} else {
					a.toast("备注已提交")
				}
				a.loadReviewDetail(id, d.Comparison.Kind)
			})
		}
	})
}
