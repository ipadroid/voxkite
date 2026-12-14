package embedded

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

type embeddingFake struct {
	calls   atomic.Int32
	entered chan speech.EmbeddingRequest
	release chan struct{}
	fail    bool
}

func (f *embeddingFake) Embed(_ context.Context, req speech.EmbeddingRequest) (speech.EmbeddingResponse, error) {
	f.calls.Add(1)
	if f.entered != nil {
		f.entered <- req
		<-f.release
	}
	if f.fail {
		return speech.EmbeddingResponse{Model: "partial"}, errors.New("failed")
	}
	return speech.EmbeddingResponse{Model: req.Model}, nil
}
func embeddingRequest() speech.EmbeddingRequest {
	return speech.EmbeddingRequest{Model: "model", Input: []string{"input"}, Profile: speech.EmbeddingRawV1}
}
func TestEmbeddingValidationAndLifecycle(t *testing.T) {
	f := &embeddingFake{}
	rt := newTestRuntime(t, func(o *Options) { o.Embedding = f })
	unstarted, err := New(rt.opts)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = unstarted.Embed(context.Background(), embeddingRequest()); speech.CodeOf(err) != speech.CodeUnavailable {
		t.Fatal(err)
	}
	missing := newTestRuntime(t, nil)
	if _, err = missing.Embed(context.Background(), embeddingRequest()); speech.CodeOf(err) != speech.CodeUnavailable {
		t.Fatal(err)
	}
	bad := []speech.EmbeddingRequest{}
	add := func(change func(*speech.EmbeddingRequest)) { r := embeddingRequest(); change(&r); bad = append(bad, r) }
	add(func(r *speech.EmbeddingRequest) { r.Profile = "bad" })
	add(func(r *speech.EmbeddingRequest) { r.Model = " " })
	add(func(r *speech.EmbeddingRequest) { r.Input = nil })
	add(func(r *speech.EmbeddingRequest) { r.Dimensions = -1 })
	add(func(r *speech.EmbeddingRequest) { r.Input = []string{"\xff"} })
	add(func(r *speech.EmbeddingRequest) { r.Input = []string{"a\x00b"} })
	add(func(r *speech.EmbeddingRequest) { r.Input = []string{" \t"} })
	for _, req := range bad {
		if _, err := rt.Embed(context.Background(), req); speech.CodeOf(err) != speech.CodeInvalidArgument {
			t.Fatalf("invalid request: %v", err)
		}
	}
	bad = nil
	add(func(r *speech.EmbeddingRequest) { r.Input = make([]string, 9) })
	add(func(r *speech.EmbeddingRequest) { r.Input = []string{strings.Repeat("a", 16385)} })
	add(func(r *speech.EmbeddingRequest) { r.Model = strings.Repeat("a", 16385) })
	add(func(r *speech.EmbeddingRequest) {
		r.Input = []string{strings.Repeat("a", 16384), strings.Repeat("a", 16384), strings.Repeat("a", 16384), strings.Repeat("a", 16384), "a"}
	})
	for _, req := range bad {
		if _, err := rt.Embed(context.Background(), req); speech.CodeOf(err) != speech.CodeResourceExhausted {
			t.Fatalf("request above limits: %v", err)
		}
	}
	if f.calls.Load() != 0 {
		t.Fatal("invalid request reached executor")
	}
	f.fail = true
	got, err := rt.Embed(context.Background(), embeddingRequest())
	if err == nil || got.Model != "" {
		t.Fatalf("partial result: %+v %v", got, err)
	}
	if err := rt.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := rt.Embed(context.Background(), embeddingRequest()); speech.CodeOf(err) != speech.CodeUnavailable {
		t.Fatal(err)
	}
}
func waitEmbeddingQueue(t *testing.T, rt *Runtime) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for rt.sched.Stats().HeavyQueued == 0 && time.Now().Before(deadline) {
		runtime.Gosched()
	}
	if rt.sched.Stats().HeavyQueued == 0 {
		t.Fatal("not queued")
	}
}
func TestEmbeddingSharesRewriteSlotAndSnapshots(t *testing.T) {
	rw := &processRewriter{entered: make(chan struct{}), release: make(chan struct{})}
	f := &embeddingFake{entered: make(chan speech.EmbeddingRequest, 2), release: make(chan struct{})}
	rt := newTestRuntime(t, func(o *Options) { o.Rewriter = rw; o.Embedding = f })
	rewriteDone := make(chan error, 1)
	go func() { _, err := rt.Process(context.Background(), processInput()); rewriteDone <- err }()
	<-rw.entered
	req := embeddingRequest()
	done := make(chan error, 1)
	go func() { _, err := rt.Embed(context.Background(), req); done <- err }()
	waitEmbeddingQueue(t, rt)
	req.Input[0] = "changed"
	close(rw.release)
	if err := <-rewriteDone; err != nil {
		t.Fatal(err)
	}
	got := <-f.entered
	if got.Input[0] != "input" {
		t.Fatalf("snapshot: %q", got.Input[0])
	}
	close(f.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
func TestEmbeddingCancellationRetainsSlot(t *testing.T) {
	f := &embeddingFake{entered: make(chan speech.EmbeddingRequest, 2), release: make(chan struct{})}
	rt := newTestRuntime(t, func(o *Options) { o.Embedding = f })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := rt.Embed(ctx, embeddingRequest()); done <- err }()
	<-f.entered
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancel blocked")
	}
	if rt.sched.Stats().HeavyRunning != 1 {
		t.Fatal("released running slot")
	}
	ctx2, cancel2 := context.WithCancel(context.Background())
	done2 := make(chan error, 1)
	go func() { _, err := rt.Embed(ctx2, embeddingRequest()); done2 <- err }()
	waitEmbeddingQueue(t, rt)
	cancel2()
	if err := <-done2; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	next := make(chan error, 1)
	go func() { _, err := rt.Embed(context.Background(), embeddingRequest()); next <- err }()
	waitEmbeddingQueue(t, rt)
	close(f.release)
	<-f.entered
	if err := <-next; err != nil {
		t.Fatal(err)
	}
	if f.calls.Load() != 2 {
		t.Fatalf("calls: %d", f.calls.Load())
	}
}

func TestEmbeddingCloseDrains(t *testing.T) {
	f := &embeddingFake{entered: make(chan speech.EmbeddingRequest, 1), release: make(chan struct{})}
	rt := newTestRuntime(t, func(o *Options) { o.Embedding = f })
	done := make(chan error, 1)
	go func() { _, err := rt.Embed(context.Background(), embeddingRequest()); done <- err }()
	<-f.entered
	closed := make(chan error, 1)
	go func() { closed <- rt.Close() }()
	select {
	case err := <-closed:
		t.Fatalf("close returned before executor drained: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	close(f.release)
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
	<-done
}
