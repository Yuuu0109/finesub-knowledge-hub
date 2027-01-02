package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/egoist/mygo"
)

const (
	nonokaInventoryVersion = 1
	nonokaStateFormat      = "finesub-review-nonoka-slots-1"
	nonokaBundleFormat     = "finesub-review-nonoka-bundle-1"
	nonokaStateFile        = "slots-state.json"
	nonokaMaxBundleBytes   = 128 * 1024 * 1024
	sqliteHeaderMagic      = "SQLite format 3\x00"
)

var (
	nonokaSlotNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	nonokaMu         sync.Mutex
	nonokaSlotsDirOv string // overridden in tests
)

// NonokaBundleManifest mirrors finesub-review-team-manifest.json produced by backend/app/native.py.
type NonokaBundleManifest struct {
	Format       string            `json:"format"`
	Profile      string            `json:"profile"`
	Engine       string            `json:"engine"`
	Commit       string            `json:"commit"`
	Schema       int               `json:"schema"`
	Subjects     int               `json:"subjects"`
	NativeRev    int               `json:"native_rev"`
	Team         map[string]any    `json:"team"`
	Release      map[string]any    `json:"release"`
	Files        map[string]string `json:"files"`
	BundleSHA256 string            `json:"bundle_sha256,omitempty"`
}

// NonokaSlotRecord matches scripts/nonoka_slots.py slots-state.json entries.
type NonokaSlotRecord struct {
	Kind             string         `json:"kind"`
	Label            string         `json:"label"`
	LocalLabel       string         `json:"local_label,omitempty"`
	Path             string         `json:"path"`
	BasePath         string         `json:"base_path,omitempty"`
	BundleSHA256     string         `json:"bundle_sha256,omitempty"`
	Release          map[string]any `json:"release,omitempty"`
	Team             map[string]any `json:"team,omitempty"`
	Profile          string         `json:"profile,omitempty"`
	Subjects         int            `json:"subjects,omitempty"`
	Inventory        string         `json:"inventory"`
	InventoryVersion int            `json:"inventory_version,omitempty"`
	UpdatedAt        string         `json:"updated_at"`
	DirtySavedAt     string         `json:"dirty_saved_at,omitempty"`
}

func (rec NonokaSlotRecord) displayLabel(name string) string {
	if rec.LocalLabel != "" {
		return rec.LocalLabel
	}
	// Older imports used the internal directory name as a missing label.
	if label := strings.TrimSpace(rec.Label); label != "" && label != name {
		return rec.Label
	}
	switch rec.Kind {
	case "personal":
		return "个人知识库"
	case "team":
		return "团队知识库"
	case "local":
		return "本机导入库"
	case "merged":
		return "合并结果"
	default:
		return "未命名知识库"
	}
}

// NonokaSlotsState matches scripts/nonoka_slots.py slots-state.json.
type NonokaSlotsState struct {
	Format   string                      `json:"format"`
	Active   string                      `json:"active"`
	Previous string                      `json:"previous"`
	Slots    map[string]NonokaSlotRecord `json:"slots"`
}

// NonokaSlotItem is the frontend-friendly slot entry returned by NonokaStatus.
type NonokaSlotItem struct {
	Name         string `json:"name"`
	Kind         string `json:"kind"`
	Label        string `json:"label"`
	ReleaseName  string `json:"releaseName"`
	Profile      string `json:"profile"`
	Subjects     int    `json:"subjects"`
	BundleSHA256 string `json:"bundleSha256"`
	UpdatedAt    string `json:"updatedAt"`
	Active       bool   `json:"active"`
}

// NonokaStatusView describes the local Nonoka knowledge directory and managed slots.
type NonokaStatusView struct {
	NonokaDir       string           `json:"nonokaDir"`
	SlotsDir        string           `json:"slotsDir"`
	DirExists       bool             `json:"dirExists"`
	HasLiveDB       bool             `json:"hasLiveDb"`
	Active          string           `json:"active"`
	ActiveLabel     string           `json:"activeLabel"`
	Previous        string           `json:"previous"`
	HasUnsavedEdits bool             `json:"hasUnsavedEdits"`
	GlossaryFiles   int              `json:"glossaryFiles"`
	Slots           []NonokaSlotItem `json:"slots"`
}

// NonokaApplyResult reports the outcome of applying a release bundle or switching slots.
type NonokaApplyResult struct {
	Learning           *LearningSummary `json:"learning,omitempty"`
	Active             string           `json:"active"`
	Previous           string           `json:"previous"`
	SavedPreviousEdits bool             `json:"savedPreviousEdits"`
	BackedUpPersonal   bool             `json:"backedUpPersonal"`
	BundleSHA256       string           `json:"bundleSha256,omitempty"`
	Subjects           int              `json:"subjects,omitempty"`
	Status             NonokaStatusView `json:"status"`
}

