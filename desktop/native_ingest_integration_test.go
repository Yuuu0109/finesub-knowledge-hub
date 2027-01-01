package main

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// REVIEW_TEST_PYTHON is a Python executable with backend/requirements.txt.
// The server uses a private database, synthetic account and ephemeral loopback
// port. Only stdin can trigger the worker. Never use an existing server here.
const ingestTestService = `
import os, socket, sys, threading, time, uvicorn
from pathlib import Path
os.environ['REVIEW_DATA_DIR'] = sys.argv[1]
os.environ['DATABASE_URL'] = 'sqlite:///' + (Path(sys.argv[1]) / 'integration.db').as_posix()
os.environ['COOKIE_SECURE'] = 'false'
from app.db import DEFAULT_TEAM_ID, Session, TeamAdmin, User, init_db
from app.main import app
from app.security import hash_password
from app.worker import run_once
init_db()
with Session.begin() as db:
    admin = User(username='fixture', name='测试管理员', role='admin', password=hash_password(input()))
    db.add(admin)
    db.flush()
    db.add(TeamAdmin(team_id=DEFAULT_TEAM_ID, user_id=admin.id))
sock = socket.socket()
sock.bind(('127.0.0.1', 0))
server = uvicorn.Server(uvicorn.Config(app, access_log=False, log_level='error'))
thread = threading.Thread(target=server.run, kwargs={'sockets':[sock]}, daemon=True)
thread.start()
while thread.is_alive() and not server.started:
    time.sleep(0.01)
if not server.started:
    raise RuntimeError('test service failed to start')
print(sock.getsockname()[1])
try:
    for line in sys.stdin:
        if line.strip() == 'work':
            print('ok' if run_once() else 'idle')
finally:
    server.should_exit = True
    thread.join(timeout=3)
`

func isolatedIngestApp(t *testing.T) (*nativeApp, func()) {
	t.Helper()
	py := os.Getenv("REVIEW_TEST_PYTHON")
	if py == "" {
		t.Skip("set REVIEW_TEST_PYTHON to use the isolated FastAPI server and worker")
	}
	root := t.TempDir()
	old := localConfigDir
	localConfigDir = filepath.Join(root, "profile")
	t.Cleanup(func() { localConfigDir = old })
	t.Setenv("APPDATA", root)
	t.Setenv("LOCALAPPDATA", root)
	cmd := newCLICommand(py, []string{"-B", "-u", "-X", "utf8", "-c", ingestTestService, root})
	cmd.Dir = "../backend"
	// The invalid ZIP case intentionally makes the worker log an error.
	var serviceLog bytes.Buffer
	cmd.Stderr = &serviceLog
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	kill, release, err := startCommandTree(cmd)
	if err != nil {
		t.Fatal(err)
	}
	timeoutDone := make(chan struct{})
	timeout := time.AfterFunc(90*time.Second, func() { kill(); close(timeoutDone) })
	t.Cleanup(func() {
		_ = stdin.Close()
		if err := cmd.Wait(); err != nil {
			t.Errorf("isolated API shutdown: %v", err)
		}
		if !timeout.Stop() {
			<-timeoutDone
		}
		release()
		if t.Failed() && serviceLog.Len() > 0 {
			t.Log(serviceLog.String())
		}
	})
	password := rand.Text()
	if _, err := fmt.Fprintln(stdin, password); err != nil {
		t.Fatal(err)
	}
	output := bufio.NewScanner(stdout)
	if !output.Scan() {
		t.Fatalf("test service failed to start: %v", output.Err())
	}
	port, err := strconv.Atoi(output.Text())
	if err != nil || port <= 0 {
		t.Fatal("missing server port")
	}
	client, err := newReviewClient()
	if err != nil {
		t.Fatal(err)
	}
	client.Timeout = 8 * time.Second
	a := newNativeApp(&shellService{client: client})
	t.Cleanup(a.cancel)
	a.api.server = fmt.Sprintf("http://127.0.0.1:%d", port)
	var session object
	if err := a.api.call("POST", "/auth/sign-in", object{"username": "fixture", "password": password}, &session); err != nil {
		t.Fatal(err)
	}
	a.user, a.team = obj(session, "user"), obj(session, "team")
	a.setCSRF(str(session, "csrf"))
	if !a.admin() || a.team == nil {
		t.Fatal("expected team admin")
	}
	if err := a.api.call("GET", "/settings", nil, &a.settings); err != nil {
		t.Fatal(err)
	}
	return a, func() {
		t.Helper()
		if _, err := io.WriteString(stdin, "work\n"); err != nil {
			t.Fatal(err)
		}
		if !output.Scan() || output.Text() != "ok" {
			t.Fatalf("expected worker to process queued job, got %q", output.Text())
		}
	}
}

