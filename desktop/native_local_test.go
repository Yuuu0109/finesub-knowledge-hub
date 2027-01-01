package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func localUIFixture(t *testing.T) *nativeApp {
	t.Helper()
	root := t.TempDir()
	t.Setenv("APPDATA", root)
	oldConfig, oldSlots, oldSource := localConfigDir, nonokaSlotsDirOv, pendingSource
	localConfigDir, nonokaSlotsDirOv, pendingSource = filepath.Join(root, "client"), filepath.Join(root, "slots"), nil
	t.Cleanup(func() { localConfigDir, nonokaSlotsDirOv, pendingSource = oldConfig, oldSlots, oldSource })
	return &nativeApp{svc: &shellService{}, route: "local"}
}

func localClick(t *testing.T, tt *ui.Tester, title string) {
	t.Helper()
	if err := tt.Click(title); err != nil {
		t.Fatalf("%s failed: %v; rendered %q", title, err, tt.Texts())
	}
}

func TestNativeLocalHomeAndPreviews(t *testing.T) {
	a := localUIFixture(t)
	a.enterLocal()
	tt := ui.NewTester(a.view, 900, 640)
	if !tt.HasText("未找到本机知识库") || !tt.HasText("选择文件夹") {
		t.Fatal(tt.Texts())
	}
	localClick(t, tt, "合并知识库")
	if a.local.panel != localMergePanel || !tt.HasText("选择并预览") || a.local.merge.base != originDB {
		t.Fatal(tt.Texts())
	}
	tt.ClickAt(12, 20)
	if a.local.panel == "" {
		t.Fatal("backdrop closed dialog")
	}
	tt.Key(0, ui.KeyEscape)
	if a.local.panel != "" {
		t.Fatalf("Escape left panel %q", a.local.panel)
	}
	localClick(t, tt, "更多")
	tt.ChooseMenuItem("替换知识库")
	if a.local.panel != localReplacePanel || a.local.merge.merge || a.local.merge.base != "" {
		t.Fatal(tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	a.openTeamMerge(NonokaPackageInput{ReleaseID: "test", ReleaseName: "测试版本"})
	tt.Frame()
	if !a.local.merge.includeLocal || !tt.HasText("预览合并") || a.local.merge.base != originLive {
		t.Fatal(tt.Texts())
	}
}

func TestNativeLocalConfigSecrets(t *testing.T) {
	a := localUIFixture(t)
	f := &a.local.config
	a.local.panel = localConfigPanel
	f.set(LocalLLMConfigView{Provider: "openai_compat", APIKeyProvider: "openai_compat", HasAPIKey: true, APIKeyMask: "掩码", Timeout: 180})
	f.input.APIKey = "draft-only"
	tt := ui.NewTester(a.view, 1280, 860)
	if !f.hasSavedKey() || !tt.HasText("清除已保存的 API Key") {
		t.Fatal(tt.Texts())
	}
	localClick(t, tt, "模型接口地址")
	tt.Type("https://example.test")
	if f.hasSavedKey() || f.input.APIKey != "" || tt.HasText("清除已保存的 API Key") {
		t.Fatal("endpoint inherited old credentials")
	}
	f.input.APIKey = "fresh"
	f.input.Model = "manual"
	f.changeProvider("agy")
	if f.input.APIKey != "" || f.drafts["openai_compat"].APIKey != "" {
		t.Fatal("provider inherited credentials")
	}
	f.changeProvider("openai_compat")
	if f.input.Model != "manual" || f.input.APIKey != "" {
		t.Fatal("provider draft restore failed")
	}
	f.timeout = "901"
	a.runLocalConfig(true)
	if !a.problem {
		t.Fatal("invalid timeout accepted")
	}
	tt.Key(0, ui.KeyEscape)
	if f.loaded || f.input.APIKey != "" || len(f.drafts) != 0 {
		t.Fatal("closing left a draft")
	}
}

func TestNativeLocalConfigPages(t *testing.T) {
	for _, size := range [][2]int{{900, 640}, {1280, 860}} {
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
			a := localUIFixture(t)
			a.local.loaded = true
			tt := ui.NewTester(a.view, size[0], size[1])
			localClick(t, tt, "用户菜单")
			localClick(t, tt, "设置")
			if a.local.panel != "设置" || tt.HasText("本机配置") {
				t.Fatal("sidebar and settings dialog must use the same title")
			}
			tab, ok := tt.Find("本机模型")
			if !ok || !tt.HasText("检测连接") || tt.HasText("导入旧版草稿") || tt.HasText("检查更新") || tt.HasText("字体许可") {
				t.Fatal("expected only model actions on open", tt.Texts())
			}
			localClick(t, tt, "输入模型名称")
			tt.Key(ui.Cmd, ui.KeyA)
			tt.Type("unsaved-model")
			check := func(name string, controls ...string) {
				t.Helper()
				if pos, found := tt.Find("本机模型"); !found || pos != tab {
					t.Errorf("tabs moved on %s: %+v => %+v", name, tab, pos)
				}
				var boxes []ui.Rect
				for _, label := range controls {
					r, found := tt.Find(label)
					if !found || r.W <= 0 || r.H <= 0 || r.X < 0 || r.X+r.W > float32(size[0]) ||
						r.Y < tab.Y+tab.H || r.Y+r.H > float32(size[1]-24) {
						t.Fatalf("missing or clipped %s: %+v", label, r)
					}
					for i, prev := range boxes {
						if r.X < prev.X+prev.W && prev.X < r.X+r.W && r.Y < prev.Y+prev.H && prev.Y < r.Y+r.H {
							t.Fatalf("%s overlaps %s on %s: %+v, %+v", label, controls[i], name, r, prev)
						}
					}
					boxes = append(boxes, r)
				}
				saveNativeImage(t, tt, fmt.Sprintf("config-%s-%d", name, size[0]))
			}
			check("model", "保存配置")
			localClick(t, tt, "草稿迁移")
			check("drafts", "导入旧版草稿")
			if tt.HasText("检测连接") || tt.HasText("检查更新") || tt.HasText("字体许可") || a.dialog.yes != nil {
				t.Fatal("switching to drafts should only offer import")
			}
			localClick(t, tt, "关于")
			const homepage = "https://github.com/Yuuu0109/finesub-knowledge-hub"
			const github = "GitHub 项目主页"
			check("about", "当前版本  "+version, github, "检查更新", "字体许可")
			icon, _ := tt.Find(github)
			license, _ := tt.Find("字体许可")
			gap := icon.X - (license.X + license.W)
			if tt.HasText(homepage) || icon.W != icon.H || icon.W < 34 || license.W != icon.W || license.H != icon.H ||
				license.Y != icon.Y || license.X <= float32(size[0])/2 || gap < 0 || gap > 12 {
				t.Fatal("expected two matching icons together at the right of the About footer", license, icon)
			}
			for _, tip := range []struct {
				rect ui.Rect
				text string
			}{{license, "查看字体许可"}, {icon, "在 GitHub 打开项目主页"}} {
				tt.Move(tip.rect.X+tip.rect.W/2, tip.rect.Y+tip.rect.H/2)
				tt.Advance(time.Second)
				if !tt.HasText(tip.text) {
					t.Fatalf("missing tooltip %q", tip.text)
				}
			}
			if len(tt.OpenedURLs()) != 0 {
				t.Fatal("opening About should not launch a browser")
			}
			localClick(t, tt, github)
			if got := tt.OpenedURLs(); len(got) != 1 || got[0] != homepage {
				t.Fatalf("expected one visit to the GitHub project, got %v", got)
			}
			if tt.HasText("导入旧版草稿") || tt.HasText("保存配置") || a.updates != (nativeUpdates{}) {
				t.Fatal("switching tabs should not check for updates")
			}
			localClick(t, tt, "检查更新")
			if a.updates.open || !tt.HasText(errUpdatesDisabled.Error()) {
				t.Fatal("development build should display the update result in place", tt.Texts())
			}
			a.updates.message = strings.Repeat("无法连接更新服务器，请检查网络。\n", 40)
			tt.Frame()
			check("error", github, "检查更新", "字体许可")
			a.updates.info = &UpdateInfo{Version: "1.0", Notes: strings.Repeat("一条更新记录\n", 80)}
			tt.Frame()
			check("release", github, "下载并安装", "重新检查", "字体许可")
			localClick(t, tt, "字体许可")
			r, ok := tt.Find("字体许可正文")
			if !ok || r.H <= 0 || r.Y < 0 || r.Y+r.H > float32(size[1]) || !tt.HasText("SIL OPEN FONT LICENSE") {
				t.Fatalf("missing or clipped license scroll area: %+v", r)
			}
			saveNativeImage(t, tt, fmt.Sprintf("config-license-%d", size[0]))
			tt.Scroll(r.X+r.W/2, r.Y+r.H/2, 0, 10000)
			saveNativeImage(t, tt, fmt.Sprintf("config-license-end-%d", size[0]))
			tt.Key(0, ui.KeyEscape)
			if a.local.panel != localConfigPanel || tt.HasText("字体许可正文") || !tt.HasText("下载并安装") || !tt.HasText("字体许可") {
				t.Fatal("Escape should close only the license and return to About")
			}
			localClick(t, tt, "本机模型")
			if a.local.config.input.Model != "unsaved-model" || !tt.HasText("保存配置") {
				t.Fatal("changing pages lost the model draft")
			}
			localClick(t, tt, "关于")
			tt.Key(0, ui.KeyEscape)
			localClick(t, tt, "用户菜单")
			localClick(t, tt, "设置")
			if !tt.HasText("保存配置") || a.local.config.input.Model == "unsaved-model" || a.updates.info == nil {
				t.Fatal("reopening should reset the form, preserve updates and start with model settings")
			}
		})
	}
}

