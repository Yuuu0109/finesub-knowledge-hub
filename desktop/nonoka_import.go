package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

//go:embed nonoka_import.py
var nonokaImportScript string

// NonokaPackageInput describes a release that predates precompiled bundles.
// Neither executable paths nor filesystem destinations come from the page.
type NonokaPackageInput struct {
	ReleaseID   string `json:"releaseId"`
	ReleaseName string `json:"releaseName"`
	Profile     string `json:"profile"`
	SHA256      string `json:"sha256"`
	Subjects    int    `json:"subjects"`
	Independent bool   `json:"independent"`
	TeamSlug    string `json:"teamSlug"`
	TeamName    string `json:"teamName"`
}

func nonokaPython(appDir string) (string, error) {
	runtimeDir := filepath.Join(appDir, "runtime")
	raw, err := os.ReadFile(filepath.Join(appDir, "storage.json"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if err == nil {
		var storage struct {
			RuntimeDir string `json:"runtimeDir"`
		}
		if json.Unmarshal(raw, &storage) != nil {
			return "", errors.New("无法读取 Nonoka 的运行环境配置")
		}
		if storage.RuntimeDir != "" {
			runtimeDir = storage.RuntimeDir
		}
	}
	if !filepath.IsAbs(runtimeDir) || strings.HasPrefix(runtimeDir, `\\`) {
		return "", errors.New("Nonoka 运行环境必须在本机")
	}
	layers := filepath.Join(runtimeDir, "layers", "python")
	entries, err := os.ReadDir(layers)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	var python string
	var latest time.Time
	for _, e := range entries {
		dir := filepath.Join(layers, e.Name())
		if !e.IsDir() || isRegularEntry(dir) != nil {
			continue
		}
		info, err := os.Stat(filepath.Join(dir, ".nonoka-layer.json"))
		if err != nil || !info.Mode().IsRegular() || !info.ModTime().After(latest) {
			continue
		}
		exe := filepath.Join(dir, "python.exe")
		if stat, err := os.Stat(exe); err == nil && stat.Mode().IsRegular() && isRegularEntry(exe) == nil {
			python, latest = exe, info.ModTime()
		}
	}
	if python == "" {
		return "", errors.New("未找到 Nonoka X 的 Python 运行环境，请先在 Nonoka X 中安装运行环境")
	}
	return python, nil
}

// Only the verified export goes into the temporary store. The interpreter
// never receives the live knowledge path, the session cookie or LLM keys.
func buildLocalNonokaBundle(appDir string, raw []byte, input NonokaPackageInput) ([]byte, error) {
	tmp, err := os.MkdirTemp("", "finesub-nonoka-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	if err := os.WriteFile(filepath.Join(tmp, "release.zip"), raw, 0o600); err != nil {
		return nil, err
	}
	if err := runNonokaAdapter(appDir, tmp, "导入", input); err != nil {
		return nil, err
	}
	return os.ReadFile(filepath.Join(tmp, "nonoka.zip"))
}

// Resolve the interpreter and the pinned engine from the installed application,
// never from the selected knowledge directory or the WebView.
func runNonokaAdapter(appDir, tmp, operation string, input any) error {
	python, err := nonokaPython(appDir)
	if err != nil {
		return err
	}
	env := []string{"SystemRoot=" + os.Getenv("SystemRoot"), "WINDIR=" + os.Getenv("WINDIR")}
	for _, key := range []string{"HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "TEMP", "TMP"} {
		env = append(env, key+"="+tmp)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	data, err := json.Marshal(input)
	if err != nil {
		return err
	}
	// An inline script with Windows argument quoting can exceed CreateProcess's
	// command line limit. Each operation owns a fresh, private working folder.
	script := filepath.Join(tmp, "nonoka_import.py")
	if err := os.WriteFile(script, []byte(nonokaImportScript), 0o600); err != nil {
		return err
	}
	args := []string{"-B", "-I", "-X", "utf8", script, filepath.Join(appDir, "app-resources")}
	code, stdout, _, err := runCommandTree(ctx, python, args, tmp, env, string(data))
	if err != nil {
		return fmt.Errorf("启动 Nonoka %s失败：%w", operation, err)
	}
	if code != 0 {
		if msg := strings.TrimSpace(stdout); msg != "" {
			return fmt.Errorf("本机%s失败：%s", operation, msg)
		}
		return fmt.Errorf("Nonoka 运行环境无法完成%s，请在 Nonoka 中检查运行环境", operation)
	}
	return nil
}

// ApplyNonokaPackage uses the release's existing download permissions. A
// failed precompiled bundle never falls back to a different artifact.
func (s *shellService) ApplyNonokaPackage(server string, input NonokaPackageInput) (NonokaApplyResult, error) {
	nonokaMu.Lock()
	defer nonokaMu.Unlock()
	if input.Subjects <= 0 || input.Subjects > 2000 {
		return NonokaApplyResult{}, errors.New("知识记录数无效，已停止替换")
	}
	file := "download"
	if input.Independent {
		file = "package"
	}
	raw, err := s.downloadReleaseFile(server, input.ReleaseID, file, input.SHA256)
	if err != nil {
		return NonokaApplyResult{}, err
	}
	appDir := filepath.Join(os.Getenv("APPDATA"), "Nonoka X")
	bundle, err := buildLocalNonokaBundle(appDir, raw, input)
	if err != nil {
		return NonokaApplyResult{}, err
	}
	return applyNonokaBundleBytes(effectiveNonokaDir(), defaultNonokaSlotsDir(), bundle, "", "")
}
