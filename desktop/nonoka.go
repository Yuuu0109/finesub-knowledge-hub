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
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
)

const (
	nonokaStateFormat     = "finesub-review-nonoka-slots-1"
	nonokaBundleFormat    = "finesub-review-nonoka-bundle-1"
	nonokaStateFile       = "slots-state.json"
	nonokaMaxBundleBytes  = 128 * 1024 * 1024
	sqliteHeaderMagic     = "SQLite format 3\x00"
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
	Kind         string         `json:"kind"`
	Label        string         `json:"label"`
	Path         string         `json:"path"`
	BasePath     string         `json:"base_path,omitempty"`
	BundleSHA256 string         `json:"bundle_sha256,omitempty"`
	Release      map[string]any `json:"release,omitempty"`
	Team         map[string]any `json:"team,omitempty"`
	Profile      string         `json:"profile,omitempty"`
	Subjects     int            `json:"subjects,omitempty"`
	Inventory    string         `json:"inventory"`
	UpdatedAt    string         `json:"updated_at"`
	DirtySavedAt string         `json:"dirty_saved_at,omitempty"`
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
	Active              string           `json:"active"`
	Previous            string           `json:"previous"`
	SavedPreviousEdits  bool             `json:"savedPreviousEdits"`
	BackedUpPersonal    bool             `json:"backedUpPersonal"`
	BundleSHA256        string           `json:"bundleSha256,omitempty"`
	Subjects            int              `json:"subjects,omitempty"`
	Status              NonokaStatusView `json:"status"`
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
		return filepath.Join(appdata, "FineSub Review", "nonoka-slots")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "share", "finesub-review", "nonoka-slots")
}

func effectiveNonokaDir() string {
	localConfigMu.Lock()
	cfg, err := loadLocalConfigLocked()
	localConfigMu.Unlock()
	if err == nil && cfg.NonokaDir != "" {
		return cfg.NonokaDir
	}
	return defaultNonokaKnowledgeDir()
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func checkNonokaIdle(nonokaDir string) error {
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
	}
	dbPath := filepath.Join(nonokaDir, "knowledge.sqlite")
	if _, err := os.Stat(dbPath); err == nil {
		if err := checkFileUnlocked(dbPath); err != nil {
			return err
		}
	}
	return nil
}

