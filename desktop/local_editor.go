package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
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
	SlotName   string `json:"slotName"`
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

type LocalEntryCreateInput struct {
	SlotName   string `json:"slotName"`
	LibraryKey string `json:"libraryKey"`
	Category   string `json:"category"`
	Name       string `json:"name"`
	Intro      string `json:"intro"`
	Kind       string `json:"kind"`
	SeedStyle  bool   `json:"seedStyle"`
	Body       string `json:"body,omitempty"`
}

type LocalEntryCreateResult struct {
	LibraryKey string     `json:"libraryKey"`
	Entry      LocalEntry `json:"entry"`
}

type localEditorLibrary struct {
	dir, slots, active, scope, label string
	slotName, savedLive, inventory   string
}

type localEditorReply struct {
	LibraryID      string       `json:"libraryId"`
	SavedLibraryID string       `json:"savedLibraryId"`
	Entries        []LocalEntry `json:"entries"`
	ReadOnlyReason string       `json:"readOnlyReason"`
	LocalEntry
	LocalEntrySaveResult
}

type cachedInvEntry struct {
	statSig   string
	inventory string
}

var (
	localEditorAppDirOverride string // overridden in tests
	runLocalEditorAdapter     = runNonokaAdapter
	errEditorSwitched         = errors.New("当前知识库已切换，请重新打开词条")
	errEditorChanged          = errors.New("知识库有新改动，未覆盖原文件，请重试")
	editorInvCache            = map[string]cachedInvEntry{}
)

func isRealEditorAdapter() bool {
	return reflect.ValueOf(runLocalEditorAdapter).Pointer() == reflect.ValueOf(runNonokaAdapter).Pointer()
}

func fileStatSig(path string) string {
	info, err := os.Stat(path)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%d:%d", info.Size(), info.ModTime().UnixNano())
}

