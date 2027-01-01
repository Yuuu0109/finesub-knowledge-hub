package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestRebaseSlotState(t *testing.T) {
	root := t.TempDir()
	oldProfile := filepath.Join(root, "用户", "FineSub Review")
	newProfile := filepath.Join(root, "用户", "FineSub Knowledge Hub")
	oldDir := filepath.Join(oldProfile, "nonoka-slots")
	newDir := filepath.Join(newProfile, "nonoka-slots")
	live := filepath.Join(oldDir, "team-default", "live")
	baseDir := filepath.ToSlash(oldDir)
	if runtime.GOOS == "windows" {
		baseDir = strings.ToUpper(baseDir)
	}
	input := map[string]any{
		"format": nonokaStateFormat, "active": "team-default", "previous": nil,
		"extra": json.Number("9007199254740993"),
		"slots": map[string]any{
			"personal": map[string]any{"path": filepath.Join(oldDir, "personal", "live")},
			"team-default": map[string]any{
				"path": live, "base_path": baseDir + "/team-default/base",
				"label": "FineSub Review", "extra": map[string]any{"path": live},
			},
			"external": map[string]any{"path": filepath.Join(oldDir+"-backup", "live")},
			"relative": map[string]any{"path": "nonoka-slots/relative/live"},
			"outside":  map[string]any{"path": filepath.ToSlash(oldDir) + "/../private/live"},
		},
	}
	data, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	got, err := rebaseSlotState(data, oldProfile, newProfile)
	if err != nil {
		t.Fatal(err)
	}
	slots := input["slots"].(map[string]any)
	slots["personal"].(map[string]any)["path"] = filepath.Join(newDir, "personal", "live")
	team := slots["team-default"].(map[string]any)
	team["path"] = filepath.Join(newDir, "team-default", "live")
	team["base_path"] = filepath.Join(newDir, "team-default", "base")
	want, err := json.MarshalIndent(input, "", "  ")
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("unexpected slot migration: %v\ngot %s\nwant %s", err, got, want)
	}
	again, err := rebaseSlotState(got, oldProfile, newProfile)
	if err != nil || !bytes.Equal(again, got) {
		t.Fatalf("second migration changed the state: %v", err)
	}
}

func TestRebaseSlotStateRejectsMalformedState(t *testing.T) {
	prefix := `{"format":"` + nonokaStateFormat + `","slots":`
	for _, input := range []string{
		`{`, `{}`, `{"format":"unknown","slots":{}}`,
		prefix + `null}`, prefix + `[]}`, prefix + `{}}{}`,
		prefix + `{"personal":null}}`, prefix + `{"personal":{}}}`,
		prefix + `{"personal":{"path":42}}}`,
		prefix + `{"personal":{"path":"live","base_path":false}}}`,
	} {
		if got, err := rebaseSlotState([]byte(input), "old", "new"); err == nil || got != nil {
			t.Fatalf("accepted invalid state %s", input)
		}
	}
}
