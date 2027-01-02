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
	"unicode/utf8"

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
	DecisionCount                                                                int `json:"decision_count"`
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
	count   int
}

type reviewList struct {
	Items []reviewEntry
	Total int
}

type reviewVisit struct {
	status    string
	decisions int
}

type reviewVisits map[string]reviewVisit

func (v reviewVisits) visited(item reviewEntry, filterStatus string) bool {
	last, ok := v[item.ID]
	if !ok {
		return false
	}
	if item.Status == "" {
		item.Status = filterStatus
	}
	// A late objection reopens an approved revision without changing its ID.
	// The count also catches an approval and reopening between two visits.
	if item.Status != "pending" {
		return true
	}
	return (last.status == "pending" || last.status == "") && item.DecisionCount <= last.decisions
}

type reviewState struct {
	filters            reviewFilters
	list               reviewList
	listStale          bool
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
	seen               reviewVisits
	deck               reviewDeck
	triage             reviewTriage
	profile            reviewProfile
}

func (r *reviewState) unsavedDetail() bool {
	return strings.TrimSpace(r.note) != "" || strings.TrimSpace(r.reason) != ""
}

func (r *reviewState) unsavedQuick() bool {
	return strings.TrimSpace(r.deck.reason) != "" || strings.TrimSpace(r.triage.reason) != "" ||
		(r.triage.editing != nil && r.edit.dirty())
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

func (f reviewFilters) nextPath(anchor string, limit int) string {
	q := f.values()
	q.Del("page")
	if anchor != "" {
		q.Set("after", anchor)
	}
	q.Set("limit", strconv.Itoa(limit))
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
			if (req.route == "entries" || req.route == "mine") && !a.review.listStale {
				// A failed preview must not leave the previous document under a new selection.
				a.review.detail = nil
			}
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
	seen := a.pendingReviewSeen
	a.pendingReviewSeen = nil
	*r = reviewState{autoNext: !a.reviewAutoNextOff, split: libraryDefaultWidth, seen: seen}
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
	r.md.Theme = entryTheme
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
	// Keep the previous results visible, but only a successful list read
	// can make them interactive for the current filters and page.
	r.listStale = true
	r.searchAt = time.Time{}
	r.filters.Page = max(1, page)
	f, preferred := r.filters, r.selected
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
		r.listStale = false
		if len(data.Items) == 0 {
			r.selected = ""
			r.detail = nil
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
	if r.listStale {
		return
	}
	changed := r.detail == nil || r.detail.Entry.EntryID != e.EntryID
	r.selected = e.EntryID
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
		d.preparePreview()
		return nil
	}, func() {
		if changed {
			r.tab = 0
		}
		r.detail = &d
	})
}

