package main

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
)

type localCopy struct {
	NonokaStorageItem
	display  string
	selected bool
}

type localStorageForm struct {
	view    NonokaStorageView
	slots   []localCopy
	order   string
	editing *localCopy
	label   string
	notice  string
	showDir bool
}

func localBytes(n int64) string {
	size := float64(n)
	units := []string{"B", "KB", "MB", "GB", "TB"}
	i := 0
	for size >= 1024 && i < len(units)-1 {
		size /= 1024
		i++
	}
	return strings.TrimSuffix(fmt.Sprintf("%.1f", size), ".0") + " " + units[i]
}

func (s *localStorageForm) set(view NonokaStorageView) {
	*s = localStorageForm{view: view, order: s.order, showDir: s.showDir}
	if s.order == "" {
		s.order = "默认排序"
	}
	counts, seen := map[string]int{}, map[string]int{}
	for _, slot := range view.Slots {
		counts[slot.Label]++
	}
	// Number duplicates once in the service's original order. Keep these
	// numbers, names and revisions unchanged through sort and confirmation.
	for _, slot := range view.Slots {
		label := slot.Label
		if counts[label] > 1 {
			seen[label]++
			label += fmt.Sprintf("（%d）", seen[label])
		}
		s.slots = append(s.slots, localCopy{NonokaStorageItem: slot, display: label})
	}
}

func (s *localStorageForm) ordered() []*localCopy {
	copies := make([]*localCopy, len(s.slots))
	for i := range s.slots {
		copies[i] = &s.slots[i]
	}
	switch s.order {
	case "按占用从大到小":
		slices.SortStableFunc(copies, func(a, b *localCopy) int { return cmp.Compare(b.Bytes, a.Bytes) })
	case "按名称排序":
		slices.SortStableFunc(copies, func(a, b *localCopy) int { return cmp.Compare(a.Label, b.Label) })
	}
	return copies
}

func (s *localStorageForm) selection(quick bool) []localCopy {
	var list []localCopy
	for _, slot := range s.slots {
		if slot.CanDelete && ((quick && slot.CanClean) || (!quick && slot.selected)) {
			list = append(list, slot)
		}
	}
	return list
}

func localCopyBytes(items []localCopy) int64 {
	var n int64
	for _, slot := range items {
		n += slot.Bytes
	}
	return n
}

func localCleanupPlan(items []localCopy, quick bool) (NonokaCleanupRequest, string) {
	request := NonokaCleanupRequest{Quick: quick}
	var text strings.Builder
	fmt.Fprintf(&text, "将永久删除 %d 个知识库，预计释放 %s。\n", len(items), localBytes(localCopyBytes(items)))
	previous, manual := false, false
	for _, slot := range items {
		request.Items = append(request.Items, NonokaCleanupItem{Name: slot.Name, Revision: slot.Revision})
		fmt.Fprintf(&text, "\n%s  %s  %s  %d 个文件  %s", slot.display, slot.ReleaseName, localTimestamp(slot.UpdatedAt), slot.Files, localBytes(slot.Bytes))
		previous = previous || slot.Previous
		manual = manual || !slot.CanClean
	}
	text.WriteString("\n\n原始版和本地版将一起删除，不影响 Nonoka X 当前知识库和云端数据。")
	if manual {
		text.WriteString("\n所选知识库含本机保存的内容或改动，删除后无法恢复。请先确认已备份。")
	}
	if previous {
		text.WriteString("\n删除后将无法切回上一个知识库。")
	}
	return request, text.String()
}

func (a *nativeApp) openLocalStorage() {
	a.local.panel = localStoragePanel
	a.reloadLocalStorage("")
}

func (a *nativeApp) reloadLocalStorage(notice string) {
	var view NonokaStorageView
	var status NonokaStatusView
	svc := a.svc
	a.task("正在统计占用空间", func() error {
		var err error
		view, err = svc.NonokaStorage()
		var statusErr error
		status, statusErr = svc.NonokaStatus()
		return errors.Join(err, statusErr)
	}, func(err error) {
		l := &a.local
		l.status = status
		l.loaded = err == nil
		l.storage.set(view)
		l.storage.notice = notice
		l.notice = ""
		if err != nil {
			a.fail(err)
		}
	})
}

func (a *nativeApp) confirmLocalCleanup(items []localCopy, quick bool) {
	if len(items) == 0 {
		return
	}
	request, body := localCleanupPlan(items, quick)
	title := "确认删除知识库"
	if quick {
		title = "确认清理知识库"
	}
	a.confirm(title, body, func() {
		var result NonokaCleanupResult
		svc := a.svc
		a.task("正在删除所选知识库", func() error {
			var err error
			result, err = svc.RemoveNonokaCopies(request)
			return err
		}, func(err error) {
			// Even a rejected request may mean that another process has changed
			// the active copy. Refresh both lists before allowing a new selection.
			if err != nil {
				a.reloadLocalStorage(err.Error())
				return
			}
			a.reloadLocalStorage(fmt.Sprintf("已删除 %d 个知识库，释放 %s。%s", result.Removed, localBytes(result.FreedBytes), result.Warning))
		})
	})
}

