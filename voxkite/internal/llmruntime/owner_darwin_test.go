//go:build darwin

package llmruntime

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

type ownerStarter struct {
	started chan struct{}
	stopped chan struct{}
	block   bool
}

func (s *ownerStarter) Start(ctx context.Context, _ ProcessSpec) (Process, error) {
	close(s.started)
	if s.block {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return &ownerProcess{s.stopped}, nil
}

type ownerProcess struct{ stopped chan struct{} }

func (p *ownerProcess) BaseURL() string { return "http://127.0.0.1" }
func (p *ownerProcess) Stop() error     { close(p.stopped); return nil }
func TestDarwinOwnerLifecycle(t *testing.T) {
	for _, mode := range []string{"eof", "cancel", "callback", "startup"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			for _, f := range []string{ServerEntrypoint, "model"} {
				if err := os.WriteFile(filepath.Join(dir, f), []byte("x"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			var fds [2]int
			if err := unix.Pipe(fds[:]); err != nil {
				t.Fatal(err)
			}
			r := os.NewFile(uintptr(fds[0]), "blocking lifeline reader")
			w := os.NewFile(uintptr(fds[1]), "lifeline writer")
			defer w.Close()
			starter := &ownerStarter{started: make(chan struct{}), stopped: make(chan struct{}), block: mode == "startup"}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			ready := make(chan struct{})
			sentinel := errors.New("callback failure")
			result := make(chan error, 1)
			go func() {
				result <- RunDarwinManagedOwner(ctx, r, SupervisorOptions{InstallDir: dir, ModelPath: filepath.Join(dir, "model"), Starter: starter}, func(Endpoint) error {
					close(ready)
					if mode == "callback" {
						return sentinel
					}
					return nil
				})
			}()
			select {
			case <-starter.started:
			case err := <-result:
				t.Fatalf("owner exited before startup: %v", err)
			case <-time.After(3 * time.Second):
				t.Fatal("owner did not start")
			}
			if mode != "startup" {
				select {
				case <-ready:
				case <-time.After(3 * time.Second):
					t.Fatal("owner did not become ready")
				}
			}
			switch mode {
			case "eof", "startup":
				if err := w.Close(); err != nil {
					t.Fatal(err)
				}
			case "cancel":
				cancel()
			}
			select {
			case err := <-result:
				if mode == "callback" && !errors.Is(err, sentinel) {
					t.Fatalf("callback: %v", err)
				}
				if mode == "cancel" && !errors.Is(err, context.Canceled) {
					t.Fatalf("cancel: %v", err)
				}
				if mode == "eof" && err != nil {
					t.Fatal(err)
				}
				if mode == "startup" && !errors.Is(err, context.Canceled) {
					t.Fatalf("startup: %v", err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("owner did not exit")
			}
			if mode != "startup" {
				select {
				case <-starter.stopped:
				default:
					t.Fatal("process not stopped")
				}
			}
		})
	}
}
