package main

import (
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

type ingestBatch struct {
	page                   int
	batches                []object
	active, preview        object
	upload, paused         bool
	poll                   *importPoll
	name, category, source string
	files                  ingestFiles
	chosen                 map[string]bool
}

// A request owns its token even if the user reopens the same batch after
// leaving the page and resetting the entire ingest state.
type importPoll struct {
	id, teamID string
}

func (b *ingestBatch) unsaved() bool {
	return b.upload && (strings.TrimSpace(b.name) != "" || strings.TrimSpace(b.source) != "" || len(b.files.files) > 0)
}

func (b *ingestBatch) eligible() ([]string, bool) {
	var ids []string
	blocked := false
	items := rows(b.active, "items")
	for _, item := range items {
		if yes(item, "grouped") && str(item, "error") != "" {
			blocked = true
		}
	}
	for _, item := range items {
		if str(item, "error") == "" && str(item, "classification") != "duplicate" && !(blocked && yes(item, "grouped")) {
			ids = append(ids, str(item, "id"))
		}
	}
	return ids, blocked
}

func (b *ingestBatch) toggleGroup(on bool) {
	for _, item := range rows(b.active, "items") {
		if !yes(item, "grouped") || str(item, "classification") == "duplicate" || str(item, "error") != "" {
			continue
		}
		id := str(item, "id")
		if on {
			b.chosen[id] = true
		} else {
			delete(b.chosen, id)
		}
	}
}

func (a *nativeApp) loadImportPage(n int, id string) {
	b := &a.ingest.batch
	b.poll = nil
	var list []object
	a.get("/imports?page="+strconv.Itoa(n), &list, func() {
		b.page, b.batches = n, list
		if id != "" {
			a.openImport(id)
		} else {
			b.active = nil
			a.param = ""
		}
	})
}

func (a *nativeApp) applyImportDetail(id string, data object) {
	b := &a.ingest.batch
	b.paused = false
	reset := str(b.active, "id") != id || str(b.active, "status") != str(data, "status")
	a.param = id
	b.active = data
	for i, item := range b.batches {
		if str(item, "id") == id {
			b.batches[i] = data
		}
	}
	if reset {
		b.chosen = map[string]bool{}
		ids, _ := b.eligible()
		for _, itemID := range ids {
			b.chosen[itemID] = true
		}
	}
}

func (a *nativeApp) openImport(id string) {
	b := &a.ingest.batch
	b.poll = nil
	api := a.api
	var data object
	a.task("正在读取批次", func() error {
		return api.call("GET", "/imports/"+url.PathEscape(id), nil, &data)
	}, func(err error) {
		if err != nil {
			b.paused = true
			a.fail(err)
			return
		}
		a.applyImportDetail(id, data)
	})
}

func (a *nativeApp) pollImport(id string) {
	b := &a.ingest.batch
	if id == "" || a.route != "imports" || a.busy != "" || b.upload || b.paused || b.poll != nil {
		return
	}
	poll := &importPoll{id: id, teamID: str(a.team, "id")}
	b.poll = poll
	api := a.api
	run := func() {
		var data object
		err := api.call("GET", "/imports/"+url.PathEscape(id), nil, &data)
		a.update(func() { a.finishImportPoll(poll, data, err) })
	}
	if a.win == nil {
		run()
	} else {
		go run()
	}
}

func (a *nativeApp) finishImportPoll(poll *importPoll, data object, err error) {
	b := &a.ingest.batch
	if b.poll != poll {
		return
	}
	b.poll = nil
	if b.upload || a.route != "imports" || str(a.team, "id") != poll.teamID || str(b.active, "id") != poll.id {
		return
	}
	if err != nil {
		b.paused = true
		a.fail(err)
		return
	}
	a.applyImportDetail(poll.id, data)
}

func (a *nativeApp) ingestImportFiles(paths []string) {
	var f ingestFiles
	a.run("正在读取文件", func() error {
		var err error
		f, err = readImportUpload(paths)
		return err
	}, func() {
		b := &a.ingest.batch
		b.files = f
		if b.name == "" {
			if len(f.files) == 1 {
				name := filepath.Base(f.files[0].Name)
				b.name = strings.TrimSuffix(name, filepath.Ext(name))
			} else {
				b.name = "知识库导入 · " + time.Now().Format("2006-01-02")
			}
		}
	})
}

func (a *nativeApp) viewImportUpload(c *ui.Context) {
	b := &a.ingest.batch
	page(c, func() {
		card(c, func() {
			heading(c, "导入待审核知识")
			textField(c, &b.name).Label("批次名称").Placeholder("批次名称")
			zone := ui.Column(c).Gap(10).Padding(14).Radius(8).Background(surfaceSoft).Border(1, c.Theme().Border)
			if files := zone.DroppedFiles(); len(files) > 0 && a.busy == "" {
				a.ingestImportFiles(files)
			}
			if zone.FileDragOver() {
				zone.Border(2, c.Theme().Accent)
			}
			zone.Children(func() {
				muted(c, "拖入 ZIP、Markdown 或 JSONL，每批最多 200 个文件、30 MB")
				bar(c, func() {
					if action(c, "选择文件") {
						a.pickIngestFiles("选择批次文件", false, true, contributionExt, nil)
					}
					if action(c, "选择目录") {
						a.pickIngestFiles("选择批次目录", true, true, nil, nil)
					}
					ingestPath(c, b.files.description()).TextColor(c.Theme().TextMuted).FontSize(13)
				})
				if len(b.files.files) > 1 {
					expanded := ui.Local(zone, "files", func() bool { return false })
					ui.Collapsible(c, "文件清单", expanded, func() {
						for _, file := range b.files.files {
							ui.Text(c, file.Name).SingleLine().Tooltip(file.Name).FontSize(13)
						}
					})
				}
			})
			bar(c, func() { muted(c, "单独 Markdown 文件所属分类"); ingestCategory(c, &b.category, true) })
			ui.TextArea(c, &b.source).Label("来源与备注").Placeholder("来源与备注").Height(84)
		})
	})
	bar(c, func() {
		ui.Spacer(c)
		secondaryButton(c, "取消").OnClick(func() { b.upload = false; b.files = ingestFiles{} })
		primaryButton(c, "上传并预检").Disabled(len(b.files.files) == 0 || strings.TrimSpace(b.name) == "").OnClick(func() {
			form := uploadForm{Files: b.files.files, Fields: map[string]string{"name": b.name, "source": b.source, "category": b.category}}
			var result object
			a.post("/imports", form, &result, func() {
				*b = ingestBatch{}
				a.toast("文件已上传，正在执行预检")
				a.loadImportPage(1, str(result, "id"))
			})
		})
	})
}

func (a *nativeApp) downloadImport(asset object) {
	api, svc := a.api, a.svc
	id, digest := str(asset, "id"), str(asset, "digest")
	var data []byte
	var name string
	a.run("正在下载原始文件", func() error {
		var err error
		data, name, err = api.download("/assets/" + url.PathEscape(id) + "/download")
		if err != nil {
			return err
		}
		if digest != "" && !strings.EqualFold(sha256Hex(data), digest) {
			return errors.New("原始文件校验失败，未保存")
		}
		return nil
	}, func() {
		path, err := svc.SaveDownload(name, data)
		if err != nil {
			a.fail(err)
		} else if path != "" {
			a.toast("已保存到 " + path)
		}
	})
}

func (a *nativeApp) viewImports(c *ui.Context) {
	b := &a.ingest.batch
	if b.upload {
		a.viewImportUpload(c)
		return
	}
	if b.preview != nil {
		bar(c, func() {
			ingestPath(c, str(b.preview, "path")).FontWeight(600)
			if action(c, "返回批次") {
				b.preview = nil
			}
		})
		if b.preview != nil {
			lines := ingestStrings(b.preview["diff"])
			ui.List(c, nil, len(lines), func(i int) {
				line := lines[i]
				t := ui.Text(c, line).Selectable()
				if strings.HasPrefix(line, "+") {
					t.TextColor(c.Theme().Success)
				} else if strings.HasPrefix(line, "-") {
					t.TextColor(c.Theme().Danger)
				}
			}).Grow(1).Gap(4)
			if len(lines) == 0 {
				muted(c, "与基础版本相同")
			}
		}
		return
	}
	bar(c, func() {
		if ingestCompact(c) {
			ingestPicker(c, "批次", b.batches, b.active, a.openImport)
		}
		if primary(c, "上传待审核知识") {
			b.poll = nil
			b.upload = true
			b.category = "common"
		}
		if action(c, "刷新") {
			a.loadImportPage(max(1, b.page), str(b.active, "id"))
		}
		ui.Spacer(c)
		ingestPager(c, b.page, len(b.batches) == 30, func(n int) { a.loadImportPage(n, "") })
	})
	ui.Row(c).FillWidth().Grow(1).MinHeight(0).Gap(14).AlignItems(ui.Stretch).Children(func() {
		ingestSidebar(c.Key(b.page), b.batches, b.active, a.openImport)
		ingestPanel(c.Key(str(b.active, "id")), func() {
			if b.active == nil {
				if len(b.batches) == 0 {
					muted(c, "暂无导入批次")
				} else {
					muted(c, "选择一个导入批次")
				}
				return
			}
			a.viewImportDetail(c)
		})
	})
}

func (a *nativeApp) viewImportDetail(c *ui.Context) {
	b := &a.ingest.batch
	data := b.active
	id, status := str(data, "id"), str(data, "status")
	bar(c, func() {
		ingestPath(c, str(data, "name")).FontWeight(600)
		muted(c, label(status))
	})
	if source := str(data, "source"); source != "" {
		ui.Text(c, source).SingleLine().Tooltip(source).TextColor(c.Theme().TextMuted).FontSize(13)
	}
	switch status {
	case "confirmed":
		bar(c, func() {
			if action(c, "查看词条") {
				a.goTo("entries", "", "batch_id="+url.QueryEscape(id))
			}
			if primary(c, "去发布") {
				a.goTo("releases")
			}
		})
	case "queued", "processing":
		if b.paused {
			muted(c, "状态读取失败，点击刷新继续。")
		} else {
			muted(c, "正在执行导入预检")
		}
	case "failed":
		job := obj(data, "job")
		if str(job, "id") != "" && action(c, "重试导入") {
			a.post("/jobs/"+url.PathEscape(str(job, "id"))+"/retry", nil, nil, func() { a.openImport(id) })
		}
	}
	items := rows(data, "items")
	counts := map[string]int{}
	for _, item := range items {
		counts[str(item, "classification")]++
	}
	var summary []string
	for _, kind := range []string{"new", "changed", "duplicate", "invalid", "renamed", "deleted"} {
		if counts[kind] > 0 {
			summary = append(summary, fmt.Sprintf("%s %d", label(kind), counts[kind]))
		}
	}
	if len(summary) > 0 {
		muted(c, strings.Join(summary, "  ·  "))
	}
	ids, blocked := b.eligible()
	if status == "preview" {
		if len(items) == 0 {
			muted(c, "没有可导入的知识正文")
		}
		if blocked {
			ui.Text(c, "关联变更组校验失败，请修正后重新上传。").TextColor(c.Theme().Danger)
		}
		if len(ids) > 0 {
			bar(c, func() {
				ingestToggleAll(c, fmt.Sprintf("全选有效项 · 已选 %d", len(b.chosen)), b.chosen, ids)
				ui.Spacer(c)
				confirm := func(direct bool) {
					var selected []string
					for _, itemID := range ids {
						if b.chosen[itemID] {
							selected = append(selected, itemID)
						}
					}
					a.ingestCommit("/imports/"+url.PathEscape(id)+"/confirm", "item_ids", selected, direct, func() { b.active = nil; a.openImport(id) })
				}
				secondaryButton(c, "导入待审").Disabled(len(b.chosen) == 0).OnClick(func() { confirm(false) })
				primaryButton(c, "直接通过入库").Disabled(len(b.chosen) == 0).OnClick(func() { confirm(true) })
			})
		}
	}
	assets := rows(data, "assets")
	ui.List(c.Key(status), nil, 1+len(items)+len(assets), func(i int) {
		switch {
		case i == 0:
			if status == "failed" {
				ingestMessages(c, obj(data, "job"))
			}
			ingestMessages(c, data)
		case i <= len(items):
			item := items[i-1]
			itemID := str(item, "id")
			bar(c, func() {
				if status == "preview" {
					disabled := str(item, "error") != "" || str(item, "classification") == "duplicate" || blocked && yes(item, "grouped")
					if ingestCheck(c, b.chosen, itemID, label(str(item, "classification")), disabled) && yes(item, "grouped") {
						b.toggleGroup(b.chosen[itemID])
					}
				} else {
					muted(c, label(str(item, "classification")))
				}
				ingestPath(c, str(item, "path"))
				if action(c, "预览") {
					var preview object
					a.get("/import-items/"+url.PathEscape(itemID), &preview, func() { b.preview = preview })
				}
			})
			if yes(item, "grouped") {
				muted(c, "关联变更组")
			}
			ingestMessages(c, item)
		default:
			if i == len(items)+1 {
				ui.Text(c, "原始上传文件").FontWeight(600)
			}
			asset := assets[i-1-len(items)]
			bar(c, func() {
				ingestPath(c, str(asset, "filename"))
				secondaryButton(c, "下载").OnClick(func() { a.downloadImport(asset) })
			})
		}
	}).Grow(1).Gap(14).Dividers(1, rule).Padding(0, 8, 0, 0)
}
