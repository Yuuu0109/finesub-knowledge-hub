package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/egoist/mygo"
)

// LocalLLMConfig stores local-only LLM provider settings for running
// merge-session tasks directly from the desktop client. Secrets stay on disk in
// the user data directory and are never transmitted to the review server.
type LocalLLMConfig struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	BaseURL  string `json:"baseUrl"`
	APIKey   string `json:"apiKey,omitempty"`
	// Keep the saved secret bound to its original endpoint across provider changes.
	APIKeyProvider string `json:"apiKeyProvider,omitempty"`
	APIKeyBaseURL  string `json:"apiKeyBaseUrl,omitempty"`
	CLIPath        string `json:"cliPath"`
	CodexHome      string `json:"codexHome"`
	Timeout        int    `json:"timeout"`
}

// LocalConfig holds desktop-only preferences for Nonoka slot sync and local LLM.
type LocalConfig struct {
	NonokaDir string         `json:"nonokaDir"`
	LLM       LocalLLMConfig `json:"llm"`
}

// LocalLLMConfigView is returned to the WebView without exposing the raw API key.
type LocalLLMConfigView struct {
	Provider       string `json:"provider"`
	Model          string `json:"model"`
	BaseURL        string `json:"baseUrl"`
	HasAPIKey      bool   `json:"hasApiKey"`
	APIKeyMask     string `json:"apiKeyMask"`
	APIKeyProvider string `json:"apiKeyProvider,omitempty"`
	APIKeyBaseURL  string `json:"apiKeyBaseUrl,omitempty"`
	CLIPath        string `json:"cliPath"`
	CodexHome      string `json:"codexHome"`
	Timeout        int    `json:"timeout"`
}

// LocalConfigView is the redacted view of LocalConfig sent to the page.
type LocalConfigView struct {
	NonokaDir        string             `json:"nonokaDir"`
	DefaultNonokaDir string             `json:"defaultNonokaDir"`
	EffectiveDir     string             `json:"effectiveNonokaDir"`
	LLM              LocalLLMConfigView `json:"llm"`
}

// LocalConfigInput is accepted from the page when updating settings. Leaving
// APIKey empty preserves any existing saved key unless ClearAPIKey is true.
type LocalConfigInput struct {
	NonokaDir   string `json:"nonokaDir"`
	Provider    string `json:"provider"`
	Model       string `json:"model"`
	BaseURL     string `json:"baseUrl"`
	APIKey      string `json:"apiKey"`
	ClearAPIKey bool   `json:"clearApiKey"`
	CLIPath     string `json:"cliPath"`
	CodexHome   string `json:"codexHome"`
	Timeout     int    `json:"timeout"`
}

var (
	localConfigMu  sync.Mutex
	localConfigDir string // overridden in tests
)

func localConfigPath() (string, error) {
	if localConfigDir != "" {
		return filepath.Join(localConfigDir, "local-config.json"), nil
	}
	dir, err := mygo.App.Path(mygo.PathUserData)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "local-config.json"), nil
}

func defaultLocalConfig() LocalConfig {
	return LocalConfig{
		LLM: LocalLLMConfig{
			Provider: "codex",
			Timeout:  180,
		},
	}
}

func normalizeLocalConfig(cfg LocalConfig) LocalConfig {
	cfg.NonokaDir = strings.TrimSpace(cfg.NonokaDir)
	cfg.LLM.Provider = strings.ToLower(strings.TrimSpace(cfg.LLM.Provider))
	switch cfg.LLM.Provider {
	case "codex", "agy", "openai_compat", "gemini", "anthropic":
	default:
		cfg.LLM.Provider = "codex"
	}
	cfg.LLM.Model = strings.TrimSpace(cfg.LLM.Model)
	cfg.LLM.BaseURL = strings.TrimRight(strings.TrimSpace(cfg.LLM.BaseURL), "/")
	cfg.LLM.APIKey = strings.TrimSpace(cfg.LLM.APIKey)
	if cfg.LLM.APIKey == "" {
		cfg.LLM.APIKeyProvider, cfg.LLM.APIKeyBaseURL = "", ""
	} else if cfg.LLM.APIKeyProvider == "" {
		// Older local-config.json files stored a single, unscoped key.
		cfg.LLM.APIKeyProvider, cfg.LLM.APIKeyBaseURL = cfg.LLM.Provider, cfg.LLM.BaseURL
	}
	cfg.LLM.CLIPath = strings.TrimSpace(cfg.LLM.CLIPath)
	cfg.LLM.CodexHome = strings.TrimSpace(cfg.LLM.CodexHome)
	if cfg.LLM.Timeout < 15 {
		cfg.LLM.Timeout = 180
	} else if cfg.LLM.Timeout > 900 {
		cfg.LLM.Timeout = 900
	}
	return cfg
}

