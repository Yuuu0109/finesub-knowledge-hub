package main

import (
	"archive/zip"
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"
)

// The preview and the write use the very same bytes. Only native pickers supply
// source paths. The page receives a short-lived handle, never a writable path.
type LocalKnowledgePreview struct {
	ID               string        `json:"id"`
	Base             string        `json:"base"`
	Source           string        `json:"source"`
	Target           string        `json:"target"`
	Subjects         int           `json:"subjects"`
	Added            int           `json:"added"`
	Identical        int           `json:"identical"`
	Conflicts        []string      `json:"conflicts"`
	Warnings         []string      `json:"warnings,omitempty"`
	SkippedPrivate   int           `json:"skippedPrivate"`
	Merged           int           `json:"merged"`
	ModelResolved    int           `json:"modelResolved"`
	ModelEligible    int           `json:"modelEligible"`
	PreservesHistory bool          `json:"preservesHistory"`
	History          *LocalHistory `json:"history,omitempty"`
}

type LocalConflict struct {
	Base      sourceDocument  `json:"base"`
	Incoming  sourceDocument  `json:"incoming"`
	Suggested *sourceDocument `json:"suggested,omitempty"`
	Reason    string          `json:"reason,omitempty"`
}

type localKnowledgePlan struct {
	preview    LocalKnowledgePreview
	inventory  string
	basePath   string
	inputPaths []string
	bundle     []byte
	releaseZIP []byte
	docs       []sourceDocument
	conflicts  map[string]LocalConflict
	mergeState
}

func readLocalArchive(path string) ([]byte, error) {
	if err := checkSourcePath(path); err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > nonokaMaxBundleBytes {
		return nil, errors.New("请选择不超过 128 MB 的知识库包")
	}
	raw, err := io.ReadAll(io.LimitReader(f, nonokaMaxBundleBytes+1))
	if err != nil || len(raw) > nonokaMaxBundleBytes {
		return nil, errors.New("无法读取知识库包或文件过大")
	}
	return raw, nil
}

// A native bundle can contain local-only entries in rendered/. Read its database
// through the same visibility filter and snapshot checks as a standalone file.
func readLocalZIP(raw []byte) (sourceDocuments, []byte, error) {
	var docs sourceDocuments
	reader, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil || len(reader.File) > sourceMaxFiles+4 {
		return docs, nil, errors.New("知识库 ZIP 无效或文件过多")
	}
	seen := make(map[string]bool)
	for _, f := range reader.File {
		name := strings.TrimSuffix(f.Name, "/")
		clean, err := safeZipRelative(name)
		key := strings.ToLower(name)
		if err != nil || clean != name || !filepath.IsLocal(name) || seen[key] || f.Mode()&os.ModeSymlink != 0 {
			return docs, nil, errors.New("知识库包中存在无效或重复的路径")
		}
		seen[key] = true
	}
	if seen["finesub-review-team-manifest.json"] {
		manifest, files, err := verifyNonokaBundle(raw, "")
		if err != nil {
			return docs, nil, err
		}
		if manifest.Subjects <= 0 || manifest.Schema != 6 {
			return docs, nil, errors.New("知识库为空或 Nonoka 版本不兼容")
		}
		return docs, files["knowledge.sqlite"], nil
	}
	kinds := map[string]string{}
	var total int
	for _, f := range reader.File {
		if f.FileInfo().IsDir() || f.Name == "source-manifest.json" || f.Name == "finesub-review-profile.json" {
			continue
		}
		if f.Name == "finesub-review-compat.json" {
			return docs, nil, errors.New("此版本需要专用兼容工具")
		}
		category, name, _ := strings.Cut(strings.TrimPrefix(f.Name, "rendered/"), "/")
		if (category != "common" && category != "streamer" && category != "style") ||
			strings.Contains(name, "/") || !strings.HasSuffix(name, ".md") {
			return docs, nil, fmt.Errorf("不支持包中的文件 %s，请改选知识库 ZIP 或提取包", f.Name)
		}
		data, err := readZipFileBytes(f, sourceMaxFile)
		if err != nil {
			return docs, nil, err
		}
		total += len(data)
		if total > sourceMaxBytes {
			return docs, nil, errors.New("知识文件未通过校验或超过大小上限")
		}
		docs.addMarkdown(category, name, data, kinds)
	}
	docs.setKinds(kinds)
	if seen["finesub-review-profile.json"] || (seen["common/index.md"] && seen["streamer/index.md"]) {
		docs.releaseZIP = raw
	}
	return docs, nil, nil
}

