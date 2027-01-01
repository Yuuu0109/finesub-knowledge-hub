package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

// IDs used for decisions and queue cursors are revision IDs. Entry IDs stay
// stable across revisions and are used for routing and draft ownership only.
type reviewEntry struct {
	ID, Title, Category, Kind, Summary, Status, Source, Content, Operation, Path string
	EntryID                                                                      string `json:"entry_id"`
	Current                                                                      string `json:"current_revision"`
	Created                                                                      string `json:"created_at"`
	Group                                                                        string `json:"group_id"`
	Number                                                                       int
	Count                                                                        int `json:"review_count"`
	Published                                                                    bool
	Push                                                                         object `json:"push_summary"`
}

type reviewNote struct {
	Revision                     string `json:"revision_id"`
	Created                      string `json:"created_at"`
	Author, Body, Reason, Status string
}

type reviewVote struct{ Part, Choice, Reason string }

type reviewDetail struct {
	Entry                  reviewEntry
	Versions, Related      []reviewEntry
	Reviews, Decisions     []reviewNote
	Quick                  []reviewVote `json:"quick_votes"`
	Diff, Errors, Warnings []string
	Comparison             struct {
		Number int
		Kind   string
	}
	preview string
}

type reviewList struct {
	Items []reviewEntry
	Total int
}

type reviewState struct {
	filters            reviewFilters
	list               reviewList
	split              float32
	widthAt            time.Time
	reveal             string
	searchAt           time.Time
	request            *reviewRequest
	problem            string
	selected, anchor   string
	detail             *reviewDetail
	md                 markdown.Options
	tab                int
	edit               reviewEdit
	note, reason       string
	autoNext, finished bool
	deck               reviewDeck
	triage             reviewTriage
	profile            reviewProfile
}

type reviewRequest struct {
	route  string
	cancel context.CancelFunc
}

func (r *reviewState) cancelRead() {
	if r.request != nil {
		r.request.cancel()
		r.request = nil
	}
}

type reviewFilters struct {
	Search, Status, Category, Reviewed, Batch, Group string
	Mine                                             bool
	Page                                             int
}

func reviewQuery(raw string) (reviewFilters, string) {
	q, _ := url.ParseQuery(raw)
	page, _ := strconv.Atoi(q.Get("page"))
	f := reviewFilters{Search: q.Get("q"), Status: q.Get("status"), Category: q.Get("category"), Reviewed: q.Get("reviewed"), Batch: q.Get("batch_id"), Group: q.Get("group_id"), Mine: q.Get("mine") == "true", Page: max(1, page)}
	if !slices.Contains(reviewStatuses, f.Status) {
		f.Status = ""
	}
	if !slices.Contains(reviewCategories, f.Category) {
		f.Category = ""
	}
	if f.Reviewed != "yes" && f.Reviewed != "no" {
		f.Reviewed = ""
	}
	return f, q.Get("selected")
}

var reviewStatuses = []string{"", "pending", "needs_changes", "approved", "rejected"}
var reviewCategories = []string{"", "streamer", "common", "style", "translation"}

func (f reviewFilters) values() url.Values {
	q := url.Values{}
	for k, v := range map[string]string{"q": f.Search, "status": f.Status, "category": f.Category, "reviewed": f.Reviewed, "batch_id": f.Batch, "group_id": f.Group} {
		if v != "" {
			q.Set(k, v)
		}
	}
	if f.Mine {
		q.Set("mine", "true")
	}
	q.Set("page", strconv.Itoa(max(1, f.Page)))
	return q
}

func (f reviewFilters) nextPath(anchor string) string {
	q := f.values()
	q.Del("page")
	q.Set("after", anchor)
	q.Set("limit", "1")
	return "/entries?" + q.Encode()
}

func (f reviewFilters) reviewing() bool {
	return f.Status == "pending" || f.Reviewed != "" || f.Mine || f.Group != "" || f.Batch != ""
}