func (d *reviewDetail) preparePreview() {
	d.preview = editorPreview(d.Entry.Content)
	d.count = utf8.RuneCountInString(strings.TrimSpace(d.Entry.Content))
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

// The server can omit kind, date or status on a compact entry (e.g. a card).
// Keep separators and version prefixes with the fields that supplied them.
func reviewMeta(parts ...string) string {
	fields := parts[:0]
	for _, part := range parts {
		if part = strings.TrimSpace(part); part != "" {
			fields = append(fields, part)
		}
	}
	return strings.Join(fields, " · ")
}

func (e reviewEntry) versionLabel() string {
	if e.Number > 0 {
		return fmt.Sprintf("v%d", e.Number)
	}
	return ""
}

func reviewCaption(c *ui.Context, text string) {
	if text != "" {
		ui.Text(c, text).FontSize(13).TextColor(c.Theme().TextMuted).SingleLine().Tooltip(text)
	}
}

func reviewPick(c *ui.Context, target *string, keys, names []string) bool {
	choice := names[max(0, slices.Index(keys, *target))]
	if selectField(c, &choice, names).Label(names[0]).MinWidth(104).Grow(1).Changed() {
		*target = keys[slices.Index(names, choice)]
		return true
	}
	return false
}

func reviewPaper(c *ui.Context) ui.Element {
	return panel(c).Gap(10).Padding(14)
}

func reviewDocumentTabs(c *ui.Context, tab *int, editing bool) {
	tabs := []string{"正文", "原文", "对比"}
	if editing {
		tabs = append(tabs, "编辑")
	}
	ui.Row(c).AlignItems(ui.Center).Children(func() {
		libraryTabs(c, tab, "正文视图", tabs...)
	})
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

func (a *nativeApp) reviewLibraryTabs(c *ui.Context) {
	tab := 0
	if a.review.filters.Mine {
		tab = 1
	}
	ui.Column(c).FillWidth().Height(36).Shrink(0).Justify(ui.Center).Children(func() {
		if libraryTabs(c, &tab, "团队视图", "全部词条", "我的审核", "主播档案") {
			a.goTo([]string{"entries", "mine", "streamer"}[tab])
		}
	})
}

func (a *nativeApp) reviewListView(c *ui.Context) {
	r := &a.review
	// The two review filters need a little more room than local categories.
	if librarySplit(c, &r.split, 250, "词条列表", "词条预览", func() {
		a.teamEntries(c)
	}, func() {
		a.teamEntryPreview(c)
	}) {
		r.widthAt = c.Now().Add(250 * time.Millisecond)
	}
}

func (a *nativeApp) teamEntries(c *ui.Context) {
	r := &a.review
	f := &r.filters
	a.reviewLibraryTabs(c)
	changed, submitted := librarySearch(c, &f.Search, "搜索名称、别名或正文")
	if changed {
		r.cancelRead()
		r.listStale = true
		r.problem = ""
		r.searchAt = c.Now().Add(300 * time.Millisecond)
	}
	if submitted || !r.searchAt.IsZero() && !c.Now().Before(r.searchAt) {
		a.loadReviewList(1)
	}
	if !r.searchAt.IsZero() {
		c.After(r.searchAt.Sub(c.Now()))
	}
	active := max(0, slices.Index(reviewCategories, f.Category))
	if libraryTabs(c, &active, "分类", "全部", "主播", "通用", "风格", "纠错") {
		f.Category = reviewCategories[active]
		a.loadReviewList(1)
	}
	ui.Row(c).FillWidth().Gap(6).Children(func() {
		if reviewPick(c, &f.Status, reviewStatuses, []string{"全部状态", "待确认", "待补充", "已通过", "已驳回"}) {
			a.loadReviewList(1)
		}
		if reviewPick(c, &f.Reviewed, []string{"", "no", "yes"}, []string{"全部记录", "我未审核", "我已审核"}) {
			a.loadReviewList(1)
		}
	})
	if f.Batch != "" || f.Group != "" {
		scope := "关联变更组"
		if f.Batch != "" {
			scope = "当前导入批次"
		}
		muted(c, scope)
	}
	ui.Box(c).Height(1).FillWidth().Background(rule)
	ui.Scroll(c.Key(f.values().Encode())).Grow(1).Gap(4).Children(func() {
		for _, e := range r.list.Items {
			item := ui.Column(c.Key(e.ID)).Focusable().Role(ui.RoleButton).Label(e.Title).Radius(8).Disabled(r.listStale)
			selected := e.EntryID == r.selected
			if selected {
				item.Background(accentSoft)
			} else if item.Hovered() {
				item.Background(c.Theme().SurfaceHover)
			}
			item.Children(func() {
				libraryItem(c, e.Title, reviewMeta(label(e.Category), e.Summary), selected, func() {
					if status := reviewBadge(e); status != "" {
						ui.Text(c, status).FontSize(12).TextColor(c.Theme().TextMuted).SingleLine().Shrink(0)
					}
				})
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
		ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
			if secondaryButton(c, "上一页").Disabled(r.listStale || f.Page <= 1).Clicked() {
				a.loadReviewList(f.Page - 1)
			}
			ui.Textf(c, "%d / %d", f.Page, pages).Grow(1).TextAlign(ui.Center).SingleLine().FontSize(12)
			if secondaryButton(c, "下一页").Disabled(r.listStale || f.Page >= pages).Clicked() {
				a.loadReviewList(f.Page + 1)
			}
		})
	}
	ui.Row(c).FillWidth().Shrink(0).Gap(6).Children(func() {
		if secondaryButton(c, "提交改动").Grow(1).Clicked() {
			a.goTo("contribute")
		}
		if secondaryButton(c, "改动审核").Grow(1).Clicked() {
			a.goTo("quick")
		}
	})
	filtered := f.Search != "" || f.Status != "" || f.Category != "" || f.Reviewed != "" || f.Batch != "" || f.Group != ""
	clear, refresh := libraryListFooter(c, r.list.Total, a.busy != "", filtered)
	if clear {
		a.goTo("entries")
	}
	if refresh {
		if r.searchAt.IsZero() {
			a.loadReviewList(f.Page)
		} else {
			a.loadReviewList(1)
		}
	}
}

func (a *nativeApp) teamEntryPreview(c *ui.Context) {
	r := &a.review
	d := r.detail
	if d == nil {
		if r.problem == "" && r.request == nil && r.searchAt.IsZero() {
			ui.Column(c).Grow(1).FillWidth().Center().Children(func() { muted(c, "没有找到匹配的知识") })
		}
		return
	}
	e := d.Entry
	disabled := r.listStale || r.request != nil || r.problem != "" || r.selected != e.EntryID ||
		!slices.ContainsFunc(r.list.Items, func(item reviewEntry) bool { return item.EntryID == e.EntryID && item.ID == e.ID })
	libraryHeader(c, e.Title, func() {
		if status := reviewBadge(e); status != "" {
			ui.Text(c, status).FontSize(12).TextColor(c.Theme().TextMuted).SingleLine().Shrink(0)
		}
		caption := "查看详情"
		if r.filters.reviewing() {
			caption = "开始审核"
		}
		if primaryButton(c, caption).Disabled(disabled).Clicked() {
			a.goTo("review", e.EntryID, r.filters.values().Encode())
		}
	})
	libraryToolbar(c, &r.tab, []string{"正文", "原文", "对比"}, func() {
		if e.Category == "streamer" && secondaryButton(c, "查看主播档案").Height(32).Disabled(disabled).Clicked() {
			a.goTo("streamer", e.EntryID, a.query)
		}
	})
	ui.Scroll(c.Key(fmt.Sprint(e.ID, r.tab))).FillWidth().Grow(1).Padding(16).Gap(6).Children(func() {
		r.document(c, d)
	})
	libraryFooter(c, reviewMeta(label(e.Category), e.versionLabel(), reviewDate(e.Created), e.Kind), d.count)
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
		entryBody(ui.Text(c, d.Entry.Content)).FillWidth().Selectable()
	case 2:
		if len(d.Diff) == 0 {
			muted(c, "正文无差异")
		}
		ui.Column(c).Selectable().Font(monoFont).FontSize(diffSize).LineHeight(diffLineHeight).TextColor(inkSecondary).Children(func() {
			for _, line := range d.Diff {
				row := ui.Text(c, line).Padding(2, 4).MinHeight(24)
				switch {
				case strings.HasPrefix(line, "+++"), strings.HasPrefix(line, "---"), strings.HasPrefix(line, "@@"):
					row.Background(c.Theme().SurfaceHover).FontWeight(500)
				case strings.HasPrefix(line, "+"):
					row.Background(successSoft).TextColor(c.Theme().Success)
				case strings.HasPrefix(line, "-"):
					row.Background(dangerSoft).TextColor(c.Theme().Danger)
				}
			}
		})
	}
}
