package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

type NonokaCleanupItem struct {
	Name     string `json:"name"`
	Revision string `json:"revision"`
}

type NonokaCleanupRequest struct {
	Items []NonokaCleanupItem `json:"items"`
	Quick bool                `json:"quick"`
}

type NonokaCleanupResult struct {
	Removed    int    `json:"removed"`
	FreedBytes int64  `json:"freedBytes"`
	Warning    string `json:"warning"`
}

func (s *shellService) RemoveNonokaCopies(request NonokaCleanupRequest) (NonokaCleanupResult, error) {
	nonokaMu.Lock()
	defer nonokaMu.Unlock()
	return removeNonokaCopies(effectiveNonokaDir(), defaultNonokaSlotsDir(), request)
}

// Only accept the names and revisions shown in the confirmation dialog. Never
// accept a directory from the WebView or automatically include a newer copy.
func removeNonokaCopies(nonokaDir, slotsDir string, request NonokaCleanupRequest) (NonokaCleanupResult, error) {
	var result NonokaCleanupResult
	if len(request.Items) == 0 {
		return result, errors.New("请选择要删除的知识库")
	}
	if err := checkStorageRoot(slotsDir); err != nil {
		return result, err
	}
	root, err := os.OpenRoot(slotsDir)
	if err != nil {
		return result, err
	}
	defer root.Close()
	unlock, err := acquireLockFile(filepath.Join(slotsDir, ".slots.lock"))
	if err != nil {
		return result, err
	}
	defer unlock()
	before, err := root.ReadFile(nonokaStateFile)
	if err != nil {
		return result, err
	}
	st, err := readNonokaState(slotsDir)
	if err != nil {
		return result, err
	}
	view, err := scanNonokaStorage(nonokaDir, slotsDir, st)
	if err != nil {
		return result, err
	}
	available := make(map[string]NonokaStorageItem)
	for _, slot := range view.Slots {
		if slot.CanDelete && (!request.Quick || slot.CanClean) {
			available[slot.Name] = slot
		}
	}
	var selected []NonokaStorageItem
	for _, item := range request.Items {
		slot, ok := available[item.Name]
		if !ok || !nonokaSlotNameRe.MatchString(item.Name) || !filepath.IsLocal(item.Name) ||
			item.Name == "personal" || item.Name == st.Active || item.Revision == "" || slot.Revision != item.Revision {
			return result, errors.New("所选知识库已变化或受保护，请重新核对后再试")
		}
		delete(available, item.Name) // Reject duplicate requests before moving any files.
		selected = append(selected, slot)
	}

	// Keep unknown fields in other clients' records. Only remove the selected
	// entries and the previous pointer if it referred to one of them.
	var doc, records map[string]json.RawMessage
	if json.Unmarshal(before, &doc) != nil || json.Unmarshal(doc["slots"], &records) != nil {
		return result, errors.New("无法读取已保存的知识库列表")
	}
	for _, slot := range selected {
		delete(records, slot.Name)
		if st.Previous == slot.Name {
			doc["previous"] = json.RawMessage(`""`)
		}
	}
	doc["slots"], err = json.Marshal(records)
	if err != nil {
		return result, err
	}
	after, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return result, err
	}

	// Detach whole directories on the same volume. No permanent deletion until
	// every rename and the atomic state update have succeeded.
	stage, err := os.MkdirTemp(slotsDir, ".cleanup-")
	if err != nil {
		return result, err
	}
	pending := filepath.Base(stage)
	var moved []string
	rollback := func(cause error) (NonokaCleanupResult, error) {
		var undo error
		for _, name := range moved {
			undo = errors.Join(undo, renameNonokaFile(filepath.Join(stage, name), filepath.Join(slotsDir, name)))
		}
		if undo != nil {
			return result, fmt.Errorf("%w，未能恢复的文件保留在 %s：%v", cause, stage, undo)
		}
		_ = root.Remove(pending)
		return result, cause
	}
	for _, slot := range selected {
		if err := renameNonokaFile(filepath.Join(slotsDir, slot.Name), filepath.Join(stage, slot.Name)); err != nil {
			return rollback(fmt.Errorf("无法移动“%s”，请关闭占用文件的程序后重试：%w", slot.Label, err))
		}
		moved = append(moved, slot.Name)
	}
	current, err := root.ReadFile(nonokaStateFile)
	if err != nil || !bytes.Equal(current, before) {
		return rollback(errors.New("知识库列表已变化，请刷新后重试"))
	}
	if err := writePrivateFile(filepath.Join(slotsDir, nonokaStateFile), after); err != nil {
		return rollback(err)
	}
	result.Removed = len(selected)
	for _, slot := range selected {
		if err := root.RemoveAll(filepath.Join(pending, slot.Name)); err == nil {
			result.FreedBytes += slot.Bytes
		} else {
			result.Warning = "部分文件仍被占用，未计入已释放空间。剩余文件位于 " + stage
		}
	}
	_ = root.Remove(pending)
	return result, nil
}
