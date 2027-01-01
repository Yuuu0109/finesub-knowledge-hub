package main

import (
	"archive/zip"
	"bytes"
	"crypto/rand"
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
	"unicode/utf8"

	"github.com/egoist/mygo"
)

// Match the limits enforced by the review server's merge_engine.parse_source_upload.
const (
	sourceMaxFiles = 2000
	sourceMaxFile  = 2 << 20
	sourceMaxBytes = 30 << 20
)

type sourceDocument struct {
	Path string `json:"path"`
	Body string `json:"body"`
	Kind string `json:"kind"`
}

type sourceDocuments struct {
	Schema          int
	Documents       []sourceDocument
	SkippedSubjects int
	SkippedNodes    int
	History         *LocalHistory
	snapshot        []byte // frozen for the local merge only, never serialized
	releaseZIP      []byte // preserve existing release indices and profile when installing unchanged
}

// Only counts and a per-extraction handle are returned to the page on preview.
// Raw SQLite contents, source paths and credentials never enter the archive.
type NonokaSourceSummary struct {
	ID                  string `json:"id"`
	Method              string `json:"method"`
	Schema              int    `json:"schema"`
	Exported            int    `json:"exported"`
	SkippedSubjects     int    `json:"skippedSubjects"`
	SkippedNodes        int    `json:"skippedNodes"`
	SkippedPrivateLines int    `json:"skippedPrivateLines"`
	Bytes               int    `json:"bytes"`
}

type nonokaSourcePackage struct {
	summary NonokaSourceSummary
	raw     []byte
}

// Only one local preview can be open at a time. Guard it and slot changes with nonokaMu.
var pendingSource *nonokaSourcePackage

func checkSourcePath(path string) error {
	if !filepath.IsAbs(path) || strings.HasPrefix(path, `\\`) {
		return errors.New("请选择本机知识库")
	}
	for p := path; p != filepath.Dir(p); p = filepath.Dir(p) {
		if err := isRegularEntry(p); err != nil {
			return err
		}
	}
	return nil
}

func readNonokaSource(appDir, path string, includeLocal bool) (sourceDocuments, error) {
	db, rendered, err := locateNonokaSource(path)
	if err != nil {
		return sourceDocuments{}, err
	}
	if rendered != "" {
		return readRenderedSource(rendered)
	}
	return extractDatabase(appDir, db, includeLocal)
}

func locateNonokaSource(path string) (database, rendered string, err error) {
	if err := checkSourcePath(path); err != nil {
		return "", "", err
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", "", errors.New("未找到知识库，请重新选择文件或文件夹")
	}
	if info.IsDir() {
		if strings.EqualFold(filepath.Base(path), "rendered") {
			return "", path, nil
		}
		db := filepath.Join(path, "knowledge.sqlite")
		if err := isRegularEntry(db); err != nil {
			return "", "", err
		}
		info, err = os.Stat(db)
		if errors.Is(err, os.ErrNotExist) {
			return "", filepath.Join(path, "rendered"), nil
		}
		if err != nil {
			return "", "", err
		}
		path = db
	}
	// Never substitute stale rendered files for a broken or unreadable database.
	if !info.Mode().IsRegular() {
		return "", "", errors.New("请选择有效的知识库文件")
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if err := isRegularEntry(path + suffix); err != nil {
			return "", "", err
		}
	}
	db, err := os.Open(path)
	if err != nil {
		return "", "", err
	}
	header := make([]byte, len(sqliteHeaderMagic))
	_, err = io.ReadFull(db, header)
	db.Close()
	if err != nil || string(header) != sqliteHeaderMagic {
		return "", "", errors.New("无法识别这个知识库文件，请检查文件是否完整")
	}
	return path, "", nil
}