func TestIngestFastAPIWorker(t *testing.T) {
	a, work := isolatedIngestApp(t)
	a.goTo("imports")
	tt := ui.NewTester(a.view, 1120, 812)
	click := func(name string) {
		t.Helper()
		if err := tt.Click(name); err != nil {
			t.Fatalf("click %q: %v, %q, %v", name, err, a.message, tt.Texts())
		}
	}
	file := filepath.Join(t.TempDir(), "测试词条.md")
	body := "# 测试词条\n用于校对的词条。\n\n## 档案\n本名: 测试词条\n类型: 梗\n\n## 用法\n- 出自测试节目。\n"
	if err := os.WriteFile(file, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	click("上传待审核知识")
	a.ingestImportFiles([]string{file})
	tt.Frame()
	click("上传并预检")
	batch := &a.ingest.batch
	if str(batch.active, "status") != "queued" {
		t.Fatalf("upload did not queue: %s %v", a.message, batch.active)
	}
	work()
	a.pollIngest()
	tt.Frame()
	if str(batch.active, "status") != "preview" || len(batch.chosen) != 1 {
		t.Fatalf("worker preview: %s %v", a.message, batch.active)
	}
	click("预览")
	if !strings.Contains(strings.Join(ingestStrings(batch.preview["diff"]), "\n"), "测试词条") {
		t.Fatal("missing preview diff")
	}
	click("返回批次")
	click("导入待审")
	click("确认")
	if str(batch.active, "status") != "confirmed" {
		t.Fatalf("confirmation failed: %s %v", a.message, batch.active)
	}
	var entries object
	if err := a.api.call("GET", "/entries?batch_id="+str(batch.active, "id"), nil, &entries); err != nil {
		t.Fatal(err)
	}
	items := rows(entries, "items")
	if len(items) != 1 || str(items[0], "status") != "pending" || str(items[0], "path") != "common/测试词条.md" {
		t.Fatalf("wrong pending entries: %v", items)
	}

	click("多源汇总")
	click("任务名称")
	tt.Type("汇总验证")
	click("新建")
	m := &a.ingest.merge
	if str(m.session, "id") == "" {
		t.Fatalf("missing merge session: %s", a.message)
	}
	m.pickSource(uploadFile{Field: "file", Name: "候选.md", Data: []byte("# 候选\n新词条。\n\n## 档案\n- [本名] 候选\n")})
	tt.Frame()
	click("上传到团队")
	if len(m.units) != 1 || str(m.units[0], "target_path") != "common/候选.md" {
		t.Fatalf("source not indexed: %s %v", a.message, m.units)
	}
	click("查看 / 编辑")
	if m.draft == "" {
		t.Fatal("empty deterministic draft")
	}
	click("保存并确认")
	click("提交审核（1）")
	click("确认")
	if len(m.units) != 1 || str(m.units[0], "status") != "committed" {
		t.Fatalf("commit not reflected: %s %v", a.message, m.units)
	}

	click("提交改动")
	s := &a.ingest.submission
	s.files = ingestFiles{files: []uploadFile{{Field: "file", Name: "投稿.md", Data: []byte(strings.ReplaceAll(body, "测试词条", "投稿"))}}}
	tt.Frame()
	click("预览差异")
	if len(rows(s.preview, "items")) != 1 {
		t.Fatalf("preview: %s %v", a.message, s.preview)
	}
	if len(s.chosen) == 0 {
		click("全选可提交项")
	}
	click("提交审核 · 1")
	if s.submitted != "已提交 1 项改动" {
		t.Fatalf("submission: %s", a.message)
	}

	// Approve the import and contribution in separate releases so that the
	// rollback must remove just the second entry, leaving both archives intact.
	publish := func(entry object) object {
		t.Helper()
		if entry != nil {
			decision := object{"revision_id": str(entry, "id"), "status": "approved", "reason": "已核对测试来源"}
			if err := a.api.call("POST", "/entries/"+str(entry, "entry_id")+"/decision", decision, nil); err != nil {
				t.Fatal(err)
			}
			a.goTo("releases")
			tt.Frame()
			if len(a.releases.selected) == 0 {
				click("全选可发布项")
			}
			click("创建发布 · 1")
			click("确认发布")
		} else {
			click("回退原因")
			tt.Type("撤回第二版中的测试投稿")
			click("确认回退")
		}
		if !a.releases.processing() {
			t.Fatalf("release did not queue: %s", a.message)
		}
		work()
		a.refreshReleases()
		tt.Frame()
		for _, record := range a.releases.history {
			if str(record, "status") == "failed" {
				t.Fatalf("worker release error: %v", obj(record, "report"))
			}
			if yes(record, "current") && str(record, "status") == "ready" {
				return record
			}
		}
		t.Fatalf("no active release: %s", a.message)
		return nil
	}
	first := publish(items[0])
	var recent object
	if err := a.api.call("GET", "/entries?q="+url.QueryEscape("投稿"), nil, &recent); err != nil {
		t.Fatal(err)
	}
	if len(rows(recent, "items")) != 1 {
		t.Fatalf("contribution missing: %v", recent)
	}
	second := publish(rows(recent, "items")[0])
	if num(first, "count") != 1 || num(second, "count") != 2 {
		t.Fatal("wrong release counts")
	}
	a.startPublish(first)
	tt.Frame()
	changes := rows(a.releases.preview, "items")
	if len(changes) != 1 || str(changes[0], "operation") != "deleted" || str(changes[0], "path") != "common/投稿.md" {
		t.Fatalf("incorrect rollback preview: %s %v", a.message, changes)
	}
	rollback := publish(nil)
	if str(rollback, "rollback_of") != str(first, "id") || num(rollback, "count") != 1 {
		t.Fatal("rollback did not establish a new current version")
	}
	for _, version := range []object{first, second, rollback} {
		raw, _, err := a.api.download("/releases/" + str(version, "id") + "/download")
		if err != nil || sha256Hex(raw) != str(obj(version, "report"), "sha256") {
			t.Fatalf("release checksum mismatch: %v", err)
		}
	}
	// Failed jobs need explicit retry. Polling must only observe them.
	a.goTo("imports")
	tt.Frame()
	click("上传待审核知识")
	batch.name = "损坏的归档"
	batch.files = ingestFiles{files: []uploadFile{{Field: "files", Name: "bad.zip", Data: []byte("not a zip")}}}
	tt.Frame()
	click("上传并预检")
	work()
	a.pollIngest()
	tt.Frame()
	if str(batch.active, "status") != "failed" || str(obj(batch.active, "job"), "error") == "" {
		t.Fatalf("preflight error missing: %v", batch.active)
	}
	click("重试导入")
	if str(batch.active, "status") != "queued" {
		t.Fatalf("retry was not queued: %s", a.message)
	}
	work()
	a.pollIngest()
	if str(batch.active, "status") != "failed" {
		t.Fatal("retry should not accept broken input")
	}
}
