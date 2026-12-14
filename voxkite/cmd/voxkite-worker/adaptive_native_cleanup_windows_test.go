//go:build native && windows

package main

import (
	"errors"
	"os"
	"os/exec"
	"testing"
)

func configureNativeCleanup(cmd *exec.Cmd) {}

func cleanupNativeProcess(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		t.Errorf("cannot terminate product process: %v", err)
	}
}
