//go:build darwin

package worker

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/llmruntime"
	"github.com/ipadroid/voxkite/internal/workerhost"
	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/protocol/ipc"
	"github.com/ipadroid/voxkite/pkg/speech"
	wk "github.com/ipadroid/voxkite/runtime/worker"
	"golang.org/x/sys/unix"
)

type cleanupRuntime struct{ speech.Runtime }

// TestS0602PBHelper is entered only in the test-owned worker or server.
func TestS0602PBHelper(t *testing.T) {
	role := os.Getenv("S0602PB_ROLE")
	if role == "" {
		return
	}
	fail := func(err error) { fmt.Fprintln(os.Stderr, err); os.Exit(2) }
	if role == "server" {
		args := os.Args
		var host, port, model string
		for i := 0; i+1 < len(args); i++ {
			switch args[i] {
			case "--host":
				host = args[i+1]
			case "--port":
				port = args[i+1]
			case "-m":
				model = args[i+1]
			}
		}
		if err := os.WriteFile(os.Getenv("S0602PB_MARKER"), []byte(strconv.Itoa(os.Getpid())), 0600); err != nil {
			fail(err)
		}
		go func() { time.Sleep(12 * time.Second); os.Exit(0) }()
		if os.Getenv("S0602PC_SLOW") == "1" {
			time.Sleep(10 * time.Second)
		}
		mux := http.NewServeMux()
		mux.HandleFunc("/v1/models", func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer "+os.Getenv(llmruntime.APIKeyEnv) {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			fmt.Fprintf(w, `{"data":[{"id":%q}]}`, model)
		})
		server := &http.Server{Addr: host + ":" + port, Handler: mux, ReadHeaderTimeout: time.Second}
		if err := server.ListenAndServe(); err != nil {
			fail(err)
		}
		os.Exit(0)
	}
	time.AfterFunc(20*time.Second, func() { os.Exit(3) })
	dir := os.Getenv("S0602PB_DIR")
	if role == "owner" {
		lifeline := os.NewFile(3, "lifeline")
		ready := os.NewFile(4, "ready")
		err := llmruntime.RunDarwinManagedOwner(context.Background(), lifeline, llmruntime.SupervisorOptions{InstallDir: dir, ModelPath: filepath.Join(dir, "model.gguf"), StartupTimeout: 15 * time.Second}, func(llmruntime.Endpoint) error { _, err := ready.Write([]byte{1}); return err })
		closeErr := ready.Close()
		if err != nil || closeErr != nil {
			fail(fmt.Errorf("owner: %v; ready close: %v", err, closeErr))
		}
		os.Exit(0)
	}
	readLease, writeLease, err := os.Pipe()
	if err != nil {
		fail(err)
	}
	readReady, writeReady, err := os.Pipe()
	if err != nil {
		fail(err)
	}
	owner := exec.Command(os.Args[0], "-test.run=^TestS0602PBHelper$")
	owner.Env = append(os.Environ(), "S0602PB_ROLE=owner")
	owner.ExtraFiles = []*os.File{readLease, writeReady}
	owner.Stderr = os.Stderr
	if err := owner.Start(); err != nil {
		fail(err)
	}
	if err := readLease.Close(); err != nil {
		fail(err)
	}
	if err := writeReady.Close(); err != nil {
		fail(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "owner"), []byte(strconv.Itoa(owner.Process.Pid)), 0600); err != nil {
		fail(err)
	}
	var signal [1]byte
	if _, err := io.ReadFull(readReady, signal[:]); err != nil {
		fail(err)
	}
	if err := readReady.Close(); err != nil {
		fail(err)
	}
	host, err := workerhost.New(workerhost.Options{Runtime: cleanupRuntime{}, Transport: "stdio"})
	if err != nil {
		fail(err)
	}
	listener, err := ipc.NewStdioTransport(ipc.StdioTransportOptions{In: os.Stdin, Out: os.Stdout}).Listen(context.Background())
	if err != nil {
		fail(err)
	}
	conn, err := listener.Accept(context.Background())
	if err != nil {
		fail(err)
	}
	err = host.Serve(context.Background(), conn)
	closeErr := writeLease.Close()
	waitErr := owner.Wait()
	if err != nil {
		fail(err)
	}
	if closeErr != nil {
		fail(closeErr)
	}
	if waitErr != nil {
		fail(waitErr)
	}
	os.Exit(0)
}

