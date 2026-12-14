//go:build darwin

package llmruntime

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestManagedGroupLeaderExitsBeforeIgnoringChild(t *testing.T) {
	dir := t.TempDir()
	pidfile := filepath.Join(dir, "pid")
	readyfile := filepath.Join(dir, "ready")
	child := exec.Command("/bin/sleep", "30")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = child.Process.Kill(); _ = child.Wait() }()
	cmd := exec.Command("/bin/sh", "-c", `trap 'exit 0' TERM; (trap '' TERM; echo ready > "$2"; exec /bin/sleep 10) & echo $! > "$1"; wait`, "fixture", pidfile, readyfile)
	configureManagedCommand(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	p := &execProcess{cmd: cmd, done: make(chan struct{})}
	go func() { p.waitErr = p.waitManaged(); close(p.done) }()
	t.Cleanup(func() { _ = p.Stop() })
	var pid int
	ready := false
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		b, err := os.ReadFile(pidfile)
		if err == nil {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
			if _, readyErr := os.Stat(readyfile); pid > 0 && readyErr == nil {
				ready = true
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !ready {
		t.Fatal("child did not start")
	}
	if err := p.Stop(); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("/bin/ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 || len(out) != 0 {
			t.Fatalf("inspect fixture descendant: %v", err)
		}
	} else if state := strings.TrimSpace(string(out)); !strings.HasPrefix(state, "Z") {
		t.Errorf("descendant still running: %q", state)
	}
	if err := child.Process.Signal(syscall.Signal(0)); err != nil {
		t.Fatalf("independent process died: %v", err)
	}
}

func TestManagedGroupNormalExitClosesCleanly(t *testing.T) {
	cmd := exec.Command("/usr/bin/true")
	configureManagedCommand(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	p := &execProcess{cmd: cmd, done: make(chan struct{})}
	go func() { p.waitErr = p.waitManaged(); close(p.done) }()
	select {
	case <-p.done:
	case <-time.After(3 * time.Second):
		t.Fatal("wait timed out")
	}
	if p.waitErr != nil {
		t.Fatalf("wait: %v", p.waitErr)
	}
	if err := p.Stop(); err != nil {
		t.Fatalf("stop after a normal exit: %v", err)
	}
}

func TestManagedGroupSignalFailureIsReported(t *testing.T) {
	// An invalid signal is a real error on a live group.
	cmd := exec.Command("/bin/sleep", "30")
	configureManagedCommand(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	p := &execProcess{cmd: cmd}
	defer func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); _ = cmd.Wait() }()
	if err := p.signalGroup(syscall.Signal(-1)); err == nil {
		t.Fatal("invalid signal accepted")
	}
}

func TestManagedGroupUnconfirmedCleanupBlocksReplacement(t *testing.T) {
	done := make(chan struct{})
	close(done)
	p := &execProcess{done: done, groupErr: syscall.EPERM}
	s := &Supervisor{proc: p, retiring: true}
	if s.Running() {
		t.Fatal("retiring process group reported as running")
	}
	if _, err := s.Acquire(context.Background()); !errors.Is(err, syscall.EPERM) {
		t.Fatalf("acquire replaced process with unconfirmed cleanup: %v", err)
	}
	if err := s.stopLocked(); !errors.Is(err, syscall.EPERM) {
		t.Fatalf("stop lost the group cleanup error: %v", err)
	}
}
