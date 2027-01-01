package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
)

type ingestState struct {
	submission contributionState
	merge      ingestMerge
	batch      ingestBatch
}

func (a *nativeApp) leaveIngest() {
	if id := a.ingest.submission.list.ID; id != "" && a.svc != nil {
		a.svc.DiscardStructuredPush(id)
	}
	a.ingest = ingestState{}
}

func (a *nativeApp) enterIngest() {
	if !a.admin() {
		a.route = "contribute"
	}
	switch a.route {
	case "merge":
		a.loadMergeSessions()
	case "imports":
		a.loadImportPage(1, a.param)
	default:
		a.loadContribution()
	}
}

func (a *nativeApp) pollIngest() {
	if !a.admin() || a.busy != "" {
		return
	}
	switch a.route {
	case "merge":
		m := &a.ingest.merge
		if m.editing != nil {
			return
		}
		wasRunning := m.runner.Running
		m.runner = a.svc.GetMergeRunnerState(a.api.server, str(a.team, "id"), str(a.user, "id"))
		if wasRunning && !m.runner.Running && str(m.session, "id") == m.runner.SessionID {
			a.openMergeSession(m.runner.SessionID)
		}
	case "imports":
		b := &a.ingest.batch
		switch str(b.active, "status") {
		case "queued", "processing":
			if !b.upload && !b.paused {
				a.openImport(str(b.active, "id"))
			}
		}
	}
}

func (a *nativeApp) viewIngest(c *ui.Context) {
	if a.admin() {
		current := a.route
		bar(c, func() {
			for _, t := range []struct{ id, title string }{{"contribute", "提交改动"}, {"merge", "多源汇总"}, {"imports", "导入批次"}} {
				if sectionTab(c, t.title, t.id == current) {
					a.goTo(t.id)
				}
			}
		})
	}
	switch {
	case a.route == "merge" && a.admin():
		a.viewMerge(c)
	case a.route == "imports" && a.admin():
		a.viewImports(c)
	default:
		a.viewContribution(c)
	}
}

// Keep the content pane wide enough for the submit actions and a readable path.
func ingestCompact(c *ui.Context) bool { return contentWidth(c) < 800 }

func ingestStatus(row object) string {
	status := label(str(row, "status"))
	if str(row, "status") == "ready" {
		status = "待提交"
	}
	if _, ok := row["sources"]; ok {
		return fmt.Sprintf("%s · %d 份资料", status, len(rows(row, "sources")))
	}
	return status
}

func ingestPicker(c *ui.Context, title string, entries []object, active object, open func(string)) {
	if len(entries) == 0 {
		return
	}
	current := "选择" + title
	options := make([]string, len(entries))
	for i, row := range entries {
		// A team may use the same name for different imports or sessions.
		name := str(row, "name")
		if runes := []rune(name); len(runes) > 24 {
			name = string(runes[:16]) + "…" + string(runes[len(runes)-8:])
		}
		options[i] = fmt.Sprintf("%d · %s · %s", i+1, name, ingestStatus(row))
		if str(row, "id") == str(active, "id") {
			current = options[i]
		}
	}
	if ui.Select(c.Key(title), &current, options).Label(title).Width(180).Tooltip(str(active, "name")).Changed() {
		if i := slices.Index(options, current); i >= 0 {
			open(str(entries[i], "id"))
		}
	}
}

func ingestSidebar(c *ui.Context, entries []object, active object, open func(string)) {
	if ingestCompact(c) || len(entries) == 0 {
		return
	}
	ui.List(c, nil, len(entries), func(i int) {
		row := entries[i]
		id, name := str(row, "id"), str(row, "name")
		selected := id == str(active, "id")
		b := flatButton(c.Key(id), name).FillWidth().Padding(10, 12).Tooltip(name)
		if selected {
			b.Background(c.Theme().SurfacePressed)
		}
		b.Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
				title := ui.Text(c, name).MaxLines(2)
				if selected {
					title.Bold().TextColor(c.Theme().Accent)
				}
				muted(c, ingestStatus(row))
			})
		}).OnClick(func() { open(id) })
	}).Width(206).Shrink(0).Padding(5, 8, 5, 5).Gap(4).Dividers(1, rule).Background(paper).Border(1, rule).Radius(10)
}

func ingestPanel(c *ui.Context, children func()) {
	ui.Column(c).Grow(1).MinWidth(0).MinHeight(0).Padding(14).Gap(10).Radius(10).Background(paper).Border(1, rule).Children(children)
}

