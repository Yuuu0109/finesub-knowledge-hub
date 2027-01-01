package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

const profileName = appName

func prepareDesktopProfile() error {
	// mygo generate runs main to discover bindings, without starting the app.
	if os.Getenv("MYGO_GENERATE") != "" {
		return nil
	}
	err := migrateWindowsProfiles(os.Getenv("APPDATA"), os.Getenv("LOCALAPPDATA"))
	if err != nil {
		// MyGo's dialogs are not available until App.Run starts.
		message := "无法迁移本机数据。请关闭旧版程序，检查以下目录后重新启动。\n\n" + strings.ReplaceAll(err.Error(), "\x00", "")
		_, _ = windows.MessageBox(0, windows.StringToUTF16Ptr(message), windows.StringToUTF16Ptr(appName), windows.MB_ICONERROR)
	}
	return err
}

type profileMove struct {
	old, next string
}

// Each directory stays on its own volume. Renaming preserves everything,
// including private files, without copying or recursively deleting any tree.
func planProfileMove(root string) (*profileMove, error) {
	if root == "" {
		return nil, nil
	}
	if !filepath.IsAbs(root) {
		return nil, fmt.Errorf("应用数据目录必须是绝对路径：%s", root)
	}
	old := filepath.Join(root, legacyProfileName)
	info, err := os.Lstat(old)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("旧数据路径不是文件夹：%s", old)
	}
	if err := isRegularEntry(old); err != nil {
		return nil, err
	}
	next := filepath.Join(root, profileName)
	if _, err := os.Lstat(next); err == nil {
		return nil, fmt.Errorf("新旧目录同时存在，未覆盖任何数据。请先备份并核对这两个目录。\n%s\n%s", old, next)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return &profileMove{old, next}, nil
}

func moveProfileDir(from, to string) error {
	// Never replace a destination created after the preflight. WebView2 can
	// keep files open for several seconds after the previous EXE has exited.
	timeout := time.Second
	if _, err := os.Lstat(filepath.Join(from, "WebView2")); err == nil {
		timeout = 15 * time.Second
	}
	deadline := time.Now().Add(timeout)
	src, dst := windows.StringToUTF16Ptr(from), windows.StringToUTF16Ptr(to)
	for {
		err := windows.MoveFile(src, dst)
		if err == nil {
			return nil
		}
		busy := errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_SHARING_VIOLATION)
		if !busy || time.Now().After(deadline) {
			return &os.LinkError{Op: "迁移目录", Old: from, New: to, Err: err}
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func migrateWindowsProfiles(roamingRoot, localRoot string) (result error) {
	roaming, err := planProfileMove(roamingRoot)
	if err != nil {
		return err
	}
	var local *profileMove
	if !strings.EqualFold(filepath.Clean(roamingRoot), filepath.Clean(localRoot)) {
		local, err = planProfileMove(localRoot)
		if err != nil {
			return err
		}
	}
	if roaming == nil && local == nil {
		return nil
	}

	// Guard the short interval in which slot paths are being rewritten.
	// The handle disappears automatically if the process exits.
	mutex, err := windows.CreateMutex(nil, false, windows.StringToUTF16Ptr(`Local\FineSub.KnowledgeHub.ProfileMigration`))
	if mutex != 0 {
		defer windows.CloseHandle(mutex)
	}
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return errors.New("另一个窗口正在迁移本机数据，请稍后重试")
	}
	if err != nil {
		return err
	}
	if local != nil {
		if err := moveProfileDir(local.old, local.next); err != nil {
			return err
		}
		defer func() {
			if result != nil {
				result = errors.Join(result, moveProfileDir(local.next, local.old))
			}
		}()
	}
	if roaming == nil {
		return nil
	}
	return roaming.moveWithSlots()
}

func (m profileMove) moveWithSlots() error {
	state := filepath.Join(m.old, "nonoka-slots", nonokaStateFile)
	before, unlock, err := readLockedProfileSlots(state)
	if errors.Is(err, os.ErrNotExist) {
		return moveProfileDir(m.old, m.next)
	}
	if err != nil {
		return err
	}

	// Write atomically before the final rename. After an interruption either
	// the legacy directory still exists (safe to retry) or all paths are ready.
	after, err := rebaseSlotState(before, m.old, m.next)
	changed := err == nil && !bytes.Equal(before, after)
	if changed {
		err = writePrivateFile(state, after)
	}
	unlock() // Windows requires all handles closed before moving the directory.
	if err != nil {
		return fmt.Errorf("无法迁移 %s：%w", state, err)
	}
	if err := moveProfileDir(m.old, m.next); err != nil {
		if changed {
			err = errors.Join(err, restoreProfileSlots(state, before, after))
		}
		return err
	}
	return nil
}

func readLockedProfileSlots(state string) ([]byte, func(), error) {
	slots := filepath.Dir(state)
	lock := filepath.Join(slots, ".slots.lock")
	for _, path := range []string{filepath.Dir(slots), slots, state, lock} {
		if err := isRegularEntry(path); err != nil {
			return nil, nil, err
		}
	}
	if _, err := os.Lstat(state); err != nil {
		return nil, nil, err
	}
	unlock, err := acquireLockFile(lock)
	if err != nil {
		return nil, nil, err
	}
	data, err := os.ReadFile(state)
	if err != nil {
		unlock()
		return nil, nil, err
	}
	return data, unlock, nil
}

// A legacy client may have saved its own changes while the directory was
// locked by Windows. Never overwrite a newer list or recreate a missing one.
func restoreProfileSlots(state string, before, after []byte) error {
	current, unlock, err := readLockedProfileSlots(state)
	if err != nil {
		return err
	}
	defer unlock()
	if !bytes.Equal(current, after) {
		return fmt.Errorf("知识库列表已被其他程序修改，已保留最新内容：%s", state)
	}
	return writePrivateFile(state, before)
}
