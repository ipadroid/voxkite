package llmruntime

import (
	"errors"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestTerminateWaitIsBounded(t *testing.T) {
	for _, notify := range []bool{false, true} {
		t.Run(map[bool]string{false: "withheld", true: "completed"}[notify], func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^TestSupervisorProcessHelper$")
			cmd.Env = append(os.Environ(), "VOXKITE_PROCESS_HELPER=wait")
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			done := make(chan struct{})
			waited := make(chan struct{})
			go func() {
				_ = cmd.Wait()
				if notify {
					close(done)
				}
				close(waited)
			}()
			start := time.Now()
			err := terminateWithTimeout(cmd, done, 50*time.Millisecond)
			if notify && err != nil {
				t.Fatalf("termination: %v", err)
			}
			if !notify && !errors.Is(err, errExitWaitTimeout) {
				t.Fatalf("expected timeout, got %v", err)
			}
			if time.Since(start) > time.Second {
				t.Fatalf("termination took %v", time.Since(start))
			}
			select {
			case <-waited:
			case <-time.After(time.Second):
				t.Fatal("child not reaped")
			}
		})
	}
}
