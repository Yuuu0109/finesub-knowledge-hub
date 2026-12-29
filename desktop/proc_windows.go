//go:build windows

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

const (
	winProcessQueryLimitedInformation = 0x1000
	winProcessSetQuota                = 0x0100
	winProcessTerminate               = 0x0001
	winStillActive                    = 259
	winCreateNoWindow                 = 0x08000000
	winJobObjectExtendedLimitInfo     = 9
	winJobObjectLimitKillOnJobClose   = 0x00002000
	winLockfileExclusiveLock          = 0x00000002
	winLockfileFailImmediately        = 0x00000001
)

var (
	modKernel32              = syscall.NewLazyDLL("kernel32.dll")
	procOpenProcess          = modKernel32.NewProc("OpenProcess")
	procGetExitCodeProcess   = modKernel32.NewProc("GetExitCodeProcess")
	procCreateJobObjectW     = modKernel32.NewProc("CreateJobObjectW")
	procSetInfoJobObject     = modKernel32.NewProc("SetInformationJobObject")
	procAssignProcessToJob   = modKernel32.NewProc("AssignProcessToJobObject")
	procLockFileEx           = modKernel32.NewProc("LockFileEx")
	procUnlockFileEx         = modKernel32.NewProc("UnlockFileEx")
)

type winIOCounters struct {
	ReadOperationCount  uint64
	WriteOperationCount uint64
	OtherOperationCount uint64
	ReadTransferCount   uint64
	WriteTransferCount  uint64
	OtherTransferCount  uint64
}

type winJobBasicLimit struct {
	PerProcessUserTimeLimit int64
	PerJobUserTimeLimit     int64
	LimitFlags              uint32
	MinimumWorkingSetSize   uintptr
	MaximumWorkingSetSize   uintptr
	ActiveProcessLimit      uint32
	Affinity                uintptr
	PriorityClass           uint32
	SchedulingClass         uint32
}

type winJobExtendedLimit struct {
	BasicLimitInformation winJobBasicLimit
	IoInfo                winIOCounters
	ProcessMemoryLimit    uintptr
	JobMemoryLimit        uintptr
	PeakProcessMemoryUsed uintptr
	PeakJobMemoryUsed     uintptr
}

func pidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, _, _ := procOpenProcess.Call(winProcessQueryLimitedInformation, 0, uintptr(pid))
	if h == 0 {
		return false
	}
	defer syscall.CloseHandle(syscall.Handle(h))
	var code uint32
	r, _, _ := procGetExitCodeProcess.Call(h, uintptr(unsafe.Pointer(&code)))
	if r == 0 {
		return false
	}
	return code == winStillActive
}

func isRegularEntry(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("拒绝符号链接或联接点：%s", path)
	}
	if data, ok := info.Sys().(*syscall.Win32FileAttributeData); ok {
		if data.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return fmt.Errorf("拒绝符号链接或联接点：%s", path)
		}
	}
	return nil
}

// checkFileUnlocked verifies no other process holds an open handle on dbPath.
func checkFileUnlocked(path string) error {
	ptr, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	h, err := syscall.CreateFile(
		ptr,
		syscall.GENERIC_READ|syscall.GENERIC_WRITE,
		0, // exclusive share mode: fails immediately if Nonoka or SQLite has it open
		nil,
		syscall.OPEN_EXISTING,
		syscall.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		if errors.Is(err, syscall.ERROR_FILE_NOT_FOUND) || errors.Is(err, syscall.ERROR_PATH_NOT_FOUND) {
			return nil
		}
		return errors.New("Nonoka 知识库数据库正被占用，请先完全退出 Nonoka 后重试")
	}
	_ = syscall.CloseHandle(h)
	return nil
}

func acquireLockFile(lockPath string) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	var ov syscall.Overlapped
	r, _, _ := procLockFileEx.Call(
		f.Fd(),
		winLockfileExclusiveLock|winLockfileFailImmediately,
		0,
		1,
		0,
		uintptr(unsafe.Pointer(&ov)),
	)
	if r == 0 {
		_ = f.Close()
		return nil, fmt.Errorf("知识库写锁被占用（%s），请先关闭 Nonoka 或等待其他任务结束", filepath.Base(lockPath))
	}
	return func() {
		var uov syscall.Overlapped
		_, _, _ = procUnlockFileEx.Call(f.Fd(), 0, 1, 0, uintptr(unsafe.Pointer(&uov)))
		_ = f.Close()
	}, nil
}

// runCommandTree launches a CLI command with CREATE_NO_WINDOW inside a Windows
// Job Object so context cancellation or timeout tears down the full process tree.
func runCommandTree(ctx context.Context, exe string, args []string, cwd string, env []string, stdinText string) (int, string, string, error) {
	cmdPath := exe
	cmdArgs := args
	// .cmd / .bat shims (such as npm-installed codex.cmd) must run via cmd.exe /c.
	ext := strings.ToLower(filepath.Ext(exe))
	if ext == ".cmd" || ext == ".bat" {
		comspec := os.Getenv("COMSPEC")
		if comspec == "" {
			comspec = "cmd.exe"
		}
		cmdPath = comspec
		cmdArgs = append([]string{"/d", "/s", "/c", exe}, args...)
	}

	cmd := exec.Command(cmdPath, cmdArgs...)
	cmd.Dir = cwd
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: winCreateNoWindow,
		HideWindow:    true,
	}
	if stdinText != "" {
		cmd.Stdin = strings.NewReader(stdinText)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	job, _, _ := procCreateJobObjectW.Call(0, 0)
	if job != 0 {
		var info winJobExtendedLimit
		info.BasicLimitInformation.LimitFlags = winJobObjectLimitKillOnJobClose
		_, _, _ = procSetInfoJobObject.Call(
			job,
			winJobObjectExtendedLimitInfo,
			uintptr(unsafe.Pointer(&info)),
			unsafe.Sizeof(info),
		)
		defer syscall.CloseHandle(syscall.Handle(job))
	}

	if err := cmd.Start(); err != nil {
		return -1, "", "", err
	}
	if job != 0 && cmd.Process != nil {
		if h, _, _ := procOpenProcess.Call(winProcessSetQuota|winProcessTerminate, 0, uintptr(cmd.Process.Pid)); h != 0 {
			_, _, _ = procAssignProcessToJob.Call(job, h)
			_ = syscall.CloseHandle(syscall.Handle(h))
		}
	}

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	select {
	case err := <-done:
		code := 0
		if err != nil {
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) {
				code = exitErr.ExitCode()
			} else {
				return -1, stdout.String(), stderr.String(), err
			}
		}
		return code, stdout.String(), stderr.String(), nil
	case <-ctx.Done():
		if job != 0 {
			_ = syscall.CloseHandle(syscall.Handle(job))
			job = 0
		}
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		<-done
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return -1, stdout.String(), stderr.String(), errors.New("本机 CLI 执行超时，已回收进程树")
		}
		return -1, stdout.String(), stderr.String(), errors.New("已取消本机汇总任务")
	}
}
