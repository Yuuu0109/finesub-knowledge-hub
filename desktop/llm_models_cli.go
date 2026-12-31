package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
)

func listCLIModels(ctx context.Context, cfg LocalLLMConfig) ([]LLMModelOption, error) {
	exe, err := findCLIExecutable(cfg.Provider, cfg.CLIPath)
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "finesub-models-*")
	if err != nil {
		return nil, errors.New("无法创建模型查询临时目录")
	}
	defer os.RemoveAll(dir)
	if cfg.Provider == "agy" {
		// The background updater can open its own Windows console even when
		// the parent CLI is hidden. Skip it only for model discovery.
		env := sanitizedCLIEnv(map[string]string{"AGY_CLI_DISABLE_AUTO_UPDATE": "true"})
		code, stdout, _, err := runCommandTree(ctx, exe, []string{"models"}, dir, env, "")
		if err != nil || code != 0 {
			return nil, errors.New("无法获取 Antigravity 模型，请检查 CLI 版本和登录状态")
		}
		return parseAgyModels(stdout), nil
	}

	cmd := newCLICommand(exe, []string{"app-server"})
	cmd.Dir = dir
	cmd.Env = sanitizedCLIEnv(map[string]string{"CODEX_HOME": cfg.CodexHome})
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	defer stdin.Close()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	defer stdout.Close()
	var models []LLMModelOption
	err = runCLICommand(ctx, cmd, func() error {
		// EOF ends the stdio server. Only close stdin after the final reply.
		defer stdin.Close()
		stop := context.AfterFunc(ctx, func() { stdout.Close() })
		defer stop()
		var err error
		models, err = queryCodexModels(stdin, stdout)
		return err
	})
	if err != nil {
		return nil, errors.New("无法获取 Codex 模型，请检查 CLI 版本和登录状态")
	}
	return models, nil
}

func parseAgyModels(stdout string) []LLMModelOption {
	// agy models prints a status line, then one tab-separated ID and label per row.
	var models []LLMModelOption
	for _, line := range strings.Split(stdout, "\n") {
		id, name, ok := strings.Cut(line, "\t")
		id = strings.TrimSpace(id)
		if ok && id != "" && !strings.ContainsAny(id, " \x1b") {
			models = append(models, LLMModelOption{ID: id, Name: strings.TrimSpace(name)})
		}
	}
	return models
}

func queryCodexModels(stdin io.Writer, stdout io.Reader) ([]LLMModelOption, error) {
	send := json.NewEncoder(stdin)
	if err := send.Encode(map[string]any{
		"method": "initialize", "id": 1,
		"params": map[string]any{"clientInfo": map[string]string{
			"name": "finesub_review", "title": appName, "version": version,
		}},
	}); err != nil {
		return nil, err
	}
	lines := bufio.NewScanner(stdout)
	lines.Buffer(nil, 4<<20)
	var models []LLMModelOption
	seen := make(map[string]bool)
	wantID := 1
	for lines.Scan() {
		var reply struct {
			ID     int    `json:"id"`
			Method string `json:"method"`
			Result *struct {
				Data []struct {
					ID          string `json:"id"`
					Model       string `json:"model"`
					DisplayName string `json:"displayName"`
					Hidden      bool   `json:"hidden"`
				} `json:"data"`
				NextCursor string `json:"nextCursor"`
			} `json:"result"`
		}
		if json.Unmarshal(lines.Bytes(), &reply) != nil || reply.Method != "" || reply.ID != wantID {
			continue // notifications and unrelated responses
		}
		if reply.Result == nil {
			return nil, errors.New("Codex 未返回查询结果")
		}
		params := map[string]any{"limit": 100, "includeHidden": false}
		if wantID == 1 {
			if err := send.Encode(map[string]any{"method": "initialized", "params": struct{}{}}); err != nil {
				return nil, err
			}
		} else {
			for _, model := range reply.Result.Data {
				if model.Hidden {
					continue
				}
				id := model.Model
				if id == "" {
					id = model.ID
				}
				models = append(models, LLMModelOption{ID: id, Name: model.DisplayName})
			}
			if reply.Result.NextCursor == "" {
				return models, nil
			}
			if wantID > maxModelPages || seen[reply.Result.NextCursor] {
				return nil, errors.New("Codex 模型列表分页异常")
			}
			seen[reply.Result.NextCursor] = true
			params["cursor"] = reply.Result.NextCursor
		}
		wantID++
		if err := send.Encode(map[string]any{"method": "model/list", "id": wantID, "params": params}); err != nil {
			return nil, err
		}
	}
	return nil, io.ErrUnexpectedEOF
}
