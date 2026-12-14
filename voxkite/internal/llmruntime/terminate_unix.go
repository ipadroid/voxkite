//go:build !windows

package llmruntime

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"
)

func terminate(cmd *exec.Cmd, done <-chan struct{}) error {
	return terminateWithTimeout(cmd, done, terminationTimeout)
}

func terminateWithTimeout(cmd *exec.Cmd, done <-chan struct{}, timeout time.Duration) error {
	select {
	case <-done:
		return nil
	default:
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil && !errors.Is(err, os.ErrProcessDone) {
		if killErr := cmd.Process.Kill(); killErr != nil && !errors.Is(killErr, os.ErrProcessDone) {
			return errors.Join(err, killErr)
		}
		return waitForExit(done, timeout)
	}
	if err := waitForExit(done, timeout); err == nil {
		return nil
	}
	if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return err
	}
	return waitForExit(done, timeout)
}