func TestNativeLocalConfigWithoutModel(t *testing.T) {
	a := localUIFixture(t)
	a.local.panel = localConfigPanel
	tt := ui.NewTester(a.view, 900, 640)
	if !tt.HasText("重新读取配置") {
		t.Fatal("failed model load should allow a retry")
	}
	localClick(t, tt, "草稿迁移")
	if !tt.HasText("当前仅导入本机记录") {
		t.Fatal("missing offline import scope")
	}
	a.user, a.team = object{"id": "admin", "role": "admin"}, object{"id": "team"}
	tt.Frame()
	if !tt.HasText("当前账号在本团队的审核草稿") {
		t.Fatal("missing administrator import scope")
	}
	localClick(t, tt, "关于")
	if !tt.HasText("检查更新") || !tt.HasText("字体许可") {
		t.Fatal("model load failure blocked About actions")
	}
	a.updates.info = &UpdateInfo{Version: "1.0", Prepared: true}
	tt.Frame()
	if !tt.HasText("立即重启") {
		t.Fatal("model load failure blocked updates")
	}
	a.busy = "处理中"
	tt.Frame()
	_ = tt.Click("本机模型")
	tt.Key(0, ui.KeyEscape)
	a.busy = ""
	tt.Frame()
	if a.local.panel != localConfigPanel || !tt.HasText("立即重启") {
		t.Fatal("busy settings should not switch or close", a.local.panel, tt.Texts())
	}
}

