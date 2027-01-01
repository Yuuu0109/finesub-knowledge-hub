package main

import (
	"errors"
	"fmt"

	"github.com/egoist/mygo/ui"
)

// Only the body gives up height when a local dialog reaches its limit. Leave
// room for the scrollbar beside text and buttons, including focus rings.
func localPanelBody(c *ui.Context) ui.Element {
	return ui.Scroll(c).Shrink(1).Gap(8).Padding(2, 12, 2, 2)
}

func localPanelBar(c *ui.Context, content func()) {
	ui.Row(c).FillWidth().Shrink(0).AlignItems(ui.Center).Gap(8).Wrap().Children(content)
}

func localPath(c *ui.Context, path string) {
	localPanelBody(c).MaxHeight(64).Shrink(0).Children(func() { paragraph(c, path) })
}

type localExtractForm struct {
	origin       string
	includeLocal bool
	summary      *NonokaSourceSummary
	saved        string
	use          func([]byte)
}

const (
	originLive   = "当前知识库"
	originDB     = "知识库文件"
	originFolder = "知识库文件夹"
)

func localSourceKey(label string) string {
	switch label {
	case originLive:
		return "current"
	case originDB:
		return "file"
	case originFolder:
		return "folder"
	}
	return ""
}

func (a *nativeApp) openLocalExtract(use func([]byte)) {
	if a.busy != "" {
		return
	}
	origin := originDB
	if a.local.status.HasLiveDB {
		origin = originLive
	}
	a.local.panel = localExtractPanel
	a.local.extract = localExtractForm{origin: origin, use: use}
}

func (a *nativeApp) viewLocalExtract(c *ui.Context) {
	f := &a.local.extract
	busy := a.busy != ""
	svc := a.svc
	if f.summary == nil {
		localPanelBody(c).Children(func() {
			ui.Field(c, "从哪里提取", func() {
				if selectField(c, &f.origin, []string{originLive, originDB, originFolder}).Disabled(busy).Changed() {
					f.includeLocal = false
				}
			})
			ui.Checkbox(c, &f.includeLocal, "包含仅自己可见的内容").Disabled(busy)
		})
		run := map[string]string{originLive: "开始提取", originDB: "选择文件", originFolder: "选择文件夹"}[f.origin]
		if primaryButton(c, run).Shrink(0).Disabled(busy).Clicked() {
			origin, include := localSourceKey(f.origin), f.includeLocal
			var summary *NonokaSourceSummary
			a.run("正在提取知识库", func() error {
				var err error
				summary, err = svc.ExtractNonokaSource(origin, include)
				return err
			}, func() { f.summary = summary })
		}
		return
	}
	s := *f.summary
	localPanelBody(c).Children(func() {
		heading(c, fmt.Sprintf("已提取 %d 个词条 · %s", s.Exported, localBytes(int64(s.Bytes))))
		if s.Method == "rendered-fallback" || s.Schema == 0 {
			paragraph(c, "Markdown 缺少可见性信息，分享前请逐条确认没有私人内容。")
		} else if f.includeLocal {
			paragraph(c, "可能包含私人内容，分享前请检查。")
		}
		muted(c, fmt.Sprintf("已跳过 %d 个私人词条、%d 条私人内容，移除 %d 行隐私信息", s.SkippedSubjects, s.SkippedNodes, s.SkippedPrivateLines))
		if f.saved != "" {
			paragraph(c, "已保存到 "+f.saved)
		}
	})
	localPanelBar(c, func() {
		if secondaryButton(c, "重新提取").Disabled(busy).Clicked() {
			svc.DiscardNonokaSource(s.ID)
			f.summary = nil
			f.saved = ""
			f.includeLocal = false
		}
		ui.Spacer(c)
		if secondaryButton(c, "保存到电脑").Disabled(busy).Clicked() {
			a.saveLocalFile(func() (string, error) { return svc.SaveNonokaSource(s.ID) }, &f.saved)
		}
		if f.use != nil && primaryButton(c, "用于汇总").Disabled(busy).Clicked() {
			data, err := svc.ReadNonokaSource(s.ID)
			if err == nil && len(data) != s.Bytes {
				err = errors.New("提取包长度不一致，请重新提取")
			}
			if err != nil {
				a.fail(err)
				return
			}
			// Pass bytes to the draft only. The user still chooses whether to upload.
			use := f.use
			a.closeLocalOverlay()
			use(data)
		}
	})
}

func (a *nativeApp) saveLocalFile(save func() (string, error), dest *string) {
	var path string
	a.run("正在保存文件", func() error {
		var err error
		path, err = save()
		return err
	}, func() {
		if path != "" {
			*dest = path
		}
	})
}

type localArchiveForm struct {
	list    []LearningArchive
	current *LearningArchive
	details ArchivePage
	offset  int
	saved   string
}

