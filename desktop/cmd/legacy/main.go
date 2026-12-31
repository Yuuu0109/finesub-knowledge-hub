// MyGo relaunches the original path after swapping an update. Keep existing
// shortcuts and GitHub's dot-separated download names working across renames.
package main

import (
	"os"
	"os/exec"
	"path/filepath"
)

func hubCommand(exe string, args []string) *exec.Cmd {
	return exec.Command(filepath.Join(filepath.Dir(exe), "FineSub Knowledge Hub.exe"), args...)
}

func main() {
	exe, err := os.Executable()
	if err != nil {
		os.Exit(1)
	}
	cmd := hubCommand(exe, os.Args[1:])
	if cmd.Start() != nil {
		os.Exit(1)
	}
	_ = cmd.Process.Release()
}