func TestNativeLocalCopySelection(t *testing.T) {
	var f localStorageForm
	f.set(NonokaStorageView{Slots: []NonokaStorageItem{
		{Name: "a", Label: "同名", Active: true},
		{Name: "b", Label: "同名", Revision: "r2", CanDelete: true, CanClean: true, Bytes: 2048},
		{Name: "c", Label: "同名", Revision: "r3", CanDelete: true, Modified: true, Previous: true, Bytes: 4096},
		{Name: "personal", Label: "个人库"},
		{Name: "missing", Label: "未知", Incomplete: true},
	}})
	f.order = "按占用从大到小"
	if f.ordered()[0].display != "同名（3）" {
		t.Fatal(f.ordered()[0])
	}
	for i := range f.slots {
		f.slots[i].selected = true
	}
	req, body := localCleanupPlan(f.selection(true), true)
	if !req.Quick || len(req.Items) != 1 || req.Items[0].Revision != "r2" || !strings.Contains(body, "同名（2）") {
		t.Fatal(req, body)
	}
	req, body = localCleanupPlan(f.selection(false), false)
	if req.Quick || len(req.Items) != 2 || req.Items[1].Revision != "r3" || !strings.Contains(body, "无法恢复") || !strings.Contains(body, "无法切回上一个") {
		t.Fatal(req, body)
	}
}

func TestNativeLocalModelPickerAndManualInput(t *testing.T) {
	a := localUIFixture(t)
	a.enterLocal()
	tt := ui.NewTester(a.view, 900, 640)
	localClick(t, tt, "用户菜单")
	localClick(t, tt, "设置")
	f := &a.local.config
	f.models = []LLMModelOption{{ID: "first"}, {ID: "second", Name: "中文别名"}}
	tt.Frame()
	localClick(t, tt, "选择模型")
	localClick(t, tt, "second · 中文别名")
	if f.input.Model != "second" {
		t.Fatal("picker stored display text instead of model ID", f.input.Model)
	}
	localClick(t, tt, "保存配置")
	tt.Key(0, ui.KeyEscape)
	localClick(t, tt, "用户菜单")
	localClick(t, tt, "设置")
	if f.input.Model != "second" {
		t.Fatal("saved model was not restored")
	}
	localClick(t, tt, "输入模型名称")
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("manual")
	if f.input.Model != "manual" {
		t.Fatal("manual input lost", f.input.Model)
	}
}

