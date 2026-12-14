package main

import (
	"context"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/runtime/worker"
)

// syncLogBuffer is a buffer that the logger of the parent process and the
// test may use at the same time.
type syncLogBuffer struct {
	mu  sync.Mutex
	buf strings.Builder
}

// Write appends p to the buffer.
func (b *syncLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

// String returns the content of the buffer.
func (b *syncLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// TestTheSupervisorOfTheWorkerUsesTheLoggerOfTheParent checks that the
// supervisor of a worker writes to the logger of the parent process.
//
// The supervisor lifts the transitions of the adaptive state machine of the
// worker to the info level, so the supervisor needs the logger of the parent
// process and not a logger of its own.
func TestTheSupervisorOfTheWorkerUsesTheLoggerOfTheParent(t *testing.T) {
	logs := &syncLogBuffer{}
	logger := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelInfo}))
	spawner := &rejectingSpawner{spec: make(chan worker.Spec, 1)}

	r, err := newServeRuntime(serveRuntimeOptions{
		Mode: "worker",
		Environment: environmentOptions{
			CatalogPath: filepath.Join("..", "..", "models", "catalog.json"),
			CacheDir:    t.TempDir(),
		},
		Spawner: spawner,
		Logger:  logger,
	})
	if err != nil {
		t.Fatalf("newServeRuntime error = %v; want nil", err)
	}
	defer func() {
		if err := r.Close(); err != nil {
			t.Errorf("Close error = %v; want nil", err)
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := r.Start(ctx); err == nil {
		t.Fatal("the runtime started a worker that cannot be spawned")
	}

	out := logs.String()
	if !strings.Contains(out, "worker: cannot start the worker") {
		t.Fatalf("the logger of the parent holds no record of the supervisor: %q", out)
	}
	if !strings.Contains(out, "level=WARN") {
		t.Errorf("the record of the supervisor is not a record of the logger of the parent: %q", out)
	}
}

// TestTheSupervisorOfTheWorkerKeepsItsOwnLoggerWithoutTheParent checks that
// a parent that holds no logger leaves the supervisor with its own default.
//
// The supervisor discards its records when it holds no logger, so a parent
// that does not ask for a log does not get one, and the records of the
// supervisor do not leak into the logger of the process.
func TestTheSupervisorOfTheWorkerKeepsItsOwnLoggerWithoutTheParent(t *testing.T) {
	defaults := &syncLogBuffer{}
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(defaults, &slog.HandlerOptions{Level: slog.LevelInfo})))
	defer slog.SetDefault(previous)

	spawner := &rejectingSpawner{spec: make(chan worker.Spec, 1)}
	r, err := newServeRuntime(serveRuntimeOptions{
		Mode: "worker",
		Environment: environmentOptions{
			CatalogPath: filepath.Join("..", "..", "models", "catalog.json"),
			CacheDir:    t.TempDir(),
		},
		Spawner: spawner,
	})
	if err != nil {
		t.Fatalf("newServeRuntime error = %v; want nil", err)
	}
	defer func() {
		if err := r.Close(); err != nil {
			t.Errorf("Close error = %v; want nil", err)
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := r.Start(ctx); err == nil {
		t.Fatal("the runtime started a worker that cannot be spawned")
	}

	if out := defaults.String(); strings.Contains(out, "worker: cannot start the worker") {
		t.Fatalf("the records of the supervisor reached the logger of the process: %q", out)
	}
}
