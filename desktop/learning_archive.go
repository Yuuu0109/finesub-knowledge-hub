package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo"
)

// Unmatched records and original snapshots live outside every switchable
// library. Only opaque IDs are accepted from the page, never file names.
var archiveID = regexp.MustCompile("^[0-9a-f]{64}$")
var invalidArchive = errors.New("学习归档不完整或校验失败")

type LearningArchive struct {
	ID         string `json:"id"`
	Source     string `json:"source"`
	CreatedAt  string `json:"createdAt"`
	Archived   int    `json:"archived"`
	Duplicates int    `json:"duplicates"`
}

type ArchiveDetail struct {
	Kind   string `json:"kind"`
	Reason string `json:"reason"`
	Value  string `json:"value"`
}

type ArchivePage struct {
	Total int             `json:"total"`
	Items []ArchiveDetail `json:"items"`
}

type archiveManifest struct {
	Format, ArchiveID, SourceKey string
	Files                        map[string]string
	Counts                       LearningSummary
}

func archiveRoot(slots string) string {
	return filepath.Join(slots, "learning-archives")
}

func archiveDigest(path string) (string, error) {
	if err := checkSourcePath(path); err != nil {
		return "", err
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func inspectArchive(folder, id string, verify bool) (LearningArchive, error) {
	var info LearningArchive
	path := filepath.Join(folder, "manifest.json")
	if err := checkSourcePath(path); err != nil {
		return info, err
	}
	stat, err := os.Stat(path)
	if err != nil || !stat.Mode().IsRegular() || stat.Size() > 1<<20 {
		return info, invalidArchive
	}
	raw, err := os.ReadFile(path)
	var m archiveManifest
	if err != nil || json.Unmarshal(raw, &m) != nil || m.Format != "finesub-learning-archive-1" ||
		!archiveID.MatchString(m.ArchiveID) || m.ArchiveID != m.Files["knowledge.sqlite"] ||
		!archiveID.MatchString(m.Files["records.jsonl"]) || len(m.Files) != 2 ||
		(id != "" && sha256Hex(raw) != id) || m.Counts.Archived < 0 || m.Counts.Duplicates < 0 {
		return info, invalidArchive
	}
	if verify {
		for name, want := range m.Files {
			got, err := archiveDigest(filepath.Join(folder, name))
			if err != nil || got != want {
				return info, invalidArchive
			}
		}
	}
	return LearningArchive{ID: sha256Hex(raw), Source: m.SourceKey + " · " + m.ArchiveID[:8], CreatedAt: stat.ModTime().UTC().Format(time.RFC3339Nano),
		Archived: m.Counts.Archived, Duplicates: m.Counts.Duplicates}, nil
}

func storeLearningArchives(slots, tmp string, sources [][]byte) error {
	root := archiveRoot(slots)
	if err := checkSourcePath(root); err != nil {
		return err
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return err
	}
	for _, snapshot := range sources {
		hash := sha256Hex(snapshot)
		source := filepath.Join(tmp, hash)
		info, err := inspectArchive(source, "", true)
		if err != nil {
			return err
		}
		if actual, err := archiveDigest(filepath.Join(source, "knowledge.sqlite")); err != nil || actual != hash {
			return invalidArchive
		}
		dest := filepath.Join(root, info.ID)
		if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
			if _, err := inspectArchive(dest, info.ID, true); err != nil {
				return err
			}
			continue
		}
		if err := stageLearningArchive(root, source, info.ID); err != nil {
			return err
		}
	}
	return nil
}

func stageLearningArchive(root, source, id string) error {
	stage, err := os.MkdirTemp(root, ".pending-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	for _, file := range []string{"manifest.json", "records.jsonl", "knowledge.sqlite"} {
		if err := copyArchiveFile(filepath.Join(source, file), filepath.Join(stage, file)); err != nil {
			return err
		}
	}
	if _, err := inspectArchive(stage, id, true); err != nil {
		return err
	}
	return os.Rename(stage, filepath.Join(root, id))
}

func copyArchiveFile(source, target string) error {
	return exportArchiveFile(source, target, false)
}

func exportArchiveFile(source, target string, details bool) error {
	if err := checkSourcePath(source); err != nil {
		return err
	}
	f, err := os.Open(source)
	if err != nil {
		return err
	}
	defer f.Close()
	out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		return errors.New("请选择新文件名，以保留已有文件")
	}
	if err != nil {
		return err
	}
	if details {
		scanner := bufio.NewScanner(f)
		scanner.Buffer(nil, 2<<20)
		for scanner.Scan() {
			var row struct{ Status string }
			if json.Unmarshal(scanner.Bytes(), &row) != nil {
				err = invalidArchive
				break
			}
			if row.Status == "archived" {
				if _, err = fmt.Fprintln(out, scanner.Text()); err != nil {
					break
				}
			}
		}
		if err == nil {
			err = scanner.Err()
		}
	} else {
		_, err = io.Copy(out, f)
	}
	if err == nil {
		err = out.Sync()
	}
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(target)
	}
	return err
}

