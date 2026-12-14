//go:build windows

package llmruntime

import (
	"errors"
	"os"
	"os/exec"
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
	if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return err
	}
	return waitForExit(done, timeout)
}