func ingestPath(c *ui.Context, path string) ui.Element {
	return ui.Text(c, path).Grow(1).MinWidth(0).MaxLines(2).Tooltip(path)
}

func ingestCardTitle(c *ui.Context, title, note string) {
	ui.Text(c, title).MaxLines(2).Tooltip(title).Bold()
	if strings.TrimSpace(note) != "" {
		muted(c, note)
	}
}

func ingestSelect(c *ui.Context, name string, current *string, ids []string, names []string) bool {
	if len(ids) == 0 || len(ids) != len(names) {
		return false
	}
	index := slices.Index(ids, *current)
	if index < 0 {
		index = 0
	}
	choice := names[index]
	if ui.Select(c.Key(name), &choice, names).Label(name).MaxWidth(310).Changed() {
		if selected := slices.Index(names, choice); selected >= 0 {
			*current = ids[selected]
			return true
		}
	}
	return false
}

func ingestCategory(c *ui.Context, current *string, includeTranslation bool) {
	ids := knowledgeCategories
	names := []string{"通用知识", "主播档案", "翻译风格"}
	if includeTranslation {
		ids = append(slices.Clone(ids), "translation")
		names = append(names, "翻译纠错")
	}
	ingestSelect(c, "文件分类", current, ids, names)
}

func ingestCheck(c *ui.Context, selected map[string]bool, id, name string, disabled bool) bool {
	checked := selected[id]
	if ui.Checkbox(c.Key(id), &checked, name).MaxWidthPercent(100).Tooltip(name).Disabled(disabled).Changed() {
		if checked {
			selected[id] = true
		} else {
			delete(selected, id)
		}
		return true
	}
	return false
}

func ingestToggleAll(c *ui.Context, name string, selected map[string]bool, ids []string) {
	all := len(ids) > 0 && len(ids) == len(selected)
	if ui.Checkbox(c, &all, name).Disabled(len(ids) == 0).Changed() {
		clear(selected)
		if all {
			for _, id := range ids {
				selected[id] = true
			}
		}
	}
}

func ingestMessages(c *ui.Context, row object) {
	if err := str(row, "error"); err != "" {
		ui.Text(c, err).Selectable().FillWidth().TextColor(c.Theme().Danger)
	}
	for _, key := range []string{"errors", "warnings", "notices"} {
		for _, s := range ingestStrings(row[key]) {
			text := ui.Text(c, s).Selectable().FillWidth()
			switch key {
			case "errors":
				text.TextColor(c.Theme().Danger)
			case "warnings":
				text.TextColor(c.Theme().Warning)
			default:
				text.TextColor(c.Theme().TextMuted)
			}
		}
	}
}

func ingestStrings(value any) []string {
	switch values := value.(type) {
	case []string:
		return values
	case []any:
		result := make([]string, 0, len(values))
		for _, v := range values {
			if text, ok := v.(string); ok {
				result = append(result, text)
			}
		}
		return result
	}
	return nil
}

func ingestPager(c *ui.Context, n int, more bool, load func(int)) {
	if n <= 1 && !more {
		return
	}
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Button(c, "上一页").Disabled(n <= 1).OnClick(func() { load(n - 1) })
		muted(c, fmt.Sprintf("第 %d 页", n))
		ui.Button(c, "下一页").Disabled(!more).OnClick(func() { load(n + 1) })
	})
}

func ingestShort(s string) string { r := []rune(s); return string(r[:min(8, len(r))]) }

func (a *nativeApp) ingestCommit(path, key string, ids []string, direct bool, done func()) {
	if len(ids) == 0 || !a.admin() {
		return
	}
	title := "提交审核"
	if direct {
		title = "直接通过入库"
	}
	a.confirm(title, fmt.Sprintf("确认将选中的 %d 项%s？", len(ids), title), func() {
		if !a.admin() {
			a.fail(errors.New("管理权限已变化，请重新进入"))
			return
		}
		var result object
		a.post(path, object{key: ids, "auto_approve": direct}, &result, func() {
			count := num(result, "created")
			message := fmt.Sprintf("已生成 %d 个待审项", count)
			if direct {
				if _, ok := result["approved"]; ok {
					count = num(result, "approved")
				}
				message = fmt.Sprintf("已直接通过 %d 项，可在共享与同步中发布", count)
			}
			a.toast(message)
			done()
		})
	})
}
