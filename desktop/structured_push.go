package main

import (
	"context"
	"crypto/rand"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

// Use the unmodified upstream exchange implementation even in the trimmed
// Nonoka distribution. The Python bridge verifies its pinned digest on load.
//
//go:embed share_push.py share_mapping.py share_bridge.py third_party/finesub/*
var pushAssets embed.FS

type PushEntry struct {
	Key      string `json:"key"`
	Title    string `json:"title"`
	Category string `json:"category"`
}
type PushList struct {
	ID              string      `json:"id"`
	Entries         []PushEntry `json:"entries"`
	SkippedSubjects int         `json:"skippedSubjects"`
	SkippedNodes    int         `json:"skippedNodes"`
	SkippedLegacy   int         `json:"skippedLegacy"`
}
type ReceiptResult struct {
	Nodes     int  `json:"nodes"`
	Items     int  `json:"items"`
	Changed   int  `json:"changed"`
	Unchanged bool `json:"unchanged"`
}

type pushPackage struct {
	Title, Category string
	Bundle          json.RawMessage
	Local           map[string]any
}

type structuredPlan struct {
	id, scope, inventory string
	entries              map[string]pushPackage
}

func runPushBridge(tmp string, input map[string]any, result any) error {
	for _, path := range []string{"share_push.py", "share_mapping.py", "share_bridge.py", "third_party/finesub/exchange.py"} {
		data, err := pushAssets.ReadFile(path)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(tmp, filepath.Base(path)), data, 0600); err != nil {
			return err
		}
	}
	app := localEditorAppDirOverride
	if app == "" {
		app = filepath.Join(os.Getenv("APPDATA"), "Nonoka X")
	}
	if err := runNonokaAdapter(app, tmp, "处理结构化投稿", input); err != nil {
		return err
	}
	f, err := os.Open(filepath.Join(tmp, "result.json"))
	if err != nil {
		return err
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || st.Size() > nonokaMaxBundleBytes {
		return errors.New("结构化投稿太大，请分批整理知识库")
	}
	return json.NewDecoder(f).Decode(result)
}

// A visibility change committed into the WAL after the picker opened must
// invalidate the selection even if SQLite hasn't checkpointed it yet.
func pushInventory(lib localEditorLibrary) (string, error) {
	inv, err := inventoryKnowledge(lib.dir)
	if err != nil {
		return "", err
	}
	for _, ext := range []string{"-wal", "-journal"} {
		name := filepath.Join(lib.dir, "knowledge.sqlite"+ext)
		if _, err := os.Lstat(name); errors.Is(err, os.ErrNotExist) {
			continue
		}
		digest, err := archiveDigest(name)
		if err != nil {
			return "", err
		}
		// A read-only snapshot can create an empty WAL in an idle store.
		// It contains no database changes and is equivalent to no WAL.
		if digest != sha256Hex(nil) {
			inv += ext + digest
		}
	}
	return inv, nil
}

func (s *shellService) ListStructuredPush() (PushList, error) {
	nonokaMu.Lock()
	defer nonokaMu.Unlock()
	s.pushPlan = nil
	var list PushList
	lib, err := currentEditorLibrary()
	if err != nil {
		return list, err
	}
	if err := checkMergeRendered(lib.dir); err != nil {
		return list, err
	}
	inv, err := pushInventory(lib)
	if err != nil {
		return list, err
	}
	tmp, err := os.MkdirTemp("", "fs-push-")
	if err != nil {
		return list, err
	}
	defer os.RemoveAll(tmp)
	var raw struct {
		Packages []pushPackage
		Subjects int `json:"skipped_subjects"`
		Nodes    int `json:"skipped_nodes"`
		Legacy   int `json:"skipped_legacy"`
	}
	if err := runPushBridge(tmp, map[string]any{"operation": "push_list", "source": filepath.Join(lib.dir, "knowledge.sqlite")}, &raw); err != nil {
		return list, err
	}
	list = PushList{ID: rand.Text(), Entries: []PushEntry{}, SkippedSubjects: raw.Subjects, SkippedNodes: raw.Nodes, SkippedLegacy: raw.Legacy}
	plan := &structuredPlan{id: list.ID, scope: lib.scope, inventory: inv, entries: map[string]pushPackage{}}
	for _, pkg := range raw.Packages {
		token := rand.Text()
		list.Entries = append(list.Entries, PushEntry{Key: token, Title: pkg.Title, Category: pkg.Category})
		plan.entries[token] = pkg
	}
	s.pushPlan = plan
	return list, nil
}

func (s *shellService) DiscardStructuredPush(id string) {
	nonokaMu.Lock()
	defer nonokaMu.Unlock()
	if s.pushPlan != nil && s.pushPlan.id == id {
		s.pushPlan = nil
	}
}

type pushOwner struct{ origin, team, user string }

func (o pushOwner) ledger(slots, key string) string {
	scope := sha256Hex([]byte(o.origin + "\x00" + o.team + "\x00" + o.user))
	return filepath.Join(slots, "share-pushes", scope, sha256Hex([]byte(key))+".json")
}

func (s *shellService) authenticatedMember(ctx context.Context, server string) (pushOwner, error) {
	origin, err := validateReviewServerOrigin(server)
	if err != nil {
		return pushOwner{}, err
	}
	if s.client == nil {
		return pushOwner{}, errors.New("请先登录团队知识库")
	}
	me, err := reviewAPICall(ctx, s.client, origin, "", http.MethodGet, "/auth/me", nil)
	if err != nil {
		return pushOwner{}, err
	}
	team, _ := me["team"].(map[string]any)
	user, _ := me["user"].(map[string]any)
	t, _ := team["id"].(string)
	u, _ := user["id"].(string)
	if me["account"] != true || t == "" || u == "" {
		return pushOwner{}, errors.New("无法确认当前投稿身份")
	}
	return pushOwner{origin, t, u}, nil
}

// Persist the private handle ledger before handing any selected wire bundles
// to the page. Retries of this preview retain exactly the same idempotency keys.
func (s *shellService) ReadStructuredPush(id string, keys []string, server, teamID, userID string) (string, error) {
	if len(keys) == 0 || len(keys) > sourceMaxFiles {
		return "", errors.New("请选择 1 至 2000 个词条")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	owner, err := s.authenticatedMember(ctx, server)
	if err != nil {
		return "", err
	}
	if owner.team != teamID || owner.user != userID {
		return "", errors.New("团队或身份已变化，请重新选择")
	}
	nonokaMu.Lock()
	defer nonokaMu.Unlock()
	plan := s.pushPlan
	lib, err := currentEditorLibrary()
	if err != nil {
		return "", err
	}
	if plan == nil || plan.id != id || plan.scope != lib.scope {
		return "", errors.New("本机词条选择已过期")
	}
	if inv, err := pushInventory(lib); err != nil || inv != plan.inventory {
		return "", errors.New("知识库已有修改，请重新选择公开词条")
	}
	selected := map[string]bool{}
	bundles := make([]json.RawMessage, 0, len(keys))
	for _, key := range keys {
		pkg, ok := plan.entries[key]
		if !ok || selected[key] {
			return "", errors.New("词条选择无效或重复")
		}
		selected[key] = true
		bundles = append(bundles, pkg.Bundle)
	}
	payload, err := json.Marshal(bundles)
	if err != nil || len(payload) > sourceMaxBytes {
		return "", errors.New("投稿超过 30 MB，请减少词条数量")
	}
	for _, key := range keys {
		record := plan.entries[key].Local
		pushKey, _ := record["idempotency_key"].(string)
		if pushKey == "" {
			return "", errors.New("缺少原生投稿标识")
		}
		record["team_id"], record["user_id"] = owner.team, owner.user
		path := owner.ledger(lib.slots, pushKey)
		if err := checkSourcePath(path); err != nil {
			return "", err
		}
		data, err := json.Marshal(record)
		if err != nil {
			return "", err
		}
		if err := writePrivateFile(path, data); err != nil {
			return "", err
		}
	}
	return string(payload), nil
}

var pushIDPattern = regexp.MustCompile("^[0-9a-f]{32}$")

func (s *shellService) BindStructuredReceipt(server, pushID string) (ReceiptResult, error) {
	var result ReceiptResult
	if !pushIDPattern.MatchString(pushID) {
		return result, errors.New("投稿编号无效")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	owner, err := s.authenticatedMember(ctx, server)
	if err != nil {
		return result, err
	}
	info, err := reviewAPICall(ctx, s.client, owner.origin, "", http.MethodGet, "/contributions/receipts/"+pushID, nil)
	if err != nil {
		return result, err
	}
	receipt, _ := info["receipt"].(map[string]any)
	key, _ := info["idempotency_key"].(string)
	corpus, _ := info["corpus_id"].(string)
	if info["id"] != pushID || info["team_id"] != owner.team || info["user_id"] != owner.user || info["status"] != "published" || key == "" || corpus == "" ||
		receipt["idempotency_key"] != key || receipt["team_id"] != owner.team || receipt["corpus_id"] != corpus {
		return result, errors.New("未取得本人在当前团队的正式回执")
	}
	for _, field := range []string{"digest", "release_id", "revision_id"} {
		value, _ := info[field].(string)
		if value == "" || receipt[field] != value {
			return result, errors.New("回执与发布记录不符")
		}
	}
	nonokaMu.Lock()
	defer nonokaMu.Unlock()
	lib, err := currentEditorLibrary()
	if err != nil {
		return result, err
	}
	path := owner.ledger(lib.slots, key)
	if err := checkSourcePath(path); err != nil {
		return result, err
	}
	raw, err := os.ReadFile(path)
	var record map[string]any
	if err != nil || json.Unmarshal(raw, &record) != nil || record["user_id"] != owner.user || record["team_id"] != owner.team || record["idempotency_key"] != key {
		return result, errors.New("未找到此账号的本机投稿记录，请使用原投稿电脑和身份")
	}
	if err := checkNonokaIdle(lib.dir); err != nil {
		return result, err
	}
	if err := checkMergeRendered(lib.dir); err != nil {
		return result, err
	}
	before, err := inventoryKnowledge(lib.dir)
	if err != nil {
		return result, err
	}
	tmp, err := os.MkdirTemp("", "fs-bind-")
	if err != nil {
		return result, err
	}
	defer os.RemoveAll(tmp)
	request := map[string]any{"operation": "push_bind", "source": filepath.Join(lib.dir, "knowledge.sqlite"),
		"team": owner.team, "corpus": corpus, "receipt": receipt, "local": record}
	var summary struct {
		Nodes, Items, Changed int
		Replayed              bool
	}
	if err := runPushBridge(tmp, request, &summary); err != nil {
		return result, err
	}
	result = ReceiptResult{Nodes: summary.Nodes, Items: summary.Items, Changed: summary.Changed, Unchanged: summary.Replayed}
	if result.Unchanged {
		return result, nil
	}
	bundle, err := readLocalArchive(filepath.Join(tmp, "nonoka.zip"))
	if err != nil {
		return ReceiptResult{}, err
	}
	if _, err := applyNonokaBundle(lib.dir, lib.slots, bundle, "", "merged-"+sha256Hex(bundle)[:16], before); err != nil {
		return ReceiptResult{}, fmt.Errorf("回执尚未应用：%w", err)
	}
	s.localPlan, s.pushPlan = nil, nil
	return result, nil
}
