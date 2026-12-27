//go:build native && unix

package main

import (
	"os/exec"
	"syscall"
	"testing"
)

func configureNativeCleanup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func killNativeProcessGroup(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil && err != syscall.ESRCH {
		return err
	}
	return nil
}

func cleanupNativeProcess(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	if err := killNativeProcessGroup(cmd); err != nil {
		t.Errorf("cannot terminate product process group: %v", err)
	}
}