func extractDatabase(appDir, path string, includeLocal bool) (sourceDocuments, error) {
	var docs sourceDocuments
	tmp, err := os.MkdirTemp("", "finesub-source-")
	if err != nil {
		return docs, err
	}
	defer os.RemoveAll(tmp)
	input := map[string]any{"operation": "extract", "source": path, "includeLocal": includeLocal}
	if err := runNonokaAdapter(appDir, tmp, "提取", input); err != nil {
		return docs, err
	}
	f, err := os.Open(filepath.Join(tmp, "documents.json"))
	if err != nil {
		return docs, errors.New("本机引擎未返回提取结果")
	}
	defer f.Close()
	if err := json.NewDecoder(f).Decode(&docs); err != nil || docs.Schema == 0 {
		return docs, errors.New("无法解析本机引擎的提取结果")
	}
	return docs, nil
}

var sourceIndexLine = regexp.MustCompile(`^-\s+(.+?)\s+\[([^\]]+)\]\s*\|`)

// A rendered export is usable even on a computer without a Nonoka runtime.
// Copy only known, top-level entry Markdown. Rebuild index.md from entry types.
func readRenderedSource(root string) (sourceDocuments, error) {
	var docs sourceDocuments
	if err := isRegularEntry(root); err != nil {
		return docs, err
	}
	kinds := map[string]string{}
	total := 0
	for _, category := range []string{"common", "streamer", "style"} {
		dir := filepath.Join(root, category)
		if err := isRegularEntry(dir); err != nil {
			return docs, err
		}
		files, err := os.ReadDir(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return docs, err
		}
		for _, entry := range files {
			name := entry.Name()
			if strings.HasPrefix(name, ".") || !strings.EqualFold(filepath.Ext(name), ".md") {
				continue
			}
			path := filepath.Join(dir, name)
			if err := isRegularEntry(path); err != nil {
				return docs, err
			}
			info, err := entry.Info()
			if err != nil || !info.Mode().IsRegular() || info.Size() > sourceMaxFile {
				return docs, errors.New("知识文件异常或单个文件超过 2 MB")
			}
			f, err := os.Open(path)
			if err != nil {
				return docs, err
			}
			raw, err := io.ReadAll(io.LimitReader(f, sourceMaxFile+1))
			f.Close()
			if err != nil {
				return docs, err
			}
			if len(raw) > sourceMaxFile {
				return docs, errors.New("单个知识文件不能超过 2 MB")
			}
			total += len(raw)
			if total > sourceMaxBytes || len(docs.Documents) >= sourceMaxFiles {
				return docs, errors.New("提取内容超过汇总上限，请分批选择文件")
			}
			docs.addMarkdown(category, name, raw, kinds)
		}
	}
	docs.setKinds(kinds)
	return docs, nil
}

func (docs *sourceDocuments) addMarkdown(category, name string, raw []byte, kinds map[string]string) {
	body := strings.TrimPrefix(string(raw), "\ufeff")
	if !strings.EqualFold(name, "index.md") {
		docs.Documents = append(docs.Documents, sourceDocument{Path: category + "/" + name, Body: body})
		return
	}
	if category == "common" {
		for _, line := range strings.Split(body, "\n") {
			if m := sourceIndexLine.FindStringSubmatch(line); m != nil {
				kinds[m[1]+".md"] = m[2]
			}
		}
	}
}

func (docs *sourceDocuments) setKinds(kinds map[string]string) {
	for i, doc := range docs.Documents {
		if name, ok := strings.CutPrefix(doc.Path, "common/"); ok {
			docs.Documents[i].Kind = kinds[name]
		}
	}
}

var (
	sourceComment = regexp.MustCompile(`(?s)<!--.*?-->`)
	privateField  = regexp.MustCompile(`^\s*(?:[-*+]\s*)?\[\s*(?:中之人|真实姓名|隐私)\s*\]`)
)

func cleanSourceText(body string) (string, int, error) {
	if !utf8.ValidString(body) || strings.ContainsRune(body, 0) {
		return "", 0, errors.New("知识文件必须是 UTF-8 文本")
	}
	// Renderer guidance and old human edits are not knowledge to be shared.
	body = sourceComment.ReplaceAllString(body, "")
	if strings.Contains(body, "<!--") {
		return "", 0, errors.New("知识文件中有未闭合的注释")
	}
	body = strings.ReplaceAll(strings.ReplaceAll(body, "\r\n", "\n"), "\r", "\n")
	lines := strings.Split(body, "\n")
	kept := lines[:0]
	removed := 0
	for _, line := range lines {
		if privateField.MatchString(strings.TrimSpace(line)) {
			removed++
		} else {
			kept = append(kept, line)
		}
	}
	return strings.TrimSpace(strings.Join(kept, "\n")) + "\n", removed, nil
}