func readLocalKnowledge(appDir, path string, replace, includeLocal bool) (sourceDocuments, []byte, error) {
	label := filepath.Base(path)
	if strings.EqualFold(filepath.Ext(path), ".zip") {
		raw, err := readLocalArchive(path)
		if err != nil {
			return sourceDocuments{}, nil, err
		}
		docs, database, err := readLocalZIP(raw)
		if err != nil || database == nil {
			return docs, nil, err
		}
		tmp, err := os.MkdirTemp("", "finesub-library-")
		if err != nil {
			return sourceDocuments{}, nil, err
		}
		defer os.RemoveAll(tmp)
		path = filepath.Join(tmp, "knowledge.sqlite")
		if err := os.WriteFile(path, database, 0600); err != nil {
			return sourceDocuments{}, nil, err
		}
	}
	db, rendered, err := locateNonokaSource(path)
	if err != nil {
		return sourceDocuments{}, nil, err
	}
	if rendered != "" {
		docs, err := readRenderedSource(rendered)
		return docs, nil, err
	}
	if !replace {
		docs, err := mergeSnapshot(appDir, db, includeLocal)
		return docs, nil, err
	}
	tmp, err := os.MkdirTemp("", "finesub-snapshot-")
	if err != nil {
		return sourceDocuments{}, nil, err
	}
	defer os.RemoveAll(tmp)
	input := map[string]string{
		"operation": "snapshot", "source": db, "teamSlug": "local", "teamName": label,
	}
	if err := runNonokaAdapter(appDir, tmp, "读取知识库", input); err != nil {
		return sourceDocuments{}, nil, err
	}
	raw, err := readLocalArchive(filepath.Join(tmp, "nonoka.zip"))
	return sourceDocuments{}, raw, err
}

func (p *localKnowledgePlan) combine(appDir string, base, incoming sourceDocuments) error {
	byPath := make(map[string]int)
	p.conflicts = make(map[string]LocalConflict)
	if p.basePath == "" {
		p.releaseZIP = incoming.releaseZIP
	}
	for group, source := range []sourceDocuments{base, incoming} {
		if len(source.Documents) == 0 && (group == 1 || p.basePath != "") {
			if source.SkippedSubjects > 0 {
				return errors.New("所选知识库只有私人词条，请勾选「包含仅自己可见的内容」后重试")
			}
			return errors.New("没有可合并或替换的词条，请检查知识库内容和可见性")
		}
		p.preview.SkippedPrivate += source.SkippedSubjects + source.SkippedNodes
		seen := make(map[string]bool)
		for i, doc := range source.Documents {
			key := strings.ToLower(doc.Path)
			if seen[key] {
				return fmt.Errorf("同一知识库内出现重名词条 %s", doc.Path)
			}
			seen[key] = true
			_, name, _ := strings.Cut(doc.Path, "/")
			doc.Body = strings.ReplaceAll(doc.Body, "\r\n", "\n")
			source.Documents[i] = doc
			first, _, _ := strings.Cut(doc.Body, "\n")
			if !filepath.IsLocal(name) || strings.ContainsAny(name, "/\\:*?\"<>|\r\n\x00") ||
				strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".md") ||
				!utf8.ValidString(doc.Body) || strings.ContainsRune(doc.Body, 0) ||
				strings.TrimSpace(first) != "# "+strings.TrimSuffix(name, ".md") {
				return fmt.Errorf("词条标题与文件名不一致或内容无效：%s", doc.Path)
			}
			if index, exists := byPath[key]; exists {
				current := p.docs[index]
				if current.Path == doc.Path && current.Kind == doc.Kind && strings.TrimSpace(current.Body) == strings.TrimSpace(doc.Body) {
					p.preview.Identical++
				} else {
					p.preview.Conflicts = append(p.preview.Conflicts, current.Path)
					p.conflicts[current.Path] = LocalConflict{Base: current, Incoming: doc}
				}
				continue
			}
			if group == 1 {
				p.preview.Added++
			}
			byPath[key] = len(p.docs)
			p.docs = append(p.docs, doc)
		}
	}
	p.preview.Subjects = len(p.docs)
	if p.preview.Subjects > sourceMaxFiles {
		return errors.New("合并结果超过 2000 个词条，请分批处理")
	}
	sort.Strings(p.preview.Conflicts)
	if p.basePath != "" {
		return p.beginRound(appDir, base, incoming)
	}
	return nil
}

