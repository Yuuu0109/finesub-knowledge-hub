package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

func (s *shellService) RenameNonokaCopy(name, currentLabel, label string) error {
	nonokaMu.Lock()
	defer nonokaMu.Unlock()
	return renameNonokaCopy(defaultNonokaSlotsDir(), name, currentLabel, label)
}

// A local label is metadata. Never open a working database or use the label
// as a file name, even when renaming the active or protected personal copy.
func renameNonokaCopy(slotsDir, name, currentLabel, label string) error {
	if !nonokaSlotNameRe.MatchString(name) || !filepath.IsLocal(name) || strings.HasSuffix(name, ".") {
		return errors.New("知识库标识无效")
	}
	label = strings.TrimSpace(label)
	if label == "" || utf8.RuneCountInString(label) > 100 || strings.IndexFunc(label, unicode.IsControl) >= 0 {
		return errors.New("请输入 1 到 100 个字符的单行名称")
	}
	if err := checkStorageRoot(slotsDir); err != nil {
		return err
	}
	unlock, err := acquireLockFile(filepath.Join(slotsDir, ".slots.lock"))
	if err != nil {
		return err
	}
	defer unlock()
	path := filepath.Join(slotsDir, nonokaStateFile)
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	state, err := decodeNonokaState(raw)
	if err != nil {
		return err
	}
	rec, ok := state.Slots[name]
	if !ok || rec.displayLabel(name) != currentLabel {
		return errors.New("知识库已变化，请刷新列表后重试")
	}
	if label == currentLabel {
		return nil
	}

	// Keep fields written by other clients, including large JSON numbers.
	var doc map[string]any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&doc); err != nil {
		return err
	}
	slots, _ := doc["slots"].(map[string]any)
	slot, ok := slots[name].(map[string]any)
	if !ok {
		return errors.New("无法读取知识库信息")
	}
	rec.LocalLabel = ""
	if label == rec.displayLabel(name) {
		delete(slot, "local_label")
	} else {
		slot["local_label"] = label
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return writePrivateFile(path, data)
}
