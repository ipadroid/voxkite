package llmruntime

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

type blockingResidencyStarter struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (b *blockingResidencyStarter) Start(ctx context.Context, spec ProcessSpec) (Process, error) {
	b.once.Do(func() { close(b.started) })
	select {
	case <-b.release:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return &fakeProcess{baseURL: "http://127.0.0.1:9999"}, nil
}

func TestSupervisorResidencySnapshotIdleUnloadAndReuse(t *testing.T) {
	starter := &fakeStarter{}
	s := newTestSupervisor(t, starter, func(o *SupervisorOptions) {
		o.IdleUnload = time.Hour
	})

	if snap := s.Residency(); snap.Running || snap.Inflight != 0 || !snap.LoadedAt.IsZero() || !snap.LastActivity.IsZero() {
		t.Fatalf("initial residency = %+v, want zero absent", snap)
	}

	if _, err := s.Acquire(context.Background()); err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	live := s.Residency()
	if !live.Running || live.Inflight != 1 || live.LoadedAt.IsZero() || live.LastActivity.IsZero() {
		t.Fatalf("in-flight residency = %+v", live)
	}
	if err := s.UnloadIdle(); speech.CodeOf(err) != speech.CodeModelNotReady {
		t.Fatalf("UnloadIdle while in flight = %v, want MODEL_NOT_READY", err)
	}
	if !s.Running() {
		t.Fatal("busy UnloadIdle stopped the running server")
	}
	if err := s.Release(); err != nil {
		t.Fatalf("Release: %v", err)
	}
	idle := s.Residency()
	if !idle.Running || idle.Inflight != 0 || idle.LoadedAt.IsZero() || idle.LastActivity.Before(live.LastActivity) {
		t.Fatalf("released residency = %+v", idle)
	}

	if err := s.UnloadIdle(); err != nil {
		t.Fatalf("idle UnloadIdle: %v", err)
	}
	if s.Running() {
		t.Fatal("UnloadIdle left the managed server running")
	}
	if snap := s.Residency(); snap.Running || snap.Inflight != 0 || !snap.LoadedAt.IsZero() || !snap.LastActivity.IsZero() {
		t.Fatalf("unloaded residency = %+v, want zero absent", snap)
	}
	stopped, calls := starter.lastProcess().stoppedReports()
	if !stopped || calls != 1 {
		t.Fatalf("stopped=%v calls=%d, want true/1", stopped, calls)
	}
	if err := s.UnloadIdle(); err != nil {
		t.Fatalf("idempotent UnloadIdle: %v", err)
	}

	if _, err := s.Acquire(context.Background()); err != nil {
		t.Fatalf("Acquire after idle unload: %v", err)
	}
	if starter.count() != 2 {
		t.Fatalf("starts after reuse = %d, want 2", starter.count())
	}
	reused := s.Residency()
	if !reused.Running || reused.LoadedAt.IsZero() {
		t.Fatalf("residency after reuse = %+v", reused)
	}
	if err := s.Release(); err != nil {
		t.Fatalf("Release after reuse: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := s.UnloadIdle(); speech.CodeOf(err) != speech.CodeUnavailable {
		t.Fatalf("UnloadIdle after close = %v, want UNAVAILABLE", err)
	}
}

func TestSupervisorResidencyTracksAutoIdleUnload(t *testing.T) {
	starter := &fakeStarter{}
	s := newTestSupervisor(t, starter, func(o *SupervisorOptions) {
		o.IdleUnload = 60 * time.Millisecond
	})
	if _, err := s.Acquire(context.Background()); err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	if err := s.Release(); err != nil {
		t.Fatalf("Release: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if !s.Residency().Running {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if s.Running() {
		t.Fatal("the server was not unloaded after the idle timeout")
	}
	if snap := s.Residency(); snap.Running || !snap.LoadedAt.IsZero() || !snap.LastActivity.IsZero() {
		t.Fatalf("residency after auto idle unload = %+v, want absent", snap)
	}
	if starter.count() != 1 {
		t.Fatalf("residency polling restarted the server: starts=%d", starter.count())
	}
}

func TestSupervisorResidencyDoesNotBlockDuringStartup(t *testing.T) {
	starter := &blockingResidencyStarter{started: make(chan struct{}), release: make(chan struct{})}
	released := false
	release := func() {
		if !released {
			released = true
			close(starter.release)
		}
	}
	defer release()
	s := newTestSupervisor(t, starter, func(o *SupervisorOptions) { o.IdleUnload = time.Hour })

	acquired := make(chan error, 1)
	go func() {
		if _, err := s.Acquire(context.Background()); err != nil {
			acquired <- err
			return
		}
		acquired <- s.Release()
	}()
	select {
	case <-starter.started:
	case <-time.After(2 * time.Second):
		t.Fatal("the starter did not begin")
	}

	result := make(chan struct{}, 1)
	go func() {
		_ = s.Residency()
		result <- struct{}{}
	}()
	select {
	case <-result:
	case <-time.After(300 * time.Millisecond):
		t.Fatal("Residency blocked on a starting supervisor")
	}
	if snap := s.Residency(); snap.Running || !snap.LoadedAt.IsZero() {
		t.Fatalf("residency during startup = %+v, want absent", snap)
	}

	release()
	select {
	case err := <-acquired:
		if err != nil {
			t.Fatalf("Acquire after startup release: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Acquire did not finish after release")
	}
	if snap := s.Residency(); !snap.Running || snap.LoadedAt.IsZero() {
		t.Fatalf("residency after startup = %+v", snap)
	}
}
