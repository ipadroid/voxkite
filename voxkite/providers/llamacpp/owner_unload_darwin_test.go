package llamacpp

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestOwnedRewriteRetirementGuards(t *testing.T) {
	ctx := context.Background()
	loadedAt := time.Now().Add(-time.Minute).UTC()
	lastActivity := time.Now().UTC()
	owner := &ownerServer{inflight: 1, loadedAt: loadedAt, lastActivity: lastActivity}
	rw := &Rewriter{opts: Options{Model: "local"}, server: owner, ownsServer: true}

	if !rw.ManagedCapable("local") {
		t.Fatal("ownerServer should be reported as managed-capable for matching model")
	}
	if rw.ManagedCapable("unrelated") {
		t.Fatal("ownerServer should not match unrelated model")
	}
	if state, ref, _, _ := rw.ManagedStatus("local"); state != "ABSENT" || ref != 0 {
		t.Fatalf("nil owner reported (%q, %d), want (ABSENT, 0)", state, ref)
	}
	if err := rw.UnloadManaged(ctx, "local"); !errors.Is(err, speech.ErrModelNotReady) {
		t.Fatalf("busy: %v", err)
	}
	if err := rw.UnloadManaged(ctx, "unrelated"); err != nil {
		t.Fatal(err)
	}

	owner.inflight = 0
	owner.mu.Lock()
	if state, ref, gotLoaded, gotLast := rw.ManagedStatus("local"); state != "READY" || ref == 0 || !gotLoaded.IsZero() || !gotLast.IsZero() {
		t.Errorf("cold start must be busy without racing timestamps: got (%q, %d, %v, %v)", state, ref, gotLoaded, gotLast)
	}
	if err := rw.UnloadManaged(ctx, "local"); !errors.Is(err, speech.ErrModelNotReady) {
		t.Errorf("cold start unload: %v", err)
	}
	owner.mu.Unlock()

	if err := rw.UnloadManaged(ctx, "local"); err != nil || owner.closed {
		t.Fatalf("idle unload closed provider: %v", err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := rw.UnloadManaged(canceled, "local"); speech.CodeOf(err) != speech.CodeCanceled {
		t.Fatalf("cancel: %v", err)
	}

	rw.ownsServer = false
	owner.inflight = 1
	if rw.ManagedCapable("local") {
		t.Fatal("borrowed owner should not report managed capability")
	}
	if err := rw.UnloadManaged(ctx, "local"); err != nil {
		t.Fatalf("touched a borrowed server: %v", err)
	}

	remote, err := New(Options{Endpoint: "http://127.0.0.1:23456", Model: "local", WorkerPath: "/unused/worker"})
	if err != nil {
		t.Fatal(err)
	}
	if remote.ManagedCapable("local") {
		t.Fatal("external rewriter reported managed capability")
	}
	if state, ref, _, _ := remote.ManagedStatus("local"); state != "ABSENT" || ref != 0 {
		t.Fatalf("reported external model: %s/%d", state, ref)
	}
	if err := remote.UnloadManaged(ctx, "local"); err != nil {
		t.Fatal(err)
	}
}