func inventoryKnowledge(folder string) (string, error) {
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
	return sha256Hex(encoded), nil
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
	if err := os.Rename(tmpPath, dst); err != nil {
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
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return err
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		_ = os.Remove(filepath.Join(dstDir, "knowledge.sqlite"+suffix))
	}
	srcDB := filepath.Join(srcDir, "knowledge.sqlite")
	dstDB := filepath.Join(dstDir, "knowledge.sqlite")
	if info, err := os.Stat(srcDB); err == nil && !info.IsDir() {
		if err := copyFileAtomic(srcDB, dstDB); err != nil {
			return err
		}
	} else {
		_ = os.Remove(dstDB)
	}

	srcRendered := filepath.Join(srcDir, "rendered")
	dstRendered := filepath.Join(dstDir, "rendered")
	tmpRendered := filepath.Join(dstDir, fmt.Sprintf(".rendered.%d.tmp", os.Getpid()))
	_ = os.RemoveAll(tmpRendered)
	defer os.RemoveAll(tmpRendered)

	hasRendered := false
	if info, err := os.Stat(srcRendered); err == nil && info.IsDir() {
		if err := copyDirTree(srcRendered, tmpRendered); err != nil {
			return err
		}
		hasRendered = true
	}
	if err := os.RemoveAll(dstRendered); err != nil {
		return err
	}
	if hasRendered {
		if err := os.Rename(tmpRendered, dstRendered); err != nil {
			return err
		}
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
	var st NonokaSlotsState
	if err := json.Unmarshal(raw, &st); err != nil {
		return NonokaSlotsState{}, fmt.Errorf("Nonoka 槽位状态文件损坏：%w", err)
	}
	if st.Format != nonokaStateFormat {
		return NonokaSlotsState{}, errors.New("未知的 Nonoka 槽位状态格式")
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
	if err := os.Rename(tmpPath, filepath.Join(slotsDir, nonokaStateFile)); err != nil {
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
			st.Slots["personal"] = NonokaSlotRecord{
				Kind:      "personal",
				Label:     "个人知识库",
				Path:      personalDir,
				Inventory: inv,
				UpdatedAt: nowUTC,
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
	liveInv, err := inventoryKnowledge(nonokaDir)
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
		slot.DirtySavedAt = nowUTC
		st.Slots[st.Active] = slot
		return true, false, nil
	}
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
	hasLiveDB := false
	if info, err := os.Stat(filepath.Join(nonokaDir, "knowledge.sqlite")); err == nil && !info.IsDir() {
		hasLiveDB = true
	}
	hasUnsaved := false
	if hasLiveDB && st.Active != "" {
		if slot, ok := st.Slots[st.Active]; ok {
			if liveInv, err := inventoryKnowledge(nonokaDir); err == nil && liveInv != slot.Inventory {
				hasUnsaved = true
			}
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
		label := rec.Label
		if label == "" {
			label = name
		}
		if name == st.Active {
			activeLabel = label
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
	if !nonokaSlotNameRe.MatchString(chosenSlot) {
		return NonokaApplyResult{}, fmt.Errorf("无效槽位名：%s", chosenSlot)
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
	savedPrev, backedUpPersonal, err := saveBackActiveSlot(nonokaDir, slotsDir, &st)
	if err != nil {
		return NonokaApplyResult{}, err
	}
	prevActive := st.Active

	baseDir := filepath.Join(slotsDir, chosenSlot, "base")
	liveDir := filepath.Join(slotsDir, chosenSlot, "live")
	if err := unpackVerifiedBundleFiles(files, baseDir); err != nil {
		return NonokaApplyResult{}, err
	}
	if err := copyKnowledgePayload(baseDir, liveDir); err != nil {
		return NonokaApplyResult{}, err
	}
	if err := copyKnowledgePayload(liveDir, nonokaDir); err != nil {
		return NonokaApplyResult{}, err
	}
	inv, err := inventoryKnowledge(nonokaDir)
	if err != nil {
		return NonokaApplyResult{}, err
	}
	label, _ := manifest.Team["name"].(string)
	if label == "" {
		label = chosenSlot
	}
	kind := "team"
	if strings.HasPrefix(chosenSlot, "merged-") {
		kind = "merged"
	}
	st.Slots[chosenSlot] = NonokaSlotRecord{
		Kind:         kind,
		Label:        label,
		Path:         liveDir,
		BasePath:     baseDir,
		BundleSHA256: manifest.BundleSHA256,
		Release:      manifest.Release,
		Team:         manifest.Team,
		Profile:      manifest.Profile,
		Subjects:     manifest.Subjects,
		Inventory:    inv,
		UpdatedAt:    time.Now().UTC().Format(time.RFC3339),
	}
	if prevActive != "" && prevActive != chosenSlot {
		st.Previous = prevActive
	}
	st.Active = chosenSlot
	if err := writeNonokaState(slotsDir, st); err != nil {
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

func switchNonokaSlotInternal(nonokaDir, slotsDir, targetSlot string) (NonokaApplyResult, error) {
	targetSlot = strings.TrimSpace(targetSlot)
	if targetSlot == "" {
		return NonokaApplyResult{}, errors.New("请指定要切换的槽位")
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
		return NonokaApplyResult{}, fmt.Errorf("槽位不存在：%s", targetSlot)
	}
	if _, err := os.Stat(filepath.Join(target.Path, "knowledge.sqlite")); err != nil {
		return NonokaApplyResult{}, fmt.Errorf("槽位数据缺失：%s", target.Path)
	}
	savedPrev, backedUpPersonal, err := saveBackActiveSlot(nonokaDir, slotsDir, &st)
	if err != nil {
		return NonokaApplyResult{}, err
	}
	prev := st.Active
	if err := copyKnowledgePayload(target.Path, nonokaDir); err != nil {
		return NonokaApplyResult{}, err
	}
	inv, err := inventoryKnowledge(nonokaDir)
	if err != nil {
		return NonokaApplyResult{}, err
	}
	target.Inventory = inv
	st.Slots[targetSlot] = target
	if prev != "" && prev != targetSlot {
		st.Previous = prev
	}
	st.Active = targetSlot
	if err := writeNonokaState(slotsDir, st); err != nil {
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

func (s *shellService) PickNonokaDir() (LocalConfigView, error) {
	current := effectiveNonokaDir()
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Title:       "选择 Nonoka 知识库目录（包含 knowledge.sqlite 的 knowledge 文件夹）",
		DefaultPath: current,
		Directory:   true,
	})
	if err != nil {
		return LocalConfigView{}, err
	}
	if len(paths) == 0 || strings.TrimSpace(paths[0]) == "" {
		return s.GetLocalConfig()
	}
	localConfigMu.Lock()
	defer localConfigMu.Unlock()
	cfg, err := loadLocalConfigLocked()
	if err != nil {
		cfg = defaultLocalConfig()
	}
	cfg.NonokaDir = strings.TrimSpace(paths[0])
	if err := saveLocalConfigLocked(cfg); err != nil {
		return LocalConfigView{}, fmt.Errorf("保存 Nonoka 路径失败：%w", err)
	}
	return toLocalConfigView(cfg), nil
}

// ApplyNonokaRelease downloads the verified Nonoka bundle from the active review
// server using the shared authenticated HTTP client and replaces the local
// Nonoka knowledge store safely (auto-backing up personal data and keeping glossary/).
func (s *shellService) ApplyNonokaRelease(server, releaseID, expectedSHA256, slotName string) (NonokaApplyResult, error) {
	nonokaMu.Lock()
	defer nonokaMu.Unlock()

	if s.client == nil {
		return NonokaApplyResult{}, errors.New("内部网络客户端未初始化")
	}
	origin, err := validateReviewServerOrigin(server)
	if err != nil {
		return NonokaApplyResult{}, err
	}
	relID := strings.TrimSpace(releaseID)
	if relID == "" || strings.ContainsAny(relID, "/\\?# ") {
		return NonokaApplyResult{}, errors.New("无效的发布版本标识")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+"/api/releases/"+relID+"/nonoka-bundle", nil)
	if err != nil {
		return NonokaApplyResult{}, err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return NonokaApplyResult{}, fmt.Errorf("下载 Nonoka 知识库包失败：%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return NonokaApplyResult{}, fmt.Errorf("无法获取 Nonoka 知识库包（HTTP %d）：%s", resp.StatusCode, strings.TrimSpace(string(detail)))
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, nonokaMaxBundleBytes+1))
	if err != nil {
		return NonokaApplyResult{}, fmt.Errorf("读取 Nonoka 知识库包失败：%w", err)
	}
	return applyNonokaBundleBytes(effectiveNonokaDir(), defaultNonokaSlotsDir(), raw, expectedSHA256, slotName)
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
		return NonokaApplyResult{}, errors.New("没有可回退的上一个槽位")
	}
	return switchNonokaSlotInternal(effectiveNonokaDir(), defaultNonokaSlotsDir(), st.Previous)
}
