package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestEditorGenerationTemplatesAndOutput(t *testing.T) {
	const description = "测试\n\"name\":\"内容\" <end> @test"
	for category, section := range map[string]string{"streamer": "## 频道用语", "common": "## 角色", "style": "## 约定"} {
		prompt, err := buildEditorPrompt(category, description)
		encoded, _ := json.Marshal(description)
		if err != nil || !strings.Contains(prompt, section) || !strings.HasSuffix(prompt, string(encoded)) {
			t.Fatalf("missing %s template or raw text escaped incorrectly: %v", category, err)
		}
		reply := map[string]any{"name": "测试", "intro": "简介", "body": "## 档案\r\n- [适用范围] 直播"}
		if category == "common" {
			reply["kind"] = "动画"
		}
		got, err := parseEditorDraft(category, reply)
		if err != nil || got.Category != category || strings.Contains(got.Body, "\r") || got.LibraryKey != "" || got.SeedStyle {
			t.Fatalf("invalid result: %+v %v", got, err)
		}
		for key, value := range map[string]any{"name": 123, "intro": "多\n行", "body": " ", "slotName": "other", "category": "common", "kind": "未知"} {
			previous := reply[key]
			reply[key] = value
			if _, err := parseEditorDraft(category, reply); err == nil {
				t.Fatalf("accepted invalid %s", key)
			}
			if previous != nil {
				reply[key] = previous
			} else {
				delete(reply, key)
			}
		}
	}
	if _, err := buildEditorPrompt("style", " \n "); err == nil {
		t.Fatal("accepted empty description")
	}
}

func TestNativeEditorGenerationControls(t *testing.T) {
	a := editorAppFixture(t, "# 原文\n不会发送")
	tt := editorTester(a, 900)
	click := func(name string) { t.Helper(); clickReviewTest(t, tt, name) }
	click("新建词条")
	tt.Type("社团名")
	click("AI 生成")
	f := a.editor.create
	g := f.ai
	if g == nil || !strings.Contains(g.description, "社团名") || !tt.Focused("词条描述") {
		t.Fatal("missing description", tt.Texts())
	}
	click("模型设置")
	if a.local.panel != localConfigPanel || !tt.HasText("本机模型") {
		t.Fatal("model settings did not open", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	if a.local.panel != "" || a.editor.create != f || !tt.HasText("词条描述") {
		t.Fatal("did not return to description", tt.Texts())
	}
	click("手动填写")
	if f.name != "社团名" || g.active {
		t.Fatal("lost manual form values")
	}
	click("AI 生成")
	ctx, cancel := context.WithCancel(t.Context())
	g.request = &editorGenerationRequest{cancel: cancel}
	tt.Frame()
	click("停止生成")
	if g.request != nil || ctx.Err() == nil || g.description == "" {
		t.Fatal("cancel did not preserve description")
	}
	// Never send to a provider or endpoint changed by another window.
	g.model.Model = "stale"
	click("生成草稿")
	if !strings.Contains(f.message, "配置已变化") {
		t.Fatal("stale model was accepted", f.message)
	}
	g.draft = LocalEntryCreateInput{Category: "common", Name: "社团名", Intro: "主题简介", Kind: "社区", Body: "## 档案\n- [收录范围] 社团用语"}
	g.review = true
	tt.Frame()
	reviewVisible(t, tt, "创建并编辑")
	click("返回描述")
	click("查看草稿")
	if !g.review || g.draft.Name != "社团名" {
		t.Fatal("returning to preview lost the draft")
	}
	tt.Key(0, ui.KeyEscape)
	if a.editor.create == nil || a.dialog.yes == nil {
		t.Fatal("escape discarded AI draft without confirmation")
	}
	click("确认")
	if a.editor.create != nil || a.editor.document.entry.ID != "one" || len(a.editor.library.Entries) != 2 {
		t.Fatal("closing preview changed the library")
	}
}

func TestNativeEditorGenerationSurvivesCloudResetAndReportsUnexpectedCancel(t *testing.T) {
	a := nativeFixture(t)
	a.route = "local/edit"
	a.editor.create = &editorCreateForm{tab: 1, ai: &editorGeneration{active: true, description: "测试描述"}}
	// Cloud session reset cancels a.api.ctx, not a.appCtx.
	appCtx := a.appCtx
	cloudCtx := a.api.ctx
	a.resetCloud()
	if cloudCtx.Err() == nil {
		t.Fatal("cloud context was not canceled on resetCloud")
	}
	if appCtx.Err() != nil {
		t.Fatal("local app context was canceled by cloud reset")
	}

	// Simulate an unexpected context cancellation during generation (not user stop).
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "should not be reached", 500)
	}))
	defer server.Close()
	if _, err := a.svc.SaveLocalConfig(LocalConfigInput{Provider: "openai_compat", Model: "m", BaseURL: server.URL, APIKey: "k"}); err != nil {
		t.Fatal(err)
	}
	cfg, err := a.svc.GetLocalConfig()
	if err != nil {
		t.Fatal(err)
	}
	a.appCtx = ctx
	f := a.editor.create
	f.ai.model = cfg.LLM
	a.generateEditorEntry(f, "common")
	if f.ai.request != nil {
		t.Fatal("request did not clear after unexpected cancellation")
	}
	if !strings.Contains(f.message, "中断") {
		t.Fatalf("unexpected cancellation was silently swallowed: %q", f.message)
	}
}

