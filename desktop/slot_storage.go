package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Bytes are file lengths inside registered copies only. The working database,
// profile, state file, locks and unrelated folders are outside this total.
type NonokaStorageView struct {
	SlotsDir   string              `json:"slotsDir"`
	TotalBytes int64               `json:"totalBytes"`
	Slots      []NonokaStorageItem `json:"slots"`
}

type NonokaStorageItem struct {
	Name        string `json:"name"`
	Label       string `json:"label"`
	Kind        string `json:"kind"`
	ReleaseName string `json:"releaseName"`
	UpdatedAt   string `json:"updatedAt"`
	Reason      string `json:"reason"`
	Revision    string `json:"revision"`
	Active      bool   `json:"active"`
	Previous    bool   `json:"previous"`
	Modified    bool   `json:"modified"`
	CanDelete   bool   `json:"canDelete"`
	CanClean    bool   `json:"canClean"`
	Incomplete  bool   `json:"incomplete"`
	Bytes       int64  `json:"bytes"`
	LiveBytes   int64  `json:"liveBytes"`
	BaseBytes   int64  `json:"baseBytes"`
	Files       int    `json:"files"`
}

func checkStorageRoot(slotsDir string) error {
	if err := checkSourcePath(slotsDir); err != nil {
		return err
	}
	for _, name := range []string{nonokaStateFile, ".slots.lock"} {
		if err := isRegularEntry(filepath.Join(slotsDir, name)); err != nil {
			return err
		}
	}
	return nil
}

func (s *shellService) NonokaStorage() (NonokaStorageView, error) {
	nonokaMu.Lock()
	defer nonokaMu.Unlock()
	dir := defaultNonokaSlotsDir()
	if err := checkStorageRoot(dir); err != nil {
		return NonokaStorageView{}, err
	}
	state, err := readNonokaState(dir)
	if err != nil {
		return NonokaStorageView{}, err
	}
	// Do not ask MyGo to create the profile on an empty first launch.
	var work string
	if len(state.Slots) > 0 {
		work = effectiveNonokaDir()
	}
	return scanNonokaStorage(work, dir, state)
}

func scanNonokaStorage(nonokaDir, slotsDir string, st NonokaSlotsState) (NonokaStorageView, error) {
	view := NonokaStorageView{SlotsDir: slotsDir, Slots: make([]NonokaStorageItem, 0, len(st.Slots))}
	if err := checkStorageRoot(slotsDir); err != nil {
		return view, err
	}
	// A manually selected working folder or another saved record can refer
	// to the same directory through a different spelling or a junction.
	refs := map[string][]string{"": {nonokaDir}}
	for name, rec := range st.Slots {
		refs[name] = append(refs[name], rec.Path, rec.BasePath)
	}
	for name, paths := range refs {
		for _, p := range paths {
			if filepath.IsAbs(p) && !strings.HasPrefix(p, `\\`) {
				if resolved, err := filepath.EvalSymlinks(p); err == nil && resolved != p {
					refs[name] = append(refs[name], resolved)
				}
			}
		}
	}

	for name, rec := range st.Slots {
		item := NonokaStorageItem{
			Name: name, Label: rec.Label, Kind: rec.Kind, UpdatedAt: rec.UpdatedAt,
			Active: name == st.Active, Previous: name == st.Previous, Modified: rec.DirtySavedAt != "",
		}
		item.ReleaseName, _ = rec.Release["name"].(string)
		if item.Label == "" {
			item.Label = name
		}
		saved, _ := time.Parse(time.RFC3339, rec.DirtySavedAt)
		updated, _ := time.Parse(time.RFC3339, rec.UpdatedAt)
		if saved.After(updated) {
			item.UpdatedAt = rec.DirtySavedAt
		}
		item.Incomplete = true
		if err := item.inspect(slotsDir, rec, refs); err != nil {
			item.Reason = err.Error()
		}
		if item.Incomplete {
			item.Bytes, item.LiveBytes, item.BaseBytes, item.Files = 0, 0, 0, 0
		}
		if _, known := st.Slots[st.Active]; item.CanDelete && (!known || st.Active == "") {
			item.CanDelete, item.CanClean = false, false
			item.Reason, item.Revision = "无法确认当前知识库", ""
		}
		view.TotalBytes += item.Bytes
		view.Slots = append(view.Slots, item)
	}
	sort.Slice(view.Slots, func(i, j int) bool {
		a, b := view.Slots[i], view.Slots[j]
		if a.Active != b.Active {
			return a.Active
		}
		if a.UpdatedAt != b.UpdatedAt {
			return a.UpdatedAt > b.UpdatedAt
		}
		return a.Name < b.Name
	})
	return view, nil
}

