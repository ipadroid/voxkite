//go:build darwin

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/llmruntime"
	"golang.org/x/sys/unix"
)

const managedOwnerFixtureArg = "--voxkite-managed-owner-fixture"

func init() {
	if len(os.Args) < 2 || os.Args[1] != managedOwnerFixtureArg {
		return
	}
	// The subprocesses only run the owner or server fixture. Running TestMain
	// would build the E2E worker again inside the server's startup deadline.
	switch os.Getenv("VOX_OWNER_HELPER") {
	case "owner":
		args := []string{"__managed-owner"}
		if os.Getenv("VOX_RECEIPT") != "" {
			args = append(args, "--cleanup-receipt")
		}
		if os.Getenv("VOX_GENERATION_TRACKING") != "" {
			args = append(args, "--generation-cleanup")
		}
		if os.Getenv("VOX_EXTRA") != "" {
			args = append(args, "secret-extra")
		}
		if os.Getenv("VOX_SHORT") != "" {
			managedOwnerTimeout = 150 * time.Millisecond
		}
		os.Exit(runWithExit(args, os.Stderr, nil))
	case "server":
		if os.Getenv("VOX_HOLD_CLEANUP") != "" {
			term, release := make(chan os.Signal, 1), make(chan os.Signal, 1)
			signal.Notify(term, syscall.SIGTERM)
			signal.Notify(release, syscall.SIGUSR1)
			go func() {
				<-term
				<-release
				os.Exit(0)
			}()
		}
		var host, port, model string
		for i := 0; i+1 < len(os.Args); i++ {
			switch os.Args[i] {
			case "--host":
				host = os.Args[i+1]
			case "--port":
				port = os.Args[i+1]
			case "-m":
				model = os.Args[i+1]
			}
		}
		if err := os.WriteFile(os.Getenv("VOX_MARKER"), []byte(strconv.Itoa(os.Getpid())), 0600); err != nil {
			os.Exit(2)
		}
		mux := http.NewServeMux()
		mux.HandleFunc("/v1/models", func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer "+os.Getenv(llmruntime.APIKeyEnv) {
				w.WriteHeader(401)
				return
			}
			fmt.Fprintf(w, `{"data":[{"id":%q}]}`, model)
		})
		s := http.Server{Addr: host + ":" + port, Handler: mux, ReadHeaderTimeout: time.Second}
		if s.ListenAndServe() != nil {
			os.Exit(2)
		}
		os.Exit(0)
	default:
		os.Exit(exitUsage)
	}
}

