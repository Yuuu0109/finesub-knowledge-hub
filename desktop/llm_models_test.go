package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func isolatedModelService(t *testing.T) *shellService {
	t.Helper()
	original := localConfigDir
	localConfigDir = t.TempDir()
	t.Cleanup(func() { localConfigDir = original })
	return &shellService{}
}

func TestListLLMModelsAPIs(t *testing.T) {
	for _, test := range []struct {
		provider, header, key, cursor, first, second string
	}{
		{"openai_compat", "Authorization", "Bearer test-key", "after",
			`{"data":[{"id":"a","name":"Model A"},{"id":"a"},{"id":" "}],"has_more":true,"last_id":"next +/="}`,
			`{"data":[{"id":"b"},{"id":"a"}]}`},
		{"anthropic", "x-api-key", "test-key", "after_id",
			`{"data":[{"id":"a","display_name":"Model A"}],"has_more":true,"last_id":"next +/="}`,
			`{"data":[{"id":"b","display_name":"b"}],"has_more":false}`},
		{"gemini", "x-goog-api-key", "test-key", "pageToken",
			`{"models":[{"name":"models/a","displayName":"Model A","supportedGenerationMethods":["generateContent"]},{"name":"models/embed","supportedGenerationMethods":["embedContent"]}],"nextPageToken":"next +/="}`,
			`{"models":[{"name":"models/b"},{"name":"models/empty","supportedGenerationMethods":[]}]}`},
	} {
		t.Run(test.provider, func(t *testing.T) {
			svc := isolatedModelService(t)
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.Method != "GET" || r.URL.Path != "/proxy/v1/models" ||
					r.Header.Get(test.header) != test.key || len(r.Cookies()) != 0 ||
					strings.Contains(r.URL.String(), "test-key") {
					t.Errorf("unexpected request for %s", test.provider)
				}
				if test.provider == "anthropic" && r.Header.Get("anthropic-version") != "2023-06-01" {
					t.Error("missing Anthropic version")
				}
				if calls == 1 {
					if r.URL.RawQuery != "" {
						t.Errorf("unexpected query %q", r.URL.RawQuery)
					}
					fmt.Fprint(w, test.first)
				} else {
					if r.URL.Query().Get(test.cursor) != "next +/=" {
						t.Errorf("wrong pagination %q", r.URL.RawQuery)
					}
					fmt.Fprint(w, test.second)
				}
			}))
			defer server.Close()
			input := LocalConfigInput{Provider: test.provider, BaseURL: server.URL + "/proxy/v1/", APIKey: "test-key"}
			got, err := svc.ListLLMModels(input)
			want := []LLMModelOption{{ID: "a", Name: "Model A"}, {ID: "b"}}
			if err != nil || calls != 2 || !reflect.DeepEqual(got, want) {
				t.Fatalf("got %+v, calls %d, err %v", got, calls, err)
			}
			if _, err := os.Stat(filepath.Join(localConfigDir, "local-config.json")); !os.IsNotExist(err) {
				t.Fatalf("listing wrote settings: %v", err)
			}
		})
	}
}

func TestListLLMModelsCredentialScope(t *testing.T) {
	svc := isolatedModelService(t)
	t.Setenv("OPENAI_API_KEY", "environment-key")
	t.Setenv("ANTHROPIC_API_KEY", "")
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Header.Get("Authorization") != "Bearer saved-key" || r.URL.Path != "/v1/models" {
			t.Error("unexpected target or credential")
		}
		fmt.Fprint(w, `{"data":[{"id":"saved"}]}`)
	}))
	defer server.Close()
	// Simulate an older desktop install without key scope fields.
	legacy := fmt.Sprintf(`{"llm":{"provider":"openai_compat","baseUrl":"%s/v1/","apiKey":"saved-key","model":"manual"}}`, server.URL)
	if err := os.WriteFile(filepath.Join(localConfigDir, "local-config.json"), []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}
	current := LocalConfigInput{Provider: "openai_compat", BaseURL: server.URL + "/v1"}
	for _, input := range []LocalConfigInput{
		{Provider: "anthropic", BaseURL: current.BaseURL},
		{Provider: current.Provider, BaseURL: server.URL + "/other"},
		{Provider: current.Provider, BaseURL: current.BaseURL, ClearAPIKey: true, APIKey: "ignored"},
		{Provider: current.Provider, BaseURL: current.BaseURL + "?key=ignored"},
	} {
		if _, err := svc.ListLLMModels(input); err == nil {
			t.Error("expected missing key or invalid target")
		}
	}
	if calls != 0 {
		t.Fatal("contacted an unapproved target")
	}
	for _, other := range []LocalConfigInput{{Provider: "agy"}, {Provider: "anthropic", BaseURL: current.BaseURL}} {
		if _, err := svc.SaveLocalConfig(other); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.ListLLMModels(current); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 2 {
		t.Fatalf("saved credential was lost, calls=%d", calls)
	}
}

