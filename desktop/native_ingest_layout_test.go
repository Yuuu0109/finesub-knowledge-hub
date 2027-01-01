package main

import (
	"fmt"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestIngestLayouts(t *testing.T) {
	for _, size := range [][2]int{{900, 640}, {1280, 860}} {
		w, h := size[0], size[1]
		t.Run(fmt.Sprint(w), func(t *testing.T) {
			a := newNativeApp(&shellService{})
			t.Cleanup(a.cancel)
			a.user = object{"role": "admin", "id": "admin", "name": "测试管理员"}
			a.team = object{"id": "team", "name": "测试团队"}
			a.settings = object{"name": "字幕组知识库"}
			var tt *ui.Tester
			capture := func(name string) {
				tt = ui.NewTester(a.view, w, h)
				saveNativeImage(t, tt, fmt.Sprintf("ingest-%s-%d", name, w))
			}
			visible := func(name string) ui.Rect {
				t.Helper()
				r, ok := tt.Find(name)
				if !ok || r.W <= 0 || r.H <= 0 || r.X < 0 || r.Y < 0 || r.X+r.W > float32(w) || r.Y+r.H > float32(h) {
					t.Fatalf("%q outside %dx%d viewport: %+v", name, w, h, r)
				}
				return r
			}
			click := func(name string) {
				t.Helper()
				visible(name)
				if err := tt.Click(name); err != nil {
					t.Fatal(err)
				}
			}

			a.route = "imports"
			b := &a.ingest.batch
			b.page, b.chosen = 1, map[string]bool{}
			filename := "第七场公开活动_" + strings.Repeat("主播与嘉宾谈话中的常用词汇、地名和称呼_", 3) + "校订稿.md"
			var items, assets []object
			for i := range 30 {
				id := fmt.Sprintf("file-%02d", i)
				b.batches = append(b.batches, object{"id": id, "name": fmt.Sprintf("第 %d 批 · %s", i+1, filename), "status": "preview"})
				item := object{"id": id, "path": fmt.Sprintf("common/%02d_%s", i, filename), "classification": "new"}
				if i == 0 {
					item["warnings"] = []string{"正文包含待核对的信息，请检查原始文件。"}
				}
				items = append(items, item)
				assets = append(assets, object{"id": id, "filename": filename})
				b.chosen[id] = true
				b.files.files = append(b.files.files, uploadFile{Field: "files", Name: filename})
			}
			b.active = b.batches[0]
			b.active["items"], b.active["assets"] = items, assets
			b.active["source"] = "第七场特别活动的听写备注及录音整理"
			capture("imports")
			upload, next := visible("上传待审核知识"), visible("下一页")
			if next.Y >= upload.Y+upload.H || next.X <= upload.X+upload.W {
				t.Fatalf("pagination wrapped or overlapped: upload %+v, next %+v", upload, next)
			}
			visible("预览")
			visible("直接通过入库")
			click("全选有效项 · 已选 30")
			if len(b.chosen) != 0 {
				t.Fatal("selection was not cleared")
			}
			click("上传待审核知识")
			b.name = "七月公开活动"
			capture("upload")
			click("文件清单")
			visible("上传并预检")
			click("取消")
			if b.upload {
				t.Fatal("cancel did not return to import details")
			}

			a.route = "merge"
			m := &a.ingest.merge
			m.stage, m.bucket = "all", "all"
			m.session = object{"id": "session", "name": "直播间公开活动 · 多人整理稿", "status": "ready", "team_id": "team",
				"sources": []object{{"label": "官方公开档案"}, {"label": filename}},
				"stats":   object{"buckets": object{"field_conflict": 20}}}
			m.sessions = []object{m.session, {"id": "other", "name": filename, "status": "ready"}}
			m.units = []object{{"id": "ready", "status": "ready", "target_path": "common/通用词汇.md", "bucket": "pure_new", "ai_status": "not_needed"}}
			for i := range 20 {
				m.units = append(m.units, object{"id": fmt.Sprint(i), "target_path": "common/" + filename, "bucket": "field_conflict", "status": "open", "ai_status": "failed",
					"conflicts":           []object{{"section": "个人档案", "key": "常用称呼", "options": []object{{"body": strings.Repeat("公开资料中的初次亮相日期需核对。", 14)}, {"body": "个人知识库的记录。"}}}},
					"deterministic_draft": "# 公开资料"})
			}
			capture("merge")
			visible("提交审核（1）")
			visible("直接入库（1）")
			click("冲突与来源")
			if !tt.HasText("个人知识库的记录。") {
				t.Fatal("conflict details were hidden after expanding")
			}
			click("查看 / 编辑")
			if m.draft != "# 公开资料" {
				t.Fatal("wrong unit selected")
			}
			capture("edit")
			visible("保存并确认")
			click("取消")
			if m.editing != nil {
				t.Fatal("cancel did not return to merge results")
			}

			a.route = "contribute"
			s := &a.ingest.submission
			s.loaded, s.mode, s.pushAvailable, s.profile = true, "file", true, "finesub-0.10.0"
			s.versions = []object{{"id": "current", "name": "最新校对版", "current": true}}
			s.base = "current"
			s.files.files = []uploadFile{{Field: "file", Name: filename}}
			capture("contribute")
			visible("预览差异")
			click("提议删除")
			visible("已发布的条目路径")

			s.mode, s.list.ID = "local", "local-list"
			s.picked = map[string]bool{}
			for i := range 100 {
				s.list.Entries = append(s.list.Entries, PushEntry{Key: fmt.Sprint(i), Title: fmt.Sprintf("词条 %d · %s", i, filename), Category: "common"})
			}
			capture("local")
			visible("发送至团队预览 · 0")
			if name, kind := visible(s.list.Entries[0].Title), visible("通用知识"); name.X+name.W >= kind.X || name.Y > kind.Y || name.Y+name.H < kind.Y {
				t.Fatalf("entry and category overlapped or wrapped: %+v, %+v", name, kind)
			}
			click(s.list.Entries[0].Title)
			visible("发送至团队预览 · 1")
		})
	}
}

func TestIngestCompactPicker(t *testing.T) {
	name := strings.Repeat("同名批次的知识库 import ", 7)
	entries := []object{{"id": "a", "name": name, "status": "preview"}, {"id": "b", "name": name, "status": "preview"}}
	var opened string
	tt := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(warmTheme)
		ui.Column(c).Fill().Padding(120, 16, 16, 200).Children(func() {
			ingestPicker(c, "批次", entries, entries[0], func(id string) { opened = id })
		})
	}, 900, 640)
	if err := tt.Click("批次"); err != nil {
		t.Fatal(err)
	}
	saveNativeImage(t, tt, "ingest-picker-900")
	for _, value := range tt.Texts() {
		if strings.HasPrefix(value, "2 · ") && strings.HasSuffix(value, ingestStatus(entries[1])) {
			if err := tt.Click(value); err != nil {
				t.Fatal(err)
			}
			break
		}
	}
	if opened != "b" {
		t.Fatalf("wrong batch selected: %q", opened)
	}
}
