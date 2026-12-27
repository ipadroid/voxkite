//go:build native && windows

package main

import (
	"errors"
	"os"
	"os/exec"
	"testing"
)

func configureNativeCleanup(cmd *exec.Cmd) {}

func killNativeProcessGroup(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return err
	}
	return nil
}

func cleanupNativeProcess(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	if err := killNativeProcessGroup(cmd); err != nil {
		t.Errorf("cannot terminate product process: %v", err)
	}
}