func ownerFixture(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	marker := filepath.Join(dir, "pid")
	script := "#!/bin/sh\nexport VOX_OWNER_HELPER=server\nexec \"$VOX_OWNER_FIXTURE_EXE\" " + managedOwnerFixtureArg + " \"$@\"\n"
	if err := os.WriteFile(filepath.Join(dir, llmruntime.ServerEntrypoint), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	model := filepath.Join(dir, "model-secret")
	if err := os.WriteFile(model, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	return dir, marker
}

func ownerFixtureCommand(t *testing.T, ctx context.Context, marker string) *exec.Cmd {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, exe, managedOwnerFixtureArg)
	cmd.Env = append(os.Environ(),
		"VOX_OWNER_HELPER=owner", "VOX_OWNER_FIXTURE_EXE="+exe, "VOX_MARKER="+marker,
		"VOX_RECEIPT=", "VOX_GENERATION_TRACKING=", "VOX_EXTRA=", "VOX_SHORT=", "VOX_HOLD_CLEANUP=",
	)
	return cmd
}

func TestManagedOwnerEntry(t *testing.T) {
	for _, mode := range []string{"success", "badframe", "readtimeout", "writetimeout", "extra", "badfd", "regular", "missing"} {
		t.Run(mode, func(t *testing.T) {
			dir, marker := ownerFixture(t)
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			cmd := ownerFixtureCommand(t, ctx, marker)
			cmd.Env = append(cmd.Env, "VOX_SHORT=1")
			if mode == "extra" {
				cmd.Env = append(cmd.Env, "VOX_EXTRA=1")
			}
			sr, sw, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			rr, rw, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			lr, lw, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer sw.Close()
			defer rr.Close()
			defer lw.Close()
			cmd.ExtraFiles = []*os.File{sr, rw, lr}
			if mode == "badfd" {
				cmd.ExtraFiles = []*os.File{sw, rw, lr}
			}
			if mode == "regular" {
				f, e := os.Open(filepath.Join(dir, "model-secret"))
				if e != nil {
					t.Fatal(e)
				}
				defer f.Close()
				cmd.ExtraFiles = []*os.File{f, rw, lr}
			}
			if mode == "missing" {
				cmd.ExtraFiles = nil
			}
			if mode == "writetimeout" {
				if err = fillOwnerPipe(rw); err != nil {
					t.Fatal(err)
				}
			}
			var stdout, stderr bytes.Buffer
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr
			if err = cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if cmd.ProcessState == nil {
					_ = lw.Close()
					_ = cmd.Wait()
				}
			}()
			sr.Close()
			rw.Close()
			lr.Close()
			if mode == "success" || mode == "writetimeout" {
				err = llmruntime.WriteDarwinOwnerStart(sw, llmruntime.SupervisorOptions{InstallDir: dir, ModelPath: filepath.Join(dir, "model-secret"), StartupTimeout: 5 * time.Second})
				if err != nil {
					t.Fatal(err)
				}
				sw.Close()
			} else if mode == "badframe" {
				if _, err = sw.Write([]byte{0, 0, 0, 1, '{'}); err != nil {
					t.Fatal(err)
				}
				sw.Close()
			}
			if mode == "success" {
				if err = rr.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
					t.Fatal(err)
				}
				endpoint, e := llmruntime.ReadDarwinOwnerReady(rr)
				if e != nil || endpoint.APIKey == "" {
					t.Fatalf("ready: %v", e)
				}
				if e = lw.Close(); e != nil {
					t.Fatal(e)
				}
			}
			err = cmd.Wait()
			wantExit, wantStderr := exitFailure, "voxkite-worker: managed owner failed\n"
			if mode == "success" {
				wantExit, wantStderr = exitOK, ""
			} else if mode == "extra" {
				wantExit, wantStderr = exitUsage, "voxkite-worker: invalid managed owner invocation\n"
			}
			if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != wantExit || (wantExit == exitOK && err != nil) {
				t.Fatalf("unexpected owner exit: %v, want exit %d", err, wantExit)
			}
			if mode == "success" || mode == "writetimeout" {
				data, e := os.ReadFile(marker)
				if e != nil {
					t.Fatal(e)
				}
				pid, e := strconv.Atoi(string(data))
				if e != nil {
					t.Fatal(e)
				}
				if e = syscall.Kill(pid, 0); e != syscall.ESRCH {
					t.Fatalf("managed process survived: %v", e)
				}
			}
			if ctx.Err() != nil {
				t.Fatal("entry blocked")
			}
			if stdout.Len() != 0 || stderr.String() != wantStderr {
				t.Fatal("owner wrote unexpected command output")
			}
		})
	}
}

func TestManagedOwnerWriteDeadline(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	if err = fillOwnerPipe(w); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	err = writeOwnerReady(w, llmruntime.Endpoint{BaseURL: "http://127.0.0.1:1234", APIKey: "secret"}, 150*time.Millisecond)
	if err == nil || time.Since(start) > 2*time.Second {
		t.Fatalf("deadline: %v after %v", err, time.Since(start))
	}
}

