package rewriter

import (
	"context"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/rewrite"
	"github.com/ipadroid/voxkite/pkg/speech"
)

type qwen35ManagedStub struct {
	state       string
	ref         int
	loadedAt    time.Time
	lastUsed    time.Time
	capable     bool
	statusID    string
	unloadID    string
	unloadErr   error
	unloadCalls int
}

func (s *qwen35ManagedStub) Rewrite(context.Context, rewrite.RewriteRequest) (rewrite.RewriteResult, error) {
	return rewrite.RewriteResult{}, nil
}

func (s *qwen35ManagedStub) Close() error { return nil }

func (s *qwen35ManagedStub) ManagedStatus(modelID string) (string, int, time.Time, time.Time) {
	s.statusID = modelID
	return s.state, s.ref, s.loadedAt, s.lastUsed
}

func (s *qwen35ManagedStub) UnloadManaged(ctx context.Context, modelID string) error {
	s.unloadCalls++
	s.unloadID = modelID
	return s.unloadErr
}

func (s *qwen35ManagedStub) ManagedCapable(modelID string) bool {
	return s.capable
}

type qwen35PlainStub struct{ closed bool }

func (s *qwen35PlainStub) Rewrite(context.Context, rewrite.RewriteRequest) (rewrite.RewriteResult, error) {
	return rewrite.RewriteResult{}, nil
}

func (s *qwen35PlainStub) Close() error {
	s.closed = true
	return nil
}

func TestInstalledRewriterForwardsManagedControl(t *testing.T) {
	loadedAt := time.Now().Add(-time.Minute)
	lastUsed := time.Now()
	underlying := &qwen35ManagedStub{
		state:    "READY",
		ref:      2,
		loadedAt: loadedAt,
		lastUsed: lastUsed,
		capable:  true,
	}
	wrapped := &installedRewriter{Rewriter: underlying, unlock: func() {}}

	state, ref, gotLoadedAt, gotLastUsed := wrapped.ManagedStatus("qwen3.5-0.8b-q4-k-m")
	if state != "READY" || ref != 2 || !gotLoadedAt.Equal(loadedAt) || !gotLastUsed.Equal(lastUsed) {
		t.Fatalf("ManagedStatus = (%q, %d, %v, %v)", state, ref, gotLoadedAt, gotLastUsed)
	}
	if underlying.statusID != "qwen3.5-0.8b-q4-k-m" {
		t.Fatalf("status model id = %q", underlying.statusID)
	}
	if !wrapped.ManagedCapable("qwen3.5-0.8b-q4-k-m") {
		t.Fatal("ManagedCapable was not forwarded")
	}
	if err := wrapped.UnloadManaged(context.Background(), "qwen3.5-0.8b-q4-k-m"); err != nil {
		t.Fatalf("UnloadManaged: %v", err)
	}
	if underlying.unloadCalls != 1 || underlying.unloadID != "qwen3.5-0.8b-q4-k-m" {
		t.Fatalf("unload calls = %d, id = %q", underlying.unloadCalls, underlying.unloadID)
	}

	underlying.unloadErr = speech.NewError(speech.CodeModelNotReady, "busy")
	if err := wrapped.UnloadManaged(context.Background(), "qwen3.5-0.8b-q4-k-m"); speech.CodeOf(err) != speech.CodeModelNotReady {
		t.Fatalf("busy UnloadManaged = %v, want MODEL_NOT_READY", err)
	}
}

func TestInstalledRewriterWithoutManagedControlIsAbsent(t *testing.T) {
	wrapped := &installedRewriter{Rewriter: &qwen35PlainStub{}, unlock: func() {}}
	if state, ref, loadedAt, lastUsed := wrapped.ManagedStatus("m"); state != "ABSENT" || ref != 0 || !loadedAt.IsZero() || !lastUsed.IsZero() {
		t.Fatalf("ManagedStatus = (%q, %d, %v, %v), want ABSENT", state, ref, loadedAt, lastUsed)
	}
	if wrapped.ManagedCapable("m") {
		t.Fatal("plain rewriter reported managed capability")
	}
	if err := wrapped.UnloadManaged(context.Background(), "m"); err != nil {
		t.Fatalf("UnloadManaged = %v, want nil", err)
	}
}
