package worker

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

func TestManagedOwnerGenerationReceipts(t *testing.T) {
	for _, tc := range []struct {
		name  string
		data  string
		valid bool
	}{
		{"unused", "\x03", true},
		{"multiple owners", "\x03\x02\x01\x02\x01", true},
		{"still active", "\x03\x02", false},
		{"unsolicited", "\x03\x01", false},
		{"unknown", "\x03\x02\x04\x01", false},
		{"untracked binary", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := readManagedOwnerGeneration(strings.NewReader(tc.data)); (err == nil) != tc.valid {
				t.Fatalf("valid=%t, got %v", tc.valid, err)
			}
		})
	}
}

type cleanupSpawner struct {
	fakeSpawner
	waiting chan struct{}
	result  chan error
}

func (s *cleanupSpawner) Spawn(ctx context.Context, spec Spec) (Process, error) {
	proc, err := s.fakeSpawner.Spawn(ctx, spec)
	if err != nil || s.count() != 1 {
		return proc, err
	}
	return &cleanupProcess{Process: proc, waiting: s.waiting, result: s.result}, nil
}

type cleanupProcess struct {
	Process
	waiting chan struct{}
	result  chan error
}

func (p *cleanupProcess) managedOwnerCleanupWaiter() func() error {
	return func() error {
		close(p.waiting)
		return <-p.result
	}
}

func TestSupervisorManagedCleanupGate(t *testing.T) {
	for _, name := range []string{"restart", "shutdown", "missing receipt"} {
		t.Run(name, func(t *testing.T) {
			spawner := &cleanupSpawner{waiting: make(chan struct{}), result: make(chan error, 1)}
			s, clk := newTestSupervisor(t, spawner, nil)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := s.Start(ctx); err != nil {
				t.Fatal(err)
			}
			defer func() {
				close(spawner.result)
				_ = s.Shutdown(ctx)
			}()
			shutdown := make(chan error, 1)
			if name == "shutdown" {
				go func() { shutdown <- s.Shutdown(ctx) }()
			} else {
				spawner.last().kill()
			}
			select {
			case <-spawner.waiting:
			case <-ctx.Done():
				t.Fatal("did not wait for cleanup after reaping")
			}
			if waits := spawner.last().waits.Load(); waits != 1 {
				t.Fatalf("Wait calls before cleanup: %d", waits)
			}
			clk.Advance(time.Minute)
			if spawner.count() != 1 {
				t.Fatal("started a replacement before cleanup")
			}
			select {
			case <-s.Done():
				t.Fatal("stopped before cleanup")
			default:
			}
			var result error
			if name == "missing receipt" {
				result = errManagedOwnerCleanup
			}
			spawner.result <- result
			switch name {
			case "restart":
				waitFor(t, "restart backoff", func() bool { return s.State() == StateBackoff })
				clk.Advance(time.Minute)
				waitFor(t, "replacement", func() bool { return s.Generation() == 2 && s.State() == StateReady })
			case "shutdown":
				select {
				case err := <-shutdown:
					if err != nil {
						t.Fatal(err)
					}
				case <-ctx.Done():
					t.Fatal("shutdown did not finish after cleanup")
				}
			case "missing receipt":
				if err := s.Wait(ctx); !errors.Is(err, errManagedOwnerCleanup) {
					t.Fatalf("Wait: %v", err)
				}
				if spawner.count() != 1 {
					t.Fatal("started a replacement without cleanup proof")
				}
			}
		})
	}
}

func TestManagedOwnerCleanupTimeout(t *testing.T) {
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer write.Close()
	cleanup := observeManagedOwnerCleanup(read)
	if _, err := write.Write([]byte{3, 2}); err != nil {
		t.Fatal(err)
	}
	if err := cleanup.wait(20 * time.Millisecond); !errors.Is(err, errManagedOwnerCleanup) {
		t.Fatalf("wait: %v", err)
	}
}
