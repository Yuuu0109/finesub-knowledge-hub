package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalEditorRenderedSubjectCount(t *testing.T) {
	dir := t.TempDir()
	writeLocalFixture(t, dir, "rendered/style/extra.md", []byte("# 未收录"))
	const manifest = "rendered/.manifest.json"
	for _, data := range []string{"{}", "bad", `{"files":{"common/a.md":{}}}`} {
		writeLocalFixture(t, dir, manifest, []byte(data))
		if _, ok := renderedSubjectCount(dir); ok {
			t.Fatal("unexpected count from an invalid or old manifest")
		}
	}
	writeLocalFixture(t, dir, manifest, []byte(`{"files":{
		"common/index.md":{"subject":"derived"},
		"streamer/index.md":{"subject":"derived"},
		"common/one.md":{"subject":"a"},
		"common/old.md":{"subject":"a"},
		"streamer/two.md":{"subject":"b"},
		"style/index.md":{"subject":"c"},
		"other/one.md":{"subject":"unknown"},
		"style/other/one.md":{"subject":"nested"}
	}}`))
	// Only common and streamer have generated indexes. A style can be named index.
	if n, ok := renderedSubjectCount(dir); !ok || n != 3 {
		t.Fatal(n, ok)
	}
}

func TestLocalEditorCreateGuards(t *testing.T) {
	lib, st := editorFixture(t)
	s := &shellService{}
	before := st.Slots[st.Active].Inventory
	in := LocalEntryCreateInput{LibraryKey: lib.key("empty"), Category: "style", Name: "口语", Intro: "日常对话", SeedStyle: true}
	runLocalEditorAdapter = func(_, _, _ string, _ any) error {
		t.Fatal("invalid input reached the engine")
		return nil
	}
	for _, change := range []func(*LocalEntryCreateInput){
		func(p *LocalEntryCreateInput) { p.LibraryKey = "" },
		func(p *LocalEntryCreateInput) { p.Category = "translation" },
		func(p *LocalEntryCreateInput) { p.Name = " " },
		func(p *LocalEntryCreateInput) { p.Intro = " " },
		func(p *LocalEntryCreateInput) { p.Intro = strings.Repeat("字", 333334) },
	} {
		bad := in
		change(&bad)
		if _, err := s.CreateLocalEntry(bad); err == nil {
			t.Fatal("accepted invalid input")
		}
	}
	entry := LocalEntry{ID: "created", Category: in.Category, Name: in.Name, Intro: in.Intro, Content: "# 口语\n日常对话\n"}
	entry.Version = sha256Hex([]byte(entry.Content))
	var problem string
	runLocalEditorAdapter = func(_, tmp, _ string, input any) error {
		req := input.(map[string]any)
		if req["operation"] != "editor_create" || req["name"] != in.Name || req["intro"] != in.Intro ||
			req["category"] != in.Category || req["seedStyle"] != true || req["id"] != nil ||
			req["source"] != filepath.Join(tmp, "input", "knowledge.sqlite") {
			t.Fatal("unexpected creation request", req)
		}
		reply := localEditorReply{LibraryID: "empty", SavedLibraryID: "initialized"}
		reply.State, reply.Entry = "saved", entry
		switch problem {
		case "switched":
			reply.LibraryID = "wrong"
		case "readonly":
			reply.ReadOnlyReason = "只读"
		case "incomplete":
			reply.SavedLibraryID = ""
		case "wrong category":
			reply.Entry.Category = "common"
		case "wrong version":
			reply.Entry.Version = "invalid"
		case "conflict":
			reply.State = "conflict"
		case "race":
			writeLocalFixture(t, lib.dir, "rendered/common/示例.md", []byte("来自其他编辑器的更新"))
		}
		writeLocalFixture(t, tmp, "knowledge/knowledge.sqlite", []byte(sqliteHeaderMagic+"edited"))
		writeLocalFixture(t, tmp, "knowledge/rendered/style/口语.md", []byte(entry.Content))
		raw, err := json.Marshal(reply)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(tmp, "editor.json"), raw, 0600)
	}
	for _, problem = range []string{"switched", "readonly", "incomplete", "wrong category", "wrong version", "conflict"} {
		if _, err := s.CreateLocalEntry(in); err == nil || editorInventory(t, lib.dir) != before {
			t.Fatalf("unsafe creation for %s: %v", problem, err)
		}
	}
	problem = "race"
	if _, err := s.CreateLocalEntry(in); !errors.Is(err, errEditorChanged) {
		t.Fatalf("concurrent edit not detected: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(lib.dir, "rendered", "common", "示例.md"))
	if err != nil || string(got) != "来自其他编辑器的更新" {
		t.Fatal("concurrent edit lost", err)
	}
}

// Use the installed engine to initialize a schema-6 store with no revisions.
// All files, including slot state and editor drafts, live under t.TempDir.
func nativeEmptyEditorLibrary(t *testing.T) string {
	t.Helper()
	app, work := nativeEditorFixture(t)
	tmp := t.TempDir()
	input := map[string]any{
		"operation": "merge_apply", "teamName": "测试空库", "teamSlug": "empty", "source": "local",
		"hasBase": false, "previous": []sourceDocument{}, "documents": []sourceDocument{}, "includeLocal": false,
	}
	if err := runMergeAdapter(app, tmp, input, &LearningSummary{}); err != nil {
		t.Fatal(err)
	}
	if err := copyKnowledgePayload(filepath.Join(tmp, "knowledge"), work); err != nil {
		t.Fatal(err)
	}
	return work
}

func TestLocalEditorNativeCreate(t *testing.T) {
	work := nativeEmptyEditorLibrary(t)
	s := &shellService{}
	list, err := s.ListLocalEntries("")
	if err != nil || list.LibraryKey == "" || len(list.Entries) != 0 {
		t.Fatalf("expected an empty library: %+v, %v", list, err)
	}
	emptyKey := list.LibraryKey
	inputs := []LocalEntryCreateInput{
		{Category: "streamer", Name: "测试电台", Intro: "日语直播。"},
		{Category: "common", Kind: "游戏", Name: "测试作品", Intro: "游戏术语。"},
		{Category: "style", Name: "测试电台", Intro: "日常聊天。"},
		{Category: "style", Name: "@默认风格", Intro: "普通字幕。", SeedStyle: true},
	}
	var created []LocalEntry
	for i, input := range inputs {
		input.LibraryKey = list.LibraryKey
		result, err := s.CreateLocalEntry(input)
		entry := result.Entry
		if err != nil || entry.Name != input.Name || entry.Category != input.Category || entry.Intro != input.Intro ||
			!entry.validContent() || !strings.Contains(entry.Content, "## 档案") {
			t.Fatalf("create %s: %+v, %v", input.Category, result, err)
		}
		created = append(created, entry)
		list, err = s.ListLocalEntries("")
		if err != nil || list.LibraryKey != result.LibraryKey || len(list.Entries) != i+1 ||
			(i == 0) != (list.LibraryKey != input.LibraryKey) {
			t.Fatalf("unexpected identity on creation %d: %+v, %v", i, list, err)
		}
	}
	for _, entry := range created {
		if got, err := s.ReadLocalEntry("", list.LibraryKey, entry.ID); err != nil || got != entry {
			t.Fatalf("reopening %s changed the entry: %v", entry.Name, err)
		}
	}
	index, err := os.ReadFile(filepath.Join(work, "rendered", "common", "index.md"))
	if err != nil || !strings.Contains(string(index), "测试作品 [游戏]") {
		t.Fatalf("missing type in the regenerated index: %s, %v", index, err)
	}
	if strings.Contains(created[2].Content, "[语感]") || !strings.Contains(created[3].Content, "[语感]") {
		t.Fatal("style seed did not follow the requested option")
	}
	if count, ok := renderedSubjectCount(work); !ok || count != len(created) {
		t.Fatalf("rendered count %d, ok %v", count, ok)
	}
	original := created[0]
	saved, err := s.SaveLocalEntry(LocalEntrySaveInput{
		LibraryKey: list.LibraryKey, ID: original.ID, Version: original.Version,
		Content: strings.Replace(original.Content, "- [别名]\n", "- [别名] 测试别称\n", 1),
	})
	if err != nil || saved.State != "saved" || !strings.Contains(saved.Entry.Content, "测试别称") {
		t.Fatalf("editing the new entry failed: %v, %v", err, saved.Entry.Content)
	}
	reject := func(input LocalEntryCreateInput) {
		t.Helper()
		before := editorInventory(t, work)
		if input.LibraryKey == "" {
			input.LibraryKey = list.LibraryKey
		}
		if _, err := s.CreateLocalEntry(input); err == nil || editorInventory(t, work) != before {
			t.Fatalf("failed creation changed the library: %+v, %v", input, err)
		}
	}
	reject(inputs[0])
	reject(inputs[2])
	reject(LocalEntryCreateInput{Category: "common", Name: inputs[0].Name, Intro: "主播和通用不可重名"})
	reject(LocalEntryCreateInput{Category: "common", Name: "测试别称", Intro: "不能覆盖别名"})
	reject(LocalEntryCreateInput{Category: "common", Name: "测试新词", Intro: "过期窗口", LibraryKey: emptyKey})
	reject(LocalEntryCreateInput{Category: "streamer", Name: "多行名称\n## 档案", Intro: "格式不符"})
	writeLocalFixture(t, work, "rendered/common/未收录.md", []byte("# 未收录\n手工编辑"))
	reject(LocalEntryCreateInput{Category: "common", Name: "未收录", Intro: "不覆盖手工编辑"})
}

func TestLocalEditorNativeCreateSavedCopy(t *testing.T) {
	work := nativeEmptyEditorLibrary(t)
	slots := nonokaSlotsDirOv
	before := editorInventory(t, work)
	st := NonokaSlotsState{Format: nonokaStateFormat, Slots: map[string]NonokaSlotRecord{}}
	if _, backedUp, err := saveBackActiveSlot(work, slots, &st); err != nil || !backedUp {
		t.Fatal("failed to prepare personal slot", err)
	}
	base := filepath.Join(slots, "team-b", "base")
	if err := copyKnowledgePayload(work, base); err != nil {
		t.Fatal(err)
	}
	st.Slots["team-b"] = NonokaSlotRecord{Path: base, Kind: "team", Inventory: before}
	if err := writeNonokaState(slots, st); err != nil {
		t.Fatal(err)
	}
	s := &shellService{}
	create := func(slot, category, name string) LocalEntryCreateResult {
		t.Helper()
		list, err := s.ListLocalEntries(slot)
		if err != nil {
			t.Fatal(err)
		}
		result, err := s.CreateLocalEntry(LocalEntryCreateInput{
			SlotName: slot, LibraryKey: list.LibraryKey, Category: category, Name: name, Intro: "测试副本",
		})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	create("personal", "common", "工作库")
	working := editorInventory(t, work)
	other := create("team-b", "style", "副本风格")
	status, err := s.NonokaStatus()
	if err != nil || status.Active != "personal" || !status.HasUnsavedEdits || len(status.Slots) != 2 ||
		status.Slots[0].Subjects != 1 || status.Slots[1].Subjects != 1 ||
		editorInventory(t, work) != working || editorInventory(t, base) != before ||
		editorInventory(t, st.Slots["personal"].Path) != before {
		t.Fatalf("creating in B modified A, changed the selection or lost counts: %+v %v", status, err)
	}
	switched, err := s.SwitchNonokaSlot("team-b")
	if err != nil || !switched.SavedPreviousEdits || len(switched.Status.Slots) != 2 || switched.Status.Slots[1].Subjects != 1 {
		t.Fatalf("switch did not preserve the new subject count: %+v %v", switched, err)
	}
	if got, err := s.ReadLocalEntry("", other.LibraryKey, other.Entry.ID); err != nil || got != other.Entry {
		t.Fatal("new subject did not survive switching to the saved library", err)
	}
}