// Each navigation or change in the search terms detaches the old read. A late
// response must not reopen a list after the user switched to 改动审核.
func (a *nativeApp) reviewRead(work func(teamAPI) error, done func()) {
	a.review.cancelRead()
	req := &reviewRequest{route: a.route}
	api := a.api
	if api.ctx == nil {
		api.ctx = context.Background()
	}
	api.ctx, req.cancel = context.WithCancel(api.ctx)
	a.review.request = req
	a.review.problem = ""
	finish := func(err error) {
		req.cancel()
		if a.review.request != req || a.route != req.route {
			return
		}
		a.review.request = nil
		if err != nil {
			a.review.problem = redactTeam(err.Error())
			a.fail(err)
			return
		}
		done()
	}
	if a.win == nil {
		finish(work(api))
		return
	}
	go func() {
		err := work(api)
		a.update(func() { finish(err) })
	}()
}

func (a *nativeApp) enterReview() {
	r := &a.review
	r.cancelRead()
	*r = reviewState{autoNext: true, split: 295}
	r.md = markdown.Options{WrapCode: true, OnLink: func(address string) {
		if err := a.svc.OpenExternal(address); err != nil {
			a.fail(err)
		}
	}}
	r.filters, r.selected = reviewQuery(a.query)
	switch a.route {
	case "mine", "entries":
		if a.route == "mine" {
			r.filters.Mine = true
		}
		if r.filters.Status == "" && slices.Contains(reviewStatuses, a.param) {
			r.filters.Status = a.param
		}
		var width float32
		if a.readState("finesub-team-library-width", &width) == nil && width >= 250 && width <= 480 {
			r.split = width
		}
		a.loadReviewList(r.filters.Page)
	case "review":
		if a.query == "" {
			r.filters.Status = "pending"
		}
		a.loadReviewDetail("", "previous")
	case "streamer":
		a.loadReviewProfile()
	case "quick":
		if a.admin() {
			a.loadTriage("all", 1)
		} else {
			a.loadReviewDeck(nil)
		}
	}
}

func (a *nativeApp) viewReview(c *ui.Context) {
	r := &a.review
	if r.problem != "" {
		ui.Row(c).Gap(10).Children(func() {
			ui.Text(c, r.problem).TextColor(c.Theme().Danger).Grow(1).MaxLines(3).Selectable()
			if action(c, "重试") {
				switch a.route {
				case "entries", "mine":
					a.loadReviewList(r.filters.Page)
				case "review":
					a.loadReviewDetail("", "previous")
				case "streamer":
					a.loadReviewProfile()
				case "quick":
					if a.admin() {
						a.loadTriage(r.triage.scope, r.triage.page)
					} else {
						a.loadReviewDeck(nil)
					}
				}
			}
		})
	}
	switch a.route {
	case "entries", "mine":
		a.reviewListView(c)
	case "review":
		a.reviewDetailView(c)
	case "streamer":
		a.reviewProfileView(c)
	case "quick":
		if a.admin() {
			a.triageView(c)
		} else {
			a.reviewDeckView(c)
		}
	}
	if r.request != nil {
		muted(c, "正在读取…")
	}
	if !r.widthAt.IsZero() {
		if remaining := r.widthAt.Sub(c.Now()); remaining > 0 {
			c.After(remaining)
		} else {
			a.saveReviewWidth()
		}
	}
	if !r.edit.due.IsZero() {
		if remaining := r.edit.due.Sub(c.Now()); remaining > 0 {
			c.After(remaining)
		} else if err := a.flushReview(); err != nil {
			a.fail(err)
		}
	}
	if r.edit.failed {
		ui.Text(c, "草稿尚未保存，请先复制内容或重试。").TextColor(c.Theme().Danger)
		if action(c, "重试保存草稿") {
			if err := a.flushReview(); err != nil {
				a.fail(err)
			}
		}
	}
}

func (a *nativeApp) loadReviewList(page int) {
	r := &a.review
	r.searchAt = time.Time{}
	r.filters.Page = max(1, page)
	f, preferred := r.filters, r.selected
	r.detail = nil
	r.list = reviewList{}
	var data reviewList
	a.reviewRead(func(api teamAPI) error {
		return api.call("GET", "/entries?"+f.values().Encode(), nil, &data)
	}, func() {
		last := max(1, (data.Total+29)/30)
		if f.Page > last {
			a.loadReviewList(last)
			return
		}
		r.list = data
		if len(data.Items) == 0 {
			r.selected = ""
			a.query = f.values().Encode()
			return
		}
		idx := slices.IndexFunc(data.Items, func(e reviewEntry) bool { return e.EntryID == preferred })
		r.reveal = data.Items[max(idx, 0)].ID
		a.reviewPreview(data.Items[max(idx, 0)])
	})
}

