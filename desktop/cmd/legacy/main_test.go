package main

import (
	"path/filepath"
	"slices"
	"testing"
)

func TestHubCommand(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "本机 目录")
	args := []string{"--server", "https://example.invalid", "a & b"}
	for _, old := range []string{"FineSub Review.exe", "FineSub.Review.exe", "FineSub.Knowledge.Hub.exe"} {
		cmd := hubCommand(filepath.Join(dir, old), args)
		if cmd.Path != filepath.Join(dir, "FineSub Knowledge Hub.exe") || !slices.Equal(cmd.Args[1:], args) {
			t.Fatalf("incorrect relaunch from %s: %v", old, cmd.Args)
		}
	}
}
