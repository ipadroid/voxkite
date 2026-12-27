package llmruntime

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestOwnerClientHelper(t *testing.T) {
	if os.Getenv("VOX_OWNER_HELPER") == "" {
		return
	}
	// 强杀守护进程组时，独立 owner 必须处于自己的进程组内，才能继续观测 lifeline EOF 并完成最终清理。
	if syscall.Getpgrp() != os.Getpid() {
		os.Exit(3)
	}
	start, ready, life := os.NewFile(3, "start"), os.NewFile(4, "ready"), os.NewFile(5, "life")
	if _, err := ReadDarwinOwnerStart(start); err != nil {
		os.Exit(4)
	}
	start.Close()
	switch os.Getenv("VOX_OWNER_HELPER") {
	case "bad":
		fmt.Fprint(ready, "bad")
		ready.Close()
		io.Copy(io.Discard, life)
		os.Exit(0)
	case "slow":
		time.Sleep(200 * time.Millisecond)
	case "model-load":
		time.Sleep(5250 * time.Millisecond)
	}
	if err := WriteDarwinOwnerReady(ready, Endpoint{BaseURL: "http://127.0.0.1:1234", APIKey: "private-key"}); err != nil {
		os.Exit(5)
	}
	ready.Close()
	io.Copy(io.Discard, life)
	if os.Getenv("VOX_OWNER_HELPER") == "delayexit" {
		time.Sleep(200 * time.Millisecond)
	}
	if os.Getenv("VOX_OWNER_HELPER") == "exit" {
		os.Exit(7)
	}
	os.Exit(0)
}

func ownerHelper(t *testing.T, mode string) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "worker")
	script := fmt.Sprintf("#!/bin/sh\nVOX_OWNER_HELPER=%s exec %q -test.run '^TestOwnerClientHelper$'\n", mode, exe)
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return path
}
func TestDarwinOwnerClient(t *testing.T) {
	opts := SupervisorOptions{InstallDir: "/private/install", ModelPath: "/private/model"}
	t.Run("model can load after frame window", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		c, err := StartDarwinOwner(ctx, ownerHelper(t, "model-load"), opts)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.Close(ctx); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("success and retry", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		c, err := StartDarwinOwner(ctx, ownerHelper(t, "ok"), opts)
		if err != nil {
			t.Fatal(err)
		}
		cancel()
		if c.Endpoint().APIKey != "private-key" {
			t.Fatal("missing endpoint")
		}
		short, stop := context.WithTimeout(context.Background(), time.Millisecond)
		defer stop()
		if err := c.Wait(short); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("wait: %v", err)
		}
		if err := c.Close(context.Background()); err != nil {
			t.Fatal(err)
		}
		if err := c.Close(context.Background()); err != nil {
			t.Fatal(err)
		}
		if err := c.Wait(context.Background()); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("close retry", func(t *testing.T) {
		c, err := StartDarwinOwner(context.Background(), ownerHelper(t, "delayexit"), opts)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
		defer cancel()
		if err := c.Close(ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("close: %v", err)
		}
		if err := c.Close(context.Background()); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("bad frame", func(t *testing.T) {
		if _, err := StartDarwinOwner(context.Background(), ownerHelper(t, "bad"), opts); err == nil {
			t.Fatal("expected error")
		}
	})
	t.Run("cancel", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
		defer cancel()
		if _, err := StartDarwinOwner(ctx, ownerHelper(t, "slow"), opts); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("nonzero", func(t *testing.T) {
		c, err := StartDarwinOwner(context.Background(), ownerHelper(t, "exit"), opts)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.Close(context.Background()); err == nil {
			t.Fatal("expected exit error")
		}
	})
}

func TestDarwinOwnerReceiptPreflightAndStartFailure(t *testing.T) {
	opts := SupervisorOptions{InstallDir: "/private/install", ModelPath: "/private/model"}
	if c, err := StartDarwinOwnerWithCleanupReceipt(context.Background(), ownerHelper(t, "ok"), opts, nil); c != nil || err != errOwnerClient {
		t.Fatalf("nil writer returned client=%t, err=%v", c != nil, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, tc := range []struct {
		name string
		ctx  context.Context
		path string
		err  error
	}{
		{"canceled context", ctx, ownerHelper(t, "ok"), context.Canceled},
		{"relative path", context.Background(), "private-worker", errOwnerClient},
		{"missing executable", context.Background(), filepath.Join(t.TempDir(), "private-worker"), errOwnerClient},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			defer w.Close()
			c, err := StartDarwinOwnerWithCleanupReceipt(tc.ctx, tc.path, opts, w)
			if c != nil || err != tc.err {
				t.Fatalf("got client=%t, err=%v, want %v", c != nil, err, tc.err)
			}
			if err := r.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
				t.Fatal(err)
			}
			var b [1]byte
			if n, err := r.Read(b[:]); n != 0 || err != io.EOF {
				t.Fatalf("read %d bytes, err=%v, want empty EOF", n, err)
			}
		})
	}
}

func TestDarwinOwnerReceiptWriterClosedBeforeReady(t *testing.T) {
	path := filepath.Join(t.TempDir(), "worker")
	// Close the inherited writer and wait for lifeline EOF without sending Ready.
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexec 6>&-\nexec /bin/cat <&5 >/dev/null\n"), 0700); err != nil {
		t.Fatal(err)
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	if err := r.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	opts := SupervisorOptions{InstallDir: "/private/install", ModelPath: "/private/model"}
	startErr := make(chan error, 1)
	go func() {
		_, err := StartDarwinOwnerWithCleanupReceipt(ctx, path, opts, w)
		startErr <- err
	}()
	var b [1]byte
	n, err := r.Read(b[:])
	cancel()
	if got := <-startErr; !errors.Is(got, context.Canceled) {
		t.Errorf("start error = %v, want cancellation", got)
	}
	if n != 0 || err != io.EOF {
		t.Fatalf("read %d bytes, err=%v, want empty EOF while Ready is pending", n, err)
	}
}

// ExtraFiles must not make the parent's opposite pipe endpoint blocking.
func TestOwnerExtraFilesPreservesParentNonblocking(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	flags := func(f *os.File) uintptr {
		t.Helper()
		raw, err := f.SyscallConn()
		if err != nil {
			t.Fatal(err)
		}
		var value uintptr
		var errno syscall.Errno
		if err := raw.Control(func(fd uintptr) { value, _, errno = syscall.Syscall(syscall.SYS_FCNTL, fd, syscall.F_GETFL, 0) }); err != nil {
			t.Fatal(err)
		}
		if errno != 0 {
			t.Fatal(errno)
		}
		return value
	}
	before, childBefore := flags(w), flags(r)
	cmd := exec.Command("/bin/sh", "-c", "exit 0")
	cmd.ExtraFiles = []*os.File{r}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	after, childAfter := flags(w), flags(r)
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	t.Logf("parent O_NONBLOCK: %t -> %t; passed end: %t -> %t", before&syscall.O_NONBLOCK != 0, after&syscall.O_NONBLOCK != 0, childBefore&syscall.O_NONBLOCK != 0, childAfter&syscall.O_NONBLOCK != 0)
	if before&syscall.O_NONBLOCK == 0 {
		t.Fatal("parent pipe initially blocking")
	}
	if before&syscall.O_NONBLOCK != after&syscall.O_NONBLOCK {
		t.Fatalf("parent flags changed: %x -> %x", before, after)
	}
}