func (a *nativeApp) reviewPreview(e reviewEntry) {
	r := &a.review
	r.selected = e.EntryID
	r.detail = nil
	r.tab = 0
	q := r.filters.values()
	q.Set("selected", e.EntryID)
	a.query = q.Encode()
	var d reviewDetail
	a.reviewRead(func(api teamAPI) error {
		if err := api.call("GET", reviewDetailPath(e.EntryID, e.ID, "previous"), nil, &d); err != nil {
			return err
		}
		if d.Entry.ID != e.ID || d.Entry.EntryID != e.EntryID {
			return errors.New("词条版本不匹配，请刷新")
		}
		d.preview = editorPreview(d.Entry.Content)
		return nil
	}, func() { r.detail = &d })
}

func reviewDetailPath(entry, revision, compare string) string {
	return "/entries/" + url.PathEscape(entry) + "?" + url.Values{"revision_id": {revision}, "compare_to": {compare}}.Encode()
}

func reviewBadge(e reviewEntry) string {
	switch {
	case e.Operation == "delete":
		return "拟删除"
	case e.Published:
		return "已发布"
	case e.Status == "approved":
		return "待发布"
	default:
		return label(e.Status)
	}
}

func reviewPick(c *ui.Context, target *string, keys, names []string) bool {
	choice := names[max(0, slices.Index(keys, *target))]
	if ui.Select(c, &choice, names).Label(names[0]).Grow(1).Changed() {
		*target = keys[slices.Index(names, choice)]
		return true
	}
	return false
}

func reviewPaper(c *ui.Context) ui.Element {
	return ui.Column(c).Gap(10).Padding(12).Radius(10).Background(c.Theme().Surface).Border(1, c.Theme().Border)
}

func (a *nativeApp) saveReviewWidth() {
	if a.review.widthAt.IsZero() {
		return
	}
	a.review.widthAt = time.Time{}
	if err := a.writeState("finesub-team-library-width", a.review.split); err != nil {
		a.fail(err)
	}
}