func TestListLLMModelsInvalidResponses(t *testing.T) {
	svc := isolatedModelService(t)
	for _, status := range []int{302, 403, 200} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				w.Header().Set("Location", "/redirected")
				w.WriteHeader(status)
				fmt.Fprint(w, `{"error":"sensitive provider response"}`)
			}))
			defer server.Close()
			_, err := svc.ListLLMModels(LocalConfigInput{Provider: "gemini", BaseURL: server.URL, APIKey: "sensitive"})
			if err == nil || calls != 1 || strings.Contains(err.Error(), "sensitive") {
				t.Fatalf("err %v, calls %d", err, calls)
			}
		})
	}
}

func TestListLLMModelsStopsOnRepeatedCursor(t *testing.T) {
	svc := isolatedModelService(t)
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		fmt.Fprint(w, `{"data":[{"id":"same"}],"last_id":"same","has_more":true}`)
	}))
	defer server.Close()
	_, err := svc.ListLLMModels(LocalConfigInput{Provider: "anthropic", BaseURL: server.URL, APIKey: "test-key"})
	if err == nil || calls != 2 {
		t.Fatalf("expected repeated cursor to stop pagination, calls=%d err=%v", calls, err)
	}
}

func TestCLIModelQueryTimeout(t *testing.T) {
	// Use our own test executable as a CLI that never answers initialize.
	if os.Getenv("FINESUB_TEST_SILENT_CLI") == "1" {
		time.Sleep(15 * time.Second)
		return
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := newCLICommand(exe, []string{"-test.run=^TestCLIModelQueryTimeout$"})
	cmd.Env = append(sanitizedCLIEnv(nil), "FINESUB_TEST_SILENT_CLI=1")
	cmd.Dir = t.TempDir()
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	err = runCLICommand(ctx, cmd, func() error {
		defer in.Close()
		_, err := queryCodexModels(in, out)
		return err
	})
	if !errors.Is(err, context.DeadlineExceeded) || cmd.ProcessState == nil {
		t.Fatalf("expected timeout and process cleanup, got %v (%v)", err, cmd.ProcessState)
	}
}

func TestCLIModelProtocols(t *testing.T) {
	agy := parseAgyModels("Fetching available models...\r\ngemini-a-high\tGemini A (High)\r\nclaude-b\tClaude B\n")
	if !reflect.DeepEqual(agy, []LLMModelOption{{ID: "gemini-a-high", Name: "Gemini A (High)"}, {ID: "claude-b", Name: "Claude B"}}) {
		t.Fatalf("agy models: %+v", agy)
	}
	replies := strings.Join([]string{
		`{"id":1,"result":{"userAgent":"test"}}`,
		`{"method":"remoteControl/status/changed"}`,
		`{"id":2,"result":{"data":[{"id":"choice","model":"actual","displayName":"Model A"},{"id":"skip","hidden":true}],"nextCursor":"page2"}}`,
		`{"id":3,"result":{"data":[{"id":"b"}],"nextCursor":null}}`,
	}, "\n")
	var requests bytes.Buffer
	got, err := queryCodexModels(&requests, strings.NewReader(replies))
	if err != nil || !reflect.DeepEqual(got, []LLMModelOption{{ID: "actual", Name: "Model A"}, {ID: "b"}}) {
		t.Fatalf("codex models: %+v, %v", got, err)
	}
	dec := json.NewDecoder(&requests)
	for i, method := range []string{"initialize", "initialized", "model/list", "model/list"} {
		var request struct {
			Method string
			Params struct{ Cursor string }
		}
		if err := dec.Decode(&request); err != nil || request.Method != method || (i == 3 && request.Params.Cursor != "page2") {
			t.Fatalf("request %d: %+v err %v", i, request, err)
		}
	}
	if _, err := queryCodexModels(&requests, strings.NewReader(`{"id":1,"error":{"code":-1}}`)); err == nil {
		t.Error("accepted a failed handshake")
	}
}

// Opt-in only. Use the installed CLI and its own login, never send a prompt.
func TestListLLMModelsInstalledCLI(t *testing.T) {
	provider := os.Getenv("REVIEW_TEST_LLM_CLI")
	if provider != "agy" && provider != "codex" {
		t.Skip("set REVIEW_TEST_LLM_CLI to codex or agy")
	}
	svc := isolatedModelService(t)
	models, err := svc.ListLLMModels(LocalConfigInput{Provider: provider})
	if err != nil || len(models) == 0 {
		t.Fatalf("%s returned no models, err %v", provider, err)
	}
	t.Logf("%s returned %d models", provider, len(models))
}
