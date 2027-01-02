package main

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
)

const libraryDefaultWidth = 276

// Both workspaces use the same geometry. Only dragging the divider updates
// the stored width. A smaller window should never replace that preference.
func librarySplit(c *ui.Context, preferred *float32, minimum float32, listLabel, bodyLabel string, list, body func()) bool {
	const inset = 8 // on either side of the 1 DIP divider
	if *preferred == 0 {
		*preferred = libraryDefaultWidth
	}
	workspace := contentWidth(c)
	limit := max(minimum, min(480, workspace*0.38, workspace-412-inset-1))
	width := max(minimum, min(*preferred, limit))
	split := ui.Split(c, &width, func() {
		panel(c).Grow(1).AlignSelf(ui.Stretch).Margin(0, inset, 0, 0).Label(listLabel).
			Padding(13, 10, 6, 10).Clip().Gap(10).Children(list)
	}, func() {
		panel(c).Grow(1).AlignSelf(ui.Stretch).Margin(0, 0, 0, inset).Label(bodyLabel).Clip().Children(body)
	}).Grow(1).FillWidth()
	if !split.Changed() {
		return false
	}
	*preferred = max(minimum, min(width, limit))
	return true
}

func librarySearch(c *ui.Context, query *string, hint string) (changed, submitted bool) {
	ui.Box(c).FillWidth().Height(36).Shrink(0).Children(func() {
		field := textField(c, query).Fill().Padding(0, 30, 0, 32).Label("搜索词条").Placeholder(hint).Tooltip(hint + " (Ctrl+K)")
		ui.Box(c).Absolute().Left(10).Top(0).Bottom(0).Center().TextColor(c.Theme().TextMuted).PassThrough().Children(func() {
			symbol(c, "search", 15)
		})
		if c.Shortcut(ui.Cmd, ui.KeyK) {
			field.Focus().SetTextSelection(0, utf8.RuneCountInString(*query))
		}
		changed, submitted = field.Changed(), field.Submitted()
		if *query != "" {
			clear := flatButton(c, "清空搜索").Tooltip("清空搜索").KeepFocus().Absolute().Right(4).Top(5).Size(26, 26).Center()
			clear.Children(func() { symbol(c, "x", 14) })
			if clear.Clicked() || field.Shortcut(0, ui.KeyEscape) {
				*query = ""
				changed = true
				field.Focus()
			}
		}
	})
	return
}

func libraryTabs(c *ui.Context, selected *int, label string, names ...string) bool {
	t := c.Theme()
	parts := ui.SegmentedBase(c, selected, len(names))
	parts.Track.Label(label).AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(2).Children(func() {
		for i, name := range names {
			item := parts.Segment(i).Height(32).Padding(0, 7).Radius(6).Label(name)
			if i == *selected {
				item.Background(accentSoft).TextColor(t.Accent)
			} else if item.Hovered() {
				item.Background(t.SurfaceHover)
			}
			item.Children(func() {
				text := ui.Text(c, name).FontSize(13).SingleLine()
				if i == *selected {
					text.FontWeight(600)
				}
			})
		}
	})
	return parts.Track.Changed()
}

func libraryItem(c *ui.Context, title, intro string, selected bool, marker func()) {
	ui.Column(c).FillWidth().Gap(3).Padding(10).Children(func() {
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			tip := title
			if intro != "" {
				tip += "\n" + intro
			}
			entryListName(c, title, selected).Grow(1).MinWidth(0).Tooltip(tip)
			marker()
		})
		if intro != "" {
			ui.Text(c, strings.ReplaceAll(intro, "\n", " ")).SingleLine().FontSize(12).TextColor(c.Theme().TextMuted).Tooltip(intro)
		}
	})
}

func libraryListFooter(c *ui.Context, total int, busy, filtered bool) (clear, refresh bool) {
	ui.Box(c).Height(1).FillWidth().Background(rule)
	ui.Row(c).FillWidth().Height(30).Shrink(0).AlignItems(ui.Center).Padding(0, 4).Children(func() {
		count := fmt.Sprintf("共 %d 条", total)
		ui.Text(c, count).FontSize(13).TextColor(c.Theme().TextMuted).SingleLine().Grow(1).MinWidth(0).Tooltip(count)
		if filtered {
			clear = flatButton(c, "清除筛选").Padding(4).TextColor(c.Theme().Accent).Children(func() {
				ui.Text(c, "清除筛选").FontSize(13)
			}).Clicked()
		}
		b := flatButton(c, "刷新词条列表").Tooltip("刷新词条列表").Size(30, 30).Center().Disabled(busy)
		b.Children(func() { symbol(c, "rotate-cw", 16) })
		refresh = b.Clicked()
	})
	return
}

func libraryHeader(c *ui.Context, title string, actions func()) {
	ui.Row(c).FillWidth().Shrink(0).AlignItems(ui.Center).Padding(11, 14).Gap(10).Children(func() {
		entryTitle(c, title).MinWidth(0).SingleLine().Label("词条标题 " + title)
		actions()
	})
}

func libraryToolbar(c *ui.Context, tab *int, names []string, tools func()) {
	ui.Row(c).FillWidth().Shrink(0).Padding(6, 10).Gap(6).AlignItems(ui.Center).Background(surfaceSoft).
		BorderWidth(1, 0).BorderColor(rule).Children(func() {
		libraryTabs(c, tab, "正文视图", names...)
		ui.Spacer(c)
		tools()
	})
}

func libraryFooter(c *ui.Context, info string, count int) {
	ui.Row(c).Height(47).FillWidth().Shrink(0).Padding(0, 14).Gap(10).AlignItems(ui.Center).
		BorderWidth(1, 0, 0, 0).BorderColor(rule).FontSize(12).TextColor(c.Theme().TextMuted).Children(func() {
		ui.Text(c, info).SingleLine().Grow(1).MinWidth(0).Tooltip(info)
		ui.Textf(c, "%d 字", count).SingleLine().Shrink(0)
	})
}
