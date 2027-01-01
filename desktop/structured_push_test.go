package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStructuredPushRequiresAccount(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/api/auth/me" {
			t.Errorf("unexpected request: %v", req.URL)
		}
		_, _ = w.Write([]byte(`{"account":false,"team":{"id":"team"},"user":{"id":"user"}}`))
	}))
	defer server.Close()
	s := &shellService{client: server.Client()}
	if _, err := s.authenticatedMember(context.Background(), server.URL); err == nil {
		t.Fatal("accepted a session without an account")
	}
}

func TestStructuredPushNativeRoundTrip(t *testing.T) {
	app, work := nativeEditorFixture(t)
	root := filepath.Dir(work)
	python, err := nonokaPython(app)
	if err != nil {
		t.Fatal(err)
	}
	writeLocalFixture(t, root, "nonoka_import.py", []byte(nonokaImportScript))
	// Use the installed interpreter with only a disposable home and synthetic store.
	run := func(script string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		code := `import sys
from pathlib import Path
sys.path.insert(0, str(Path.cwd()))
from nonoka_import import load_engine
load_engine(Path(sys.argv[1]))
from finesub.llm.knowledge.node.repo import KnowledgeRepo
from finesub.llm.knowledge.node.signals import book_event
work = Path(sys.argv[2])
repo = KnowledgeRepo.open(work, auto_import=False)
` + script + "\nKnowledgeRepo.forget(work)\n"
		args := []string{"-B", "-I", "-X", "utf8", "-c", code, filepath.Join(app, "app-resources"), work}
		env := []string{"SystemRoot=" + os.Getenv("SystemRoot"), "WINDIR=" + os.Getenv("WINDIR")}
		for _, key := range []string{"HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "TEMP", "TMP"} {
			env = append(env, key+"="+root)
		}
		exit, stdout, stderr, err := runCommandTree(ctx, python, args, root, env, "")
		if exit != 0 || err != nil {
			t.Fatalf("native store: %v, %s %s", err, stdout, stderr)
		}
	}
	run(`
with repo.store.begin('import') as tx:
    for key, name in [('subject', '蓝舟'), ('second', '未勾选'), ('private', '私人资料')]:
        tx.create_node(key, 'subject', dict(surface=name, category='common', intro='合成简介。',
            entry_type='其他', section_order=['背景']), visibility='local' if key == 'private' else 'shareable')
    tx.create_node('row', 'note', dict(text='海边'), visibility='shareable')
    tx.create_membership('edge', 'subject', 'row', '背景', 0)
    tx.create_item('alias', 'subject', 'aliases', '小舟')
book_event(repo.store, dict(kind='exposed', subject_id='subject', node_id='row',
    task_id='only-local', rev=repo.rev, algo_version='demo'))
repo.refresh_rendered()
`)
	if effectiveNonokaDir() != work {
		t.Fatal("expected a temporary working copy")
	}
	const pushID = "0123456789abcdef0123456789abcdef"
	const team, user = "team-1", "member-1"
	var reply []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet || req.ContentLength != 0 {
			t.Error("unexpected upload")
			http.Error(w, "unexpected upload", 400)
			return
		}
		switch req.URL.Path {
		case "/api/auth/me":
			_ = json.NewEncoder(w).Encode(map[string]any{"account": true, "team": map[string]string{"id": team}, "user": map[string]string{"id": user}})
		case "/api/contributions/receipts/" + pushID:
			_, _ = w.Write(reply)
		default:
			http.NotFound(w, req)
		}
	}))
	defer server.Close()
	shell := &shellService{client: server.Client()}
	before := editorInventory(t, work)
	list, err := shell.ListStructuredPush()
	if err != nil || len(list.Entries) != 2 || list.SkippedSubjects != 1 {
		t.Fatalf("picker: %+v %v", list, err)
	}
	var key string
	for _, row := range list.Entries {
		if row.Title == "蓝舟" {
			key = row.Key
		}
	}
	read := func(username string, keys ...string) (string, error) {
		return shell.ReadStructuredPush(list.ID, keys, server.URL, team, username)
	}
	if _, err := read("member-2", key); err == nil {
		t.Fatal("accepted a changed account")
	}
	if _, err := read(user, key, key); err == nil {
		t.Fatal("accepted duplicate selection")
	}
	body, err := read(user, key)
	if err != nil {
		t.Fatal(err)
	}
	again, err := read(user, key)
	if err != nil || again != body || editorInventory(t, work) != before {
		t.Fatal("preview is not stable or changed the source", err)
	}
	for _, hidden := range []string{"私人资料", "未勾选", "only-local", "handle_map", "source_id", "value_hashes"} {
		if strings.Contains(body, hidden) {
			t.Fatalf("leaked %s", hidden)
		}
	}
	var bundles []map[string]any
	if json.Unmarshal([]byte(body), &bundles) != nil || len(bundles) != 1 || !strings.Contains(body, "蓝舟") {
		t.Fatal("expected a single official bundle")
	}
	id := bundles[0]["idempotency_key"].(string)
	owner := pushOwner{server.URL, team, user}
	raw, err := os.ReadFile(owner.ledger(nonokaSlotsDirOv, id))
	var ledger map[string]any
	if err != nil || json.Unmarshal(raw, &ledger) != nil || strings.Contains(string(raw), "海边") {
		t.Fatal("missing or non-private ledger", err)
	}
	receipt := map[string]any{"team_id": team, "corpus_id": "corpus01", "queue_id": 1, "server_rev": 1,
		"release_id": "release-1", "revision_id": "revision-1", "status": "published", "digest": ledger["bundle_digest"],
		"base_rev": ledger["base_rev"], "idempotency_key": id, "assigned": map[string]string{"n1": "subject1", "n2": "row1", "i1": "alias1"}}
	info := map[string]any{"id": pushID, "user_id": "other", "receipt": receipt}
	for field, value := range receipt {
		if field != "assigned" {
			info[field] = value
		}
	}
	reply, _ = json.Marshal(info)
	if _, err := shell.BindStructuredReceipt(server.URL, pushID); err == nil || editorInventory(t, work) != before {
		t.Fatal("accepted someone else's receipt")
	}
	info["user_id"] = user
	reply, _ = json.Marshal(info)
	run(`
with repo.store.begin('user') as tx:
    tx.update_node('row', payload={'text':'北岸'})
repo.refresh_rendered()
`)
	if _, err := read(user, key); err == nil {
		t.Fatal("an old selection survived a local edit")
	}
	result, err := shell.BindStructuredReceipt(server.URL, pushID)
	if err != nil || result.Nodes != 2 || result.Items != 1 || result.Changed != 1 || result.Unchanged {
		t.Fatalf("bind: %+v %v", result, err)
	}
	bound := editorInventory(t, work)
	replayed, err := shell.BindStructuredReceipt(server.URL, pushID)
	if err != nil || !replayed.Unchanged || editorInventory(t, work) != bound {
		t.Fatal("replay changed the library", replayed, err)
	}
	run(`
assert repo.store.node('subject').canonical_id == 'subject1'
assert repo.store.node('row').payload['text'] == '北岸'
assert repo.store.node('private').canonical_id is None
assert repo.store.conn.execute('SELECT task_id FROM events').fetchone()[0] == 'only-local'
`)
}
