//go:build linux

package llmruntime

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestLinuxManagedGroupCleanup(t *testing.T) {
	for _, spontaneous := range []bool{false, true} {
		t.Run(strconv.FormatBool(spontaneous), func(t *testing.T) {
			dir := t.TempDir()
			pidfile, ready := filepath.Join(dir, "pid"), filepath.Join(dir, "ready")
			independent := exec.Command("/bin/sleep", "30")
			if err := independent.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = independent.Process.Kill(); _ = independent.Wait() }()
			script := `trap 'exit 0' TERM; (trap '' TERM; echo ready > "$2"; exec /bin/sleep 30) & echo $! > "$1"; while [ ! -f "$3" ]; do sleep 0.02; done; exit 0`
			cmd := exec.Command("/bin/sh", "-c", script, "fixture", pidfile, ready, filepath.Join(dir, "exit"))
			configureManagedCommand(cmd)
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			p := &execProcess{cmd: cmd, done: make(chan struct{})}
			go func() { p.waitErr = p.waitManaged(); close(p.done) }()
			defer func() { _ = p.Stop() }()
			var pid int
			childReady := false
			deadline := time.Now().Add(3 * time.Second)
			for time.Now().Before(deadline) {
				b, err := os.ReadFile(pidfile)
				if err == nil {
					pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
				}
				if _, err := os.Stat(ready); pid > 0 && err == nil {
					childReady = true
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			if !childReady {
				t.Fatal("descendant did not start")
			}
			// Also clean up a descendant if the implementation under test fails.
			defer func() { _ = syscall.Kill(pid, syscall.SIGKILL) }()
			if spontaneous {
				if err := os.WriteFile(filepath.Join(dir, "exit"), nil, 0600); err != nil {
					t.Fatal(err)
				}
				select {
				case <-p.done:
				case <-time.After(8 * time.Second):
					t.Fatal("wait timed out")
				}
			}
			var wg sync.WaitGroup
			errs := make(chan error, 8)
			for i := 0; i < 8; i++ {
				wg.Add(1)
				go func() { defer wg.Done(); errs <- p.Stop() }()
			}
			wg.Wait()
			close(errs)
			for err := range errs {
				if err != nil {
					t.Errorf("Stop: %v", err)
				}
			}
			if err := cmd.Wait(); err == nil || !strings.Contains(err.Error(), "already called") {
				t.Errorf("second Wait = %v", err)
			}
			b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
			if err == nil {
				end := strings.LastIndexByte(string(b), ')')
				if end < 0 || len(b) < end+4 || b[end+2] != 'Z' {
					t.Errorf("descendant still active: %s", b)
				}
			} else if !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
			if err := independent.Process.Signal(syscall.Signal(0)); err != nil {
				t.Errorf("independent process: %v", err)
			}
		})
	}
}

func TestLinuxManagedGroupPermissionFailure(t *testing.T) {
	if value := os.Getenv("VOXKITE_TEST_GROUP_PID"); value != "" {
		pid, err := strconv.Atoi(value)
		if err != nil {
			t.Fatal(err)
		}
		process, err := os.FindProcess(pid)
		if err != nil {
			t.Fatal(err)
		}
		p := &execProcess{cmd: &exec.Cmd{Process: process}}
		if err := p.signalGroup(syscall.SIGTERM); !errors.Is(err, syscall.EPERM) {
			t.Fatalf("signal error = %v, want EPERM", err)
		}
		return
	}
	if os.Geteuid() != 0 {
		t.Skip("requires root to create a less privileged signal sender")
	}
	cmd := exec.Command("/bin/sleep", "30")
	configureManagedCommand(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	helper := exec.Command(os.Args[0], "-test.run=^TestLinuxManagedGroupPermissionFailure$")
	helper.Env = append(os.Environ(), "VOXKITE_TEST_GROUP_PID="+strconv.Itoa(cmd.Process.Pid))
	helper.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: 65534, Gid: 65534}}
	if output, err := helper.CombinedOutput(); err != nil {
		t.Fatalf("unprivileged helper: %v: %s", err, output)
	}
}