func (a *nativeApp) viewLocalStorage(c *ui.Context) {
	f := &a.local.storage
	busy := a.busy != ""
	if f.editing != nil {
		slot := *f.editing
		var submitted bool
		localPanelBody(c.Key("rename")).Children(func() {
			heading(c, "重命名知识库")
			muted(c, slot.display+"   "+localTimestamp(slot.UpdatedAt))
			ui.Field(c, "本机显示名称", func() {
				submitted = textField(c.Key(slot.Name), &f.label).Disabled(busy).AutoFocus().Submitted()
			})
		})
		localPanelBar(c, func() {
			ui.Spacer(c)
			if secondaryButton(c, "取消").Disabled(busy).Clicked() {
				f.editing = nil
			}
			next := strings.TrimSpace(f.label)
			blocked := busy || next == "" || next == slot.Label
			if primaryButton(c, "保存").Disabled(blocked).Clicked() || (submitted && !blocked) {
				svc := a.svc
				a.run("正在重命名", func() error {
					return svc.RenameNonokaCopy(slot.Name, slot.Label, next)
				}, func() { a.reloadLocalStorage("已更新本机显示名称") })
			}
		})
		return
	}
	var eligible int
	var eligibleBytes int64
	var partial bool
	for _, slot := range f.slots {
		if slot.CanDelete {
			eligible++
			eligibleBytes += slot.Bytes
		}
		partial = partial || slot.Incomplete
	}
	quick := f.selection(true)
	quickBytes := localCopyBytes(quick)
	total := f.view.TotalBytes
	localPanelBar(c, func() {
		caption := "总占用"
		if partial {
			caption = "已统计"
		}
		muted(c, caption)
		ui.Text(c, localBytes(total)).FontWeight(600).FontSize(22)
		muted(c, fmt.Sprintf("%d 个知识库", len(f.slots)))
		ui.Spacer(c)
		if secondaryButton(c, "刷新列表").Disabled(busy).Clicked() {
			a.reloadLocalStorage("")
		}
		if primaryButton(c, "一键清理").Disabled(busy || len(quick) == 0).Tooltip("仅清理未使用且无本地改动的团队库").Clicked() {
			a.confirmLocalCleanup(quick, true)
		}
	})
	if total > 0 {
		ui.Row(c).Height(8).Shrink(0).Radius(4).Clip().Children(func() {
			for _, part := range []struct {
				bytes int64
				color ui.Color
			}{{quickBytes, c.Theme().Success}, {eligibleBytes - quickBytes, accentMark}, {total - eligibleBytes, inkFaint}} {
				if part.bytes > 0 {
					ui.Box(c).FillHeight().Grow(float32(part.bytes)).Background(part.color)
				}
			}
		})
	}
	ui.Column(c).Shrink(0).Gap(4).Children(func() {
		muted(c, fmt.Sprintf("可一键清理 %s     仅手动删除 %s     已保护 %s", localBytes(quickBytes), localBytes(eligibleBytes-quickBytes), localBytes(total-eligibleBytes)))
		if partial {
			muted(c, "无法完整读取的知识库不计入总占用，也不能删除。")
		}
		if f.notice != "" {
			localPanelBody(c.Key("notice")).MaxHeight(56).Children(func() { paragraph(c, f.notice) })
		}
	})
	if len(f.slots) == 0 {
		if !busy {
			muted(c, "暂无本地知识库")
		}
		return
	}
	localPanelBar(c, func() {
		all := eligible > 0 && len(f.selection(false)) == eligible
		if ui.Checkbox(c, &all, "全选可删除项").Disabled(busy || eligible == 0).Changed() {
			for i, slot := range f.slots {
				f.slots[i].selected = all && slot.CanDelete
			}
		}
		ui.Spacer(c)
		selectField(c, &f.order, []string{"默认排序", "按占用从大到小", "按名称排序"}).Label("知识库排序").Disabled(busy)
	})
	localPanelBody(c.Key("copies")).Label("知识库清单").Dividers(1, rule).Children(func() {
		for _, slot := range f.ordered() {
			ui.Row(c.Key(slot.Name)).Gap(12).Padding(6, 0).Children(func() {
				ui.Checkbox(c, &slot.selected, "").Label("选择 " + slot.display).Disabled(busy || !slot.CanDelete)
				ui.Column(c).Grow(1).Gap(5).Children(func() {
					ui.Row(c).Gap(8).Children(func() {
						ui.Text(c, slot.display).FontWeight(600).Shrink(1)
						if slot.CanClean {
							localTag(c, "可清理", false)
						} else if slot.Reason != "" {
							ui.Text(c, slot.Reason).FontSize(13).TextColor(c.Theme().TextMuted).MaxWidth(170).Shrink(0)
						}
					})
					muted(c, "保存时间  "+localTimestamp(slot.UpdatedAt))
				})
				size := localBytes(slot.Bytes)
				if slot.Incomplete {
					size = "未知"
				}
				ui.Text(c, size).FontWeight(600).Shrink(0)
				if secondaryButton(c, "重命名").Label("重命名 " + slot.display).Disabled(busy).Clicked() {
					f.editing = slot
					f.label = slot.Label
				}
				if slot.CanDelete {
					if secondaryButton(c, "删除").Label("删除 " + slot.display).Disabled(busy).Clicked() {
						a.confirmLocalCleanup([]localCopy{*slot}, false)
					}
				} else {
					ui.Text(c, "保护中").Width(58).TextAlign(ui.Center).FontSize(13).TextColor(c.Theme().TextMuted)
				}
			})
		}
	})
	chosen := f.selection(false)
	localPanelBar(c, func() {
		if action(c, "存放位置") {
			f.showDir = !f.showDir
		}
		ui.Spacer(c)
		muted(c, fmt.Sprintf("已选 %d 项 · %s", len(chosen), localBytes(localCopyBytes(chosen))))
		if secondaryButton(c, "删除所选").Disabled(busy || len(chosen) == 0).Clicked() {
			a.confirmLocalCleanup(chosen, false)
		}
	})
	if f.showDir {
		localPath(c, f.view.SlotsDir)
	}
}
