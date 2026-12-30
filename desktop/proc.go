package main

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"strings"
	"time"
)

// An interactive caller must finish reading StdoutPipe before Wait closes it.
// Both interactive and one-shot commands share the same process-tree lifetime.
func runCLICommand(ctx context.Context, cmd *exec.Cmd, exchange func() error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	cmd.WaitDelay = 2 * time.Second
	kill, release, err := startCommandTree(cmd)
	if err != nil {
		return err
	}
	defer release()
	done := make(chan error, 1)
	go func() {
		var protocolErr error
		if exchange != nil {
			protocolErr = exchange()
		}
		waitErr := cmd.Wait()
		if protocolErr != nil {
			done <- protocolErr
		} else {
			done <- waitErr
		}
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		kill()
		<-done
		return ctx.Err()
	}
}

func runCommandTree(ctx context.Context, exe string, args []string, cwd string, env []string, stdinText string) (int, string, string, error) {
	cmd := newCLICommand(exe, args)
	cmd.Dir, cmd.Env = cwd, env
	if stdinText != "" {
		cmd.Stdin = strings.NewReader(stdinText)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := runCLICommand(ctx, cmd, nil)
	code := 0
	if err != nil {
		code = -1
		var exitErr *exec.ExitError
		switch {
		case errors.As(err, &exitErr):
			code, err = exitErr.ExitCode(), nil
		case errors.Is(err, context.DeadlineExceeded):
			err = errors.New("本机 CLI 执行超时，已回收进程树")
		case errors.Is(err, context.Canceled):
			err = errors.New("已取消本机汇总任务")
		}
	}
	return code, stdout.String(), stderr.String(), err
}
