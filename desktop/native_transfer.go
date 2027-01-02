package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/egoist/mygo"
)

// The transfer file contains only user-selected editing state. Never accept
// global preferences, server addresses, authentication or arbitrary paths.
type draftArchive struct {
	Format  string
	Records map[string]json.RawMessage
}

const transferFormat = "finesub-drafts-1"

type draftScope struct{ server, team, user string }
type draftTransferResult struct{ added, skipped, conflicts int }

func (a *nativeApp) draftScope() draftScope {
	scope := draftScope{server: a.api.server}
	if a.admin() {
		scope.team, scope.user = str(a.team, "id"), str(a.user, "id")
	}
	return scope
}
func (s draftScope) typedValue(key string, data json.RawMessage) any {
	if len(key) > 2048 || bytes.Equal(data, []byte("null")) {
		return nil
	}
	if key == editorWidthKey || key == "finesub-team-library-width" {
		var p editorPreferences
		if json.Unmarshal(data, &p) == nil && p.Width >= 232 && p.Width <= 480 {
			if key == editorWidthKey {
				return p
			}
			return max(float32(250), p.Width)
		}
		return nil
	}
	if after, ok := strings.CutPrefix(key, "finesub-local:"); ok {
		lib, tail, more := strings.Cut(after, ":")
		if !releaseHash.MatchString(lib) {
			return nil
		}
		if !more {
			var selection editorSelection
			if json.Unmarshal(data, &selection) == nil && selection.ID != "" {
				return selection
			}
			return nil
		}
		kind, id, _ := strings.Cut(tail, ":")
		if id == "" {
			return nil
		}
		switch kind {
		case "draft":
			var draft editorDraft
			var fields object
			if json.Unmarshal(data, &draft) == nil && releaseHash.MatchString(draft.Version) && json.Unmarshal(data, &fields) == nil {
				if _, ok := fields["content"].(string); ok {
					return draft
				}
			}
		case "position":
			var p editorPosition
			if json.Unmarshal(data, &p) == nil && p.ScrollTop >= 0 && p.ScrollTop < 1e9 {
				return p
			}
		}
		return nil
	}
	prefix := s.server + ":finesub-edit:" + s.team + ":" + s.user + ":"
	if id, ok := strings.CutPrefix(key, prefix); ok && s.team != "" && s.user != "" && id != "" && !strings.Contains(id, ":") {
		var draft reviewDraft
		var fields object
		if json.Unmarshal(data, &draft) == nil && draft.BaseRevision != "" && json.Unmarshal(data, &fields) == nil {
			_, content := fields["content"].(string)
			_, source := fields["source"].(string)
			if content && source {
				return draft
			}
		}
	}
	return nil
}

func parseDraftArchive(r io.Reader) (draftArchive, error) {
	const limit = 32 << 20
	raw, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return draftArchive{}, err
	}
	var archive draftArchive
	if len(raw) > limit || json.Unmarshal(raw, &archive) != nil || archive.Format != transferFormat || archive.Records == nil || len(archive.Records) > 10000 {
		return draftArchive{}, errors.New("无法识别草稿文件，请选择 32 MB 以内的 FineSub 草稿导出文件")
	}
	return archive, nil
}

// Use per-record import receipts. Importing the same file again must not
// resurrect a draft after the user saved the entry or discarded its changes.
func (a *nativeApp) importDraftArchive(scope draftScope, archive draftArchive) (draftTransferResult, error) {
	var result draftTransferResult
	for key, data := range archive.Records {
		typed := scope.typedValue(key, data)
		if typed == nil {
			result.skipped++
			continue
		}
		encoded, err := json.Marshal(typed)
		if err != nil {
			return result, err
		}
		receipt := "import:" + sha256Hex(append([]byte(key+"\x00"), encoded...))
		var imported bool
		if err = a.readState(receipt, &imported); err != nil {
			return result, err
		}
		if imported {
			result.skipped++
			continue
		}
		var current json.RawMessage
		if err = a.readState(key, &current); err != nil {
			return result, err
		}
		if current != nil && !bytes.Equal(current, encoded) {
			result.conflicts++
			continue
		}
		if err = a.swapState(key, nil, typed); err != nil {
			return result, err
		}
		if err = a.writeState(receipt, true); err != nil {
			return result, err
		}
		result.added++
	}
	return result, nil
}

func (a *nativeApp) pickDraftArchive() {
	if !a.canLeave() {
		return
	}
	var archive draftArchive
	scope := a.draftScope()
	a.run("正在读取草稿", func() error {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Title: "选择旧版草稿", Filters: []mygo.FileFilter{{Name: "FineSub 草稿", Extensions: []string{"json"}}}})
		if err != nil || len(paths) == 0 {
			return err
		}
		file, err := os.Open(paths[0])
		if err != nil {
			return err
		}
		defer file.Close()
		archive, err = parseDraftArchive(file)
		return err
	}, func() {
		if archive.Records == nil {
			return
		}
		a.confirm("导入旧版草稿", fmt.Sprintf("文件含 %d 条编辑记录。只导入本机记录和当前管理账号在本团队的草稿。冲突时保留现稿，原文件不变。", len(archive.Records)), func() {
			if scope != a.draftScope() {
				a.toast("账号或团队已变化，请重新选择文件")
				return
			}
			var result draftTransferResult
			a.run("正在导入草稿", func() error {
				var err error
				result, err = a.importDraftArchive(scope, archive)
				return err
			}, func() {
				a.toast(fmt.Sprintf("导入 %d 条，跳过 %d 条，保留现稿 %d 条。重新打开词条查看。", result.added, result.skipped, result.conflicts))
			})
		})
	})
}
