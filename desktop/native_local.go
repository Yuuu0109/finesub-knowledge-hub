package main

import (
	"context"
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"
)

type localState struct {
	status    NonokaStatusView
	loaded    bool
	notice    string
	archived  bool
	panel     string
	configTab int
	config    localModelForm
	storage   localStorageForm
	extract   localExtractForm
	merge     localMergeForm
	archive   localArchiveForm
}

const (
	localStoragePanel = "管理本地知识库"
	localMergePanel   = "合并知识库"
	localReplacePanel = "替换知识库"
	localExtractPanel = "提取知识库"
	localArchivePanel = "学习归档"
)

func (a *nativeApp) enterLocal() {
	if a.route == "config" {
		a.loadLocalConfig()
		return
	}
	a.refreshLocal()
}

func (a *nativeApp) readLibrary(work func(context.Context) error, finish func(error)) {
	if a.busy != "" {
		return
	}
	ctx, cancel := context.WithCancel(a.editorContext())
	a.cancelLibraryRead = cancel
	a.task("正在读取知识库", func() error { return work(ctx) }, func(err error) {
		defer cancel()
		a.cancelLibraryRead = nil
		if ctx.Err() == nil {
			finish(err)
		}
	})
}

func (a *nativeApp) refreshLocal() {
	var status NonokaStatusView
	svc := a.svc
	a.readLibrary(func(context.Context) error {
		var err error
		status, err = svc.NonokaStatus()
		return err
	}, func(err error) {
		a.local.status = status
		a.local.loaded = err == nil
		if err != nil {
			a.fail(err)
		}
	})
}

func (a *nativeApp) pickLocalDirectory() {
	var next *NonokaStatusView
	svc := a.svc
	a.run("选择知识库文件夹", func() error {
		var err error
		next, err = svc.PickNonokaDir()
		return err
	}, func() {
		if next != nil {
			a.local.status = *next
			a.local.loaded = true
			a.local.notice = ""
		}
	})
}

func (a *nativeApp) switchLocalLibrary(slot NonokaSlotItem) {
	var result NonokaApplyResult
	svc := a.svc
	a.run("正在切换知识库", func() error {
		var err error
		result, err = svc.SwitchNonokaSlot(slot.Name)
		return err
	}, func() { a.showLocalResult(result) })
}

func (a *nativeApp) showLocalResult(result NonokaApplyResult) {
	l := &a.local
	l.loaded = true
	l.status = result.Status
	if a.route == "releases" {
		a.releases.local = result.Status
	}
	name := result.Status.ActiveLabel
	if name == "" {
		name = result.Active
	}
	l.notice = "已切换至 " + name
	if result.SavedPreviousEdits {
		l.notice += "（原改动已自动保存）"
	}
	l.archived = false
	if s := result.Learning; s != nil {
		l.archived = true
		l.notice += fmt.Sprintf("，导入学习事件 %d 条、证据 %d 条，去重 %d 条，未匹配 %d 条已在本机归档", s.Events, s.Evidence, s.Duplicates, s.Archived)
	}
	if a.route != "local" {
		a.toast(l.notice)
	}
}

func localTimestamp(raw string) string {
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t.Local().Format("2006-01-02 15:04")
	}
	return raw
}

func localTag(c *ui.Context, title string, warning bool) {
	fg, bg := c.Theme().Success, successSoft
	if warning {
		fg, bg = c.Theme().Warning, warningSoft
	}
	ui.Badge(c, title).Radius(4).TextColor(fg).Background(bg)
}