func (a *nativeApp) reviewListView(c *ui.Context) {
	r := &a.review
	f := &r.filters
	bar(c, func() {
		if primary(c, "改动审核") {
			a.goTo("quick")
		}
		if action(c, "提交改动") {
			a.goTo("contribute")
		}
		if action(c, "主播档案") {
			a.goTo("streamer")
		}
		if action(c, "我的审核") {
			a.goTo("mine")
		}
		if action(c, "清除筛选") {
			a.goTo("entries")
		}
		if f.Batch != "" {
			muted(c, "当前导入批次")
		} else if f.Group != "" {
			muted(c, "关联变更组")
		} else if f.Mine {
			muted(c, "我的审核")
		}
	})
	width, _ := c.Size()
	maxPane := max(float32(255), min(float32(480), width-560))
	pane := max(250, min(r.split, maxPane))
	if ui.Split(c, &pane, func() {
		ui.Column(c).Fill().Gap(10).Padding(0, 10, 0, 0).Children(func() {
			search := ui.TextInput(c, &f.Search).Placeholder("搜索名称、别名或正文").Label("搜索词条")
			if c.Shortcut(ui.Cmd, ui.KeyK) {
				search.Focus()
				search.SetTextSelection(0, len([]rune(f.Search)))
			}
			if search.Changed() {
				r.cancelRead()
				r.list = reviewList{}
				r.detail = nil
				r.searchAt = c.Now().Add(300 * time.Millisecond)
			}
			if search.Submitted() || !r.searchAt.IsZero() && !c.Now().Before(r.searchAt) {
				a.loadReviewList(1)
			}
			if !r.searchAt.IsZero() {
				c.After(r.searchAt.Sub(c.Now()))
			}
			active := max(0, slices.Index(reviewCategories, f.Category))
			if ui.Segmented(c, &active, "全部", "主播", "通用", "风格", "纠错").Label("分类").Changed() {
				f.Category = reviewCategories[active]
				a.loadReviewList(1)
			}
			bar(c, func() {
				if reviewPick(c, &f.Status, reviewStatuses, []string{"全部状态", "待确认", "待补充", "已通过", "已驳回"}) {
					a.loadReviewList(1)
				}
				if reviewPick(c, &f.Reviewed, []string{"", "no", "yes"}, []string{"全部记录", "我未审核", "我已审核"}) {
					a.loadReviewList(1)
				}
			})
			bar(c, func() {
				muted(c, fmt.Sprintf("共 %d 条", r.list.Total))
				ui.Spacer(c)
				if action(c, "刷新") {
					a.loadReviewList(f.Page)
				}
			})
			ui.Scroll(c.Key(f.values().Encode())).Grow(1).Gap(4).Children(func() {
				for _, e := range r.list.Items {
					item := ui.Column(c.Key(e.ID)).Focusable().Role(ui.RoleButton).Label(e.Title).Radius(8).Padding(10).Gap(5)
					if e.EntryID == r.selected {
						item.Background(c.Theme().Selection)
					} else if item.Hovered() {
						item.Background(c.Theme().SurfaceHover)
					}
					item.Children(func() {
						ui.Text(c, e.Title).Bold().SingleLine()
						if e.Summary != "" {
							ui.Text(c, e.Summary).TextColor(c.Theme().TextMuted).MaxLines(2).FontSize(12)
						}
						ui.Text(c, label(e.Category)+"   ·   "+reviewBadge(e)).TextColor(c.Theme().TextMuted).FontSize(12)
					})
					if item.Clicked() {
						a.reviewPreview(e)
					}
					if r.reveal == e.ID {
						item.ScrollIntoView()
						r.reveal = ""
					}
				}
			})
			if pages := (r.list.Total + 29) / 30; pages > 1 {
				bar(c, func() {
					if ui.Button(c, "上一页").Disabled(f.Page <= 1).Clicked() {
						a.loadReviewList(f.Page - 1)
					}
					ui.Textf(c, "%d / %d", f.Page, pages)
					if ui.Button(c, "下一页").Disabled(f.Page >= pages).Clicked() {
						a.loadReviewList(f.Page + 1)
					}
				})
			}
		})
	}, func() {
		reviewPaper(c).Fill().Children(func() {
			d := r.detail
			if d == nil {
				if r.problem == "" && r.request == nil && r.searchAt.IsZero() {
					muted(c, "没有找到匹配的知识")
				}
				return
			}
			e := d.Entry
			bar(c, func() {
				ui.Text(c, e.Title).Bold().FontSize(19).Grow(1).MaxLines(2)
				caption := "查看详情"
				if f.reviewing() {
					caption = "开始审核"
				}
				if primary(c, caption) {
					a.goTo("review", e.EntryID, f.values().Encode())
				}
			})
			if e.Category == "streamer" && action(c, "查看主播档案") {
				a.goTo("streamer", e.EntryID, a.query)
			}
			ui.Segmented(c, &r.tab, "正文", "原文", "对比").Label("正文视图")
			ui.Scroll(c.Key(fmt.Sprint(e.ID, r.tab))).Grow(1).Gap(6).Children(func() { r.document(c, d) })
			muted(c, fmt.Sprintf("%s · %s   v%d · %s   %s", label(e.Category), e.Kind, e.Number, reviewBadge(e), reviewDate(e.Created)))
		})
	}).Grow(1).FillWidth().Changed() {
		r.split = max(250, min(pane, maxPane))
		r.widthAt = c.Now().Add(250 * time.Millisecond)
	}
}

func reviewDate(raw string) string {
	if d, err := time.Parse(time.RFC3339, raw); err == nil {
		return d.Local().Format("2006-01-02 15:04")
	}
	return raw
}

func (r *reviewState) document(c *ui.Context, d *reviewDetail) {
	switch r.tab {
	case 0:
		markdown.View(c, d.preview, &r.md)
	case 1:
		paragraph(c, d.Entry.Content)
	case 2:
		if len(d.Diff) == 0 {
			muted(c, "正文无差异")
		}
		ui.Column(c).Selectable().Children(func() {
			for i, line := range d.Diff {
				row := ui.Text(c, line).Padding(4)
				switch {
				case i < 2 || strings.HasPrefix(line, "@@"):
					row.TextColor(c.Theme().TextMuted)
				case strings.HasPrefix(line, "+"):
					row.Background(ui.Hex("#e1f6e9")).TextColor(ui.Hex("#175c43"))
				case strings.HasPrefix(line, "-"):
					row.Background(ui.Hex("#ffe8e3")).TextColor(ui.Hex("#923431"))
				}
			}
		})
	}
}