func TestManagedOwnerCleanupReceipt(t *testing.T) {
	for _, mode := range []string{"success", "extra", "badframe", "missing", "read-end", "named-fifo", "ready-failure", "interrupted", "broken-pipe", "full-pipe"} {
		t.Run(mode, func(t *testing.T) {
			dir, marker := ownerFixture(t)
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			cmd := ownerFixtureCommand(t, ctx, marker)
			cmd.Env = append(cmd.Env, "VOX_RECEIPT=1")
			if mode == "extra" {
				cmd.Env = append(cmd.Env, "VOX_EXTRA=1")
			}
			if mode == "success" {
				cmd.Env = append(cmd.Env, "VOX_HOLD_CLEANUP=1")
			}
			sr, sw := managedOwnerTestPipe(t)
			rr, rw := managedOwnerTestPipe(t)
			lr, lw := managedOwnerTestPipe(t)
			cr, cw := managedOwnerTestPipe(t)
			cmd.ExtraFiles = []*os.File{sr, rw, lr}
			switch mode {
			case "missing":
			case "read-end":
				cmd.ExtraFiles = append(cmd.ExtraFiles, cr)
			case "named-fifo":
				fifo := filepath.Join(dir, "receipt-fifo")
				if err := unix.Mkfifo(fifo, 0600); err != nil {
					t.Fatal(err)
				}
				r, err := os.OpenFile(fifo, os.O_RDONLY|unix.O_NONBLOCK, 0)
				if err != nil {
					t.Fatal(err)
				}
				defer r.Close()
				w, err := os.OpenFile(fifo, os.O_WRONLY|unix.O_NONBLOCK, 0)
				if err != nil {
					t.Fatal(err)
				}
				defer w.Close()
				cmd.ExtraFiles = append(cmd.ExtraFiles, w)
				cr = r
			default:
				cmd.ExtraFiles = append(cmd.ExtraFiles, cw)
			}
			switch mode {
			case "full-pipe":
				if err := fillOwnerPipe(cw); err != nil {
					t.Fatal(err)
				}
			case "ready-failure":
				closeManagedOwnerTestFile(t, rr)
			case "broken-pipe":
				closeManagedOwnerTestFile(t, cr)
			}
			var err error
			if mode == "badframe" {
				_, err = sw.Write([]byte{0, 0, 0, 1, '{'})
			} else {
				err = llmruntime.WriteDarwinOwnerStart(sw, llmruntime.SupervisorOptions{
					InstallDir: dir, ModelPath: filepath.Join(dir, "model-secret"), StartupTimeout: 5 * time.Second,
				})
			}
			if err != nil {
				t.Fatal(err)
			}
			closeManagedOwnerTestFile(t, sw)
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if cmd.ProcessState == nil {
					_ = lw.Close()
					_ = cmd.Wait()
				}
			}()
			for _, file := range []*os.File{sr, rw, lr, cw} {
				closeManagedOwnerTestFile(t, file)
			}
			if mode == "named-fifo" {
				closeManagedOwnerTestFile(t, cmd.ExtraFiles[3])
			}
			switch mode {
			case "success", "interrupted", "broken-pipe", "full-pipe":
				if err := rr.SetReadDeadline(time.Now().Add(6 * time.Second)); err != nil {
					t.Fatal(err)
				}
				if _, err := llmruntime.ReadDarwinOwnerReady(rr); err != nil {
					t.Fatalf("readiness: %v, expected a running synthetic server", err)
				}
				pid := managedOwnerTestPID(t, marker)
				switch mode {
				case "success":
					released := false
					defer func() {
						if !released {
							if err := syscall.Kill(pid, syscall.SIGUSR1); err != nil && err != syscall.ESRCH {
								t.Error(err)
							}
						}
					}()
					closeManagedOwnerTestFile(t, lw)
					if err := cr.SetReadDeadline(time.Now().Add(150 * time.Millisecond)); err != nil {
						t.Fatal(err)
					}
					var receipt [1]byte
					if n, err := cr.Read(receipt[:]); n != 0 || !errors.Is(err, os.ErrDeadlineExceeded) {
						t.Fatalf("receipt while server held cleanup: read %d bytes, err %v", n, err)
					}
					if err := syscall.Kill(pid, syscall.SIGUSR1); err != nil {
						t.Fatal(err)
					}
					released = true
					if err := cr.SetReadDeadline(time.Now().Add(6 * time.Second)); err != nil {
						t.Fatal(err)
					}
					if err := llmruntime.ReadDarwinOwnerCleanupReceipt(cr); err != nil {
						t.Fatal(err)
					}
					if err := syscall.Kill(pid, 0); err != syscall.ESRCH {
						t.Fatalf("managed process still present at receipt EOF: %v", err)
					}
				case "interrupted":
					if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
						t.Fatal(err)
					}
				default:
					closeManagedOwnerTestFile(t, lw)
				}
			}

			err = cmd.Wait()
			wantExit, wantStderr := exitFailure, "voxkite-worker: managed owner failed\n"
			switch mode {
			case "success":
				wantExit, wantStderr = exitOK, ""
			case "extra":
				wantExit, wantStderr = exitUsage, "voxkite-worker: invalid managed owner invocation\n"
			}
			if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != wantExit || (wantExit == exitOK && err != nil) {
				t.Fatalf("owner exit %v, want %d", err, wantExit)
			}
			if ctx.Err() != nil || stdout.Len() != 0 || stderr.String() != wantStderr {
				t.Fatalf("unexpected command result: context %v, stdout %q, stderr %q", ctx.Err(), &stdout, &stderr)
			}
			switch mode {
			case "success", "broken-pipe":
			default:
				if mode != "named-fifo" {
					if err := cr.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
						t.Fatal(err)
					}
				}
				data, err := io.ReadAll(cr)
				if err != nil {
					t.Fatal(err)
				}
				if mode == "full-pipe" {
					if len(data) == 0 || bytes.Count(data, []byte{0}) != len(data) {
						t.Fatal("full receipt pipe did not contain only the original filler")
					}
				} else if len(data) != 0 {
					t.Fatalf("failed invocation emitted %d receipt bytes", len(data))
				}
			}
			switch mode {
			case "success", "ready-failure", "interrupted", "broken-pipe", "full-pipe":
				if err := syscall.Kill(managedOwnerTestPID(t, marker), 0); err != syscall.ESRCH {
					t.Fatalf("managed process survived: %v", err)
				}
			default:
				if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("invalid invocation launched the server: %v", err)
				}
			}
		})
	}
}

