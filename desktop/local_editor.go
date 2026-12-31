package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

type LocalEntry struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Category string `json:"category"`
	Intro    string `json:"intro"`
	Content  string `json:"content,omitempty"`
	Version  string `json:"version,omitempty"`
}

type LocalEntryList struct {
	LibraryKey     string       `json:"libraryKey"`
	Label          string       `json:"label"`
	Entries        []LocalEntry `json:"entries"`
	ReadOnlyReason string       `json:"readOnlyReason,omitempty"`
}

type LocalEntrySaveInput struct {
	LibraryKey string `json:"libraryKey"`
	ID         string `json:"id"`
	Version    string `json:"version"`
	Content    string `json:"content"`
	Confirmed  bool   `json:"confirmed"`
}

type LocalEntrySaveResult struct {
	State   string     `json:"state"`
	Entry   LocalEntry `json:"entry"`
	Changes []string   `json:"changes,omitempty"`
}

type localEditorLibrary struct {
	dir, slots, active, scope, label string
}

type localEditorReply struct {
	LibraryID      string       `json:"libraryId"`
	Entries        []LocalEntry `json:"entries"`
	ReadOnlyReason string       `json:"readOnlyReason"`
	LocalEntry
	LocalEntrySaveResult
}

var (
	localEditorAppDirOverride string // overridden in tests
	runLocalEditorAdapter     = runNonokaAdapter
	errEditorSwitched         = errors.New("当前知识库已切换，请重新打开词条")
	errEditorChanged          = errors.New("知识库有新改动，未覆盖原文件，请重试")
)

// Resolve the live folder on the Go side for every call. A saved copy must
// never become an edit target, even if it was selected as a custom folder.
func currentEditorLibrary() (localEditorLibrary, error) {
	var lib localEditorLibrary
	localConfigMu.Lock()
	cfg, err := loadLocalConfigLocked()
	localConfigMu.Unlock()
	if err != nil {
		return lib, err
	}
	lib.dir = filepath.Clean(resolveNonokaDir(cfg.NonokaDir))
	lib.slots = defaultNonokaSlotsDir()
	if !hasNonokaDatabase(lib.dir) {
		return lib, errors.New("未找到可用的本机知识库，请先选择知识库文件夹")
	}
	if err := checkStorageRoot(lib.slots); err != nil {
		return lib, err
	}
	// On Windows a short path can name the very same saved copy. Reject
	// reparse points above first, then expand aliases before comparing roots.
	if lib.dir, err = filepath.EvalSymlinks(lib.dir); err != nil {
		return lib, err
	}
	if slots, err := filepath.EvalSymlinks(lib.slots); err == nil {
		lib.slots = slots
	} else if !errors.Is(err, os.ErrNotExist) {
		return lib, err
	}
	st, err := readNonokaState(lib.slots)
	if err != nil {
		return lib, err
	}
	if storagePathsOverlap(lib.dir, lib.slots) {
		return lib, errors.New("请切换到正在使用的知识库，不能直接编辑备份")
	}
	for _, rec := range st.Slots {
		if storagePathsOverlap(lib.dir, rec.Path) || storagePathsOverlap(lib.dir, rec.BasePath) {
			return lib, errors.New("不能直接编辑已保存的知识库副本")
		}
	}
	active, ok := st.Slots[st.Active]
	lib.label = "本机知识库"
	if st.Active != "" {
		if !ok {
			return lib, errors.New("无法确认当前使用的知识库")
		}
		lib.label = active.displayLabel(st.Active)
	}
	// Keep drafts bound to the working directory, selected slot and original
	// database lineage. A new edit or a display name change must not rekey it.
	lib.active = st.Active
	draftSlot := st.Active
	if _, exists := st.Slots["personal"]; !exists && st.Active == "" {
		// saveBackActiveSlot will put this first library in personal/live.
		// Never assume an existing, unselected personal copy belongs to it.
		draftSlot = "personal"
	}
	lib.scope = strings.Join([]string{lib.dir, draftSlot, active.BundleSHA256}, "\x00")
	return lib, nil
}

