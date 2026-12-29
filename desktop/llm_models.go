package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"
)

// LLMModelOption.ID is passed to the runner. Name is only a search/display aid.
type LLMModelOption struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

const maxModelPages = 50

// ListLLMModels only reads the draft settings. A model isn't required until
// inference, and neither the review server nor its cookie jar is involved.
func (s *shellService) ListLLMModels(input LocalConfigInput) ([]LLMModelOption, error) {
	localConfigMu.Lock()
	existing, err := loadLocalConfigLocked()
	localConfigMu.Unlock()
	if err != nil {
		return nil, err
	}
	merged, err := mergeConfigInput(existing, input)
	if err != nil {
		return nil, err
	}
	cfg := merged.LLM
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var models []LLMModelOption
	switch cfg.Provider {
	case "codex", "agy":
		models, err = listCLIModels(ctx, cfg)
	case "openai_compat", "gemini", "anthropic":
		// Never send an environment credential to a newly typed custom URL.
		base := apiBaseURL(cfg.Provider, cfg.BaseURL)
		saved := existing.LLM
		allowEnv := base == apiBaseURL(cfg.Provider, "") ||
			(saved.Provider == cfg.Provider && base == apiBaseURL(saved.Provider, saved.BaseURL))
		key := cfg.apiKey(allowEnv && !input.ClearAPIKey)
		if key == "" {
			return nil, errors.New("填写 API Key 后可获取模型")
		}
		api := httpAPIInvoker{kind: cfg.Provider, apiKey: key, baseURL: base}
		models, err = api.listModels(ctx)
	}
	if ctx.Err() != nil {
		return nil, errors.New("获取模型超时")
	}
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool)
	result := make([]LLMModelOption, 0, len(models))
	for _, model := range models {
		model.ID = strings.TrimSpace(model.ID)
		model.Name = strings.TrimSpace(model.Name)
		if model.ID == "" || seen[model.ID] || strings.ContainsAny(model.ID, "\x00\n\r\t") {
			continue
		}
		seen[model.ID] = true
		if model.Name == model.ID {
			model.Name = ""
		}
		result = append(result, model)
	}
	return result, nil
}

type apiModelPage struct {
	Data []struct {
		ID          string `json:"id"`
		DisplayName string `json:"display_name"`
		Name        string `json:"name"`
	} `json:"data"`
	HasMore bool   `json:"has_more"`
	LastID  string `json:"last_id"`
	Models  []struct {
		Name        string   `json:"name"`
		DisplayName string   `json:"displayName"`
		Methods     []string `json:"supportedGenerationMethods"`
	} `json:"models"`
	NextPageToken string `json:"nextPageToken"`
}

func (h *httpAPIInvoker) listModels(ctx context.Context) ([]LLMModelOption, error) {
	client := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	var models []LLMModelOption
	cursor := ""
	seen := make(map[string]bool)
	for range maxModelPages {
		page, err := h.fetchModelPage(ctx, client, cursor)
		if err != nil {
			return nil, err
		}
		if h.kind == "gemini" {
			for _, m := range page.Models {
				if m.Methods != nil && !slices.Contains(m.Methods, "generateContent") {
					continue
				}
				id := strings.TrimPrefix(m.Name, "models/")
				models = append(models, LLMModelOption{ID: id, Name: m.DisplayName})
			}
			cursor = page.NextPageToken
			if cursor == "" {
				return models, nil
			}
		} else {
			for _, m := range page.Data {
				name := m.DisplayName
				if name == "" {
					name = m.Name
				}
				models = append(models, LLMModelOption{ID: m.ID, Name: name})
			}
			if !page.HasMore {
				return models, nil
			}
			cursor = page.LastID
		}
		if cursor == "" || seen[cursor] {
			return nil, errors.New("模型列表分页异常")
		}
		seen[cursor] = true
	}
	return nil, errors.New("模型列表页数过多")
}

func (h *httpAPIInvoker) fetchModelPage(ctx context.Context, client *http.Client, cursor string) (*apiModelPage, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, h.baseURL+"/models", nil)
	if err != nil {
		return nil, errors.New("模型列表地址无效")
	}
	if cursor != "" {
		param := map[string]string{"openai_compat": "after", "anthropic": "after_id", "gemini": "pageToken"}[h.kind]
		query := req.URL.Query()
		query.Set(param, cursor)
		req.URL.RawQuery = query.Encode()
	}
	req.Header.Set("Accept", "application/json")
	h.authenticate(req)
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New("无法连接模型服务")
	}
	defer resp.Body.Close()
	// Never echo response bodies or request URLs into the WebView.
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("获取模型失败（HTTP %d）", resp.StatusCode)
	}
	var page apiModelPage
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil || json.Unmarshal(raw, &page) != nil ||
		(h.kind == "gemini" && page.Models == nil) || (h.kind != "gemini" && page.Data == nil) {
		return nil, errors.New("服务未返回有效的模型列表")
	}
	return &page, nil
}
