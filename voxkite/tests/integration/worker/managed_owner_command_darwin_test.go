//go:build darwin

package worker

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/llmruntime"
	"golang.org/x/sys/unix"
)

// TestS0602PGFixture owns the lease; the parent test controls only this process.
func TestS0602PGFixture(t *testing.T) {
	if os.Getenv("S0602PG_FIXTURE") != "1" {
		return
	}
	time.AfterFunc(20*time.Second, func() { os.Exit(3) })
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	dir := os.Getenv("S0602PG_DIR")
	worker := os.Getenv("S0602PG_WORKER")
	opts := llmruntime.SupervisorOptions{InstallDir: dir, ModelPath: filepath.Join(dir, "model.gguf"), StartupTimeout: 6 * time.Second}
	var c *llmruntime.DarwinOwnerClient
	var err error
	if os.Getenv("S0602PJ_RECEIPT") == "1" {
		writer := os.NewFile(3, "cleanup receipt writer")
		c, err = llmruntime.StartDarwinOwnerWithCleanupReceipt(ctx, worker, opts, writer)
	} else {
		c, err = llmruntime.StartDarwinOwner(ctx, worker, opts)
	}
	if os.Getenv("S0602PJ_START_FAILURE") == "1" && err != nil && ctx.Err() == nil {
		os.Exit(0)
	}
	if err != nil {
		os.Exit(4)
	}
	if _, err := os.Stdout.Write([]byte{1}); err != nil {
		os.Exit(5)
	}
	var b [1]byte
	if _, err := io.ReadFull(os.Stdin, b[:]); err != nil || b[0] != 1 {
		os.Exit(6)
	}
	closeCtx, done := context.WithTimeout(context.Background(), 5*time.Second)
	defer done()
	if c.Close(closeCtx) != nil || c.Wait(closeCtx) != nil {
		os.Exit(7)
	}
	os.Exit(0)
}

// pgProcess inspects only a PID learned from the fixture's own marker or parent.
func pgProcess(pid int) ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/bin/ps", "-o", "pid=,ppid=,pgid=,command=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		if e, ok := err.(*exec.ExitError); ok && e.ExitCode() == 1 && ctx.Err() == nil {
			return nil, nil
		}
		return nil, fmt.Errorf("process inspection failed")
	}
	return strings.Fields(string(out)), nil
}

func TestS0602PGManagedOwnerCommand(t *testing.T) {
	testManagedOwnerCommand(t, false, []string{"normal", "crash"})
}

func TestS0602PJManagedOwnerCleanupReceipt(t *testing.T) {
	testManagedOwnerCommand(t, true, []string{"normal", "crash", "failed startup"})
}

