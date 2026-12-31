package main

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"finesub-knowledge-hub/mergeassets"
)

//go:embed local_merge.py
var localMergeScript []byte

type LocalHistory struct {
	Revisions int `json:"revisions"`
	Events    int `json:"events"`
	Evidence  int `json:"evidence"`
	Acks      int `json:"acks"`
}

type LearningSummary struct {
	Events     int `json:"events"`
	Evidence   int `json:"evidence"`
	Skipped    int `json:"skipped"`
	Archived   int `json:"archived"`
	Duplicates int `json:"duplicates"`
}

// Only the preview is exposed to the WebView. A round owns immutable inputs
// so retries and later sources can never change an earlier decision.
type mergeState struct {
	includeLocal     bool
	original         []sourceDocument
	baseDB           []byte
	sources          [][]byte
	sourceLabels     []string
	base, incoming   []sourceDocument
	prior            LocalKnowledgePreview
	tasks, proposals map[string]map[string]any
}

type fusionResult struct {
	Documents []sourceDocument
	Warnings  []string
	Conflicts map[string]struct {
		LocalConflict
		Task map[string]any
	}
	Added, Identical, Merged, ModelResolved int
}

func runMergeAdapter(appDir, tmp string, input map[string]any, out any) error {
	if err := os.WriteFile(filepath.Join(tmp, "local_merge.py"), localMergeScript, 0600); err != nil {
		return err
	}
	if input["operation"] != "merge_snapshot" {
		if err := os.CopyFS(tmp, mergeassets.Files); err != nil {
			return err
		}
	}
	if err := runNonokaAdapter(appDir, tmp, "合并知识库", input); err != nil {
		return err
	}
	f, err := os.Open(filepath.Join(tmp, "result.json"))
	if err != nil {
		return err
	}
	defer f.Close()
	return json.NewDecoder(f).Decode(out)
}

func mergeSnapshot(appDir, db string, includeLocal bool) (sourceDocuments, error) {
	var docs sourceDocuments
	if info, err := os.Stat(db); err != nil || info.Size() > nonokaMaxBundleBytes {
		return docs, errors.New("请选择不超过 128 MB 的知识库文件")
	}
	if strings.EqualFold(filepath.Base(db), "knowledge.sqlite") {
		if err := checkMergeRendered(filepath.Dir(db)); err != nil {
			return docs, err
		}
	}
	tmp, err := os.MkdirTemp("", "fs-")
	if err != nil {
		return docs, err
	}
	defer os.RemoveAll(tmp)
	input := map[string]any{"operation": "merge_snapshot", "source": db, "includeLocal": includeLocal}
	if err = runMergeAdapter(appDir, tmp, input, &docs); err != nil {
		return docs, err
	}
	docs.snapshot, err = readLocalArchive(filepath.Join(tmp, "knowledge", "knowledge.sqlite"))
	return docs, err
}

// Compare only known Markdown paths. The manifest itself never dictates a
// filesystem path to open, and the original rendered files are never rewritten.
func checkMergeRendered(root string) error {
	dir := filepath.Join(root, "rendered")
	path := filepath.Join(dir, ".manifest.json")
	if err := checkSourcePath(dir); err != nil {
		return err
	}
	if err := isRegularEntry(path); err != nil {
		return err
	}
	docs, err := readRenderedSource(dir)
	if err != nil || len(docs.Documents) == 0 {
		return err
	}
	raw, err := readLocalArchive(path)
	var manifest struct {
		Files map[string]struct{ SHA256 string }
	}
	if err != nil || json.Unmarshal(raw, &manifest) != nil {
		return errors.New("无法核对 rendered 目录的修改记录，请先在 Nonoka X 中检查")
	}
	for _, doc := range docs.Documents {
		if manifest.Files[doc.Path].SHA256 != sha256Hex([]byte(strings.ReplaceAll(doc.Body, "\r\n", "\n"))) {
			return fmt.Errorf("%s 有尚未收录的修改，请先在 Nonoka X 中处理后再合并", doc.Path)
		}
	}
	return nil
}

