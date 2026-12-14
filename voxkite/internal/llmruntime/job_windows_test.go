//go:build windows

package llmruntime

import (
	"errors"
	"os"
	"os/exec"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestJobHelperProcess(t *testing.T) {
	if os.Getenv("VOXKITE_JOB_HELPER") != "1" {
		return
	}
	time.Sleep(2 * time.Minute)
	os.Exit(0)
}

func startJobHelper(t *testing.T) (*exec.Cmd, windows.Handle, <-chan error) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestJobHelperProcess$")
	cmd.Env = append(os.Environ(), "VOXKITE_JOB_HELPER=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait(); close(done) }()
	t.Cleanup(func() {
		if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			t.Errorf("cleanup helper: %v", err)
		}
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("helper did not exit during cleanup")
		}
	})
	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE|windows.PROCESS_QUERY_INFORMATION, false, uint32(cmd.Process.Pid))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := windows.CloseHandle(h); err != nil {
			t.Error(err)
		}
	})
	return cmd, h, done
}

func TestJobStopsAssignedProcess(t *testing.T) {
	for _, action := range []string{"terminate", "close"} {
		t.Run(action, func(t *testing.T) {
			_, process, done := startJobHelper(t)
			job, err := newWindowsJob()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := job.Close(); err != nil {
					t.Error(err)
				}
			})
			if err := job.assign(process); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-done:
				t.Fatalf("helper exited before %s: %v", action, err)
			default:
			}
			if action == "terminate" {
				err = job.terminate(42)
			} else {
				err = job.Close()
			}
			if err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("helper exited successfully instead of being terminated")
				}
			case <-time.After(10 * time.Second):
				t.Fatal("helper did not exit")
			}
			if err := job.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestJobCloseConcurrentAndInvalidAssignment(t *testing.T) {
	job, err := newWindowsJob()
	if err != nil {
		t.Fatal(err)
	}
	if err := job.assign(windows.InvalidHandle); err == nil {
		t.Fatal("invalid process assignment succeeded")
	}
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for i := 0; i < cap(errs); i++ {
		wg.Add(1)
		go func() { defer wg.Done(); errs <- job.Close() }()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
	if !errors.Is(job.assign(windows.InvalidHandle), windows.ERROR_INVALID_HANDLE) {
		t.Error("assignment after close must report invalid handle")
	}
	if !errors.Is(job.terminate(1), windows.ERROR_INVALID_HANDLE) {
		t.Error("termination after close must report invalid handle")
	}
}