func testManagedOwnerCommand(t *testing.T, withReceipt bool, modes []string) {
	t.Helper()
	skipWithoutWorker(t)
	for _, mode := range modes {
		t.Run(mode, func(t *testing.T) {
			failStartup := mode == "failed startup"
			dir := t.TempDir()
			exe, err := os.Executable()
			if err != nil {
				t.Fatal("test executable unavailable")
			}
			marker := filepath.Join(dir, "server-marker")
			script := fmt.Sprintf("#!/bin/sh\nexport S0602PB_ROLE=server\nexec %s -test.run=^TestS0602PBHelper$ -- \"$@\"\n", strconv.Quote(exe))
			if !failStartup {
				if err := os.WriteFile(filepath.Join(dir, llmruntime.ServerEntrypoint), []byte(script), 0700); err != nil {
					t.Fatal("server fixture setup failed")
				}
			}
			if err := os.WriteFile(filepath.Join(dir, "model.gguf"), []byte("fixture"), 0600); err != nil {
				t.Fatal("model fixture setup failed")
			}
			control := exec.Command("/bin/sleep", "30")
			if err := control.Start(); err != nil {
				t.Fatal("control start failed")
			}
			defer func() {
				if err := control.Process.Kill(); err != nil {
					t.Error("control cleanup failed")
				}
				if err := control.Wait(); err == nil {
					t.Error("control exited unexpectedly")
				}
			}()
			inputR, inputW, err := os.Pipe()
			if err != nil {
				t.Fatal("control pipe failed")
			}
			defer inputW.Close()
			outputR, outputW, err := os.Pipe()
			if err != nil {
				inputR.Close()
				t.Fatal("ready pipe failed")
			}
			defer outputR.Close()
			cmd := exec.Command(exe, "-test.run=^TestS0602PGFixture$")
			cmd.Env = append(os.Environ(), "S0602PG_FIXTURE=1", "S0602PG_DIR="+dir, "S0602PG_WORKER="+workerBinary, "S0602PB_MARKER="+marker)
			cmd.Stdin, cmd.Stdout = inputR, outputW
			var receiptR, receiptW *os.File
			if withReceipt {
				receiptR, receiptW, err = os.Pipe()
				if err != nil {
					inputR.Close()
					outputW.Close()
					t.Fatal("receipt pipe failed")
				}
				defer receiptR.Close()
				cmd.Env = append(cmd.Env, "S0602PJ_RECEIPT=1")
				cmd.ExtraFiles = []*os.File{receiptW}
			}
			if failStartup {
				cmd.Env = append(cmd.Env, "S0602PJ_START_FAILURE=1")
			}
			started := time.Now()
			startErr := cmd.Start()
			if receiptW != nil {
				if err := receiptW.Close(); err != nil {
					t.Error("observer's writer close failed")
				}
			}
			if startErr != nil {
				inputR.Close()
				outputW.Close()
				t.Fatal("fixture start failed")
			}
			if err := inputR.Close(); err != nil {
				t.Error("input close failed")
			}
			if err := outputW.Close(); err != nil {
				t.Error("output close failed")
			}
			waited := make(chan error, 1)
			go func() { waited <- cmd.Wait() }()
			reaped := false
			defer func() {
				if !reaped {
					if err := cmd.Process.Kill(); err != nil && err != os.ErrProcessDone {
						t.Error("fixture cleanup failed")
					}
					select {
					case <-waited:
					case <-time.After(3 * time.Second):
						t.Error("fixture wait timed out")
					}
				}
			}()
			// The server independently self-expires after 12 seconds even on failure.
			defer func() {
				deadline := time.Now().Add(15 * time.Second)
				for time.Now().Before(deadline) {
					data, err := os.ReadFile(marker)
					if os.IsNotExist(err) {
						return
					}
					if err != nil {
						t.Error("marker cleanup read failed")
						return
					}
					pid, err := strconv.Atoi(string(data))
					if err != nil {
						t.Error("invalid cleanup marker")
						return
					}
					fields, err := pgProcess(pid)
					if err != nil {
						t.Error(err)
						return
					}
					if len(fields) == 0 {
						return
					}
					time.Sleep(50 * time.Millisecond)
				}
				t.Error("server fixture did not self-expire")
			}()
			if err := outputR.SetReadDeadline(time.Now().Add(9 * time.Second)); err != nil {
				t.Fatal("ready deadline failed")
			}
			var b [1]byte
			if failStartup {
				if n, err := outputR.Read(b[:]); n != 0 || err != io.EOF {
					t.Fatal("expected fixture to fail before Ready")
				}
				select {
				case err := <-waited:
					reaped = true
					if err != nil {
						t.Fatal("fixture did not observe an owner startup error")
					}
				case <-time.After(3 * time.Second):
					t.Fatal("failed fixture exit timed out")
				}
				if err := receiptR.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
					t.Fatal("receipt deadline failed")
				}
				if n, err := receiptR.Read(b[:]); n != 0 || err != io.EOF {
					t.Fatalf("failed startup receipt read %d bytes, err=%v, want empty EOF", n, err)
				}
				return
			}
			if _, err := io.ReadFull(outputR, b[:]); err != nil || b[0] != 1 {
				t.Fatal("fixture did not reach ready")
			}
			data, err := os.ReadFile(marker)
			if err != nil {
				t.Fatal("server marker missing")
			}
			server, err := strconv.Atoi(string(data))
			if err != nil || server <= 0 {
				t.Fatal("invalid server marker")
			}
			sf, err := pgProcess(server)
			if err != nil || len(sf) < 4 {
				t.Fatal("server identity unavailable")
			}
			owner, err := strconv.Atoi(sf[1])
			if err != nil || owner <= 0 {
				t.Fatal("invalid owner identity")
			}
			of, err := pgProcess(owner)
			if err != nil || len(of) < 5 {
				t.Fatal("owner identity unavailable")
			}
			sid, err := unix.Getsid(server)
			if err != nil || sid != server || sf[0] != strconv.Itoa(server) || sf[2] != sf[0] || !strings.Contains(strings.Join(sf[3:], " "), "TestS0602PBHelper") || of[0] != strconv.Itoa(owner) || of[1] != strconv.Itoa(cmd.Process.Pid) || !strings.HasSuffix(of[3], "/voxkite-worker") || of[4] != "__managed-owner" {
				t.Fatal("fixture process identity mismatch")
			}
			if withReceipt && (len(of) != 6 || of[5] != "--cleanup-receipt") {
				t.Fatal("owner receipt invocation mismatch")
			}
			if mode == "normal" {
				if _, err := inputW.Write([]byte{1}); err != nil {
					t.Fatal("fixture close request failed")
				}
			} else {
				if err := cmd.Process.Kill(); err != nil {
					t.Fatal("fixture kill failed")
				}
			}
			select {
			case err := <-waited:
				reaped = true
				if mode == "normal" && err != nil {
					t.Fatal("unexpected fixture exit")
				}
				if mode == "crash" {
					status, ok := cmd.ProcessState.Sys().(syscall.WaitStatus)
					if !ok || !status.Signaled() || status.Signal() != syscall.SIGKILL {
						t.Fatal("fixture did not exit from SIGKILL")
					}
				}
			case <-time.After(6 * time.Second):
				t.Fatal("fixture exit timed out")
			}
			deadline := time.Now().Add(5 * time.Second)
			if fallbackLimit := started.Add(11 * time.Second); fallbackLimit.Before(deadline) {
				deadline = fallbackLimit
			}
			if withReceipt {
				if err := receiptR.SetReadDeadline(deadline); err != nil {
					t.Fatal("receipt deadline failed")
				}
				if err := llmruntime.ReadDarwinOwnerCleanupReceipt(receiptR); err != nil {
					t.Fatal(err)
				}
				if sf, err := pgProcess(server); err != nil || len(sf) != 0 || !time.Now().Before(deadline) {
					t.Fatal("receipt did not confirm server exit before the fixture fallback")
				}
			}
			for {
				sf, se := pgProcess(server)
				of, oe := pgProcess(owner)
				if se != nil || oe != nil {
					t.Fatal("exit inspection failed")
				}
				if len(sf) == 0 && len(of) == 0 && time.Now().Before(deadline) {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("owner or server survived cleanup deadline")
				}
				time.Sleep(50 * time.Millisecond)
			}
			if err := control.Process.Signal(syscall.Signal(0)); err != nil {
				t.Fatal("unrelated control did not survive")
			}
		})
	}
}
