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

func cleanupNativeProcess(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil && err != syscall.ESRCH {
		t.Errorf("cannot terminate product process group: %v", err)
	}
}