func storagePathsOverlap(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	rel, err := filepath.Rel(a, b)
	if err == nil && filepath.IsLocal(rel) {
		return true
	}
	rel, err = filepath.Rel(b, a)
	return err == nil && filepath.IsLocal(rel)
}

func (item *NonokaStorageItem) inspect(slotsDir string, rec NonokaSlotRecord, refs map[string][]string) error {
	name := item.Name
	if !nonokaSlotNameRe.MatchString(name) || !filepath.IsLocal(name) || strings.HasSuffix(name, ".") {
		return errors.New("副本名称异常")
	}
	// Never use paths from slots-state.json as traversal roots.
	root := filepath.Join(slotsDir, name)
	live, base := filepath.Join(root, "live"), filepath.Join(root, "base")
	if !strings.EqualFold(filepath.Clean(rec.Path), live) ||
		(name != "personal" && !strings.EqualFold(filepath.Clean(rec.BasePath), base)) {
		return errors.New("副本位置异常")
	}
	for owner, paths := range refs {
		if owner != name {
			for _, p := range paths {
				if storagePathsOverlap(root, p) {
					return errors.New("与其他知识库位置重叠")
				}
			}
		}
	}
	manifest, err := item.measure(root)
	if err != nil {
		return err
	}
	item.Incomplete = false
	if item.Active {
		return errors.New("使用中")
	}
	if name == "personal" || rec.Kind == "personal" {
		return errors.New("个人知识库备份")
	}
	if rec.Kind != "team" && rec.Kind != "local" && rec.Kind != "merged" {
		return errors.New("未知副本类型")
	}
	for _, dir := range []string{live, base} {
		db, _, err := locateNonokaSource(dir)
		if err != nil || db != filepath.Join(dir, "knowledge.sqlite") {
			return errors.New("副本文件不完整")
		}
	}
	current, err := checkInventory(live, &rec)
	if err != nil || current != rec.Inventory {
		item.Modified = true
		return errors.New("副本与保存记录不符")
	}
	original, err := inventoryKnowledge(base)
	if err != nil {
		return errors.New("无法检查原始副本")
	}
	if manifest != nil {
		var m NonokaBundleManifest
		if json.Unmarshal(manifest, &m) != nil || m.Format != nonokaBundleFormat {
			return errors.New("原始副本清单异常")
		}
		files, _ := json.Marshal(m.Files)
		if sha256Hex(files) != original {
			return errors.New("原始副本校验失败")
		}
	}
	item.Modified = item.Modified || current != original
	item.CanDelete = true
	switch {
	case item.Modified:
		item.Reason = "含本地改动"
	case rec.Kind != "team" || strings.HasPrefix(name, "local-") || strings.HasPrefix(name, "merged-"):
		item.Reason = "本地保存"
	default:
		item.CanClean = true
	}
	// Bind confirmation to this exact record and both versions of its data.
	snapshot, err := json.Marshal([]any{item, rec, original, current, sha256Hex(manifest)})
	if err != nil {
		item.CanDelete, item.CanClean = false, false
		return err
	}
	item.Revision = sha256Hex(snapshot)
	return nil
}

// Inspect every entry before hashing content. Reject unexpected files,
// database journals, temporary swap trees and links instead of deleting them.
func (item *NonokaStorageItem) measure(root string) ([]byte, error) {
	var manifest []byte
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || isRegularEntry(p) != nil {
			return errors.New("无法安全读取副本")
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		if rel == "." && d.IsDir() {
			return nil
		}
		dir, path, _ := strings.Cut(filepath.ToSlash(rel), "/")
		if dir != "live" && dir != "base" {
			return errors.New("含未识别的文件")
		}
		rendered := strings.HasPrefix(path, "rendered/")
		if d.IsDir() && (path == "" || path == "rendered" || rendered) {
			return nil
		}
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() {
			return errors.New("文件类型异常")
		}
		if dir == "base" && path == "finesub-review-team-manifest.json" {
			if info.Size() > 4<<20 {
				return errors.New("副本清单过大")
			}
			manifest, err = os.ReadFile(p)
			if err != nil {
				return err
			}
		} else if !rendered && path != "knowledge.sqlite" {
			return errors.New("含未识别的文件")
		}
		item.Files++
		item.Bytes += info.Size()
		if dir == "live" {
			item.LiveBytes += info.Size()
		} else {
			item.BaseBytes += info.Size()
		}
		return nil
	})
	return manifest, err
}