func maskSecret(secret string) string {
	s := strings.TrimSpace(secret)
	if s == "" {
		return ""
	}
	r := []rune(s)
	if len(r) <= 6 {
		return "••••••"
	}
	return string(r[:3]) + "••••" + string(r[len(r)-4:])
}

func loadLocalConfigLocked() (LocalConfig, error) {
	cfg := defaultLocalConfig()
	path, err := localConfigPath()
	if err != nil {
		return cfg, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cfg, nil
		}
		return cfg, err
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return defaultLocalConfig(), fmt.Errorf("本机配置文件损坏：%w", err)
	}
	return normalizeLocalConfig(cfg), nil
}

func saveLocalConfigLocked(cfg LocalConfig) error {
	cfg = normalizeLocalConfig(cfg)
	path, err := localConfigPath()
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return writePrivateFile(path, data)
}

func writePrivateFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+"-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	_ = os.Chmod(tmpPath, 0o600)
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func toLocalConfigView(cfg LocalConfig) LocalConfigView {
	defDir := defaultNonokaKnowledgeDir()
	eff := cfg.NonokaDir
	if eff == "" {
		eff = defDir
	}
	return LocalConfigView{
		NonokaDir:        cfg.NonokaDir,
		DefaultNonokaDir: defDir,
		EffectiveDir:     eff,
		LLM: LocalLLMConfigView{
			Provider:       cfg.LLM.Provider,
			Model:          cfg.LLM.Model,
			BaseURL:        cfg.LLM.BaseURL,
			HasAPIKey:      cfg.LLM.APIKey != "",
			APIKeyMask:     maskSecret(cfg.LLM.APIKey),
			APIKeyProvider: cfg.LLM.APIKeyProvider,
			APIKeyBaseURL:  cfg.LLM.APIKeyBaseURL,
			CLIPath:        cfg.LLM.CLIPath,
			CodexHome:      cfg.LLM.CodexHome,
			Timeout:        cfg.LLM.Timeout,
		},
	}
}

func mergeConfigInput(existing LocalConfig, input LocalConfigInput) (LocalConfig, error) {
	next := normalizeLocalConfig(existing)
	next.NonokaDir = strings.TrimSpace(input.NonokaDir)
	provider := strings.ToLower(strings.TrimSpace(input.Provider))
	switch provider {
	case "":
		// keep existing provider
	case "codex", "agy", "openai_compat", "gemini", "anthropic":
		next.LLM.Provider = provider
	default:
		return next, fmt.Errorf("不支持的模型提供方：%s", input.Provider)
	}
	next.LLM.Model = strings.TrimSpace(input.Model)
	next.LLM.BaseURL = strings.TrimRight(strings.TrimSpace(input.BaseURL), "/")
	if next.LLM.BaseURL != "" {
		if err := validateExternalAPIBase(next.LLM.BaseURL); err != nil {
			return next, err
		}
	}
	if input.ClearAPIKey {
		next.LLM.APIKey = ""
	} else if trimmed := strings.TrimSpace(input.APIKey); trimmed != "" {
		next.LLM.APIKey = trimmed
		next.LLM.APIKeyProvider, next.LLM.APIKeyBaseURL = next.LLM.Provider, next.LLM.BaseURL
	}
	next.LLM.CLIPath = strings.TrimSpace(input.CLIPath)
	next.LLM.CodexHome = strings.TrimSpace(input.CodexHome)
	if input.Timeout > 0 {
		next.LLM.Timeout = input.Timeout
	}
	return normalizeLocalConfig(next), nil
}

func (s *shellService) GetLocalConfig() (LocalConfigView, error) {
	localConfigMu.Lock()
	defer localConfigMu.Unlock()
	cfg, err := loadLocalConfigLocked()
	if err != nil {
		return LocalConfigView{}, err
	}
	return toLocalConfigView(cfg), nil
}

func (s *shellService) SaveLocalConfig(input LocalConfigInput) (LocalConfigView, error) {
	localConfigMu.Lock()
	defer localConfigMu.Unlock()
	existing, err := loadLocalConfigLocked()
	if err != nil {
		existing = defaultLocalConfig()
	}
	next, err := mergeConfigInput(existing, input)
	if err != nil {
		return LocalConfigView{}, err
	}
	if err := saveLocalConfigLocked(next); err != nil {
		return LocalConfigView{}, fmt.Errorf("保存本机配置失败：%w", err)
	}
	return toLocalConfigView(next), nil
}
