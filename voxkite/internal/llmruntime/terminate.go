package llmruntime

import (
	"errors"
	"time"
)

var errExitWaitTimeout = errors.New("timed out waiting for managed llama-server exit; process reaping is not confirmed")

const terminationTimeout = 5 * time.Second

func waitForExit(done <-chan struct{}, timeout time.Duration) error {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
		return nil
	case <-timer.C:
		return errExitWaitTimeout
	}
}
