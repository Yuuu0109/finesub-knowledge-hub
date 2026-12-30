package main

import (
	_ "embed"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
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

func codexLoginHome(login string) (string, error) {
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
	login, err := filepath.Abs(login)
	if err != nil {
		return "", err
	}
	// --ignore-user-config and project_doc_max_bytes=0 do not suppress
	// global instructions. Codex would insert them before any tool call.
	for _, name := range []string{"AGENTS.md", "AGENTS.override.md"} {
		if _, err := os.Lstat(filepath.Join(login, name)); !errors.Is(err, os.ErrNotExist) {
			return "", errors.New("请为汇总指定不含 AGENTS.md 或 AGENTS.override.md 的独立 Codex 登录目录")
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

// Never turn arbitrary CLI output, diagnostics or tool results into a proposal.
func codexMergeResult(stdout string) (map[string]any, error) {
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
			return nil, errors.New("Codex 汇总事件格式异常，未提交结果")
		}
		switch event.Type {
		case "thread.started", "turn.started":
			continue
		case "turn.failed", "error":
			return nil, errors.New("Codex 汇总失败，未提交结果")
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
				return nil, errors.New("Codex 汇总出现意外的工具活动，未提交结果")
			}
		default:
			return nil, errors.New("Codex 汇总出现未知事件，未提交结果")
		}
	}
	if !completed {
		return nil, errors.New("Codex 汇总未完成，未提交结果")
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