func TestNativeEditorGenerationRoundTrip(t *testing.T) {
	work := nativeEmptyEditorLibrary(t)
	const description = "直播闲聊，少用长句。熟人之间说等一下，不说请稍作等候。"
	const body = "## 档案\n- [适用范围] 直播闲聊\n- [字幕长度] 偏短\n\n## 约定\n- [口吻] 熟人之间用自然短句。\n\n## 正例\n- [口吻] ちょっと待って → 等一下。\n\n## 反例\n- [口吻] ちょっと待って → 请稍作等候。"
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct{ Messages []struct{ Content string } }
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || len(payload.Messages) != 2 {
			t.Error("unexpected model request", err)
			http.Error(w, "bad request", 400)
			return
		}
		prompt := payload.Messages[1].Content
		if !strings.Contains(prompt, "## 正例") || !strings.Contains(prompt, description) ||
			strings.Contains(prompt, "不发送的词条") || strings.Contains(prompt, "私有草稿") ||
			strings.Contains(prompt, "test-key") || strings.Contains(prompt, work) {
			t.Error("incorrect prompt scope")
		}
		num := calls.Add(1)
		if num == 2 {
			http.Error(w, "private upstream error", 503)
			return
		}
		text, _ := json.Marshal(map[string]string{"name": "直播口语", "intro": "适用于熟人对话。", "body": body})
		quoted, _ := json.Marshal(string(text))
		fmt.Fprintf(w, "{\"choices\":[{\"message\":{\"content\":%s}}]}", quoted)
	}))
	defer server.Close()
	a := newNativeApp(&shellService{})
	t.Cleanup(a.cancel)
	_, err := a.svc.SaveLocalConfig(LocalConfigInput{Provider: "openai_compat", Model: "test-model", BaseURL: server.URL, APIKey: "test-key"})
	if err != nil {
		t.Fatal(err)
	}
	empty, err := a.svc.ListLocalEntries("")
	if err != nil {
		t.Fatal(err)
	}
	_, err = a.svc.CreateLocalEntry(LocalEntryCreateInput{LibraryKey: empty.LibraryKey, Category: "common", Name: "不发送的词条", Intro: "仅本地"})
	if err != nil {
		t.Fatal(err)
	}
	before := editorInventory(t, work)
	tt := editorTester(a, 900)
	click := func(name string) { t.Helper(); clickReviewTest(t, tt, name) }
	click("编辑知识库")
	e := &a.editor
	e.document.body.Buffer.Set("私有草稿")
	click("翻译风格")
	click("新建词条")
	click("AI 生成")
	tt.Type(description)
	saveNativeImage(t, tt, "ai-entry-description")
	if calls.Load() != 0 {
		t.Fatal("model contacted before pressing generate")
	}
	click("生成草稿")
	g := e.create.ai
	if !g.review || !g.checked || g.draft.Body != body || editorInventory(t, work) != before || calls.Load() != 1 {
		t.Fatal("generation or preview failed", e.create.message, tt.Texts())
	}
	saveNativeImage(t, tt, "ai-entry-review")
	click("词条正文草稿")
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("## 正例\n- [不存在] 你好")
	click("创建并编辑")
	if e.create == nil || e.create.message == "" || editorInventory(t, work) != before || len(e.library.Entries) != 1 {
		t.Fatal("invalid edit wrote a partial record", tt.Texts())
	}
	saveNativeImage(t, tt, "ai-entry-invalid")
	click("词条正文草稿")
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type(strings.Replace(body, "自然短句", "生活化短句", 1))
	click("返回描述")
	click("重新生成")
	if !strings.Contains(e.create.message, "503") || strings.Contains(e.create.message, "private") || g.description != description {
		t.Fatal("failed retry lost input or exposed raw error", e.create.message)
	}
	click("查看草稿")
	click("创建并编辑")
	if e.create != nil || e.document.entry.Name != "直播口语" || e.document.entry.Category != "style" || calls.Load() != 2 {
		t.Fatal("creation failed or contacted model again", tt.Texts())
	}
	click("刷新词条列表")
	if e.document.dirty() || !strings.Contains(e.document.content, "生活化短句") || len(e.library.Entries) != 2 || e.message != "" {
		t.Fatal("lost revised draft on refresh", tt.Texts())
	}
}