const localArchiveLimit = 20

func (a *nativeApp) openLocalArchives() {
	svc := a.svc
	var archives []LearningArchive
	a.run("正在读取学习归档", func() error {
		var err error
		archives, err = svc.ListLearningArchives()
		return err
	}, func() {
		a.local.panel = localArchivePanel
		a.local.archive = localArchiveForm{list: archives}
	})
}

func (a *nativeApp) openArchivePage(source LearningArchive, offset int) {
	svc := a.svc
	var details ArchivePage
	a.run("正在读取归档明细", func() error {
		var err error
		details, err = svc.ReadLearningArchive(source.ID, offset, localArchiveLimit)
		return err
	}, func() {
		f := &a.local.archive
		f.current = &source
		f.details = details
		f.offset = offset
		f.saved = ""
	})
}

func localArchiveSummary(c *ui.Context, source LearningArchive) {
	ui.Column(c).Grow(1).Gap(5).Children(func() {
		ui.Text(c, source.Source).FontWeight(600)
		muted(c, fmt.Sprintf("%s · 未匹配 %d 条 · 去重 %d 条", localTimestamp(source.CreatedAt), source.Archived, source.Duplicates))
	})
}

func (a *nativeApp) viewLocalArchives(c *ui.Context) {
	f := &a.local.archive
	busy := a.busy != ""
	if f.current == nil {
		localPanelBar(c, func() {
			muted(c, fmt.Sprintf("仅保存在本机 · %d 份来源库", len(f.list)))
			ui.Spacer(c)
			if secondaryButton(c, "刷新归档").Disabled(busy).Clicked() {
				a.openLocalArchives()
			}
		})
		if len(f.list) == 0 {
			muted(c, "暂无学习归档")
			return
		}
		localPanelBody(c.Key("archives")).Label("学习归档列表").Gap(12).Dividers(1, rule).Children(func() {
			for _, item := range f.list {
				ui.Row(c.Key(item.ID)).Gap(10).Padding(4, 0).Children(func() {
					localArchiveSummary(c, item)
					if secondaryButton(c, "查看明细").Shrink(0).Disabled(busy).Clicked() {
						a.openArchivePage(item, 0)
					}
				})
			}
		})
		return
	}
	current := *f.current
	localPanelBar(c, func() {
		if secondaryButton(c, "返回列表").Disabled(busy).Clicked() {
			f.current = nil
		}
		ui.Spacer(c)
		if secondaryButton(c, "刷新归档").Disabled(busy).Clicked() {
			a.openArchivePage(current, f.offset)
		}
	})
	localPanelBody(c.Key(f.offset)).Label("未匹配原因").Gap(12).Children(func() {
		bar(c, func() { localArchiveSummary(c, current) })
		if f.details.Total == 0 {
			muted(c, "没有未匹配的记录")
		} else {
			for _, item := range f.details.Items {
				ui.Column(c).Gap(6).Children(func() {
					ui.Text(c, item.Kind+"  "+item.Reason).FontWeight(600)
					paragraph(c, item.Value)
				})
			}
		}
	})
	if f.details.Total > localArchiveLimit {
		localPanelBar(c, func() {
			muted(c, fmt.Sprintf("第 %d / %d 页", f.offset/localArchiveLimit+1, (f.details.Total+localArchiveLimit-1)/localArchiveLimit))
			ui.Spacer(c)
			if secondaryButton(c, "上一页").Disabled(busy || f.offset == 0).Clicked() {
				a.openArchivePage(current, f.offset-localArchiveLimit)
			}
			if secondaryButton(c, "下一页").Disabled(busy || f.offset+localArchiveLimit >= f.details.Total).Clicked() {
				a.openArchivePage(current, f.offset+localArchiveLimit)
			}
		})
	}
	if f.saved != "" {
		localPath(c, "已保存到 "+f.saved)
	}
	svc := a.svc
	localPanelBar(c, func() {
		ui.Spacer(c)
		if secondaryButton(c, "另存未匹配明细").Disabled(busy || current.Archived == 0).Clicked() {
			a.confirm("另存未匹配明细", "将保存全部未匹配记录和原因（JSONL），可能包含私人内容，请勿上传或分享。", func() {
				a.saveLocalFile(func() (string, error) { return svc.SaveLearningArchive(current.ID, "details") }, &f.saved)
			})
		}
		if primaryButton(c, "另存来源 SQLite").Disabled(busy).Clicked() {
			a.confirm("另存来源 SQLite", "将保存合入前的完整来源库，包含私人内容和历史。可通过「替换知识库」恢复，请勿上传或分享。", func() {
				a.saveLocalFile(func() (string, error) { return svc.SaveLearningArchive(current.ID, "source") }, &f.saved)
			})
		}
	})
}