func packageNonokaSource(docs sourceDocuments, includeLocal bool) (*nonokaSourcePackage, error) {
	info := NonokaSourceSummary{
		ID: rand.Text(), Method: "rendered-fallback", Schema: docs.Schema,
		SkippedSubjects: docs.SkippedSubjects, SkippedNodes: docs.SkippedNodes,
	}
	if docs.Schema != 0 {
		info.Method = "native-sqlite-backup"
	}
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	total := 0
	seen := make(map[string]bool)
	add := func(name, body string) error {
		key := strings.ToLower(name)
		if seen[key] {
			return errors.New("知识库存在重名文件，请先核对原库")
		}
		seen[key] = true
		total += len(body)
		if len(body) > sourceMaxFile || total > sourceMaxBytes || len(seen) > sourceMaxFiles {
			return errors.New("超过汇总限制，单文件最多 2 MB，合计最多 30 MB、2000 个文件")
		}
		entry, err := z.Create(name)
		if err != nil {
			return err
		}
		_, err = io.WriteString(entry, body)
		return err
	}
	var index, entries []string
	for _, doc := range docs.Documents {
		cat, name, ok := strings.Cut(doc.Path, "/")
		if !ok || (cat != "common" && cat != "streamer" && cat != "style") ||
			!filepath.IsLocal(name) || strings.ContainsAny(name, "/\\:*?\"<>|\r\n\x00") ||
			strings.HasPrefix(name, ".") || !strings.EqualFold(filepath.Ext(name), ".md") ||
			strings.EqualFold(name, "index.md") || len([]rune(name)) > 420 {
			return nil, errors.New("知识库包含无法导出的文件名")
		}
		body, removed, err := cleanSourceText(doc.Body)
		if err != nil {
			return nil, err
		}
		info.SkippedPrivateLines += removed
		if strings.TrimSpace(body) == "" {
			continue
		}
		if err := add("rendered/"+doc.Path, body); err != nil {
			return nil, err
		}
		entries = append(entries, doc.Path)
		if cat == "common" && doc.Kind != "" && !strings.ContainsAny(doc.Kind, "[]|\r\n") {
			title := strings.TrimSuffix(name, filepath.Ext(name))
			index = append(index, fmt.Sprintf("- %s [%s] | %s |  | ", title, doc.Kind, title))
		}
		info.Exported++
	}
	if info.Exported == 0 {
		if !includeLocal && (info.SkippedSubjects != 0 || info.SkippedNodes != 0) {
			return nil, errors.New("没有可分享的词条。如需提取私人内容，请勾选上方选项。")
		}
		return nil, errors.New("未找到可提取的词条，请检查所选的知识库")
	}
	if len(index) != 0 {
		sort.Strings(index)
		if err := add("rendered/common/index.md", strings.Join(index, "\n")+"\n"); err != nil {
			return nil, err
		}
	}
	// Keep the same source-manifest contract as scripts/nonoka_slots.py extract-source.
	fields := map[string]any{
		"format": "finesub-review-source-extract-1", "method": info.Method, "label": "本机提取",
		"source_schema": info.Schema, "include_local": includeLocal && docs.Schema != 0,
		"exported_count": info.Exported, "skipped_local_subjects": info.SkippedSubjects,
		"skipped_local_nodes": info.SkippedNodes, "skipped_private_lines": info.SkippedPrivateLines,
		"skipped_unchanged": 0, "extracted_at": time.Now().UTC().Format(time.RFC3339),
	}
	if docs.Schema == 0 {
		fields["warning"] = "仅有 Markdown，无法验证节点可见性。请逐项检查后再分享。"
		fields["entries"] = entries
	}
	manifest, err := json.Marshal(fields)
	if err != nil {
		return nil, err
	}
	if err := add("source-manifest.json", string(manifest)); err != nil {
		return nil, err
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	if buf.Len() > sourceMaxBytes {
		return nil, errors.New("提取包超过汇总上限 30 MB，请分批提取")
	}
	info.Bytes = buf.Len()
	return &nonokaSourcePackage{summary: info, raw: buf.Bytes()}, nil
}

func chooseSource(origin, title string) (string, error) {
	current := effectiveNonokaDir()
	opts := mygo.OpenDialogOptions{DefaultPath: current}
	switch origin {
	case "current":
		return current, nil
	case "file":
		opts.Title = "选择知识库文件"
		opts.Filters = []mygo.FileFilter{{Name: "知识库文件", Extensions: []string{"sqlite", "sqlite3", "db"}}}
		if title != "" {
			opts.Filters[0].Extensions = append(opts.Filters[0].Extensions, "zip")
		}
	case "folder":
		opts.Title = "选择知识库文件夹（knowledge 或 rendered）"
		opts.Directory = true
	default:
		return "", errors.New("未知的提取来源")
	}
	if title != "" {
		opts.Title = title
	}
	if info, err := os.Stat(current); err != nil || !info.IsDir() {
		opts.DefaultPath = ""
	}
	paths, err := mygo.Dialog.Open(opts)
	if err != nil || len(paths) == 0 {
		return "", err
	}
	return paths[0], nil
}

// ExtractNonokaSource never accepts a filesystem path from the WebView.
func (s *shellService) ExtractNonokaSource(origin string, includeLocal bool) (*NonokaSourceSummary, error) {
	path, err := chooseSource(origin, "")
	if err != nil || path == "" {
		return nil, err
	}
	nonokaMu.Lock()
	defer nonokaMu.Unlock()
	docs, err := readNonokaSource(filepath.Join(os.Getenv("APPDATA"), "Nonoka X"), path, includeLocal)
	if err != nil {
		return nil, err
	}
	pkg, err := packageNonokaSource(docs, includeLocal)
	if err != nil {
		return nil, err
	}
	pendingSource = pkg
	return &pkg.summary, nil
}

func (s *shellService) DiscardNonokaSource(id string) {
	nonokaMu.Lock()
	defer nonokaMu.Unlock()
	if pendingSource != nil && pendingSource.summary.ID == id {
		pendingSource = nil
	}
}

// ReadNonokaSource is requested only when explicitly filling the merge form.
func (s *shellService) ReadNonokaSource(id string) ([]byte, error) {
	nonokaMu.Lock()
	defer nonokaMu.Unlock()
	if pendingSource == nil || pendingSource.summary.ID != id {
		return nil, errors.New("提取结果已失效，请重新提取")
	}
	return pendingSource.raw, nil
}

func (s *shellService) SaveNonokaSource(id string) (string, error) {
	data, err := s.ReadNonokaSource(id)
	if err != nil {
		return "", err
	}
	path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
		Title: "保存知识库提取包", DefaultPath: "知识库提取-" + time.Now().Format("20060102-150405") + ".zip",
		Filters: []mygo.FileFilter{{Name: "ZIP 压缩包", Extensions: []string{"zip"}}},
	})
	if err != nil || path == "" {
		return "", err
	}
	if err := saveSourceZip(path, data); err != nil {
		return "", err
	}
	if filepath.Ext(path) == "" {
		path += ".zip"
	}
	return path, nil
}

func saveSourceZip(path string, data []byte) error {
	// Windows only prompts for the exact path the user typed. If we append an
	// extension, reserve the new name exclusively to avoid overwriting a file.
	if filepath.Ext(path) == "" {
		path += ".zip"
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if errors.Is(err, os.ErrExist) {
			return errors.New("已有同名压缩包，请换个文件名")
		}
		if err != nil {
			return err
		}
		_, err = f.Write(data)
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			os.Remove(path)
		}
		return err
	}
	if !strings.EqualFold(filepath.Ext(path), ".zip") {
		return errors.New("请将提取包保存为 .zip 文件")
	}
	if err := isRegularEntry(path); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".finesub-source-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err := file.Write(data); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return renameNonokaFile(file.Name(), path)
}