// Lightweight stat signature for read-only inventory caching. Any file add,
// remove, resize or mtime change invalidates the cached full-directory hash.
func knowledgeDirStat(folder string) (string, error) {
	if err := isRegularEntry(folder); err != nil {
		return "", err
	}
	var entries []string
	dbPath := filepath.Join(folder, "knowledge.sqlite")
	if info, err := os.Lstat(dbPath); err == nil && !info.IsDir() {
		if err := isRegularEntry(dbPath); err != nil {
			return "", err
		}
		entries = append(entries, fmt.Sprintf("knowledge.sqlite|%d|%d", info.Size(), info.ModTime().UnixNano()))
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	rendered := filepath.Join(folder, "rendered")
	if info, err := os.Lstat(rendered); err == nil && info.IsDir() {
		if err := isRegularEntry(rendered); err != nil {
			return "", err
		}
		err := filepath.WalkDir(rendered, func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if err := isRegularEntry(p); err != nil {
				return err
			}
			if d.IsDir() {
				return nil
			}
			st, err := d.Info()
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(folder, p)
			if err != nil {
				return err
			}
			entries = append(entries, filepath.ToSlash(rel)+"|"+strconv.FormatInt(st.Size(), 10)+"|"+strconv.FormatInt(st.ModTime().UnixNano(), 10))
			return nil
		})
		if err != nil {
			return "", err
		}
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	sort.Strings(entries)
	return strings.Join(entries, "\n"), nil
}

type editorDaemon struct {
	appDir    string
	tempRoot  string
	tmpDir    string
	savedSrc  string
	savedSig  string
	savedCopy string
	cmd       *exec.Cmd
	stdin     io.WriteCloser
	stdout    *bufio.Reader
	kill      func()
	release   func()
	idle      *time.Timer
}

var (
	editorDaemonMu     sync.Mutex
	activeEditorDaemon *editorDaemon
)

const editorDaemonIdleTimeout = 60 * time.Second

func closeEditorDaemon() {
	editorDaemonMu.Lock()
	d := activeEditorDaemon
	activeEditorDaemon = nil
	editorDaemonMu.Unlock()
	if d != nil {
		d.close()
	}
}

func (d *editorDaemon) close() {
	if d.idle != nil {
		d.idle.Stop()
	}
	if d.stdin != nil {
		_ = d.stdin.Close()
	}
	if d.kill != nil {
		d.kill()
	}
	if d.cmd != nil {
		_ = d.cmd.Wait()
	}
	if d.release != nil {
		d.release()
	}
	if d.tmpDir != "" {
		_ = os.RemoveAll(d.tmpDir)
	}
}

func startEditorDaemon(appDir string) (*editorDaemon, error) {
	python, err := nonokaPython(appDir)
	if err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp("", "finesub-editor-daemon-")
	if err != nil {
		return nil, err
	}
	script := filepath.Join(tmp, "nonoka_import.py")
	if err := os.WriteFile(script, []byte(nonokaImportScript), 0o600); err != nil {
		_ = os.RemoveAll(tmp)
		return nil, err
	}
	env := []string{"SystemRoot=" + os.Getenv("SystemRoot"), "WINDIR=" + os.Getenv("WINDIR")}
	for _, key := range []string{"HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "TEMP", "TMP"} {
		env = append(env, key+"="+tmp)
	}
	args := []string{"-B", "-I", "-u", "-X", "utf8", script, filepath.Join(appDir, "app-resources"), "--editor-daemon"}
	cmd := newCLICommand(python, args)
	cmd.Dir, cmd.Env = tmp, env
	stdin, err := cmd.StdinPipe()
	if err != nil {
		_ = os.RemoveAll(tmp)
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		_ = os.RemoveAll(tmp)
		return nil, err
	}
	kill, release, err := startCommandTree(cmd)
	if err != nil {
		_ = stdin.Close()
		_ = os.RemoveAll(tmp)
		return nil, fmt.Errorf("启动 Nonoka 词条编辑失败：%w", err)
	}
	return &editorDaemon{
		appDir:   appDir,
		tempRoot: os.TempDir(),
		tmpDir:   tmp,
		cmd:      cmd,
		stdin:    stdin,
		stdout:   bufio.NewReader(stdout),
		kill:     kill,
		release:  release,
	}, nil
}

func (d *editorDaemon) prepareSource(sourceDir string, savedCopy bool) (string, error) {
	srcDB := filepath.Join(sourceDir, "knowledge.sqlite")
	if !savedCopy {
		return srcDB, nil
	}
	sig := fileStatSig(srcDB)
	if d.savedSrc == sourceDir && d.savedSig == sig && d.savedCopy != "" {
		if _, err := os.Stat(d.savedCopy); err == nil {
			return d.savedCopy, nil
		}
	}
	dest := filepath.Join(d.tmpDir, "saved-input", "knowledge.sqlite")
	if err := copyFileAtomic(srcDB, dest); err != nil {
		return "", err
	}
	d.savedSrc, d.savedSig, d.savedCopy = sourceDir, sig, dest
	return dest, nil
}

func (d *editorDaemon) call(ctx context.Context, request map[string]any) (localEditorReply, error, bool) {
	var reply localEditorReply
	line, err := json.Marshal(request)
	if err != nil {
		return reply, err, false
	}
	line = append(line, '\n')
	type readResult struct {
		data []byte
		err  error
	}
	ch := make(chan readResult, 1)
	go func() {
		if _, err := d.stdin.Write(line); err != nil {
			ch <- readResult{err: err}
			return
		}
		data, err := d.stdout.ReadBytes('\n')
		ch <- readResult{data, err}
	}()
	timer := time.NewTimer(3 * time.Minute)
	defer timer.Stop()
	var res readResult
	select {
	case res = <-ch:
	case <-ctx.Done():
		err = ctx.Err()
	case <-timer.C:
		err = errors.New("本机词条读取超时")
	}
	if err != nil {
		// Killing the child unblocks either pipe. Join the I/O before Wait
		// closes the descriptors or another request uses this daemon.
		d.kill()
		d.kill = nil
		<-ch
		return reply, err, true
	}
	if res.err != nil {
		return reply, res.err, true
	}
	var envelope struct {
		OK     bool             `json:"ok"`
		Error  string           `json:"error"`
		Result localEditorReply `json:"result"`
	}
	if err := json.Unmarshal(res.data, &envelope); err != nil {
		return reply, errors.New("无法读取本机词条处理结果"), true
	}
	if !envelope.OK {
		if envelope.Error != "" {
			return reply, fmt.Errorf("本机词条编辑失败：%s", envelope.Error), false
		}
		return reply, errors.New("Nonoka 运行环境无法完成词条编辑，请在 Nonoka 中检查运行环境"), false
	}
	return envelope.Result, nil, false
}

func runEditorDaemonRead(ctx context.Context, appDir, sourceDir string, savedCopy bool, request map[string]any) (localEditorReply, error) {
	editorDaemonMu.Lock()
	defer editorDaemonMu.Unlock()
	tempRoot := os.TempDir()
	for attempt := 0; attempt < 2; attempt++ {
		// Shutdown cancels both queued reads and retries before taking this lock.
		if err := ctx.Err(); err != nil {
			return localEditorReply{}, err
		}
		if activeEditorDaemon != nil && (activeEditorDaemon.appDir != appDir || activeEditorDaemon.tempRoot != tempRoot) {
			activeEditorDaemon.close()
			activeEditorDaemon = nil
		}
		if activeEditorDaemon == nil {
			d, err := startEditorDaemon(appDir)
			if err != nil {
				return localEditorReply{}, err
			}
			activeEditorDaemon = d
		}
		d := activeEditorDaemon
		if d.idle != nil {
			d.idle.Stop()
		}
		src, err := d.prepareSource(sourceDir, savedCopy)
		if err != nil {
			// No idle timer is armed here. Release the process and any
			// previous snapshot immediately if staging the copy failed.
			d.close()
			activeEditorDaemon = nil
			return localEditorReply{}, err
		}
		req := make(map[string]any, len(request)+1)
		for k, v := range request {
			req[k] = v
		}
		req["source"] = src
		reply, err, transportErr := d.call(ctx, req)
		if transportErr {
			d.close()
			activeEditorDaemon = nil
			if attempt == 0 {
				continue
			}
			return localEditorReply{}, fmt.Errorf("本机词条编辑失败：%w", err)
		}
		var idle *time.Timer
		idle = time.AfterFunc(editorDaemonIdleTimeout, func() {
			editorDaemonMu.Lock()
			// Stop can race a previous callback already waiting for the lock.
			if activeEditorDaemon == d && d.idle == idle {
				activeEditorDaemon = nil
				editorDaemonMu.Unlock()
				d.close()
				return
			}
			editorDaemonMu.Unlock()
		})
		d.idle = idle
		return reply, err
	}
	return localEditorReply{}, errors.New("无法读取本机词条处理结果")
}

// Other desktop tools always work on the running library.
func currentEditorLibrary() (localEditorLibrary, error) {
	return resolveEditorLibrary("")
}

// The page selects a registered name, never a filesystem path. The active
// slot always uses the working directory so it includes unsaved local edits.
func resolveEditorLibrary(slotName string) (localEditorLibrary, error) {
	return resolveEditorLibraryMode(slotName, false)
}

func resolveEditorLibraryMode(slotName string, readOnly bool) (localEditorLibrary, error) {
	lib := localEditorLibrary{slotName: slotName, slots: defaultNonokaSlotsDir()}
	if slotName != "" && (!nonokaSlotNameRe.MatchString(slotName) || !filepath.IsLocal(slotName) || strings.HasSuffix(slotName, ".")) {
		return lib, errors.New("知识库标识无效")
	}
	if err := checkStorageRoot(lib.slots); err != nil {
		return lib, err
	}
	// The slot manager records paths using the configured spelling. On Windows
	// EvalSymlinks also expands 8.3 names. Use that form only for overlap checks.
	resolvedSlots := lib.slots
	if slots, err := filepath.EvalSymlinks(lib.slots); err == nil {
		resolvedSlots = slots
	} else if !errors.Is(err, os.ErrNotExist) {
		return lib, err
	}
	st, err := readNonokaState(lib.slots)
	if err != nil {
		return lib, err
	}
	lib.active = st.Active
	name := slotName
	if name == "" {
		name = st.Active
	}
	rec, ok := st.Slots[name]
	if name != "" && !ok {
		return lib, errors.New("未找到所选知识库，请刷新列表")
	}
	localConfigMu.Lock()
	cfg, err := loadLocalConfigLocked()
	localConfigMu.Unlock()
	if err != nil {
		return lib, err
	}
	work := cfg.NonokaDir
	if name == st.Active {
		work = resolveNonokaDir(work)
		if !hasNonokaDatabase(work) {
			return lib, errors.New("未找到可用的本机知识库，请先选择知识库文件夹")
		}
	} else {
		// Don't open the working database when editing a different copy.
		if work == "" {
			work = defaultNonokaKnowledgeDir()
		} else if _, err := os.Stat(filepath.Join(work, "knowledge.sqlite")); errors.Is(err, os.ErrNotExist) {
			work = defaultNonokaKnowledgeDir()
		}
	}
	work = filepath.Clean(work)
	if err := checkSourcePath(work); err != nil {
		return lib, err
	}
	if full, err := filepath.EvalSymlinks(work); err == nil {
		work = full
	} else if !errors.Is(err, os.ErrNotExist) {
		return lib, err
	}
	if storagePathsOverlap(work, lib.slots) || storagePathsOverlap(work, resolvedSlots) {
		return lib, errors.New("请切换到正在使用的知识库，不能直接编辑备份")
	}
	for _, other := range st.Slots {
		if storagePathsOverlap(work, other.Path) || storagePathsOverlap(work, other.BasePath) {
			return lib, errors.New("不能直接编辑已保存的知识库副本")
		}
	}
	lib.dir = work
	lib.label = "本机知识库"
	if name != "" {
		lib.label = rec.displayLabel(name)
	}
	if name != st.Active {
		if err := lib.resolveSaved(st, rec, readOnly); err != nil {
			return lib, err
		}
	}
	// Keep drafts bound to the working directory, selected slot and original
	// database lineage. A new edit or a display name change must not rekey it.
	if _, exists := st.Slots["personal"]; !exists && name == "" {
		// saveBackActiveSlot will put this first library in personal/live.
		// Never assume an existing, unselected personal copy belongs to it.
		name = "personal"
	}
	lib.scope = strings.Join([]string{work, name, rec.BundleSHA256}, "\x00")
	return lib, nil
}

func (lib *localEditorLibrary) resolveSaved(st NonokaSlotsState, rec NonokaSlotRecord, useInvCache bool) error {
	root := filepath.Join(lib.slots, lib.slotName)
	live, base := filepath.Join(root, "live"), filepath.Join(root, "base")
	if err := checkSourcePath(root); err != nil {
		return err
	}
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	for owner, other := range st.Slots {
		if owner == lib.slotName {
			continue
		}
		for _, p := range []string{other.Path, other.BasePath} {
			resolvedPath := p
			if filepath.IsAbs(p) && !strings.HasPrefix(p, `\\`) {
				if resolved, err := filepath.EvalSymlinks(p); err == nil {
					resolvedPath = resolved
				}
			}
			if storagePathsOverlap(root, p) || storagePathsOverlap(resolvedRoot, resolvedPath) {
				return errors.New("知识库与其他副本的位置重叠")
			}
		}
	}
	if rec.BasePath != "" && !strings.EqualFold(filepath.Clean(rec.BasePath), base) {
		return errors.New("知识库原版位置异常")
	}
	// Only use paths derived from the validated name. A legacy record may
	// still point at base; the first edit must make a separate live copy.
	switch {
	case strings.EqualFold(filepath.Clean(rec.Path), live):
		lib.dir = live
	case lib.slotName != "personal" && strings.EqualFold(filepath.Clean(rec.Path), base):
		if _, err := os.Lstat(live); !errors.Is(err, os.ErrNotExist) {
			return errors.New("原版旁已有工作副本，未覆盖现有文件")
		}
		lib.dir = base
	default:
		return errors.New("已保存的知识库位置异常")
	}
	var item NonokaStorageItem
	if _, err := item.measure(root); err != nil {
		return err
	}
	if !hasNonokaDatabase(lib.dir) {
		return errors.New("已保存的知识库不完整")
	}
	var inv string
	var statSig string
	if useInvCache {
		if sig, statErr := knowledgeDirStat(lib.dir); statErr == nil {
			statSig = sig
			if cached, ok := editorInvCache[lib.dir]; ok && cached.statSig == sig && cached.inventory == rec.Inventory {
				inv = cached.inventory
			}
		}
	}
	if inv == "" {
		var err error
		inv, err = checkInventory(lib.dir, &rec)
		if err != nil || rec.Inventory != inv {
			return errors.New("知识库内容与保存记录不符，请重新检查")
		}
		if statSig == "" {
			statSig, _ = knowledgeDirStat(lib.dir)
		}
		if statSig != "" {
			editorInvCache[lib.dir] = cachedInvEntry{statSig: statSig, inventory: inv}
		}
	}
	lib.savedLive, lib.inventory = live, inv
	return nil
}

func (lib localEditorLibrary) recheck() error {
	return lib.recheckMode(false)
}

func (lib localEditorLibrary) recheckMode(readOnly bool) error {
	current, err := resolveEditorLibraryMode(lib.slotName, readOnly)
	if err != nil {
		return err
	}
	if current.scope != lib.scope || current.active != lib.active || current.dir != lib.dir || current.savedLive != lib.savedLive {
		return errEditorSwitched
	}
	if current.inventory != lib.inventory {
		return errEditorChanged
	}
	return nil
}

func (lib localEditorLibrary) key(databaseID string) string {
	return sha256Hex([]byte(lib.scope + "\x00" + databaseID))
}

func runEditorRequest(tmp string, request map[string]any) (localEditorReply, error) {
	var reply localEditorReply
	appDir := localEditorAppDirOverride
	if appDir == "" {
		appDir = filepath.Join(os.Getenv("APPDATA"), "Nonoka X")
	}
	if err := runLocalEditorAdapter(appDir, tmp, "词条编辑", request); err != nil {
		return reply, err
	}
	raw, err := os.ReadFile(filepath.Join(tmp, "editor.json"))
	if err != nil || json.Unmarshal(raw, &reply) != nil {
		return reply, errors.New("无法读取本机词条处理结果")
	}
	return reply, nil
}

func (lib localEditorLibrary) run(tmp, dir, operation, libraryKey string, request map[string]any) (localEditorReply, error) {
	if lib.savedLive != "" && (operation == "editor_list" || operation == "editor_read") {
		// Opening even a read-only WAL-mode SQLite database may create sidecars
		// next to it. Saved copies have no pending journals; read a private copy.
		dir = filepath.Join(tmp, "input")
		if err := copyFileAtomic(filepath.Join(lib.dir, "knowledge.sqlite"), filepath.Join(dir, "knowledge.sqlite")); err != nil {
			return localEditorReply{}, err
		}
	}
	request["operation"] = operation
	request["source"] = filepath.Join(dir, "knowledge.sqlite")
	reply, err := runEditorRequest(tmp, request)
	if err != nil {
		return reply, err
	}
	if reply.LibraryID == "" {
		return reply, errors.New("无法读取本机词条处理结果")
	}
	if operation != "editor_list" && libraryKey != lib.key(reply.LibraryID) {
		return reply, errEditorSwitched
	}
	return reply, lib.recheck()
}

func (lib localEditorLibrary) runRead(ctx context.Context, operation, libraryKey string, request map[string]any) (localEditorReply, error) {
	request["operation"] = operation
	var reply localEditorReply
	var err error
	if isRealEditorAdapter() {
		appDir := localEditorAppDirOverride
		if appDir == "" {
			appDir = filepath.Join(os.Getenv("APPDATA"), "Nonoka X")
		}
		reply, err = runEditorDaemonRead(ctx, appDir, lib.dir, lib.savedLive != "", request)
	} else {
		tmp, tmpErr := os.MkdirTemp("", "finesub-read-")
		if tmpErr != nil {
			return localEditorReply{}, tmpErr
		}
		defer os.RemoveAll(tmp)
		dir := lib.dir
		if lib.savedLive != "" {
			dir = filepath.Join(tmp, "input")
			if err := copyFileAtomic(filepath.Join(lib.dir, "knowledge.sqlite"), filepath.Join(dir, "knowledge.sqlite")); err != nil {
				return localEditorReply{}, err
			}
		}
		request["source"] = filepath.Join(dir, "knowledge.sqlite")
		reply, err = runEditorRequest(tmp, request)
	}
	if err != nil {
		return reply, err
	}
	if reply.LibraryID == "" {
		return reply, errors.New("无法读取本机词条处理结果")
	}
	if operation != "editor_list" && libraryKey != lib.key(reply.LibraryID) {
		return reply, errEditorSwitched
	}
	return reply, lib.recheckMode(true)
}

func (s *shellService) ListLocalEntries(slotName string) (LocalEntryList, error) {
	return s.listLocalEntries(context.Background(), slotName)
}

func (s *shellService) listLocalEntries(ctx context.Context, slotName string) (LocalEntryList, error) {
	nonokaMu.Lock()
	defer nonokaMu.Unlock()
	if err := ctx.Err(); err != nil {
		return LocalEntryList{}, err
	}
	lib, err := resolveEditorLibraryMode(slotName, true)
	if err != nil {
		return LocalEntryList{}, err
	}
	reply, err := lib.runRead(ctx, "editor_list", "", map[string]any{})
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
	return entry.ID == id && entry.validContent()
}

func (entry LocalEntry) validContent() bool {
	return entry.ID != "" && entry.Content != "" && entry.Version == sha256Hex([]byte(entry.Content))
}

func (s *shellService) ReadLocalEntry(slotName, libraryKey, id string) (LocalEntry, error) {
	return s.readLocalEntry(context.Background(), slotName, libraryKey, id)
}

func (s *shellService) readLocalEntry(ctx context.Context, slotName, libraryKey, id string) (LocalEntry, error) {
	nonokaMu.Lock()
	defer nonokaMu.Unlock()
	return readLocalEntryLocked(ctx, slotName, libraryKey, id)
}

func readLocalEntryLocked(ctx context.Context, slotName, libraryKey, id string) (LocalEntry, error) {
	if err := ctx.Err(); err != nil {
		return LocalEntry{}, err
	}
	if libraryKey == "" || id == "" {
		return LocalEntry{}, errors.New("请选择本机词条")
	}
	lib, err := resolveEditorLibraryMode(slotName, true)
	if err != nil {
		return LocalEntry{}, err
	}
	reply, err := lib.runRead(ctx, "editor_read", libraryKey, map[string]any{"id": id})
	if err != nil {
		return LocalEntry{}, err
	}
	if !reply.LocalEntry.validFor(id) {
		return LocalEntry{}, errors.New("本机引擎未返回对应词条")
	}
	return reply.LocalEntry, nil
}

// Prepare creation and editing on a complete disposable copy. Both paths
// recheck the original library identity before committing the candidate.
type localEditorWrite struct {
	lib    localEditorLibrary
	before string
	reply  localEditorReply
}

func prepareEditorWrite(tmp, slotName, libraryKey, operation string, request map[string]any) (localEditorWrite, error) {
	var staged localEditorWrite
	lib, err := resolveEditorLibrary(slotName)
	if err != nil {
		return staged, err
	}
	if err := lib.checkIdle(); err != nil {
		return staged, err
	}
	source := filepath.Join(tmp, "input")
	if err := copyKnowledgePayload(lib.dir, source); err != nil {
		return staged, err
	}
	before, err := inventoryKnowledge(source)
	if err != nil {
		return staged, err
	}
	reply, err := lib.run(tmp, source, operation, libraryKey, request)
	if err != nil {
		return staged, err
	}
	if reply.ReadOnlyReason != "" {
		return staged, errors.New(reply.ReadOnlyReason)
	}
	return localEditorWrite{lib: lib, before: before, reply: reply}, nil
}

func (input *LocalEntryCreateInput) createRequest() (map[string]any, error) {
	switch input.Category {
	case "common", "streamer", "style":
	default:
		return nil, errors.New("请选择有效的词条分类")
	}
	input.Name = strings.TrimSpace(input.Name)
	input.Intro = strings.TrimSpace(input.Intro)
	input.Kind = strings.TrimSpace(input.Kind)
	if input.Name == "" || input.Intro == "" {
		return nil, errors.New("请填写词条名称和简介")
	}
	if len(input.Name)+len(input.Intro)+len(input.Kind)+len(input.Body) > 1_000_000 {
		return nil, errors.New("词条内容不能超过 1 MB")
	}
	request := map[string]any{"category": input.Category, "name": input.Name, "intro": input.Intro, "kind": input.Kind}
	if input.Body == "" {
		request["seedStyle"] = input.SeedStyle
	} else {
		if input.SeedStyle {
			return nil, errors.New("已有正文时不能再带入出厂风格")
		}
		if strings.TrimSpace(input.Body) == "" {
			return nil, errors.New("词条正文不能为空")
		}
		request["body"] = input.Body
	}
	return request, nil
}

func (input LocalEntryCreateInput) matchesCreated(reply localEditorReply) bool {
	entry := reply.Entry
	return reply.State == "saved" && entry.validContent() && entry.Category == input.Category &&
		entry.Name == input.Name && entry.Intro == input.Intro
}

// Validate in a fresh, empty store. The adapter never receives a library path,
// slot or identity. Name collisions are checked again in the selected store on save.
func previewEditorEntry(input LocalEntryCreateInput) error {
	if input.Body == "" {
		return errors.New("词条正文不能为空")
	}
	request, err := input.createRequest()
	if err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "finesub-preview-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	request["operation"] = "editor_preview_create"
	reply, err := runEditorRequest(tmp, request)
	if err != nil {
		return err
	}
	if !input.matchesCreated(reply) {
		return errors.New("新词条预览回读失败，请检查内容")
	}
	return nil
}

func (s *shellService) CreateLocalEntry(input LocalEntryCreateInput) (LocalEntryCreateResult, error) {
	nonokaMu.Lock()
	defer nonokaMu.Unlock()
	var empty LocalEntryCreateResult
	if input.LibraryKey == "" {
		return empty, errors.New("请先选择要编辑的知识库")
	}
	request, err := input.createRequest()
	if err != nil {
		return empty, err
	}
	tmp, err := os.MkdirTemp("", "finesub-create-")
	if err != nil {
		return empty, err
	}
	defer os.RemoveAll(tmp)
	staged, err := prepareEditorWrite(tmp, input.SlotName, input.LibraryKey, "editor_create", request)
	if err != nil {
		return empty, err
	}
	reply := staged.reply
	if reply.SavedLibraryID == "" || !input.matchesCreated(reply) {
		return empty, errors.New("新词条回读失败，未保存")
	}
	if err := staged.lib.commit(filepath.Join(tmp, "knowledge"), staged.before); err != nil {
		return empty, err
	}
	// The first creation in an empty database establishes its revision and
	// oldest node IDs. Return the resulting key for subsequent reads and drafts.
	return LocalEntryCreateResult{LibraryKey: staged.lib.key(reply.SavedLibraryID), Entry: reply.Entry}, nil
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
	tmp, err := os.MkdirTemp("", "finesub-edit-")
	if err != nil {
		return empty, err
	}
	defer os.RemoveAll(tmp)
	staged, err := prepareEditorWrite(tmp, input.SlotName, input.LibraryKey, "editor_save", map[string]any{
		"id": input.ID, "content": input.Content, "version": input.Version, "confirmed": input.Confirmed,
	})
	if errors.Is(err, errEditorChanged) {
		return localEditorConflict(input)
	}
	if err != nil {
		return empty, err
	}
	reply := staged.reply
	if !reply.Entry.validFor(input.ID) {
		return empty, errors.New("词条回读失败，未保存")
	}
	switch reply.State {
	case "confirm", "conflict":
		return reply.LocalEntrySaveResult, nil
	case "saved":
		if reply.Entry.Version == input.Version {
			// A normalized no-op has no candidate database to install.
			if actual, err := inventoryKnowledge(staged.lib.dir); err != nil || actual != staged.before {
				return empty, errEditorChanged
			}
			return reply.LocalEntrySaveResult, nil
		}
	default:
		return empty, errors.New("无法确认词条是否通过校验，未保存")
	}
	err = staged.lib.commit(filepath.Join(tmp, "knowledge"), staged.before)
	if errors.Is(err, errEditorChanged) {
		return localEditorConflict(input)
	}
	if err != nil {
		return empty, err
	}
	return reply.LocalEntrySaveResult, nil
}

func localEditorConflict(input LocalEntrySaveInput) (LocalEntrySaveResult, error) {
	latest, err := readLocalEntryLocked(context.Background(), input.SlotName, input.LibraryKey, input.ID)
	if err != nil {
		return LocalEntrySaveResult{}, err
	}
	if latest.Version == input.Version {
		return LocalEntrySaveResult{}, errEditorChanged
	}
	return LocalEntrySaveResult{State: "conflict", Entry: latest}, nil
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
	if lib.savedLive == "" {
		unlock, err := acquireLockFile(lib.dir + ".lock")
		if err != nil {
			return err
		}
		defer unlock()
	}
	unlockSlots, err := acquireLockFile(filepath.Join(lib.slots, ".slots.lock"))
	if err != nil {
		return err
	}
	defer unlockSlots()
	// Capture the state before rechecking the target. The commit callback
	// compares these same bytes again before replacing the state file.
	target := lib.dir
	var saveState func() error
	if lib.savedLive != "" {
		target = lib.savedLive
		saveState, err = lib.prepareSavedUpdate(after)
		if err != nil {
			return err
		}
	}
	if err := lib.recheck(); err != nil {
		return err
	}
	if err := lib.checkIdle(); err != nil {
		return err
	}
	if inventory, err := inventoryKnowledge(lib.dir); err != nil || inventory != before {
		return errEditorChanged
	}
	if target != lib.dir {
		// A legacy base-only slot must never overwrite an existing live copy.
		if err := os.Mkdir(target, 0700); err != nil {
			return err
		}
	}
	err = replaceKnowledgePayload(candidate, target, func() error {
		if actual, err := inventoryKnowledge(target); err != nil || actual != after {
			return errors.New("写入后校验失败，已停止保存")
		}
		// An active library's inventory stays unchanged, so the next switch
		// still detects and saves its working edits.
		if saveState != nil {
			return saveState()
		}
		return nil
	})
	if err != nil && target != lib.dir {
		_ = os.Remove(target) // Only remove a newly created, empty live directory.
	}
	if err == nil {
		delete(editorInvCache, lib.dir)
		if target != "" {
			delete(editorInvCache, target)
		}
	}
	return err
}

// Keep unknown fields and other slots intact. The state update runs inside
// the payload transaction, so a failed write restores the old database too.
func (lib localEditorLibrary) prepareSavedUpdate(inventory string) (func() error, error) {
	path := filepath.Join(lib.slots, nonokaStateFile)
	before, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var doc map[string]any
	decoder := json.NewDecoder(bytes.NewReader(before))
	decoder.UseNumber()
	if err := decoder.Decode(&doc); err != nil {
		return nil, err
	}
	slots, _ := doc["slots"].(map[string]any)
	record, ok := slots[lib.slotName].(map[string]any)
	if !ok || doc["active"] == lib.slotName {
		return nil, errEditorSwitched
	}
	if lib.dir != lib.savedLive {
		record["base_path"] = lib.dir
	}
	record["path"] = lib.savedLive
	record["inventory"] = inventory
	record["inventory_version"] = nonokaInventoryVersion
	record["dirty_saved_at"] = time.Now().UTC().Format(time.RFC3339)
	return func() error {
		if err := checkStorageRoot(lib.slots); err != nil {
			return err
		}
		if count, ok := renderedSubjectCount(lib.savedLive); ok {
			record["subjects"] = count
		}
		after, err := json.MarshalIndent(doc, "", "  ")
		if err != nil {
			return err
		}
		current, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(current, before) {
			return errEditorChanged
		}
		return writePrivateFile(path, after)
	}, nil
}