func prepareLocalKnowledge(appDir, target, basePath, inputPath string, includeLocal bool) (*localKnowledgePlan, error) {
	inventory, err := inventoryKnowledge(target)
	if err != nil {
		return nil, err
	}
	p := &localKnowledgePlan{basePath: basePath, inputPaths: []string{inputPath}, inventory: inventory}
	p.includeLocal = includeLocal
	p.preview = LocalKnowledgePreview{ID: rand.Text(), Target: target, Source: filepath.Base(inputPath), Conflicts: []string{}}
	var base sourceDocuments
	if basePath != "" {
		p.preview.Base = filepath.Base(basePath)
		base, _, err = readLocalKnowledge(appDir, basePath, false, includeLocal)
		if err != nil {
			return nil, fmt.Errorf("基础库：%w", err)
		}
	}
	docs, bundle, err := readLocalKnowledge(appDir, inputPath, basePath == "", includeLocal)
	if err != nil {
		return nil, err
	}
	if bundle != nil {
		manifest, _, err := verifyNonokaBundle(bundle, "")
		if err != nil || manifest.Subjects <= 0 {
			return nil, errors.New("知识库包校验失败或没有词条")
		}
		p.bundle = bundle
		p.preview.Subjects = manifest.Subjects
	} else if err := p.combine(appDir, base, docs); err != nil {
		return nil, err
	}
	return p, nil
}

func (s *shellService) PreviewLocalKnowledge(base, incoming string, includeLocal bool) (*LocalKnowledgePreview, error) {
	var basePath string
	var err error
	if base != "" {
		basePath, err = chooseSource(base, "选择基础知识库")
		if err != nil || basePath == "" {
			return nil, err
		}
	}
	inputPath, err := chooseSource(incoming, "选择要导入的知识库")
	if err != nil || inputPath == "" {
		return nil, err
	}
	nonokaMu.Lock()
	defer nonokaMu.Unlock()
	plan, err := prepareLocalKnowledge(filepath.Join(os.Getenv("APPDATA"), "Nonoka X"), effectiveNonokaDir(), basePath, inputPath, includeLocal)
	if err != nil {
		return nil, err
	}
	s.localPlan = plan
	return &plan.preview, nil
}

func (s *shellService) DiscardLocalKnowledge(id string) {
	nonokaMu.Lock()
	defer nonokaMu.Unlock()
	if s.localPlan != nil && s.localPlan.preview.ID == id {
		s.localPlan = nil
	}
}

func (s *shellService) LocalKnowledgeConflict(id, path string) (LocalConflict, error) {
	nonokaMu.Lock()
	defer nonokaMu.Unlock()
	p := s.localPlan
	if p != nil && p.preview.ID == id {
		if conflict, ok := p.conflicts[path]; ok {
			return conflict, nil
		}
	}
	return LocalConflict{}, errors.New("没有找到冲突词条，请重新预览")
}

func (p *localKnowledgePlan) selected(choices map[string]string) ([]sourceDocument, error) {
	docs := make([]sourceDocument, 0, len(p.docs))
	total := 0
	for _, doc := range p.docs {
		if conflict, ok := p.conflicts[doc.Path]; ok {
			switch choices[doc.Path] {
			case "base":
			case "incoming":
				doc = conflict.Incoming
				if doc.Path != conflict.Base.Path && p.baseDB != nil {
					// Keep the original node, including its name, when only the
					// filename's case differs on a case-insensitive filesystem.
					doc.Path = conflict.Base.Path
					title, _, _ := strings.Cut(conflict.Base.Body, "\n")
					_, rest, _ := strings.Cut(doc.Body, "\n")
					doc.Body = title + "\n" + rest
				}
			case "suggested":
				if conflict.Suggested == nil {
					return nil, fmt.Errorf("%s 没有可用的合并建议", doc.Path)
				}
				doc = *conflict.Suggested
			default:
				return nil, fmt.Errorf("请选择 %s 要保留的内容", doc.Path)
			}
		}
		total += len(doc.Body)
		if len(doc.Body) > sourceMaxFile || total > sourceMaxBytes {
			return nil, errors.New("知识库内容过大，单文件最多 2 MB，合计最多 30 MB")
		}
		docs = append(docs, doc)
	}
	return docs, nil
}