func (p *localKnowledgePlan) beginRound(appDir string, base, incoming sourceDocuments) error {
	if p.original == nil {
		p.baseDB, p.original = base.snapshot, base.Documents
		p.preview.History = base.History
		p.preview.PreservesHistory = p.baseDB != nil
	}
	if p.includeLocal && incoming.snapshot != nil {
		total := len(incoming.snapshot)
		for _, db := range p.sources {
			total += len(db)
		}
		if total > nonokaMaxBundleBytes {
			return errors.New("本次导入的学习记录来源合计超过 128 MB，请分批合并")
		}
		p.sources = append(slices.Clone(p.sources), incoming.snapshot)
		p.sourceLabels = append(slices.Clone(p.sourceLabels), filepath.Base(p.inputPaths[len(p.inputPaths)-1]))
	}
	p.base, p.incoming = base.Documents, incoming.Documents
	p.proposals = make(map[string]map[string]any)
	p.tasks = nil
	p.preview.ModelEligible = 0
	// Keep offline text-only ZIP export usable on PCs without Nonoka. Never
	// downgrade a database or a failed native merge to a text replacement.
	if _, err := nonokaPython(appDir); err != nil && p.baseDB == nil && incoming.snapshot == nil {
		p.preview.Added += p.prior.Added
		p.preview.Identical += p.prior.Identical
		return nil
	}
	return p.fuse(appDir)
}

// Visibility flags are already applied when reading SQLite. Raw Markdown may
// still contain renderer comments, previous human versions or private fields.
func modelSafe(doc sourceDocument) bool {
	_, hidden, err := cleanSourceText(doc.Body)
	return err == nil && hidden == 0 && !strings.Contains(doc.Body, "<!--")
}