func defaultNonokaKnowledgeDir() string {
	if appdata := os.Getenv("APPDATA"); appdata != "" {
		return filepath.Join(appdata, "Nonoka X", "engines", "finesub-knowledge", "knowledge")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "Nonoka X", "engines", "finesub-knowledge", "knowledge")
}

func defaultNonokaSlotsDir() string {
	if nonokaSlotsDirOv != "" {
		return nonokaSlotsDirOv
	}
	if appdata := os.Getenv("APPDATA"); appdata != "" {
		return filepath.Join(appdata, profileName, "nonoka-slots")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "share", "finesub-review", "nonoka-slots")
}

// Use the same local-path and SQLite header checks as extraction. A rendered
// export or an arbitrary SQLite file is not a live knowledge directory.
func hasNonokaDatabase(dir string) bool {
	if dir == "" {
		return false
	}
	db, _, err := locateNonokaSource(dir)
	return err == nil && db == filepath.Join(dir, "knowledge.sqlite")
}

func resolveNonokaDir(saved string) string {
	// Keep a working selection across restarts. The standard location is
	// also the target for a first import when no database exists yet.
	if hasNonokaDatabase(saved) {
		return saved
	}
	return defaultNonokaKnowledgeDir()
}

func effectiveNonokaDir() string {
	localConfigMu.Lock()
	cfg, err := loadLocalConfigLocked()
	localConfigMu.Unlock()
	if err != nil {
		return defaultNonokaKnowledgeDir()
	}
	return resolveNonokaDir(cfg.NonokaDir)
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func checkNonokaIdle(nonokaDir string) error {
	if err := isRegularEntry(nonokaDir); err != nil {
		return err
	}
	runDir := nonokaDir + ".run"
	if entries, err := os.ReadDir(runDir); err == nil {
		for _, entry := range entries {
			if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
				continue
			}
			pids := map[int]struct{}{}
			stem := strings.TrimSuffix(entry.Name(), ".json")
			if pid, err := strconv.Atoi(stem); err == nil && pid > 0 {
				pids[pid] = struct{}{}
			}
			if raw, err := os.ReadFile(filepath.Join(runDir, entry.Name())); err == nil {
				var obj map[string]any
				if json.Unmarshal(raw, &obj) == nil {
					for _, key := range []string{"pid", "owner"} {
						if num, ok := obj[key].(float64); ok && int(num) > 0 {
							pids[int(num)] = struct{}{}
						}
					}
				}
			}
			for pid := range pids {
				if pidAlive(pid) {
					return fmt.Errorf("检测到 Nonoka 知识库进程正在运行（PID %d），请先完全退出 Nonoka 后再切换", pid)
				}
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	dbPath := filepath.Join(nonokaDir, "knowledge.sqlite")
	if _, err := os.Stat(dbPath); err == nil {
		if err := checkFileUnlocked(dbPath); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// Go copies the main DB as a file. Never discard uncheckpointed writes.
	for _, suffix := range []string{"-wal", "-journal"} {
		info, err := os.Stat(dbPath + suffix)
		if err == nil && info.Size() != 0 {
			return errors.New("Nonoka 仍有未写回数据库的日志，请重新打开并正常退出 Nonoka 后重试")
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func inventoryKnowledge(folder string) (string, error) {
	return checkInventory(folder, nil)
}

// checkInventory also recognizes the previous unversioned Python slot digest.
// Its default json.dumps encoding uses ASCII and spaces after separators.
func checkInventory(folder string, slot *NonokaSlotRecord) (string, error) {
	if slot != nil && slot.InventoryVersion != 0 && slot.InventoryVersion != nonokaInventoryVersion {
		return "", errors.New("无法识别知识库清单版本，请升级客户端")
	}
	if err := isRegularEntry(folder); err != nil {
		return "", err
	}
	files := map[string]string{}
	dbPath := filepath.Join(folder, "knowledge.sqlite")
	if info, err := os.Lstat(dbPath); err == nil && !info.IsDir() {
		if err := isRegularEntry(dbPath); err != nil {
			return "", err
		}
		raw, err := os.ReadFile(dbPath)
		if err != nil {
			return "", err
		}
		files["knowledge.sqlite"] = sha256Hex(raw)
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
			raw, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(folder, p)
			if err != nil {
				return err
			}
			files[filepath.ToSlash(rel)] = sha256Hex(raw)
			return nil
		})
		if err != nil {
			return "", err
		}
	}
	encoded, err := json.Marshal(files) // encoding/json sorts map keys deterministically
	if err != nil {
		return "", err
	}
	digest := sha256Hex(encoded)
	if slot != nil && slot.InventoryVersion == 0 && slot.Inventory != digest &&
		legacyPythonInventory(files) == slot.Inventory {
		slot.Inventory = digest
	}
	return digest, nil
}

func legacyPythonInventory(files map[string]string) string {
	keys := make([]string, 0, len(files))
	for k := range files {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out, key bytes.Buffer
	encoder := json.NewEncoder(&key)
	encoder.SetEscapeHTML(false)
	out.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			out.WriteString(", ")
		}
		key.Reset()
		_ = encoder.Encode(k)
		for _, c := range utf16.Encode([]rune(strings.TrimSuffix(key.String(), "\n"))) {
			if c >= 0x7f {
				fmt.Fprintf(&out, "\\u%04x", c)
			} else {
				out.WriteByte(byte(c))
			}
		}
		out.WriteString(": \"")
		out.WriteString(files[k])
		out.WriteByte('"')
	}
	out.WriteByte('}')
	return sha256Hex(out.Bytes())
}

// Windows may briefly hold a handle on a just-written directory. Retry the
// rename, never the whole import or a failed Nonoka process/lock check.
func renameNonokaFile(src, dst string) error {
	err := os.Rename(src, dst)
	for wait := 15 * time.Millisecond; runtime.GOOS == "windows" && errors.Is(err, fs.ErrPermission) && wait <= 480*time.Millisecond; wait *= 2 {
		time.Sleep(wait)
		err = os.Rename(src, dst)
	}
	return err
}

func copyFileAtomic(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".copy-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := io.Copy(tmp, in); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := renameNonokaFile(tmpPath, dst); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func copyDirTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := isRegularEntry(p); err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		return copyFileAtomic(p, target)
	})
}

// copyKnowledgePayload copies only knowledge.sqlite and rendered/ into dstDir;
// glossary/ and other sibling directories are never touched.
func copyKnowledgePayload(srcDir, dstDir string) error {
	return replaceKnowledgePayload(srcDir, dstDir, nil)
}

// Stage both parts before changing the target. Keep the previous files until
// the caller has also persisted the slot selection, and undo moves on error.
func replaceKnowledgePayload(srcDir, dstDir string, commit func() error) (result error) {
	for _, path := range []string{srcDir, dstDir, filepath.Join(srcDir, "knowledge.sqlite"), filepath.Join(srcDir, "rendered")} {
		if err := isRegularEntry(path); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(dstDir, ".nonoka-swap-")
	if err != nil {
		return err
	}
	type move struct{ from, to string }
	var moves []move
	rename := func(from, to string) error {
		if err := renameNonokaFile(from, to); err != nil {
			return err
		}
		moves = append(moves, move{from, to})
		return nil
	}
	defer func() {
		if result != nil {
			var undo error
			for i := len(moves) - 1; i >= 0; i-- {
				undo = errors.Join(undo, renameNonokaFile(moves[i].to, moves[i].from))
			}
			if undo != nil {
				result = fmt.Errorf("%w，恢复失败，已保留备份 %s：%v", result, stage, undo)
				return
			}
		}
		_ = os.RemoveAll(stage)
	}()
	if err := copyFileAtomic(filepath.Join(srcDir, "knowledge.sqlite"), filepath.Join(stage, "knowledge.sqlite")); err != nil {
		return err
	}
	incoming := []string{"knowledge.sqlite"}
	srcRendered := filepath.Join(srcDir, "rendered")
	if info, err := os.Stat(srcRendered); err == nil {
		if !info.IsDir() {
			return errors.New("rendered 不是目录")
		}
		if err := copyDirTree(srcRendered, filepath.Join(stage, "rendered")); err != nil {
			return err
		}
		incoming = append(incoming, "rendered")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := checkNonokaIdle(dstDir); err != nil {
		return err
	}
	for _, name := range []string{"rendered", "knowledge.sqlite-wal", "knowledge.sqlite-shm", "knowledge.sqlite-journal", "knowledge.sqlite"} {
		dst := filepath.Join(dstDir, name)
		if err := isRegularEntry(dst); err != nil {
			return err
		}
		if err := rename(dst, filepath.Join(stage, "old-"+name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	for _, name := range incoming {
		if err := rename(filepath.Join(stage, name), filepath.Join(dstDir, name)); err != nil {
			return err
		}
	}
	if commit != nil {
		return commit()
	}
	return nil
}

func readNonokaState(slotsDir string) (NonokaSlotsState, error) {
	p := filepath.Join(slotsDir, nonokaStateFile)
	raw, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return NonokaSlotsState{
				Format: nonokaStateFormat,
				Slots:  map[string]NonokaSlotRecord{},
			}, nil
		}
		return NonokaSlotsState{}, err
	}
	return decodeNonokaState(raw)
}

func decodeNonokaState(raw []byte) (NonokaSlotsState, error) {
	var st NonokaSlotsState
	if err := json.Unmarshal(raw, &st); err != nil {
		return NonokaSlotsState{}, fmt.Errorf("已保存的知识库列表损坏：%w", err)
	}
	if st.Format != nonokaStateFormat {
		return NonokaSlotsState{}, errors.New("无法识别已保存的知识库列表")
	}
	if st.Slots == nil {
		st.Slots = map[string]NonokaSlotRecord{}
	}
	return st, nil
}

func writeNonokaState(slotsDir string, st NonokaSlotsState) error {
	if err := os.MkdirAll(slotsDir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(slotsDir, ".slots-state-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := renameNonokaFile(tmpPath, filepath.Join(slotsDir, nonokaStateFile)); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func safeZipRelative(name string) (string, error) {
	norm := strings.ReplaceAll(name, "\\", "/")
	if norm == "" || strings.HasPrefix(norm, "/") || strings.Contains(norm, ":") {
		return "", fmt.Errorf("压缩包包含非法路径：%s", name)
	}
	clean := path.Clean(norm)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("压缩包包含非法路径：%s", name)
	}
	return clean, nil
}

func readZipFileBytes(f *zip.File, limit int64) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("压缩包内文件超过大小上限：%s", f.Name)
	}
	return data, nil
}

func verifyNonokaBundle(raw []byte, expectedSHA256 string) (NonokaBundleManifest, map[string][]byte, error) {
	if len(raw) > nonokaMaxBundleBytes {
		return NonokaBundleManifest{}, nil, errors.New("知识库包超过 128 MB 上限")
	}
	actualSHA := sha256Hex(raw)
	if expectedSHA256 != "" && !strings.EqualFold(actualSHA, strings.TrimSpace(expectedSHA256)) {
		return NonokaBundleManifest{}, nil, errors.New("文件 SHA-256 与发布页记录不匹配，已拒绝替换")
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return NonokaBundleManifest{}, nil, fmt.Errorf("知识库包不是有效 ZIP：%w", err)
	}
	byName := map[string]*zip.File{}
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		rel, err := safeZipRelative(f.Name)
		if err != nil {
			return NonokaBundleManifest{}, nil, err
		}
		byName[rel] = f
	}
	manifestFile, ok := byName["finesub-review-team-manifest.json"]
	if !ok {
		return NonokaBundleManifest{}, nil, errors.New("不是有效的 Nonoka 预编译团队包（缺少 manifest）")
	}
	if _, ok := byName["knowledge.sqlite"]; !ok {
		return NonokaBundleManifest{}, nil, errors.New("不是有效的 Nonoka 预编译团队包（缺少 knowledge.sqlite）")
	}
	manifestBytes, err := readZipFileBytes(manifestFile, 4*1024*1024)
	if err != nil {
		return NonokaBundleManifest{}, nil, err
	}
	var manifest NonokaBundleManifest
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		return NonokaBundleManifest{}, nil, fmt.Errorf("manifest JSON 解析失败：%w", err)
	}
	if manifest.Format != nonokaBundleFormat {
		return NonokaBundleManifest{}, nil, errors.New("未知的 Nonoka 团队包格式")
	}
	if manifest.Release["unresolved_merge"] == true {
		return NonokaBundleManifest{}, nil, errors.New("合并草稿仍有待确认的冲突，请核对后重新合并")
	}
	if len(manifest.Files) == 0 {
		return NonokaBundleManifest{}, nil, errors.New("Nonoka 团队包缺少文件校验清单")
	}
	extracted := map[string][]byte{
		"finesub-review-team-manifest.json": manifestBytes,
	}
	var totalBytes int64
	for rel, expected := range manifest.Files {
		cleanRel, err := safeZipRelative(rel)
		if err != nil || cleanRel != rel {
			return NonokaBundleManifest{}, nil, fmt.Errorf("压缩包包含非法路径：%s", rel)
		}
		if cleanRel != "knowledge.sqlite" && !strings.HasPrefix(cleanRel, "rendered/") {
			return NonokaBundleManifest{}, nil, fmt.Errorf("压缩包包含未授权路径：%s", rel)
		}
		zf, ok := byName[cleanRel]
		if !ok {
			return NonokaBundleManifest{}, nil, fmt.Errorf("压缩包缺少声明文件：%s", cleanRel)
		}
		content, err := readZipFileBytes(zf, nonokaMaxBundleBytes)
		if err != nil {
			return NonokaBundleManifest{}, nil, err
		}
		totalBytes += int64(len(content))
		if totalBytes > nonokaMaxBundleBytes {
			return NonokaBundleManifest{}, nil, errors.New("解压后内容超过 128 MB 上限")
		}
		if !strings.EqualFold(sha256Hex(content), expected) {
			return NonokaBundleManifest{}, nil, fmt.Errorf("压缩包内部文件校验失败：%s", cleanRel)
		}
		extracted[cleanRel] = content
	}
	dbBytes, ok := extracted["knowledge.sqlite"]
	if !ok || len(dbBytes) < len(sqliteHeaderMagic) || string(dbBytes[:len(sqliteHeaderMagic)]) != sqliteHeaderMagic {
		return NonokaBundleManifest{}, nil, errors.New("knowledge.sqlite 文件头无效")
	}
	manifest.BundleSHA256 = actualSHA
	return manifest, extracted, nil
}

func unpackVerifiedBundleFiles(files map[string][]byte, targetDir string) error {
	if err := os.RemoveAll(targetDir); err != nil {
		return err
	}
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return err
	}
	absRoot, err := filepath.Abs(targetDir)
	if err != nil {
		return err
	}
	for rel, data := range files {
		dest := filepath.Join(absRoot, filepath.FromSlash(rel))
		absDest, err := filepath.Abs(dest)
		if err != nil {
			return err
		}
		if !strings.HasPrefix(absDest, absRoot+string(filepath.Separator)) {
			return fmt.Errorf("非法路径逃逸：%s", rel)
		}
		if err := os.MkdirAll(filepath.Dir(absDest), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(absDest, data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// Count only entries tracked by the engine. Generated indexes and untracked
// Markdown are not subjects. Older libraries may have no usable manifest.
func renderedSubjectCount(dir string) (int, bool) {
	file := filepath.Join(dir, "rendered", ".manifest.json")
	if checkSourcePath(file) != nil {
		return 0, false
	}
	f, err := os.Open(file)
	if err != nil {
		return 0, false
	}
	defer f.Close()
	var manifest struct {
		Files map[string]struct{ Subject string }
	}
	const maxBytes = 4 << 20
	raw, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil || len(raw) > maxBytes || json.Unmarshal(raw, &manifest) != nil || manifest.Files == nil {
		return 0, false
	}
	ids := make(map[string]bool)
	for rel, item := range manifest.Files {
		category, name, _ := strings.Cut(rel, "/")
		if (category != "common" && category != "streamer" && category != "style") ||
			!strings.HasSuffix(name, ".md") || strings.ContainsAny(name, "/\\") ||
			(category != "style" && strings.EqualFold(name, "index.md")) {
			continue
		}
		if item.Subject == "" {
			return 0, false
		}
		ids[item.Subject] = true
	}
	return len(ids), true
}

func saveBackActiveSlot(nonokaDir, slotsDir string, st *NonokaSlotsState) (saved bool, backedUpPersonal bool, err error) {
	hasLiveDB := false
	if info, statErr := os.Stat(filepath.Join(nonokaDir, "knowledge.sqlite")); statErr == nil && !info.IsDir() {
		hasLiveDB = true
	}
	if !hasLiveDB {
		return false, false, nil
	}
	nowUTC := time.Now().UTC().Format(time.RFC3339)
	if st.Active == "" {
		if _, exists := st.Slots["personal"]; !exists {
			personalDir := filepath.Join(slotsDir, "personal", "live")
			if err := copyKnowledgePayload(nonokaDir, personalDir); err != nil {
				return false, false, err
			}
			inv, err := inventoryKnowledge(personalDir)
			if err != nil {
				return false, false, err
			}
			subjects, _ := renderedSubjectCount(personalDir)
			st.Slots["personal"] = NonokaSlotRecord{
				Kind:             "personal",
				Label:            "个人知识库",
				Path:             personalDir,
				Subjects:         subjects,
				Inventory:        inv,
				InventoryVersion: nonokaInventoryVersion,
				UpdatedAt:        nowUTC,
			}
			st.Active = "personal"
			return true, true, nil
		}
		return false, false, nil
	}
	slot, ok := st.Slots[st.Active]
	if !ok {
		return false, false, nil
	}
	liveInv, err := checkInventory(nonokaDir, &slot)
	if err != nil {
		return false, false, err
	}
	if liveInv != slot.Inventory {
		liveDir := filepath.Join(slotsDir, st.Active, "live")
		if err := copyKnowledgePayload(nonokaDir, liveDir); err != nil {
			return false, false, err
		}
		inv, err := inventoryKnowledge(liveDir)
		if err != nil {
			return false, false, err
		}
		slot.Path = liveDir
		slot.Inventory = inv
		if count, ok := renderedSubjectCount(liveDir); ok {
			slot.Subjects = count
		}
		slot.InventoryVersion = nonokaInventoryVersion
		slot.DirtySavedAt = nowUTC
		st.Slots[st.Active] = slot
		return true, false, nil
	}
	slot.InventoryVersion = nonokaInventoryVersion
	st.Slots[st.Active] = slot
	return false, false, nil
}

func countGlossaryFiles(nonokaDir string) int {
	glossary := filepath.Join(nonokaDir, "glossary")
	info, err := os.Stat(glossary)
	if err != nil || !info.IsDir() {
		return 0
	}
	count := 0
	_ = filepath.WalkDir(glossary, func(_ string, d fs.DirEntry, walkErr error) error {
		if walkErr == nil && !d.IsDir() {
			count++
		}
		return nil
	})
	return count
}

func buildNonokaStatus(nonokaDir, slotsDir string) (NonokaStatusView, error) {
	st, err := readNonokaState(slotsDir)
	if err != nil {
		return NonokaStatusView{}, err
	}
	dirExists := false
	if info, err := os.Stat(nonokaDir); err == nil && info.IsDir() {
		dirExists = true
	}
	hasLiveDB := hasNonokaDatabase(nonokaDir)
	if !hasLiveDB {
		// Hide stale selection labels in the view without changing saved slots.
		st.Active, st.Previous = "", ""
	}
	hasUnsaved := false
	if st.Active != "" {
		if slot, ok := st.Slots[st.Active]; ok {
			liveInv, err := checkInventory(nonokaDir, &slot)
			if err != nil {
				return NonokaStatusView{}, err
			}
			hasUnsaved = liveInv != slot.Inventory
		}
	}
	names := make([]string, 0, len(st.Slots))
	for name := range st.Slots {
		names = append(names, name)
	}
	sort.Slice(names, func(i, j int) bool {
		if names[i] == st.Active {
			return true
		}
		if names[j] == st.Active {
			return false
		}
		if names[i] == "personal" {
			return true
		}
		if names[j] == "personal" {
			return false
		}
		return names[i] < names[j]
	})
	items := make([]NonokaSlotItem, 0, len(names))
	activeLabel := ""
	for _, name := range names {
		rec := st.Slots[name]
		relName, _ := rec.Release["name"].(string)
		label := rec.displayLabel(name)
		if name == st.Active {
			activeLabel = label
			if hasUnsaved {
				if count, ok := renderedSubjectCount(nonokaDir); ok {
					rec.Subjects = count
				}
			}
		}
		items = append(items, NonokaSlotItem{
			Name:         name,
			Kind:         rec.Kind,
			Label:        label,
			ReleaseName:  relName,
			Profile:      rec.Profile,
			Subjects:     rec.Subjects,
			BundleSHA256: rec.BundleSHA256,
			UpdatedAt:    rec.UpdatedAt,
			Active:       name == st.Active,
		})
	}
	return NonokaStatusView{
		NonokaDir:       nonokaDir,
		SlotsDir:        slotsDir,
		DirExists:       dirExists,
		HasLiveDB:       hasLiveDB,
		Active:          st.Active,
		ActiveLabel:     activeLabel,
		Previous:        st.Previous,
		HasUnsavedEdits: hasUnsaved,
		GlossaryFiles:   countGlossaryFiles(nonokaDir),
		Slots:           items,
	}, nil
}

func applyNonokaBundleBytes(nonokaDir, slotsDir string, raw []byte, expectedSHA256, slotName string) (NonokaApplyResult, error) {
	return applyNonokaBundle(nonokaDir, slotsDir, raw, expectedSHA256, slotName, "")
}

func applyNonokaBundle(nonokaDir, slotsDir string, raw []byte, expectedSHA256, slotName, expectedInventory string) (NonokaApplyResult, error) {
	manifest, files, err := verifyNonokaBundle(raw, expectedSHA256)
	if err != nil {
		return NonokaApplyResult{}, err
	}
	teamSlug, _ := manifest.Team["slug"].(string)
	if teamSlug == "" {
		teamSlug = "default"
	}
	chosenSlot := strings.TrimSpace(slotName)
	if chosenSlot == "" {
		chosenSlot = "team-" + teamSlug
	}
	if !nonokaSlotNameRe.MatchString(chosenSlot) || chosenSlot == "personal" {
		return NonokaApplyResult{}, errors.New("知识库名称无效")
	}

	unlockNonoka, err := acquireLockFile(nonokaDir + ".lock")
	if err != nil {
		return NonokaApplyResult{}, err
	}
	defer unlockNonoka()
	unlockSlots, err := acquireLockFile(filepath.Join(slotsDir, ".slots.lock"))
	if err != nil {
		return NonokaApplyResult{}, err
	}
	defer unlockSlots()

	if err := checkNonokaIdle(nonokaDir); err != nil {
		return NonokaApplyResult{}, err
	}
	if expectedInventory != "" {
		current, err := inventoryKnowledge(nonokaDir)
		if err != nil || current != expectedInventory {
			return NonokaApplyResult{}, errors.New("当前知识库已变化，请重新预览")
		}
		// A standalone Markdown export has no database for the slot backup.
		if _, err := os.Stat(filepath.Join(nonokaDir, "knowledge.sqlite")); errors.Is(err, os.ErrNotExist) {
			entries, err := os.ReadDir(filepath.Join(nonokaDir, "rendered"))
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return NonokaApplyResult{}, err
			}
			if len(entries) != 0 {
				return NonokaApplyResult{}, errors.New("目标仅有 rendered 文件夹，无法自动备份，请更换存放位置")
			}
		}
	}
	st, err := readNonokaState(slotsDir)
	if err != nil {
		return NonokaApplyResult{}, err
	}
	savedPrev, backedUpPersonal, err := saveBackActiveSlot(nonokaDir, slotsDir, &st)
	if err != nil {
		return NonokaApplyResult{}, err
	}
	// Saving an edited team slot and then installing into the same live/
	// would immediately erase those edits. Keep that slot available to undo.
	if st.Slots[chosenSlot].DirtySavedAt != "" {
		chosenSlot = fmt.Sprintf("%.43s-%d", chosenSlot, time.Now().UnixNano())
	}
	baseDir := filepath.Join(slotsDir, chosenSlot, "base")
	liveDir := filepath.Join(slotsDir, chosenSlot, "live")
	if err := unpackVerifiedBundleFiles(files, baseDir); err != nil {
		return NonokaApplyResult{}, err
	}
	if err := copyKnowledgePayload(baseDir, liveDir); err != nil {
		return NonokaApplyResult{}, err
	}
	label, _ := manifest.Team["name"].(string)
	if label == "" {
		label = chosenSlot
	}
	kind := "team"
	if strings.HasPrefix(chosenSlot, "merged-") {
		kind = "merged"
	} else if strings.HasPrefix(chosenSlot, "local-") {
		kind = "local"
	}
	st.Slots[chosenSlot] = NonokaSlotRecord{
		Kind:         kind,
		Label:        label,
		LocalLabel:   st.Slots[chosenSlot].LocalLabel,
		Path:         liveDir,
		BasePath:     baseDir,
		BundleSHA256: manifest.BundleSHA256,
		Release:      manifest.Release,
		Team:         manifest.Team,
		Profile:      manifest.Profile,
		Subjects:     manifest.Subjects,
		UpdatedAt:    time.Now().UTC().Format(time.RFC3339),
	}
	if err := activateNonokaSlot(nonokaDir, slotsDir, &st, chosenSlot); err != nil {
		return NonokaApplyResult{}, err
	}
	status, err := buildNonokaStatus(nonokaDir, slotsDir)
	if err != nil {
		return NonokaApplyResult{}, err
	}
	return NonokaApplyResult{
		Active:             chosenSlot,
		Previous:           st.Previous,
		SavedPreviousEdits: savedPrev,
		BackedUpPersonal:   backedUpPersonal,
		BundleSHA256:       manifest.BundleSHA256,
		Subjects:           manifest.Subjects,
		Status:             status,
	}, nil
}

func activateNonokaSlot(nonokaDir, slotsDir string, st *NonokaSlotsState, name string) error {
	slot := st.Slots[name]
	return replaceKnowledgePayload(slot.Path, nonokaDir, func() error {
		inv, err := inventoryKnowledge(nonokaDir)
		if err != nil {
			return err
		}
		slot.Inventory = inv
		slot.InventoryVersion = nonokaInventoryVersion
		st.Slots[name] = slot
		if st.Active != "" && st.Active != name {
			st.Previous = st.Active
		}
		st.Active = name
		return writeNonokaState(slotsDir, *st)
	})
}

func switchNonokaSlotInternal(nonokaDir, slotsDir, targetSlot string) (NonokaApplyResult, error) {
	targetSlot = strings.TrimSpace(targetSlot)
	if targetSlot == "" {
		return NonokaApplyResult{}, errors.New("请选择要切换的知识库")
	}
	unlockNonoka, err := acquireLockFile(nonokaDir + ".lock")
	if err != nil {
		return NonokaApplyResult{}, err
	}
	defer unlockNonoka()
	unlockSlots, err := acquireLockFile(filepath.Join(slotsDir, ".slots.lock"))
	if err != nil {
		return NonokaApplyResult{}, err
	}
	defer unlockSlots()

	if err := checkNonokaIdle(nonokaDir); err != nil {
		return NonokaApplyResult{}, err
	}
	st, err := readNonokaState(slotsDir)
	if err != nil {
		return NonokaApplyResult{}, err
	}
	target, ok := st.Slots[targetSlot]
	if !ok {
		return NonokaApplyResult{}, errors.New("未找到选择的知识库，请刷新后重试")
	}
	if _, err := os.Stat(filepath.Join(target.Path, "knowledge.sqlite")); err != nil {
		return NonokaApplyResult{}, fmt.Errorf("未找到知识库文件：%s", target.Path)
	}
	savedPrev, backedUpPersonal, err := saveBackActiveSlot(nonokaDir, slotsDir, &st)
	if err != nil {
		return NonokaApplyResult{}, err
	}
	if err := activateNonokaSlot(nonokaDir, slotsDir, &st, targetSlot); err != nil {
		return NonokaApplyResult{}, err
	}
	status, err := buildNonokaStatus(nonokaDir, slotsDir)
	if err != nil {
		return NonokaApplyResult{}, err
	}
	return NonokaApplyResult{
		Active:             targetSlot,
		Previous:           st.Previous,
		SavedPreviousEdits: savedPrev,
		BackedUpPersonal:   backedUpPersonal,
		Status:             status,
	}, nil
}

func (s *shellService) NonokaStatus() (NonokaStatusView, error) {
	nonokaMu.Lock()
	defer nonokaMu.Unlock()
	return buildNonokaStatus(effectiveNonokaDir(), defaultNonokaSlotsDir())
}

func (s *shellService) PickNonokaDir() (*NonokaStatusView, error) {
	current, err := s.NonokaStatus()
	if err != nil {
		return nil, err
	}
	if current.HasLiveDB {
		return &current, nil
	}
	start := ""
	if current.DirExists {
		start = current.NonokaDir
	}
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Title:       "选择包含 knowledge.sqlite 的知识库文件夹",
		DefaultPath: start,
		Directory:   true,
	})
	if err != nil || len(paths) == 0 || strings.TrimSpace(paths[0]) == "" {
		return nil, err
	}
	return selectNonokaDir(filepath.Clean(paths[0]))
}

func selectNonokaDir(dir string) (*NonokaStatusView, error) {
	nonokaMu.Lock()
	defer nonokaMu.Unlock()
	localConfigMu.Lock()
	defer localConfigMu.Unlock()
	cfg, err := loadLocalConfigLocked()
	if err != nil {
		return nil, err
	}
	// The standard library may have appeared while the chooser was open.
	current := resolveNonokaDir(cfg.NonokaDir)
	if hasNonokaDatabase(current) {
		dir = current
	}
	status, err := buildNonokaStatus(dir, defaultNonokaSlotsDir())
	if err != nil {
		return nil, err
	}
	if !status.HasLiveDB {
		return nil, errors.New("未找到有效的 knowledge.sqlite，请选择包含该文件的知识库文件夹")
	}
	if dir == current {
		return &status, nil
	}
	cfg.NonokaDir = dir
	if err := saveLocalConfigLocked(cfg); err != nil {
		return nil, fmt.Errorf("保存 Nonoka 路径失败：%w", err)
	}
	return &status, nil
}

// ApplyNonokaRelease downloads the verified Nonoka bundle from the active review
// server using the shared authenticated HTTP client and replaces the local
// Nonoka knowledge store safely (auto-backing up personal data and keeping glossary/).
func (s *shellService) ApplyNonokaRelease(server, releaseID, expectedSHA256, slotName string) (NonokaApplyResult, error) {
	nonokaMu.Lock()
	defer nonokaMu.Unlock()

	raw, err := s.downloadReleaseFile(server, releaseID, "nonoka-bundle", expectedSHA256)
	if err != nil {
		return NonokaApplyResult{}, err
	}
	return applyNonokaBundleBytes(effectiveNonokaDir(), defaultNonokaSlotsDir(), raw, expectedSHA256, slotName)
}

func (s *shellService) downloadReleaseFile(server, releaseID, file, expectedSHA256 string) ([]byte, error) {
	if s.client == nil {
		return nil, errors.New("内部网络客户端未初始化")
	}
	origin, err := validateReviewServerOrigin(server)
	if err != nil {
		return nil, err
	}
	relID := strings.TrimSpace(releaseID)
	if relID == "" || relID == "." || relID == ".." || strings.ContainsAny(relID, "/\\?#% ") {
		return nil, errors.New("无效的发布版本标识")
	}
	if digest, err := hex.DecodeString(expectedSHA256); err != nil || len(digest) != sha256.Size {
		return nil, errors.New("缺少有效的发布包校验值，已停止替换")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+"/api/releases/"+relID+"/"+file, nil)
	if err != nil {
		return nil, err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("下载知识库包失败：%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("无法获取知识库包（HTTP %d）：%s", resp.StatusCode, strings.TrimSpace(string(detail)))
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, nonokaMaxBundleBytes+1))
	if err != nil {
		return nil, fmt.Errorf("读取知识库包失败：%w", err)
	}
	if len(raw) > nonokaMaxBundleBytes {
		return nil, errors.New("知识库包超过 128 MB 上限")
	}
	if !strings.EqualFold(sha256Hex(raw), expectedSHA256) {
		return nil, errors.New("文件 SHA-256 与发布页记录不匹配，已拒绝替换")
	}
	return raw, nil
}

func (s *shellService) SwitchNonokaSlot(slotName string) (NonokaApplyResult, error) {
	nonokaMu.Lock()
	defer nonokaMu.Unlock()
	return switchNonokaSlotInternal(effectiveNonokaDir(), defaultNonokaSlotsDir(), slotName)
}

func (s *shellService) RollbackNonokaSlot() (NonokaApplyResult, error) {
	nonokaMu.Lock()
	defer nonokaMu.Unlock()
	st, err := readNonokaState(defaultNonokaSlotsDir())
	if err != nil {
		return NonokaApplyResult{}, err
	}
	if st.Previous == "" {
		return NonokaApplyResult{}, errors.New("没有可切回的知识库")
	}
	return switchNonokaSlotInternal(effectiveNonokaDir(), defaultNonokaSlotsDir(), st.Previous)
}
