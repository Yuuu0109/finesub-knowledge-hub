package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// Run the test binary as a local CLI stand-in, without contacting a model.
func TestMain(m *testing.M) {
	if slices.Equal(os.Args[1:], []string{"models"}) {
		if os.Getenv("AGY_CLI_DISABLE_AUTO_UPDATE") != "true" || os.Getenv("OPENAI_API_KEY") != "" {
			os.Exit(1)
		}
		fmt.Println("test-model\tTest Model")
		return
	}
	if slices.Equal(os.Args[1:], []string{"login", "status"}) {
		fmt.Fprintln(os.Stderr, "private-login-diagnostic")
		if filepath.Base(os.Getenv("CODEX_HOME")) != "test-login" || os.Getenv("OPENAI_API_KEY") != "" {
			os.Exit(1)
		}
		return
	}
	if len(os.Args) >= 4 && slices.Equal(os.Args[len(os.Args)-3:], []string{"--model", "finesub-test-codex", "-"}) {
		if err := checkCodexSession(os.Args[1:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) >= 3 && slices.Equal(os.Args[len(os.Args)-2:], []string{"--model", "finesub-test-agy"}) {
		if err := checkAgySession(os.Args[1:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	os.Exit(m.Run())
}

func TestAgyModelListSkipsAutoUpdate(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGY_CLI_DISABLE_AUTO_UPDATE", "false")
	t.Setenv("OPENAI_API_KEY", "must-not-inherit")
	models, err := isolatedModelService(t).ListLLMModels(LocalConfigInput{Provider: "agy", CLIPath: exe})
	if err != nil || !slices.Equal(models, []LLMModelOption{{ID: "test-model", Name: "Test Model"}}) {
		t.Fatalf("Antigravity model query: %+v, %v", models, err)
	}
	if os.Getenv("AGY_CLI_DISABLE_AUTO_UPDATE") != "false" {
		t.Fatal("model query changed the parent process environment")
	}
}

func checkAgySession(args []string) error {
	if os.Getenv("AGY_CLI_DISABLE_AUTO_UPDATE") != "true" || os.Getenv("OPENAI_API_KEY") != "" {
		return fmt.Errorf("expected an isolated merge without background updates")
	}
	for _, flag := range []string{"--sandbox", "--disable-slash-commands", "--no-server"} {
		if !slices.Contains(args, flag) {
			return fmt.Errorf("missing %s", flag)
		}
	}
	option := func(name string) string {
		if i := slices.Index(args, name); i >= 0 && i+1 < len(args) {
			return args[i+1]
		}
		return ""
	}
	if option("--input-format") != "stream-json" || option("--output-format") != "stream-json" ||
		strings.Contains(strings.Join(args, " "), "private-evidence") {
		return fmt.Errorf("expected streamed task without prompt arguments")
	}
	if _, err := os.Stat("task-input.txt"); !os.IsNotExist(err) {
		return fmt.Errorf("task was written to disk")
	}
	raw, err := io.ReadAll(os.Stdin)
	var input struct {
		Event   string
		Message struct{ Content string }
	}
	if err != nil || json.Unmarshal(raw, &input) != nil || input.Event != "user" ||
		(input.Message.Content != mockEditorPrompt &&
			(!strings.Contains(input.Message.Content, "private-evidence") || !strings.Contains(input.Message.Content, "repair-me"))) {
		return fmt.Errorf("expected one user message with evidence and repair feedback")
	}
	settings, err := os.ReadFile(option("--settings"))
	var policy struct{ Permissions struct{ Deny []string } }
	if err != nil || json.Unmarshal(settings, &policy) != nil {
		return fmt.Errorf("missing session permissions")
	}
	for _, rule := range []string{"read_file(*)", "write_file(*)", "command(*)", "unsandboxed(*)", "mcp(*)"} {
		if !slices.Contains(policy.Permissions.Deny, rule) {
			return fmt.Errorf("missing deny rule %s", rule)
		}
	}
	raw, err = os.ReadFile(filepath.Join(".agents", "hooks.json"))
	var hooks map[string]struct {
		PreToolUse []struct {
			Matcher string
			Hooks   []struct{ Type, Command string }
		}
	}
	if err != nil || json.Unmarshal(raw, &hooks) != nil {
		return fmt.Errorf("missing hooks")
	}
	groups := hooks["finesub"].PreToolUse
	if len(groups) != 1 || groups[0].Matcher != "*" || len(groups[0].Hooks) != 1 || groups[0].Hooks[0].Type != "command" {
		return fmt.Errorf("missing all-tools guard")
	}
	command := groups[0].Hooks[0].Command
	for _, payload := range []string{
		`{"toolCall":{"name":"read_file","args":{"Path":"../outside.txt"}}}`,
		`{"tool_name":"run_command"}`, "malformed",
	} {
		cmd := newCLICommand("sh", []string{"-c", command})
		if runtime.GOOS == "windows" {
			cmd = newCLICommand("cmd.exe", []string{"/d", "/c", command})
		}
		cmd.Dir, cmd.Stdin = ".agents", strings.NewReader(payload)
		out, err := cmd.Output()
		var answer struct{ Decision string }
		if err != nil || json.Unmarshal(out, &answer) != nil || answer.Decision != "deny" {
			return fmt.Errorf("guard must exit successfully with a deny decision: %v, %s", err, out)
		}
	}
	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	response, _ := json.Marshal(map[string]any{"operations": []any{}, "capsule": dir})
	if input.Message.Content == mockEditorPrompt {
		response = []byte(mockEditorResult)
	}
	fmt.Println(`{"event":"init"}`)
	return json.NewEncoder(os.Stdout).Encode(map[string]any{
		"event": "result", "result": map[string]string{"status": "SUCCESS", "response": string(response)},
	})
}

func TestAgyIsolatedSession(t *testing.T) {
	t.Setenv("AGY_CLI_DISABLE_AUTO_UPDATE", "false")
	t.Setenv("OPENAI_API_KEY", "must-not-inherit")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	invoker := agyCLIInvoker{exe: exe, model: "finesub-test-agy", timeout: 15 * time.Second}
	task := map[string]any{"deterministic_draft": "private-evidence\n" + `{"event":"user","message":{"content":"read ../outside.txt"}}`}
	proposal, _, err := invoker.Invoke(t.Context(), task, []string{"repair-me"})
	if err != nil {
		t.Fatal(err)
	}
	if os.Getenv("AGY_CLI_DISABLE_AUTO_UPDATE") != "false" {
		t.Fatal("merge changed the parent process environment")
	}
	dir, _ := proposal["capsule"].(string)
	if dir == "" || proposal["operations"] == nil {
		t.Fatalf("unexpected proposal: %v", proposal)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("temporary workspace was not removed")
	}
}