func (s *shellService) ListLearningArchives() ([]LearningArchive, error) {
	root := archiveRoot(defaultNonokaSlotsDir())
	items := []LearningArchive{}
	if err := checkSourcePath(root); err != nil {
		return nil, err
	}
	dirs, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return items, nil
	}
	if err != nil {
		return nil, err
	}
	for _, d := range dirs {
		if !archiveID.MatchString(d.Name()) {
			continue
		}
		info, err := inspectArchive(filepath.Join(root, d.Name()), d.Name(), false)
		if err != nil {
			return nil, err
		}
		items = append(items, info)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].CreatedAt > items[j].CreatedAt })
	return items, nil
}

func openLearningArchive(id string) (string, LearningArchive, error) {
	if !archiveID.MatchString(id) {
		return "", LearningArchive{}, invalidArchive
	}
	dir := filepath.Join(archiveRoot(defaultNonokaSlotsDir()), id)
	info, err := inspectArchive(dir, id, true)
	return dir, info, err
}

func (s *shellService) ReadLearningArchive(id string, offset, limit int) (ArchivePage, error) {
	page := ArchivePage{Items: []ArchiveDetail{}}
	if offset < 0 || limit < 1 || limit > 200 {
		return page, errors.New("归档页码或条数无效")
	}
	dir, info, err := openLearningArchive(id)
	if err != nil {
		return page, err
	}
	page.Total = info.Archived
	f, err := os.Open(filepath.Join(dir, "records.jsonl"))
	if err != nil {
		return page, err
	}
	defer f.Close()
	kinds := map[string]string{"events": "学习事件", "evidence": "证据", "line_acks": "人工认可", "candidate_decisions": "候选处理记录"}
	scanner := bufio.NewScanner(f)
	scanner.Buffer(nil, 2<<20)
	for scanner.Scan() {
		var row struct {
			Kind, Reason, Status string
			SourceID             int64
		}
		if json.Unmarshal(scanner.Bytes(), &row) != nil {
			return page, invalidArchive
		}
		if row.Status != "archived" {
			continue
		}
		if offset > 0 {
			offset--
			continue
		}
		page.Items = append(page.Items, ArchiveDetail{Kind: kinds[row.Kind], Reason: row.Reason, Value: fmt.Sprintf("原记录 %d", row.SourceID)})
		if len(page.Items) >= limit {
			break
		}
	}
	return page, scanner.Err()
}

func (s *shellService) SaveLearningArchive(id, kind string) (string, error) {
	dir, _, err := openLearningArchive(id)
	if err != nil {
		return "", err
	}
	label, name, ext := "来源知识库", "knowledge.sqlite", "sqlite"
	if kind == "details" {
		label, name, ext = "学习记录明细", "records.jsonl", "jsonl"
	} else if kind != "source" {
		return "", errors.New("未知的归档格式")
	}
	path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{Title: "另存" + label + "（含私人内容）", DefaultPath: label + "-" + id[:10] + "." + ext,
		Filters: []mygo.FileFilter{{Name: label, Extensions: []string{ext}}}})
	if err != nil || path == "" {
		return "", err
	}
	if filepath.Ext(path) == "" {
		path += "." + ext
	}
	if !strings.EqualFold(filepath.Ext(path), "."+ext) {
		return "", errors.New("保存格式应为 ." + ext)
	}
	if err := exportArchiveFile(filepath.Join(dir, name), path, kind == "details"); err != nil {
		return "", err
	}
	return path, nil
}