func TestNativeLocalSwitchAndRename(t *testing.T) {
	a := localUIFixture(t)
	work, slots := installCleanupCopies(t)
	nonokaSlotsDirOv = slots
	if err := saveLocalConfigLocked(LocalConfig{NonokaDir: work}); err != nil {
		t.Fatal(err)
	}
	a.enterLocal()
	tt := ui.NewTester(a.view, 1280, 860)
	localClick(t, tt, "切换到 个人知识库")
	if a.local.status.Active != "personal" || a.local.status.Previous != "team-b" {
		t.Fatal(a.local.status, a.message)
	}
	localClick(t, tt, localStoragePanel)
	localClick(t, tt, "重命名 个人知识库")
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("测试个人库")
	localClick(t, tt, "保存")
	tt.Key(0, ui.KeyEscape)
	localClick(t, tt, "刷新本地知识库")
	if a.local.status.ActiveLabel != "测试个人库" || a.local.status.Active != "personal" {
		t.Fatal(a.local.status, a.message)
	}
}

func TestNativeLocalCopyRemovalThroughDialog(t *testing.T) {
	a := localUIFixture(t)
	work, slots := installCleanupCopies(t)
	nonokaSlotsDirOv = slots
	if err := saveLocalConfigLocked(LocalConfig{NonokaDir: work}); err != nil {
		t.Fatal(err)
	}
	a.enterLocal()
	if a.local.status.Active != "team-b" {
		t.Fatal(a.local.status)
	}
	tt := ui.NewTester(a.view, 1280, 860)
	localClick(t, tt, localStoragePanel)
	localClick(t, tt, "一键清理")
	if a.dialog.yes == nil || !strings.Contains(a.dialog.body, "无法切回上一个") {
		t.Fatal("missing previous-library warning", a.dialog.body)
	}
	localClick(t, tt, "取消")
	if len(a.local.status.Slots) != 3 {
		t.Fatal("cancel removed data")
	}
	localClick(t, tt, "一键清理")
	localClick(t, tt, "确认")
	if len(a.local.status.Slots) != 2 || a.local.status.Previous != "" || a.local.status.Active != "team-b" {
		t.Fatalf("%+v / %s", a.local.status, a.message)
	}
	if _, err := os.Stat(filepath.Join(slots, "team-a")); !os.IsNotExist(err) {
		t.Fatal("inactive copy survived", err)
	}
	if _, err := os.Stat(filepath.Join(slots, "personal", "live", "knowledge.sqlite")); err != nil {
		t.Fatal("personal library affected", err)
	}
}

func TestNativeLocalExtractOnlyPassesChosenArchive(t *testing.T) {
	a := localUIFixture(t)
	calls := 0
	for i := 0; i < 2; i++ {
		a.openLocalExtract(func(data []byte) {
			if string(data) != "safe" {
				t.Fatal("wrong bytes")
			}
			calls++
		})
		pkg := nonokaSourcePackage{summary: NonokaSourceSummary{ID: "test", Exported: 1, Bytes: 4}, raw: []byte("safe")}
		pendingSource = &pkg
		a.local.extract.summary = &pkg.summary
		tt := ui.NewTester(a.view, 900, 640)
		if i == 0 {
			tt.Key(0, ui.KeyEscape)
		} else {
			localClick(t, tt, "用于汇总")
		}
		if calls != i || pendingSource != nil || a.local.panel != "" {
			t.Fatal("draft transfer or disposal failed", calls, a.local.panel)
		}
	}
}

