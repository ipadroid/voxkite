package worker

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"
)

type retirementGate struct {
	slog.Handler
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (h *retirementGate) Handle(ctx context.Context, r slog.Record) error {
	if r.Message == "worker: log lines omitted" {
		h.once.Do(func() { close(h.entered) })
		<-h.release
	}
	return h.Handler.Handle(ctx, r)
}

func TestRetirementLogDoesNotBlockRestartOrShutdown(t *testing.T) {
	logs := &syncBuffer{}
	gate := &retirementGate{Handler: slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}), entered: make(chan struct{}), release: make(chan struct{})}
	var release sync.Once
	t.Cleanup(func() { release.Do(func() { close(gate.release) }) })
	sp := &fakeSpawner{}
	s, err := New(Options{Spawner: sp, Logger: slog.New(gate), HeartbeatInterval: time.Hour, BackoffBase: time.Millisecond, BackoffMax: time.Millisecond, JitterFraction: 0})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		release.Do(func() { close(gate.release) })
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = s.Shutdown(ctx)
	})
	child := sp.last()
	if _, err := child.stderr.Write([]byte("private diagnostic\n")); err != nil {
		t.Fatal(err)
	}
	child.exit(errors.New("crash"))
	select {
	case <-gate.entered:
	case <-time.After(time.Second):
		t.Fatal("retirement logger not entered")
	}
	waitFor(t, "next generation handshake", func() bool { return sp.count() >= 2 && s.State() == StateReady })
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := s.Shutdown(ctx); err != nil {
		t.Fatalf("shutdown while logger blocked: %v", err)
	}
	release.Do(func() { close(gate.release) })
	waitFor(t, "diagnostic output", func() bool { return logs.String() != "" })
}

func TestRetirementLogHasOneWaitingBatch(t *testing.T) {
	logs := &syncBuffer{}
	gate := &retirementGate{Handler: slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}), entered: make(chan struct{}), release: make(chan struct{})}
	var release sync.Once
	t.Cleanup(func() { release.Do(func() { close(gate.release) }) })
	s := &Supervisor{log: slog.New(gate)}
	report := func() {
		child := &fakeChild{stderr: newLogSink()}
		if _, err := child.stderr.Write([]byte("private diagnostic\n")); err != nil {
			t.Fatal(err)
		}
		s.reportWorkerLog(&fakeProcess{child: child})
	}
	report()
	select {
	case <-gate.entered:
	case <-time.After(time.Second):
		t.Fatal("handler not entered")
	}
	for i := 0; i < 20; i++ {
		report()
	}
	s.logMu.Lock()
	active, pending := s.logActive, s.logPending != nil
	s.logMu.Unlock()
	if !active || !pending {
		t.Fatalf("active=%v pending=%v; want one active and one waiting", active, pending)
	}
	release.Do(func() { close(gate.release) })
	waitFor(t, "logger goroutine to exit", func() bool { s.logMu.Lock(); defer s.logMu.Unlock(); return !s.logActive })
	if got := strings.Count(logs.String(), "worker: log lines omitted"); got != 2 {
		t.Fatalf("got %d batches, want 2: %s", got, logs.String())
	}
}
