package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

type localState struct {
	status   NonokaStatusView
	loaded   bool
	notice   string
	archived bool
	panel    string
	config   localModelForm
	storage  localStorageForm
	extract  localExtractForm
	merge    localMergeForm
	archive  localArchiveForm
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

func (a *nativeApp) refreshLocal() {
	var status NonokaStatusView
	svc := a.svc
	a.task("正在读取知识库", func() error {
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
	fg, bg := ui.Hex("#3f6b4f"), ui.Hex("#eef3ee")
	if warning {
		fg, bg = ui.Hex("#8a5a1a"), ui.Hex("#fbf3e2")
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
		ui.Column(c).MaxWidth(1080).FillWidth().AlignSelf(ui.Center).Gap(22).Children(func() {
			bar(c, func() {
				ui.Text(c, "知识库配置").FontSize(24).Bold()
				ui.Spacer(c)
				if !s.HasLiveDB && action(c, "选择文件夹") {
					a.pickLocalDirectory()
				}
			})
			card(c, func() {
				ui.Row(c).Gap(14).Padding(6).Wrap().Children(func() {
					ui.Box(c).Size(50, 50).Radius(12).Center().Background(ui.Hex("#fff4e8")).TextColor(c.Theme().Accent).Children(func() {
						symbol(c, "book-open", 26)
					})
					ui.Column(c).Grow(1).MinWidth(230).Gap(6).Children(func() {
						if s.HasLiveDB {
							bar(c, func() {
								name := s.ActiveLabel
								if name == "" {
									name = "当前知识库"
								}
								ui.Text(c, name).Bold().FontSize(17).Shrink(1)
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
							muted(c, s.NonokaDir)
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
					ui.Button(c, "").Label("刷新本地知识库").Tooltip("刷新本地知识库").Size(38, 38).Padding(0).Center().Disabled(a.busy != "").Children(func() { symbol(c, "rotate-cw", 17) }).OnClick(a.refreshLocal)
					if ui.PrimaryButton(c, "").Label(localMergePanel).Height(38).Disabled(a.busy != "").Children(func() { symbol(c, "merge", 16); ui.Text(c, localMergePanel) }).Clicked() {
						a.openLocalMerge(true, nil)
					}
					ui.MenuButton(c, "更多", func(m *ui.Menu) {
						if m.Item(localExtractPanel).Chosen() {
							a.openLocalExtract(nil)
						}
						if m.Item(localReplacePanel).Chosen() {
							a.openLocalMerge(false, nil)
						}
						if m.Item(localArchivePanel).Chosen() {
							a.openLocalArchives()
						}
					}).Label("更多知识库操作").Height(38).Disabled(a.busy != "")
				})
			})
			if l.notice != "" {
				bar(c, func() {
					ui.Text(c, l.notice).Grow(1).TextColor(ui.Hex("#3f6b4f"))
					if l.archived && action(c, "查看学习归档") {
						a.openLocalArchives()
					}
				})
			}
			card(c, func() {
				bar(c, func() {
					heading(c, "已保存的知识库")
					ui.Spacer(c)
					if ui.Button(c, localStoragePanel).Disabled(a.busy != "").Clicked() {
						a.openLocalStorage()
					}
				})
				if len(s.Slots) == 0 && l.loaded {
					muted(c, "暂无已保存的知识库")
				}
				for _, slot := range s.Slots {
					ui.Row(c.Key(slot.Name)).Padding(8, 0).Gap(10).Children(func() {
						ui.Column(c).Grow(1).Gap(6).Children(func() {
							bar(c, func() {
								ui.Text(c, slot.Label).Bold().Shrink(1)
								if slot.Active {
									localTag(c, "使用中", false)
								}
							})
							var meta []string
							if slot.ReleaseName != "" {
								meta = append(meta, slot.ReleaseName)
							}
							if slot.Subjects > 0 {
								meta = append(meta, fmt.Sprintf("%d 个词条", slot.Subjects))
							}
							if slot.UpdatedAt != "" {
								meta = append(meta, localTimestamp(slot.UpdatedAt))
							}
							if len(meta) > 0 {
								muted(c, strings.Join(meta, "   ·   "))
							}
						})
						if !slot.Active && ui.Button(c, "切换").Label("切换到 "+slot.Label).Disabled(a.busy != "").Clicked() {
							a.switchLocalLibrary(slot)
						}
					})
				}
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
		flatButton(c, "关闭").Tooltip("关闭").Absolute().Top(14).Right(16).Size(36, 36).Center().Disabled(a.busy != "").Children(func() { symbol(c, "x", 18) }).OnClick(a.closeLocalOverlay)
		ui.Scroll(c).MaxHeight(h-136).Shrink(1).Gap(12).Padding(2, 6).Children(func() {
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
				a.viewLocalModelForm(c)
			}
		})
	})
}
