package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const mockEditorPrompt = "根据模板生成 JSON\n" + `{"description":"private-evidence 口语化 @streamer $name","template":"## 约定"}`
const mockEditorResult = `{"name":"日常口语","intro":"聊天。","body":"## 约定\n- [语感] 用自然短句。"}`

func TestEditorPromptCLI(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("OPENAI_API_KEY", "must-not-inherit")
	login := filepath.Join(t.TempDir(), "test-login")
	if err := os.Mkdir(login, 0700); err != nil {
		t.Fatal(err)
	}
	for _, provider := range []string{"codex", "agy"} {
		cfg := LocalLLMConfig{Provider: provider, CLIPath: exe, CodexHome: login, Model: "finesub-test-" + provider}
		got, err := invokeEditorPrompt(t.Context(), cfg, mockEditorPrompt)
		if err != nil || got["name"] != "日常口语" || got["operations"] != nil {
			t.Fatalf("%s CLI: %v %v", provider, got, err)
		}
		if _, err := invokeEditorPrompt(t.Context(), cfg, "private-diagnostic"); err == nil || strings.Contains(err.Error(), "private") {
			t.Errorf("unredacted %s error: %v", provider, err)
		}
	}
}

func TestEditorPromptHTTP(t *testing.T) {
	for _, tc := range []struct{ provider, endpoint, header, key, body string }{
		{"openai_compat", "/chat/completions", "Authorization", "Bearer test-key", `{"choices":[{"message":{"content":%s}}]}`},
		{"anthropic", "/messages", "x-api-key", "test-key", `{"content":[{"type":"text","text":%s}]}`},
		{"gemini", "/models/test:generateContent", "x-goog-api-key", "test-key", `{"candidates":[{"content":{"parts":[{"text":%s}]}}]}`},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Method != "POST" || req.URL.Path != tc.endpoint || req.Header.Get(tc.header) != tc.key || len(req.Cookies()) > 0 {
					t.Error("unexpected endpoint or authentication")
				}
				body, err := io.ReadAll(req.Body)
				prompt, _ := json.Marshal(mockEditorPrompt)
				if err != nil || !strings.Contains(string(body), string(prompt)) || strings.Contains(string(body), "evidence_pool") {
					t.Error("expected just the editor prompt without merge data")
				}
				result, _ := json.Marshal(mockEditorResult)
				fmt.Fprintf(w, tc.body, result)
			}))
			defer server.Close()
			cfg := LocalLLMConfig{Provider: tc.provider, Model: "test", BaseURL: server.URL,
				APIKeyProvider: tc.provider, APIKeyBaseURL: server.URL, APIKey: "test-key"}
			got, err := invokeEditorPrompt(t.Context(), cfg, mockEditorPrompt)
			if err != nil || got["name"] != "日常口语" || got["body"] != "## 约定\n- [语感] 用自然短句。" {
				t.Fatalf("unexpected result: %v %v", got, err)
			}
			cfg.BaseURL += "/other"
			if _, err := invokeEditorPrompt(t.Context(), cfg, mockEditorPrompt); err == nil || !strings.Contains(err.Error(), "API Key") {
				t.Fatalf("did not require a key for the new endpoint: %v", err)
			}
		})
	}
}

func TestEditorPromptFailureAndCancellation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if strings.HasPrefix(req.URL.Path, "/cancel/") {
			cancel()
		}
		http.Error(w, "private-diagnostic private-key", 429)
	}))
	defer server.Close()
	cfg := LocalLLMConfig{Provider: "openai_compat", Model: "test", BaseURL: server.URL,
		APIKeyProvider: "openai_compat", APIKeyBaseURL: server.URL, APIKey: "private-key"}
	if _, err := invokeEditorPrompt(ctx, cfg, mockEditorPrompt); err == nil || !strings.Contains(err.Error(), "429") ||
		strings.Contains(err.Error(), "private") {
		t.Fatalf("missing status or unredacted provider error: %v", err)
	}
	cfg.BaseURL, cfg.APIKeyBaseURL = server.URL+"/cancel", server.URL+"/cancel"
	if _, err := invokeEditorPrompt(ctx, cfg, mockEditorPrompt); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
}

func TestEditorResponseSingleObject(t *testing.T) {
	fenced := "```json\n" + mockEditorResult + "\n```"
	if obj, err := parseEditorResponse(fenced); err != nil || obj["name"] != "日常口语" {
		t.Fatal(obj, err)
	}
	for _, bad := range []string{"", "null", "[" + mockEditorResult + "]", mockEditorResult + "{}", "extra " + fenced, "private"} {
		if _, err := parseEditorResponse(bad); err == nil || strings.Contains(err.Error(), "private") {
			t.Errorf("expected rejection: %s", bad)
		}
	}
}