func (a *nativeApp) viewLocal(c *ui.Context) {
	if a.route == "config" {
		a.viewLocalConfig(c)
		return
	}
	l := &a.local
	s := l.status
	page(c, func() {
		ui.Column(c).MaxWidth(1080).FillWidth().AlignSelf(ui.Center).Gap(18).Children(func() {
			bar(c, func() {
				pageTitle(c, "知识库配置")
				ui.Spacer(c)
				if !s.HasLiveDB && action(c, "选择文件夹") {
					a.pickLocalDirectory()
				}
			})
			card(c, func() {
				ui.Row(c).FillWidth().Gap(10).Padding(6, 4).Children(func() {
					ui.Box(c).Size(50, 50).Shrink(0).Margin(0, 6, 0, 0).Radius(12).Center().Background(accentSoft).TextColor(c.Theme().Accent).Children(func() {
						symbol(c, "book-open", 26)
					})
					ui.Column(c).Grow(1).MinWidth(0).Gap(6).Children(func() {
						if s.HasLiveDB {
							ui.Row(c).FillWidth().Gap(8).Children(func() {
								name := s.ActiveLabel
								if name == "" {
									name = "当前知识库"
								}
								ui.Text(c, name).FontWeight(600).FontSize(16).SingleLine().Shrink(1).Tooltip(name)
								localTag(c, "使用中", false)
								if s.HasUnsavedEdits {
									localTag(c, "有本地改动", true)
								} else {
									for _, slot := range s.Slots {
										if slot.Active && slot.Subjects > 0 {
											muted(c, fmt.Sprintf("%d 个词条", slot.Subjects))
										}
									}
								}
							})
							ui.Text(c, s.NonokaDir).Font(monoFont).FontSize(12).TextColor(c.Theme().TextMuted).MaxLines(2).Tooltip(s.NonokaDir).Selectable()
						} else if !l.loaded && a.busy != "" {
							heading(c, "正在读取知识库…")
						} else if !l.loaded {
							heading(c, "未能读取本机知识库")
							muted(c, "请刷新重试")
						} else {
							heading(c, "未找到本机知识库")
							muted(c, "请选择包含 knowledge.sqlite 的文件夹")
						}
					})
					secondaryButton(c, "").Label("刷新本地知识库").Tooltip("刷新本地知识库").Size(38, 38).Padding(0).Center().Disabled(a.busy != "").Children(func() { symbol(c, "rotate-cw", 17) }).OnClick(a.refreshLocal)
					if buttonIcon(c, standardControl(primaryButton(c, "")), "merge", localMergePanel).Disabled(a.busy != "").Clicked() {
						a.openLocalMerge(true, nil)
					}
					standardControl(menuButton(c, "更多", func(m *ui.Menu) {
						if m.Item(localExtractPanel).Chosen() {
							a.openLocalExtract(nil)
						}
						if m.Item(localReplacePanel).Chosen() {
							a.openLocalMerge(false, nil)
						}
						if m.Item(localArchivePanel).Chosen() {
							a.openLocalArchives()
						}
					})).Label("更多知识库操作").Disabled(a.busy != "")
				})
			})
			if l.notice != "" {
				bar(c, func() {
					ui.Text(c, l.notice).Grow(1).TextColor(c.Theme().Success)
					if l.archived && action(c, "查看学习归档") {
						a.openLocalArchives()
					}
				})
			}
			card(c, func() {
				bar(c, func() {
					heading(c, "已保存的知识库")
					ui.Spacer(c)
					if secondaryButton(c, localStoragePanel).Disabled(a.busy != "").Clicked() {
						a.openLocalStorage()
					}
				})
				if len(s.Slots) == 0 && l.loaded {
					muted(c, "暂无已保存的知识库")
				}
				ui.Column(c).FillWidth().Dividers(1, rule).Gap(1).Children(func() {
					for _, slot := range s.Slots {
						ui.Row(c.Key(slot.Name)).FillWidth().Padding(11, 0).Gap(12).Children(func() {
							ui.Column(c).Grow(1).MinWidth(0).Gap(5).Children(func() {
								ui.Row(c).FillWidth().Gap(8).Children(func() {
									ui.Text(c, slot.Label).FontWeight(600).SingleLine().Shrink(1).Tooltip(slot.Label)
									if slot.Active {
										localTag(c, "使用中", false)
									}
								})
								ui.Row(c).FillWidth().Gap(14).Children(func() {
									if slot.ReleaseName != "" {
										ui.Text(c, slot.ReleaseName).FontSize(13).TextColor(c.Theme().TextMuted).SingleLine().Shrink(1).Tooltip(slot.ReleaseName)
									}
									if slot.Subjects > 0 {
										ui.Textf(c, "%d 个词条", slot.Subjects).FontSize(13).TextColor(c.Theme().TextMuted).SingleLine().Shrink(0)
									}
									if slot.UpdatedAt != "" {
										ui.Text(c, localTimestamp(slot.UpdatedAt)).FontSize(13).TextColor(c.Theme().TextMuted).SingleLine().Shrink(0)
									}
								})
							})
							if !slot.Active && secondaryButton(c, "切换").Label("切换到 "+slot.Label).Disabled(a.busy != "").Clicked() {
								a.switchLocalLibrary(slot)
							}
						})
					}
				})
			})
		})
	})
}

// Extraction and verified team previews can also open from the cloud workspace.
// Keep handles only until the dialog closes or the account changes.
func (a *nativeApp) closeLocalOverlay() {
	l := &a.local
	if l.extract.summary != nil {
		a.svc.DiscardNonokaSource(l.extract.summary.ID)
	}
	if l.merge.plan != nil {
		a.svc.DiscardLocalKnowledge(l.merge.plan.ID)
	}
	l.panel = ""
	l.merge = localMergeForm{}
	l.extract = localExtractForm{}
	l.archive = localArchiveForm{}
	l.storage = localStorageForm{}
	l.configTab = 0
	l.config = localModelForm{}
}

func (a *nativeApp) viewLocalOverlay(c *ui.Context) {
	l := &a.local
	if l.panel == "" {
		return
	}
	_, h := c.Size()
	width := float32(620)
	if l.panel == localStoragePanel {
		width = 820
	}
	if l.merge.plan != nil {
		width = 1000
	}
	var closePanel func()
	if a.busy == "" {
		closePanel = a.closeLocalOverlay
	}
	nativeDialog(c, l.panel, width, closePanel, func() {
		ui.Column(c).MaxHeight(h-136).Shrink(1).Gap(12).Padding(2, 6).Children(func() {
			switch l.panel {
			case localStoragePanel:
				a.viewLocalStorage(c)
			case localMergePanel, localReplacePanel:
				a.viewLocalMerge(c)
			case localExtractPanel:
				a.viewLocalExtract(c)
			case localArchivePanel:
				a.viewLocalArchives(c)
			case localConfigPanel:
				a.localConfigPages(c)
			}
		})
	})
}
