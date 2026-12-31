package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
)

// rebaseSlotState moves only managed slot references. External libraries,
// release metadata and fields added by other clients must survive an upgrade.
func rebaseSlotState(data []byte, oldProfile, newProfile string) ([]byte, error) {
	var state NonokaSlotsState
	if err := json.Unmarshal(data, &state); err != nil {
		return nil, fmt.Errorf("已保存的知识库列表损坏：%w", err)
	}
	if state.Format != nonokaStateFormat || state.Slots == nil {
		return nil, errors.New("无法识别已保存的知识库列表")
	}

	// The typed reader validates the application's schema but would drop
	// unknown fields and round large JSON numbers if used to write it back.
	var doc map[string]any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&doc); err != nil {
		return nil, err
	}
	slots, ok := doc["slots"].(map[string]any)
	if !ok {
		return nil, errors.New("已保存的知识库列表缺少 slots")
	}
	oldDir := filepath.Join(oldProfile, "nonoka-slots")
	newDir := filepath.Join(newProfile, "nonoka-slots")
	changed := false
	for name, value := range slots {
		slot, _ := value.(map[string]any)
		for _, key := range []string{"path", "base_path"} {
			raw, exists := slot[key]
			if !exists && key == "base_path" {
				continue
			}
			path, ok := raw.(string)
			if !ok || (key == "path" && path == "") {
				return nil, fmt.Errorf("已保存的知识库 %s 缺少有效的 %s", name, key)
			}
			if !filepath.IsAbs(path) {
				continue
			}
			rel, err := filepath.Rel(oldDir, path)
			if err != nil || rel == "." || !filepath.IsLocal(rel) {
				continue
			}
			slot[key] = filepath.Join(newDir, rel)
			changed = true
		}
	}
	if !changed {
		return data, nil
	}
	return json.MarshalIndent(doc, "", "  ")
}