func managedOwnerTestPipe(t *testing.T) (*os.File, *os.File) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, file := range []*os.File{r, w} {
			if err := file.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
				t.Error(err)
			}
		}
	})
	return r, w
}

func closeManagedOwnerTestFile(t *testing.T, file *os.File) {
	t.Helper()
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

func managedOwnerTestPID(t *testing.T, marker string) int {
	t.Helper()
	data, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(string(data))
	if err != nil || pid <= 0 {
		t.Fatalf("invalid synthetic server PID: %q", data)
	}
	return pid
}

func fillOwnerPipe(w *os.File) error {
	fd := int(w.Fd())
	if err := unix.SetNonblock(fd, true); err != nil {
		return err
	}
	data := make([]byte, 4096)
	for {
		_, err := unix.Write(fd, data)
		if err == unix.EAGAIN {
			if len(data) > 1 {
				data = data[:1]
				continue
			}
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func TestManagedOwnerGenerationReceiptAfterReadyFailure(t *testing.T) {
	dir, marker := ownerFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	cmd := ownerFixtureCommand(t, ctx, marker)
	cmd.Env = append(cmd.Env, "VOX_GENERATION_TRACKING=1")
	sr, sw := managedOwnerTestPipe(t)
	rr, rw := managedOwnerTestPipe(t)
	lr, lw := managedOwnerTestPipe(t)
	defer lw.Close()
	cr, cw := managedOwnerTestPipe(t)
	cmd.ExtraFiles = []*os.File{sr, rw, lr, cw}
	closeManagedOwnerTestFile(t, rr)
	if err := llmruntime.WriteDarwinOwnerStart(sw, llmruntime.SupervisorOptions{
		InstallDir: dir, ModelPath: filepath.Join(dir, "model-secret"), StartupTimeout: 5 * time.Second,
	}); err != nil {
		t.Fatal(err)
	}
	closeManagedOwnerTestFile(t, sw)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	for _, file := range []*os.File{sr, rw, lr, cw} {
		closeManagedOwnerTestFile(t, file)
	}
	var exitErr *exec.ExitError
	if err := cmd.Wait(); !errors.As(err, &exitErr) || exitErr.ExitCode() != exitFailure {
		t.Fatalf("expected the owner readiness write to fail, got %v", err)
	}
	if err := cr.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(io.LimitReader(cr, 3))
	want := []byte{llmruntime.OwnerTrackingStarted, llmruntime.OwnerTrackingCleaned}
	if err != nil || !bytes.Equal(data, want) {
		t.Fatalf("owner receipt %v, err %v, want %v and EOF", data, err, want)
	}
	if err := unix.Kill(managedOwnerTestPID(t, marker), 0); !errors.Is(err, unix.ESRCH) {
		t.Fatalf("managed process still present after receipt: %v", err)
	}
}
