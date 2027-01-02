package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

//go:embed codex_merge.toml
var codexMergePolicy string

// Codex resolves explicit skill and file mentions in user input before tool
// permissions apply. All untrusted text is already inside JSON strings.
var codexMentionEscapes = strings.NewReplacer("$", `\u0024`, "@", `\u0040`)

func codexMergeArgs(model string) []string {
	// A plain read-only sandbox still permits host reads. Require the named
	// profile and strict parsing so older CLIs fail instead of ignoring it.
	args := []string{"exec", "--ephemeral", "--color", "never",
		"--skip-git-repo-check", "--json", "--ignore-user-config", "--ignore-rules",
		"--strict-config", "-c", "default_permissions=finesub"}
	for line := range strings.Lines(codexMergePolicy) {
		if setting := strings.TrimSpace(line); setting != "" && !strings.HasPrefix(setting, "#") {
			args = append(args, "-c", setting)
		}
	}
	if runtime.GOOS == "windows" {
		// The legacy Windows elevated sandbox requires full-disk read access.
		args = append(args, "-c", "windows.sandbox=mxc")
	}
	if model != "" {
		args = append(args, "--model", model)
	}
	return append(args, "-")
}

func codexHomePath(login string) (string, error) {
	// Only the trusted CLI needs its existing login. Keep it outside the
	// readable workspace and never copy credentials into the task.
	if login == "" {
		login = os.Getenv("CODEX_HOME")
	}
	if login == "" {
		user, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		login = filepath.Join(user, ".codex")
	}
	return filepath.Abs(login)
}

// Login status sends no prompt and never starts a merge. Discard both output
// streams because the CLI can print account details even on success.
func testCodexLogin(cfg LocalLLMConfig) LLMTestResult {
	exe, err := findCLIExecutable("codex", cfg.CLIPath)
	if err != nil {
		return LLMTestResult{Detail: err.Error()}
	}
	login, err := codexHomePath(cfg.CodexHome)
	if err != nil {
		return LLMTestResult{Detail: "无法确定 Codex 登录目录", CLIPath: exe}
	}
	dir, err := os.MkdirTemp("", "finesub-codex-check-*")
	if err != nil {
		return LLMTestResult{Detail: "无法创建检测临时目录", CLIPath: exe}
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := newCLICommand(exe, []string{"login", "status"})
	cmd.Dir = dir
	cmd.Env = sanitizedCLIEnv(map[string]string{"CODEX_HOME": login})
	if err := runCLICommand(ctx, cmd, nil); err != nil {
		var exitErr *exec.ExitError
		switch {
		case ctx.Err() != nil:
			return LLMTestResult{Detail: "检测 Codex 登录状态超时，请重试", CLIPath: exe}
		case errors.As(err, &exitErr):
			return LLMTestResult{Detail: "未能确认 Codex 登录状态，请检查登录目录或运行 codex login", CLIPath: exe}
		default:
			return LLMTestResult{Detail: "无法启动 Codex，请检查 CLI 路径", CLIPath: exe}
		}
	}
	return LLMTestResult{OK: true, Detail: "已检测到 Codex 登录信息，汇总时会另行检查隔离配置", CLIPath: exe}
}

func codexLoginHome(login string) (string, error) {
	login, err := codexHomePath(login)
	if err != nil {
		return "", err
	}
	// --ignore-user-config and project_doc_max_bytes=0 do not suppress
	// global instructions. Codex would insert them before any tool call.
	for _, name := range []string{"AGENTS.md", "AGENTS.override.md"} {
		if _, err := os.Lstat(filepath.Join(login, name)); !errors.Is(err, os.ErrNotExist) {
			return "", errors.New("请指定不含 AGENTS.md 或 AGENTS.override.md 的独立 Codex 登录目录")
		}
	}
	return login, nil
}

func codexMergeEnvironment(root, login string) (string, []string, error) {
	// Recheck at launch in case the login directory changed after leasing.
	login, err := codexLoginHome(login)
	if err != nil {
		return "", nil, err
	}
	work, home := filepath.Join(root, "work"), filepath.Join(root, "home")
	for _, dir := range []string{work, home} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			return "", nil, err
		}
	}
	env := []string{"CODEX_HOME=" + login}
	for _, kv := range sanitizedCLIEnv(nil) {
		key, _, _ := strings.Cut(kv, "=")
		switch strings.ToUpper(key) {
		case "PATH", "PATHEXT", "SYSTEMROOT", "WINDIR", "COMSPEC", "LANG", "LC_ALL",
			"ALL_PROXY", "HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "SSL_CERT_FILE", "CODEX_CA_CERTIFICATE":
			env = append(env, kv)
		}
	}
	for _, key := range []string{"HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA",
		"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "TEMP", "TMP", "TMPDIR"} {
		env = append(env, key+"="+home)
	}
	return work, env, nil
}

// Never turn arbitrary CLI output, diagnostics or tool results into a response.
func codexAgentMessage(stdout string) (string, error) {
	var message string
	var completed bool
	for line := range strings.Lines(stdout) {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var event struct {
			Type string
			Item struct{ Type, Text string }
		}
		if completed || json.Unmarshal([]byte(line), &event) != nil {
			return "", errors.New("Codex 事件格式异常，已忽略结果")
		}
		switch event.Type {
		case "thread.started", "turn.started":
			continue
		case "turn.failed", "error":
			return "", errors.New("Codex 执行失败，已忽略结果")
		case "turn.completed":
			completed = true
		case "item.started", "item.updated", "item.completed":
			switch event.Item.Type {
			case "agent_message":
				if event.Type == "item.completed" {
					message = event.Item.Text
				}
			case "reasoning", "error": // Includes non-fatal CLI startup warnings.
			default:
				return "", errors.New("Codex 出现意外的工具活动，已忽略结果")
			}
		default:
			return "", errors.New("Codex 出现未知事件，已忽略结果")
		}
	}
	if !completed {
		return "", errors.New("Codex 执行未完成，已忽略结果")
	}
	return message, nil
}

func codexMergeResult(stdout string) (map[string]any, error) {
	message, err := codexAgentMessage(stdout)
	if err != nil {
		return nil, err
	}
	proposal, err := extractJSONObject(message)
	if err != nil {
		return nil, err
	}
	if proposal["operations"] == nil || !codexFieldsValid(proposal, "entity_decision", "operations") {
		return nil, errors.New("Codex 汇总结果含有未声明的字段或字段类型错误")
	}
	return proposal, nil
}

// The server persists the original proposal, including nested fields that
// aren't used to render the merge. Check the wire shape before uploading.
func codexFieldsValid(value any, allowed ...string) bool {
	obj, ok := value.(map[string]any)
	if !ok {
		return false
	}
	for key, v := range obj {
		if !slices.Contains(allowed, key) {
			return false
		}
		switch key {
		case "entity_decision":
			if !codexFieldsValid(v, "verdict", "canonical_title", "absorb_titles_as_aliases", "rationale") {
				return false
			}
		case "operations", "options", "evidence_ids", "absorb_titles_as_aliases":
			items, ok := v.([]any)
			if !ok {
				return false
			}
			for _, item := range items {
				switch key {
				case "operations":
					ok = codexFieldsValid(item, "op", "section", "body", "match_key", "evidence_ids",
						"synthesis", "conflict_note", "key", "summary", "options")
				case "options":
					ok = codexFieldsValid(item, "body", "evidence_ids")
				default:
					_, ok = item.(string)
				}
				if !ok {
					return false
				}
			}
		default:
			if _, ok := v.(string); !ok {
				return false
			}
		}
	}
	return true
}