func cleanupPS(pid int) (string, error) {
	out, err := exec.Command("/bin/ps", "-o", "pid=,ppid=,pgid=,command=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		if e, ok := err.(*exec.ExitError); ok && e.ExitCode() == 1 {
			return "", nil
		}
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func TestS0602PBManagedCleanupBaseline(t *testing.T) {
	for _, mode := range []string{"normal", "crash"} {
		t.Run(mode, func(t *testing.T) {
			unrelated := exec.Command("/bin/sleep", "30")
			if err := unrelated.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := unrelated.Process.Kill(); err != nil {
					t.Errorf("unrelated kill: %v", err)
				}
				if err := unrelated.Wait(); err == nil {
					t.Error("unrelated unexpectedly exited normally")
				}
			}()
			dir := t.TempDir()
			marker := filepath.Join(dir, "pid")
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			// The wrapper replaces itself with this test executable; no PID is signaled by the test except the owned worker handle.
			script := fmt.Sprintf("#!/bin/sh\nexport S0602PB_ROLE=server\nexec %s -test.run=^TestS0602PBHelper$ -- \"$@\"\n", strconv.Quote(exe))
			if err := os.WriteFile(filepath.Join(dir, llmruntime.ServerEntrypoint), []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "model.gguf"), []byte("fixture"), 0600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("S0602PB_ROLE", "worker")
			t.Setenv("S0602PB_DIR", dir)
			t.Setenv("S0602PB_MARKER", marker)
			sp := &workerSpawner{}
			s, _ := newSupervisor(t, sp, func(o *wk.Options) {
				o.Spec.Binary = exe
				o.Spec.Args = []string{"-test.run=^TestS0602PBHelper$"}
				o.BackoffBase = time.Hour
			})
			ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
			defer cancel()
			// Always observe self-expiry, including when an assertion fails.
			defer func() {
				data, err := os.ReadFile(marker)
				if os.IsNotExist(err) {
					return
				}
				if err != nil {
					t.Errorf("cleanup marker: %v", err)
					return
				}
				pid, err := strconv.Atoi(string(data))
				if err != nil {
					t.Errorf("cleanup marker PID: %v", err)
					return
				}
				deadline := time.Now().Add(15 * time.Second)
				for time.Now().Before(deadline) {
					line, e := cleanupPS(pid)
					if e != nil {
						t.Errorf("cleanup observation: %v", e)
						return
					}
					if line == "" {
						return
					}
					time.Sleep(100 * time.Millisecond)
				}
				t.Errorf("managed fixture did not self-expire pid=%d", pid)
			}()
			defer func() {
				c, done := context.WithTimeout(context.Background(), 4*time.Second)
				defer done()
				if err := s.Shutdown(c); err != nil {
					t.Errorf("supervisor cleanup: %v", err)
				}
			}()
			if err := s.Start(ctx); err != nil {
				t.Fatalf("start/handshake: %v", err)
			}
			p := sp.last()
			if p == nil {
				t.Fatal("no worker handle")
			}
			t.Logf("stage: worker started pid=%d hello=%d ack=%d", p.PID(), len(p.sentOfType(protocol.CmdHello)), len(p.receivedOfType(protocol.CmdHelloAck)))
			data, err := os.ReadFile(marker)
			if err != nil {
				t.Fatal(err)
			}
			pid, err := strconv.Atoi(string(data))
			if err != nil {
				t.Fatal(err)
			}
			line, err := cleanupPS(pid)
			if err != nil {
				t.Fatal(err)
			}
			fields := strings.Fields(line)
			sid, sidErr := unix.Getsid(pid)
			if len(fields) < 4 || fields[0] != strconv.Itoa(pid) || fields[1] != strings.TrimSpace(string(mustReadCleanup(t, filepath.Join(dir, "owner")))) || fields[2] != fields[0] || sidErr != nil || sid != pid || !strings.Contains(line, "TestS0602PBHelper") {
				t.Fatalf("unverified managed identity: %q sid=%d err=%v", line, sid, sidErr)
			}
			if len(p.sentOfType(protocol.CmdHello)) == 0 || len(p.receivedOfType(protocol.CmdHelloAck)) == 0 {
				t.Fatal("handshake frames missing")
			}
			hello := p.sentOfType(protocol.CmdHello)[0]
			ack := p.receivedOfType(protocol.CmdHelloAck)[0]
			if hello.Generation == 0 || ack.Generation != hello.Generation {
				t.Fatalf("invalid generation: hello=%d ack=%d", hello.Generation, ack.Generation)
			}
			t.Logf("stage: handshake complete generation=%d, verified child: %s sid=%d", hello.Generation, line, sid)
			if mode == "normal" {
				if err := s.Shutdown(ctx); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := p.Kill(); err != nil {
					t.Fatal(err)
				}
				if err := s.Shutdown(ctx); err != nil {
					t.Fatal(err)
				}
			}
			if p.cmd.ProcessState == nil {
				t.Fatal("worker not reaped")
			}
			deadline := time.Now().Add(5 * time.Second)
			for {
				line, err = cleanupPS(pid)
				if err != nil {
					t.Fatal(err)
				}
				if line == "" {
					if err := unrelated.Process.Signal(syscall.Signal(0)); err != nil {
						t.Fatalf("unrelated process not alive: %v", err)
					}
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("managed child survived: %s", line)
				}
				time.Sleep(50 * time.Millisecond)
			}

		})
	}
}