// Use the same Markdown and category indices as the existing release importer.
func (p *localKnowledgePlan) release(choices map[string]string) ([]byte, error) {
	if p.releaseZIP != nil {
		return p.releaseZIP, nil
	}
	docs, err := p.selected(choices)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	total := 0
	write := func(name, body string) error {
		total += len(body)
		if len(body) > sourceMaxFile || total > sourceMaxBytes {
			return errors.New("知识库内容过大，单文件最多 2 MB，合计最多 30 MB")
		}
		f, err := z.Create(name)
		if err != nil {
			return err
		}
		_, err = io.WriteString(f, body)
		return err
	}
	index := map[string][]string{}
	for _, doc := range docs {
		if err := write(doc.Path, doc.Body); err != nil {
			return nil, err
		}
		category, name, _ := strings.Cut(doc.Path, "/")
		title := strings.TrimSuffix(name, ".md")
		kind := ""
		if category == "common" {
			if doc.Kind == "" || strings.ContainsAny(doc.Kind, "[]|\r\n") {
				doc.Kind = "其他"
			}
			kind = " [" + doc.Kind + "]"
		}
		index[category] = append(index[category], "- "+title+kind+" | "+title+" |  | \n")
	}
	for _, category := range []string{"common", "streamer"} {
		lines := index[category]
		sort.Strings(lines)
		if err := write(category+"/index.md", strings.Join(lines, "")); err != nil {
			return nil, err
		}
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (s *shellService) SaveLocalMerge(id string, choices map[string]string) (string, error) {
	return s.saveLocalMergeFile(id, choices, false)
}

// Explicit local backup only. Even a public-only preview can be based on a
// database with private rows and history. Never use this for sharing.
func (s *shellService) SaveLocalMergeBackup(id string, choices map[string]string) (string, error) {
	return s.saveLocalMergeFile(id, choices, true)
}

func (s *shellService) saveLocalMergeFile(id string, choices map[string]string, backup bool) (string, error) {
	nonokaMu.Lock()
	p := s.localPlan
	nonokaMu.Unlock()
	if p == nil || p.preview.ID != id || p.basePath == "" {
		return "", errors.New("合并预览已失效，请重新选择")
	}
	title, prefix := "保存合并正文", "知识库合并-"
	if backup {
		title, prefix = "保存完整知识库（含私人内容和历史）", "本机完整备份-"
	}
	if _, err := p.selected(choices); err != nil {
		return "", err
	}
	path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
		Title: title, DefaultPath: prefix + time.Now().Format("20060102-150405") + ".zip",
		Filters: []mygo.FileFilter{{Name: "ZIP 压缩包", Extensions: []string{"zip"}}},
	})
	if err != nil || path == "" {
		return "", err
	}
	dest := path
	if filepath.Ext(dest) == "" {
		dest += ".zip"
	}
	for _, src := range append([]string{p.basePath}, p.inputPaths...) {
		if strings.EqualFold(dest, src) {
			return "", errors.New("请选择新文件名，以保留原知识库")
		}
	}
	var raw []byte
	if backup {
		raw, err = p.backup(filepath.Join(os.Getenv("APPDATA"), "Nonoka X"), choices)
	} else {
		raw, err = p.release(choices)
	}
	if err != nil {
		return "", err
	}
	if err := saveSourceZip(path, raw); err != nil {
		return "", err
	}
	return dest, nil
}

func (p *localKnowledgePlan) backup(appDir string, choices map[string]string) ([]byte, error) {
	if p.baseDB == nil {
		return nil, errors.New("请使用含 SQLite 的基础库创建完整备份")
	}
	raw, _, err := p.mergeBundle(appDir, defaultNonokaSlotsDir(), "本机完整备份", choices)
	if err != nil {
		return nil, err
	}
	if _, _, err := verifyNonokaBundle(raw, ""); err != nil {
		return nil, err
	}
	return raw, nil
}

func (s *shellService) ApplyLocalKnowledge(id string, choices map[string]string) (NonokaApplyResult, error) {
	nonokaMu.Lock()
	defer nonokaMu.Unlock()
	p := s.localPlan
	if p == nil || p.preview.ID != id || effectiveNonokaDir() != p.preview.Target {
		return NonokaApplyResult{}, errors.New("知识库或存放位置已更改，请重新预览")
	}
	result, err := p.apply(filepath.Join(os.Getenv("APPDATA"), "Nonoka X"), defaultNonokaSlotsDir(), choices)
	if err == nil {
		s.localPlan = nil
	}
	return result, err
}

func (p *localKnowledgePlan) apply(appDir, slotsDir string, choices map[string]string) (NonokaApplyResult, error) {
	bundle := p.bundle
	var learning *LearningSummary
	prefix, label := "local", p.preview.Source
	if p.basePath != "" {
		prefix, label = "merged", "本地合并 · "+time.Now().Format("01-02 15:04")
		var err error
		bundle, learning, err = p.mergeBundle(appDir, slotsDir, label, choices)
		if err != nil {
			return NonokaApplyResult{}, err
		}
	} else if bundle == nil {
		raw, err := p.release(choices)
		if err != nil {
			return NonokaApplyResult{}, err
		}
		input := NonokaPackageInput{Subjects: p.preview.Subjects, SHA256: sha256Hex(raw), TeamSlug: prefix, TeamName: label}
		bundle, err = buildLocalNonokaBundle(appDir, raw, input)
		if err != nil {
			return NonokaApplyResult{}, err
		}
	}
	slot := prefix + "-" + sha256Hex(bundle)[:16]
	result, err := applyNonokaBundle(p.preview.Target, slotsDir, bundle, "", slot, p.inventory)
	result.Learning = learning
	return result, err
}
