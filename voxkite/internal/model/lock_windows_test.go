//go:build windows

package model

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestWindowsLockHelper(t *testing.T) {
	path := os.Getenv("VOXKITE_LOCK_HELPER_PATH")
	if path == "" {
		return
	}
	_, err := lockFileMode(context.Background(), path, time.Second, os.Getenv("VOXKITE_LOCK_HELPER_SHARED") == "1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprintln(os.Stdout, "locked"); err != nil {
		t.Fatal(err)
	}
	// Leave the handle open until the process exits.
	if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
		t.Fatal(err)
	}
}

func startWindowsLockHelper(t *testing.T, path string, shared bool) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestWindowsLockHelper$")
	mode := "0"
	if shared {
		mode = "1"
	}
	cmd.Env = append(os.Environ(), "VOXKITE_LOCK_HELPER_PATH="+path, "VOXKITE_LOCK_HELPER_SHARED="+mode)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	t.Cleanup(func() {
		_ = stdin.Close()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
				t.Errorf("kill lock helper: %v", err)
			}
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Error("lock helper did not exit after being killed")
			}
		}
	})
	ready := make(chan string, 1)
	go func() { line, _ := bufio.NewReader(stdout).ReadString('\n'); ready <- line }()
	select {
	case line := <-ready:
		if line != "locked\n" && line != "locked\r\n" {
			t.Fatalf("helper readiness: %q", line)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("helper did not acquire lock")
	}
	return cmd
}

func TestWindowsLocksAcrossProcesses(t *testing.T) {
	path := filepath.Join(t.TempDir(), "model.lock")
	child := startWindowsLockHelper(t, path, true)
	releaseShared, err := lockFileMode(context.Background(), path, time.Second, true)
	if err != nil {
		t.Fatalf("second shared lock: %v", err)
	}
	releaseShared()
	_, err = lockFile(context.Background(), path, 30*time.Millisecond)
	if !errors.Is(err, speech.ErrResourceExhausted) {
		t.Fatalf("exclusive timeout: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	timer := time.AfterFunc(30*time.Millisecond, cancel)
	defer timer.Stop()
	defer cancel()
	_, err = lockFile(ctx, path, time.Second)
	if !errors.Is(err, speech.ErrCanceled) {
		t.Fatalf("exclusive cancellation: %v", err)
	}
	if err := child.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	// Wait for the OS to close the helper's handle before acquiring exclusively.
	release, err := lockFile(context.Background(), path, 5*time.Second)
	if err != nil {
		t.Fatalf("exclusive after process exit: %v", err)
	}
	release()
	startWindowsLockHelper(t, path, false)
	_, err = lockFileMode(context.Background(), path, 30*time.Millisecond, true)
	if !errors.Is(err, speech.ErrResourceExhausted) {
		t.Fatalf("shared against exclusive: %v", err)
	}
}

func TestWindowsLockUnexpectedError(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "lock")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	acquired, err := flockTry(f, false)
	if acquired || err == nil {
		t.Fatalf("closed handle: acquired=%v err=%v", acquired, err)
	}
}