func mustReadCleanup(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestS0602PCStartupDeath(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "pid")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	script := fmt.Sprintf("#!/bin/sh\nexport S0602PB_ROLE=server\nexec %s -test.run=^TestS0602PBHelper$ -- \"$@\"\n", strconv.Quote(exe))
	if err := os.WriteFile(filepath.Join(dir, llmruntime.ServerEntrypoint), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "model.gguf"), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestS0602PBHelper$")
	cmd.Env = append(os.Environ(), "S0602PB_ROLE=worker", "S0602PB_DIR="+dir, "S0602PB_MARKER="+marker, "S0602PC_SLOW=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waited := false
	defer func() {
		if !waited {
			if err := cmd.Process.Kill(); err != nil {
				t.Errorf("kill worker: %v", err)
			}
			_ = cmd.Wait()
		}
	}()
	deadline := time.Now().Add(8 * time.Second)
	var data []byte
	for time.Now().Before(deadline) {
		data, err = os.ReadFile(marker)
		if err == nil {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(string(data))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			line, err := cleanupPS(pid)
			if err != nil {
				t.Errorf("cleanup observation: %v", err)
				return
			}
			if line == "" {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Errorf("startup fixture did not self-expire: %d", pid)
	}()
	owner := strings.TrimSpace(string(mustReadCleanup(t, filepath.Join(dir, "owner"))))
	line, err := cleanupPS(pid)
	if err != nil {
		t.Fatal(err)
	}
	fields := strings.Fields(line)
	sid, sidErr := unix.Getsid(pid)
	if len(fields) < 4 || fields[0] != strconv.Itoa(pid) || fields[1] != owner || fields[2] != fields[0] || sidErr != nil || sid != pid || !strings.Contains(line, "TestS0602PBHelper") {
		t.Fatalf("unverified identity: %q sid=%d %v", line, sid, sidErr)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err == nil {
		t.Fatal("worker unexpectedly succeeded")
	}
	waited = true
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		line, err = cleanupPS(pid)
		if err != nil {
			t.Fatal(err)
		}
		if line == "" {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("startup managed process survived: %s", line)
}