func (p *localKnowledgePlan) fuse(appDir string) error {
	tmp, err := os.MkdirTemp("", "fs-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	request := map[string]any{"operation": "merge_plan", "base": p.base, "incoming": p.incoming, "proposals": p.proposals}
	var result fusionResult
	if err := runMergeAdapter(appDir, tmp, request, &result); err != nil {
		return err
	}
	if len(result.Documents) != p.preview.Subjects || len(result.Conflicts)+result.Added+result.Identical+result.Merged+result.ModelResolved != len(p.incoming) {
		return errors.New("合并数量与输入不符，已停止")
	}
	p.docs = result.Documents
	p.preview.Warnings = append(slices.Clone(p.prior.Warnings), result.Warnings...)
	p.tasks = make(map[string]map[string]any)
	p.conflicts = make(map[string]LocalConflict)
	p.preview.Conflicts = []string{}
	for path, conflict := range result.Conflicts {
		p.conflicts[path] = conflict.LocalConflict
		p.preview.Conflicts = append(p.preview.Conflicts, path)
		if !p.includeLocal && conflict.Task != nil && modelSafe(conflict.Base) && modelSafe(conflict.Incoming) {
			p.tasks[path] = conflict.Task
		}
	}
	sort.Strings(p.preview.Conflicts)
	p.preview.Added = p.prior.Added + result.Added
	p.preview.Identical = p.prior.Identical + result.Identical
	p.preview.Merged = p.prior.Merged + result.Merged
	p.preview.ModelResolved = p.prior.ModelResolved + result.ModelResolved
	p.preview.ModelEligible = len(p.tasks)
	return nil
}

func (p *localKnowledgePlan) mergeBundle(appDir, slotsDir, label string, choices map[string]string) ([]byte, *LearningSummary, error) {
	docs, err := p.selected(choices)
	if err != nil {
		return nil, nil, err
	}
	tmp, err := os.MkdirTemp("", "fs-")
	if err != nil {
		return nil, nil, err
	}
	defer os.RemoveAll(tmp)
	previous := []sourceDocument{}
	if p.baseDB != nil {
		if err := os.WriteFile(filepath.Join(tmp, "base.sqlite"), p.baseDB, 0600); err != nil {
			return nil, nil, err
		}
		previous = p.original
	}
	for i, db := range p.sources {
		dir := filepath.Join(tmp, fmt.Sprint(i))
		if err := os.Mkdir(dir, 0700); err != nil {
			return nil, nil, err
		}
		if err := os.WriteFile(filepath.Join(dir, "knowledge.sqlite"), db, 0600); err != nil {
			return nil, nil, err
		}
	}
	input := map[string]any{"operation": "merge_apply", "teamName": label, "teamSlug": "merged", "source": "local",
		"hasBase": p.baseDB != nil, "previous": previous, "documents": docs, "includeLocal": p.includeLocal, "sources": len(p.sources),
		"sourceLabels": p.sourceLabels}
	var learning LearningSummary
	if err := runMergeAdapter(appDir, tmp, input, &learning); err != nil {
		return nil, nil, err
	}
	raw, err := readLocalArchive(filepath.Join(tmp, "nonoka.zip"))
	if err != nil || len(p.sources) == 0 {
		return raw, nil, err
	}
	if _, _, err := verifyNonokaBundle(raw, ""); err != nil {
		return nil, nil, err
	}
	if err := storeLearningArchives(slotsDir, filepath.Join(tmp, "archives"), p.sources); err != nil {
		return nil, nil, fmt.Errorf("无法完整保存学习归档，已停止合并：%w", err)
	}
	return raw, &learning, nil
}

func (s *shellService) AppendLocalMerge(id string, choices map[string]string, incoming string) (*LocalKnowledgePreview, error) {
	path, err := chooseSource(incoming, "继续合入知识库")
	if err != nil || path == "" {
		return nil, err
	}
	nonokaMu.Lock()
	defer nonokaMu.Unlock()
	p := s.localPlan
	if p == nil || p.preview.ID != id || p.basePath == "" || p.preview.Target != effectiveNonokaDir() {
		return nil, errors.New("合并预览已失效，请重新选择")
	}
	next, err := p.appendSource(filepath.Join(os.Getenv("APPDATA"), "Nonoka X"), choices, path)
	if err != nil {
		return nil, err
	}
	s.localPlan = next
	return &next.preview, nil
}

func (p *localKnowledgePlan) appendSource(appDir string, choices map[string]string, path string) (*localKnowledgePlan, error) {
	selected, err := p.selected(choices)
	if err != nil {
		return nil, err
	}
	docs, _, err := readLocalKnowledge(appDir, path, false, p.includeLocal)
	if err != nil {
		return nil, err
	}
	next := *p
	next.prior = p.preview
	next.inputPaths = append(slices.Clone(p.inputPaths), path)
	next.preview.ID = rand.Text()
	next.preview.Source += " ＋ " + filepath.Base(path)
	next.docs = nil
	next.preview.Conflicts = []string{}
	next.preview.Added, next.preview.Identical = 0, 0
	if err := next.combine(appDir, sourceDocuments{Documents: selected}, docs); err != nil {
		return nil, err
	}
	return &next, nil
}

// The team update is a verified published text package. Personal history and
// merge decisions stay on the machine and never enter the download request.
func (s *shellService) PreviewTeamMerge(server string, input NonokaPackageInput, includeLocal bool) (*LocalKnowledgePreview, error) {
	file := "download"
	if input.Independent {
		file = "package"
	}
	raw, err := s.downloadReleaseFile(server, input.ReleaseID, file, input.SHA256)
	if err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp("", "fs-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	path := filepath.Join(tmp, "team.zip")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		return nil, err
	}
	nonokaMu.Lock()
	defer nonokaMu.Unlock()
	target := effectiveNonokaDir()
	p, err := prepareLocalKnowledge(filepath.Join(os.Getenv("APPDATA"), "Nonoka X"), target, target, path, includeLocal)
	if err != nil {
		return nil, err
	}
	if input.Subjects <= 0 || len(p.incoming) != input.Subjects {
		return nil, errors.New("团队版本词条数量与发布记录不符")
	}
	p.preview.Source = "团队版本 " + input.ReleaseName
	s.localPlan = p
	return &p.preview, nil
}

func (s *shellService) ResolveLocalMerge(id string) (*LocalKnowledgePreview, error) {
	nonokaMu.Lock()
	p := s.localPlan
	nonokaMu.Unlock()
	if p == nil || p.preview.ID != id || p.includeLocal || len(p.tasks) == 0 {
		return nil, errors.New("当前预览没有可交给模型处理的分歧")
	}
	localConfigMu.Lock()
	cfg, err := loadLocalConfigLocked()
	localConfigMu.Unlock()
	if err != nil {
		return nil, err
	}
	invoker, err := buildLLMInvoker(cfg.LLM, false)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	next, err := p.resolve(ctx, filepath.Join(os.Getenv("APPDATA"), "Nonoka X"), invoker)
	if err != nil {
		return nil, err
	}
	nonokaMu.Lock()
	defer nonokaMu.Unlock()
	if s.localPlan != p || effectiveNonokaDir() != p.preview.Target {
		return nil, errors.New("知识库已变化，请重新预览")
	}
	s.localPlan = next
	return &next.preview, nil
}

func (p *localKnowledgePlan) resolve(ctx context.Context, appDir string, invoker llmInvoker) (*localKnowledgePlan, error) {
	if p.includeLocal || len(p.tasks) == 0 {
		return nil, errors.New("当前预览不允许使用模型")
	}
	next := *p
	next.preview.ID = rand.Text()
	next.proposals = maps.Clone(p.proposals)
	for _, path := range p.preview.Conflicts {
		if task := p.tasks[path]; task != nil {
			proposal, _, err := invoker.Invoke(ctx, task, nil)
			if err != nil {
				return nil, fmt.Errorf("模型处理 %s 失败：%w", path, err)
			}
			next.proposals[path] = proposal
		}
	}
	if err := next.fuse(appDir); err != nil {
		return nil, err
	}
	return &next, nil
}