func (lib localEditorLibrary) key(databaseID string) string {
	return sha256Hex([]byte(lib.scope + "\x00" + databaseID))
}

func (lib localEditorLibrary) run(tmp, dir, operation string, input LocalEntrySaveInput) (localEditorReply, error) {
	var reply localEditorReply
	appDir := localEditorAppDirOverride
	if appDir == "" {
		appDir = filepath.Join(os.Getenv("APPDATA"), "Nonoka X")
	}
	request := map[string]any{
		"operation": operation, "source": filepath.Join(dir, "knowledge.sqlite"),
		"id": input.ID, "content": input.Content, "version": input.Version, "confirmed": input.Confirmed,
	}
	if err := runLocalEditorAdapter(appDir, tmp, "词条编辑", request); err != nil {
		return reply, err
	}
	raw, err := os.ReadFile(filepath.Join(tmp, "editor.json"))
	if err != nil || json.Unmarshal(raw, &reply) != nil || reply.LibraryID == "" {
		return reply, errors.New("无法读取本机词条处理结果")
	}
	if operation != "editor_list" && input.LibraryKey != lib.key(reply.LibraryID) {
		return reply, errEditorSwitched
	}
	current, err := currentEditorLibrary()
	if err != nil {
		return reply, err
	}
	if current.scope != lib.scope || current.active != lib.active {
		return reply, errEditorSwitched
	}
	return reply, nil
}

func (s *shellService) ListLocalEntries() (LocalEntryList, error) {
	nonokaMu.Lock()
	defer nonokaMu.Unlock()
	lib, err := currentEditorLibrary()
	if err != nil {
		return LocalEntryList{}, err
	}
	tmp, err := os.MkdirTemp("", "finesub-entries-")
	if err != nil {
		return LocalEntryList{}, err
	}
	defer os.RemoveAll(tmp)
	reply, err := lib.run(tmp, lib.dir, "editor_list", LocalEntrySaveInput{})
	if err != nil {
		return LocalEntryList{}, err
	}
	if reply.Entries == nil {
		return LocalEntryList{}, errors.New("本机引擎没有返回词条列表")
	}
	return LocalEntryList{
		LibraryKey: lib.key(reply.LibraryID), Label: lib.label,
		Entries: reply.Entries, ReadOnlyReason: reply.ReadOnlyReason,
	}, nil
}

func (entry LocalEntry) validFor(id string) bool {
	return entry.ID == id && entry.Content != "" && entry.Version == sha256Hex([]byte(entry.Content))
}

func (s *shellService) ReadLocalEntry(libraryKey, id string) (LocalEntry, error) {
	nonokaMu.Lock()
	defer nonokaMu.Unlock()
	return readLocalEntry(libraryKey, id)
}

func readLocalEntry(libraryKey, id string) (LocalEntry, error) {
	if libraryKey == "" || id == "" {
		return LocalEntry{}, errors.New("请选择本机词条")
	}
	lib, err := currentEditorLibrary()
	if err != nil {
		return LocalEntry{}, err
	}
	tmp, err := os.MkdirTemp("", "finesub-read-")
	if err != nil {
		return LocalEntry{}, err
	}
	defer os.RemoveAll(tmp)
	reply, err := lib.run(tmp, lib.dir, "editor_read", LocalEntrySaveInput{LibraryKey: libraryKey, ID: id})
	if err != nil {
		return LocalEntry{}, err
	}
	if !reply.LocalEntry.validFor(id) {
		return LocalEntry{}, errors.New("本机引擎未返回对应词条")
	}
	return reply.LocalEntry, nil
}