func TestNativeLocalConflictDecisions(t *testing.T) {
	a := localUIFixture(t)
	a.openLocalMerge(true, nil)
	p := &localKnowledgePlan{preview: LocalKnowledgePreview{ID: "one", Base: "基础", Source: "来源", PreservesHistory: true, ModelEligible: 1, Conflicts: []string{"a", "b"}}, conflicts: map[string]LocalConflict{
		"a": {Base: sourceDocument{Body: "原文"}, Incoming: sourceDocument{Body: "新文"}, Suggested: &sourceDocument{Body: "建议"}},
		"b": {Base: sourceDocument{Body: "原文二"}, Incoming: sourceDocument{Body: "新文二"}},
	}}
	a.svc.localPlan = p
	a.loadLocalPreview("预览", func() (*LocalKnowledgePreview, error) { return &p.preview, nil })
	f := &a.local.merge
	tt := ui.NewTester(a.view, 1280, 860)
	if !f.canUseModel() || f.selected != "a" {
		t.Fatal(tt.Texts())
	}
	localClick(t, tt, "采用建议")
	if f.canUseModel() || f.choices["a"] != "suggested" {
		t.Fatal("model action ignored user choice")
	}
	localClick(t, tt, "下一个待选")
	localClick(t, tt, "保留基础库")
	if remaining, _ := f.remaining(); remaining != 0 || f.choices["b"] != "base" {
		t.Fatal("lost conflict decision")
	}
	localClick(t, tt, "另存完整库")
	if a.dialog.yes == nil || !strings.Contains(a.dialog.body, "历史和私人内容") {
		t.Fatal("missing private content warning")
	}
	localClick(t, tt, "取消")
	a.loadLocalPreview("取消追加", func() (*LocalKnowledgePreview, error) { return nil, nil })
	if f.plan != &p.preview || len(f.choices) != 2 {
		t.Fatal("cancellation invalidated preview")
	}
	tt.Key(0, ui.KeyEscape)
	if a.svc.localPlan != nil {
		t.Fatal("closed preview still active")
	}
}

func TestNativeLocalArchivePrivateExport(t *testing.T) {
	a := localUIFixture(t)
	archived := LearningArchive{Source: "测试来源库", Archived: 21, Duplicates: 3}
	a.local.panel = localArchivePanel
	a.local.archive = localArchiveForm{current: &archived, details: ArchivePage{Total: 21, Items: []ArchiveDetail{{Kind: "学习记录", Reason: "未匹配", Value: "私有"}}}}
	tt := ui.NewTester(a.view, 1280, 860)
	if !tt.HasText("第 1 / 2 页") || !tt.HasText("私有") {
		t.Fatal(tt.Texts())
	}
	localClick(t, tt, "另存来源 SQLite")
	if a.dialog.yes == nil || !strings.Contains(a.dialog.body, "私人内容") {
		t.Fatal("missing export warning")
	}
	localClick(t, tt, "取消")
	localClick(t, tt, "返回列表")
	if a.local.archive.current != nil {
		t.Fatal("archive details left open")
	}
}

