package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalEditorBodyPreviewIsolation(t *testing.T) {
	original := runLocalEditorAdapter
	t.Cleanup(func() { runLocalEditorAdapter = original })
	input := LocalEntryCreateInput{
		SlotName: "../invalid", LibraryKey: "stale", Category: "style", Name: "口语", Intro: "短句。",
		Body: "## 档案\n- [适用范围] 直播\n\n## 约定\n- [语气] 自然口语。",
	}
	var temp string
	var corrupt bool
	runLocalEditorAdapter = func(_, tmp, _ string, raw any) error {
		temp = tmp
		req := raw.(map[string]any)
		if len(req) != 6 || req["operation"] != "editor_preview_create" || req["category"] != input.Category ||
			req["name"] != input.Name || req["intro"] != input.Intro || req["kind"] != "" || req["body"] != input.Body {
			t.Fatalf("unexpected preview data: %v", req)
		}
		var reply localEditorReply
		reply.State = "saved"
		reply.Entry = LocalEntry{ID: "temp", Category: input.Category, Name: input.Name, Intro: input.Intro,
			Content: "# 口语\n短句。\n\n" + input.Body}
		reply.Entry.Version = sha256Hex([]byte(reply.Entry.Content))
		if corrupt {
			reply.Entry.Version = "bad"
		}
		data, err := json.Marshal(reply)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(tmp, "editor.json"), data, 0600)
	}
	for _, corrupt = range []bool{false, true} {
		if err := previewEditorEntry(input); (err != nil) != corrupt {
			t.Fatalf("preview check (bad version %t): %v", corrupt, err)
		}
		if _, err := os.Stat(temp); temp == "" || !os.IsNotExist(err) {
			t.Fatal("left an isolated preview store behind", err)
		}
	}
	runLocalEditorAdapter = func(_, _, _ string, _ any) error {
		t.Fatal("unexpected adapter call")
		return nil
	}
	for _, body := range []string{"", "  \n", strings.Repeat("字", 333334), input.Body} {
		bad := input
		bad.Body, bad.SeedStyle = body, body == input.Body
		if err := previewEditorEntry(bad); err == nil {
			t.Fatal("accepted a missing or excessive body or combined it with a factory seed")
		}
	}
}

func TestLocalEditorNativeGeneratedBody(t *testing.T) {
	work := nativeEmptyEditorLibrary(t)
	s := &shellService{}
	list, err := s.ListLocalEntries("")
	if err != nil {
		t.Fatal(err)
	}
	key := list.LibraryKey
	inputs := []LocalEntryCreateInput{
		{Category: "streamer", Name: "星砂", Intro: "周末做饭直播。",
			Body: "## 档案\n- [本名] 星砂\n- [别名] 星砂电台\n\n## 直播内容\n- 每周六讲解做法。"},
		{Category: "common", Kind: "游戏", Name: "花园物语", Intro: "游戏中的固定地名。",
			Body: "## 档案\n- [本名] 花园物语\n- [收录范围] 游戏内地名\n\n## 地点\n- 橋|石桥||通往花园的入口。"},
		{Category: "style", Name: "星砂", Intro: "直播访谈用语。",
			Body: "## 档案\n- [本名] 星砂\n- [字幕长度] 偏短\n\n## 约定\n- [催促] 使用短句。\n\n## 正例\n- [催促] 早く → 快点。"},
	}
	for _, input := range inputs {
		before := editorInventory(t, work)
		if err := previewEditorEntry(input); err != nil || editorInventory(t, work) != before {
			t.Fatalf("preview %s: %v", input.Category, err)
		}
		input.LibraryKey = key
		result, err := s.CreateLocalEntry(input)
		if err != nil {
			t.Fatalf("create %s: %v", input.Category, err)
		}
		key = result.LibraryKey
		got, err := s.ReadLocalEntry("", key, result.Entry.ID)
		if err != nil || got != result.Entry {
			t.Fatalf("saved %s did not round-trip: %v", input.Category, err)
		}
		for _, line := range strings.Split(input.Body, "\n") {
			if line != "" && !strings.Contains(got.Content, line) {
				t.Fatalf("missing %s line %q in %s", input.Category, line, got.Content)
			}
		}
	}
	unchanged := editorInventory(t, work)
	reject := func(input LocalEntryCreateInput, previewOK bool) {
		t.Helper()
		if err := previewEditorEntry(input); (err == nil) != previewOK {
			t.Fatalf("unexpected preview result for %s: %v", input.Body, err)
		}
		input.LibraryKey = key
		if _, err := s.CreateLocalEntry(input); err == nil || editorInventory(t, work) != unchanged {
			t.Fatalf("failed creation left changes for %s: %v", input.Body, err)
		}
	}
	// The isolated preview cannot detect collisions in the actual library.
	reject(inputs[0], true)
	reject(LocalEntryCreateInput{Category: "common", Name: "新作品", Intro: "别名冲突",
		Body: "## 档案\n- [本名] 新作品\n- [别名] 星砂电台\n\n## 背景\n- 这是一个测试作品。"}, true)
	reject(LocalEntryCreateInput{Category: "streamer", Name: "小春", Intro: "主播",
		Body: "## 档案\n- [本名] 小春\n\n## 非法章节\n- 无效内容"}, false)
	reject(LocalEntryCreateInput{Category: "style", Name: "标点", Intro: "对话",
		Body: "## 档案\n- [本名] 标点\n\n## 约定\n- [停顿] 保留节奏。\n\n## 正例\n- [孤例] 不对应。"}, false)
	input := inputs[2]
	input.Name, input.SeedStyle = "双重风格", true
	reject(input, false)
	if after, err := s.ListLocalEntries(""); err != nil || after.LibraryKey != key || len(after.Entries) != len(inputs) {
		t.Fatal("failed creation added skeleton entries", err)
	}
}