func (s *shellService) SaveLocalEntry(input LocalEntrySaveInput) (LocalEntrySaveResult, error) {
	nonokaMu.Lock()
	defer nonokaMu.Unlock()
	var empty LocalEntrySaveResult
	if input.LibraryKey == "" || input.ID == "" || input.Version == "" {
		return empty, errors.New("请重新打开要保存的词条")
	}
	if strings.TrimSpace(input.Content) == "" || len(input.Content) > 1_000_000 {
		return empty, errors.New("词条内容不能为空，且不能超过 1 MB")
	}
	lib, err := currentEditorLibrary()
	if err != nil {
		return empty, err
	}
	if err := lib.checkIdle(); err != nil {
		return empty, err
	}
	tmp, err := os.MkdirTemp("", "finesub-edit-")
	if err != nil {
		return empty, err
	}
	defer os.RemoveAll(tmp)

	// Give the engine a complete disposable copy. No live write lock is held
	// while Python validates the edit and re-reads the resulting entry.
	source := filepath.Join(tmp, "input")
	if err := copyKnowledgePayload(lib.dir, source); err != nil {
		return empty, err
	}
	before, err := inventoryKnowledge(source)
	if err != nil {
		return empty, err
	}
	reply, err := lib.run(tmp, source, "editor_save", input)
	if err != nil {
		return empty, err
	}
	if !reply.Entry.validFor(input.ID) {
		return empty, errors.New("词条回读失败，未保存")
	}
	switch reply.State {
	case "confirm", "conflict":
		return reply.LocalEntrySaveResult, nil
	case "saved":
		if reply.Entry.Version == input.Version {
			// A normalized no-op has no candidate database to install.
			if actual, err := inventoryKnowledge(lib.dir); err != nil || actual != before {
				return empty, errEditorChanged
			}
			return reply.LocalEntrySaveResult, nil
		}
	default:
		return empty, errors.New("无法确认词条是否通过校验，未保存")
	}
	err = lib.commit(filepath.Join(tmp, "knowledge"), before)
	if errors.Is(err, errEditorChanged) {
		latest, readErr := readLocalEntry(input.LibraryKey, input.ID)
		if readErr != nil {
			return empty, readErr
		}
		if latest.Version != input.Version {
			return LocalEntrySaveResult{State: "conflict", Entry: latest}, nil
		}
	}
	if err != nil {
		return empty, err
	}
	return reply.LocalEntrySaveResult, nil
}

func (lib localEditorLibrary) checkIdle() error {
	for _, p := range []string{lib.dir + ".lock", lib.dir + ".run", filepath.Join(lib.dir, "rendered")} {
		if err := isRegularEntry(p); err != nil {
			return err
		}
	}
	return checkNonokaIdle(lib.dir)
}

func (lib localEditorLibrary) commit(candidate, before string) error {
	rendered, err := os.Stat(filepath.Join(candidate, "rendered"))
	if err != nil || !rendered.IsDir() || !hasNonokaDatabase(candidate) {
		return errors.New("本机引擎未生成有效知识库，未保存")
	}
	if err := checkNonokaIdle(candidate); err != nil {
		return err
	}
	after, err := inventoryKnowledge(candidate)
	if err != nil {
		return err
	}
	if err := checkSourcePath(lib.dir + ".lock"); err != nil {
		return err
	}
	if err := checkStorageRoot(lib.slots); err != nil {
		return err
	}
	unlock, err := acquireLockFile(lib.dir + ".lock")
	if err != nil {
		return err
	}
	defer unlock()
	unlockSlots, err := acquireLockFile(filepath.Join(lib.slots, ".slots.lock"))
	if err != nil {
		return err
	}
	defer unlockSlots()
	current, err := currentEditorLibrary()
	if err != nil {
		return err
	}
	if current.scope != lib.scope || current.active != lib.active {
		return errEditorSwitched
	}
	if err := lib.checkIdle(); err != nil {
		return err
	}
	if inventory, err := inventoryKnowledge(lib.dir); err != nil || inventory != before {
		return errEditorChanged
	}
	// Leave the saved slot unchanged: a later switch will detect the edited
	// live inventory and preserve it through the normal save-back path.
	return replaceKnowledgePayload(candidate, lib.dir, func() error {
		if actual, err := inventoryKnowledge(lib.dir); err != nil || actual != after {
			return errors.New("写入后校验失败，已停止保存")
		}
		return nil
	})
}