func TestNativeLocalPanelLayout(t *testing.T) {
	for _, size := range [][2]int{{900, 640}, {1280, 860}} {
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
			a := localUIFixture(t)
			a.local.loaded = true
			a.local.status.HasLiveDB = true
			tt := ui.NewTester(a.view, size[0], size[1])
			save := func(name string, controls ...string) {
				t.Helper()
				tt.Frame()
				saveNativeImage(t, tt, fmt.Sprintf("local-%s-%d", name, size[0]))
				for _, label := range controls {
					r, ok := tt.Find(label)
					if !ok || r.W <= 0 || r.H <= 0 || r.X < 24 || r.Y < 24 || r.X+r.W > float32(size[0]-24) || r.Y+r.H > float32(size[1]-24) {
						t.Errorf("%s: control %q out of bounds %+v", name, label, r)
					}
				}
			}
			scrollEnd := func(body, last, fixed string) {
				t.Helper()
				r, ok := tt.Find(body)
				before, visible := tt.Find(fixed)
				if !ok || !visible || r.H <= 0 {
					t.Fatalf("missing %q or %q", body, fixed)
				}
				tt.Scroll(r.X+r.W/2, r.Y+r.H/2, 0, 10000)
				end, ok := tt.Find(last)
				after, visible := tt.Find(fixed)
				if !ok || end.H <= 0 || end.Y < r.Y || end.Y+end.H > r.Y+r.H+1 || !visible || before != after {
					t.Errorf("scroll %q %+v: end %q %+v, %q moved from %+v to %+v", body, r, last, end, fixed, before, after)
				}
			}
			const stamp = "2026-09-18T08:12:54Z"
			name := "【校对组】" + strings.Repeat("公开活动特别节目第十二场", 4)
			dir := `C:\Users\Editor\Documents\` + strings.Repeat(`Subtitle-Project-2026\`, 6)
			a.local.panel = localStoragePanel
			view := NonokaStorageView{SlotsDir: dir}
			for i := range 12 {
				slot := NonokaStorageItem{Name: fmt.Sprint(i), Label: fmt.Sprintf("第 %d 场", i+1), UpdatedAt: stamp, CanDelete: i > 0, CanClean: i > 2, Bytes: int64(i+1) * 1024 * 1024}
				if i == 0 {
					slot.Label, slot.Reason = name, "正在使用"
				}
				if i == 1 {
					slot.Reason = "含本地改动"
				}
				view.TotalBytes += slot.Bytes
				view.Slots = append(view.Slots, slot)
			}
			a.local.storage.set(view)
			save("storage", "重命名 "+name, "一键清理", "存放位置", "删除所选")
			localClick(t, tt, "存放位置")
			save("storage-dir", dir, "删除所选")
			scrollEnd("知识库清单", "重命名 第 12 场", "删除所选")
			localClick(t, tt, "重命名 第 12 场")
			save("rename", "取消", "保存")
			a.closeLocalOverlay()
			a.local.panel = localConfigPanel
			f := &a.local.config
			f.set(LocalLLMConfigView{Provider: "openai_compat", HasAPIKey: true, APIKeyProvider: "openai_compat", APIKeyMask: "****Abcd", Timeout: 180})
			f.models = []LLMModelOption{{ID: "text-2026", Name: name}}
			f.result = LLMTestResult{Detail: "无法连接到模型服务，请检查接口地址和网络状态。"}
			save("config", "模型接口地址", "输入模型名称", "选择模型", "检测连接", "保存配置")
			f.result.CLIPath = dir + "cli.exe"
			f.result.Detail = strings.Repeat("无法连接到模型服务，请检查接口地址和网络状态。", 8)
			tt.Frame()
			scrollEnd("本机模型设置", "单次超时（秒）", "保存配置")
			a.closeLocalOverlay()
			a.openLocalExtract(func([]byte) {})
			save("extract", "开始提取")
			a.local.extract.summary = &NonokaSourceSummary{Exported: 432, Bytes: 6500101, SkippedSubjects: 2, SkippedNodes: 5}
			a.local.extract.saved = dir + "knowledge.zip"
			save("extract-saved", "重新提取", "保存到电脑", "用于汇总")
			a.closeLocalOverlay()
			a.local.panel = localArchivePanel
			archives := &a.local.archive
			for i := range 9 {
				archives.list = append(archives.list, LearningArchive{ID: fmt.Sprint(i), Source: fmt.Sprintf("%s-%d.sqlite", name, i), CreatedAt: stamp, Archived: 31, Duplicates: 3})
			}
			save("archives", "刷新归档", "查看明细")
			scrollEnd("学习归档列表", archives.list[8].Source, "刷新归档")
			archives.current = &archives.list[0]
			archives.saved = dir + "history.jsonl"
			archives.details.Total = 31
			for i := range 20 {
				archives.details.Items = append(archives.details.Items, ArchiveDetail{Kind: "学习记录", Reason: "未匹配", Value: fmt.Sprintf("%d · %s", i+1, name)})
			}
			save("archive-details", "返回列表", "下一页", "另存未匹配明细", "另存来源 SQLite")
			scrollEnd("未匹配原因", archives.details.Items[19].Value, "另存来源 SQLite")
			a.closeLocalOverlay()
			a.openLocalMerge(true, nil)
			save("merge", "选择并预览")
			path := "知识库/" + name + ".md"
			plan := &LocalKnowledgePreview{ID: "preview", Base: name, Source: name + ".sqlite", Subjects: 40, Added: 21, Identical: 10, Merged: 5, PreservesHistory: true, SkippedPrivate: 7, ModelEligible: 1, Conflicts: []string{path}, Target: dir}
			merge := &a.local.merge
			merge.plan, merge.selected, merge.choices = plan, path, map[string]string{}
			doc := sourceDocument{Kind: "人物", Body: strings.Repeat("## 人物介绍\n这是需要核对的一段人物描述。\n", 12)}
			merge.conflict = &LocalConflict{Base: doc, Incoming: doc, Suggested: &doc, Reason: "同名词条的正文不一致。"}
			save("merge-conflict", "继续合入", "用模型处理", "同名词条", "采用建议", "保留基础库", "应用位置  "+dir, "另存完整库", "合并并应用")
			localClick(t, tt, "采用建议")
			if merge.choices[path] != "suggested" {
				t.Fatal("suggestion was not reachable in the preview")
			}
			merge.saved = dir + "knowledge.zip"
			save("merge-saved", "应用位置  "+dir, "已保存到 "+merge.saved, "另存完整库", "合并并应用")
			localClick(t, tt, "另存完整库")
			if a.dialog.yes == nil {
				t.Fatal("backup action was not reachable")
			}
		})
	}
}
