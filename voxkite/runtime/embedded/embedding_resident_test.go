package embedded

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/resource"
	"github.com/ipadroid/voxkite/pkg/speech"
)

func embeddingResidentOptions(est func(context.Context, speech.EmbeddingRequest) (int64, error)) *ResidentMemoryOptions {
	return &ResidentMemoryOptions{LimitBytes: 10, EstimateModel: func(context.Context, speech.ModelSpec) (resource.ResidentEstimate, error) {
		return resource.ResidentEstimate{ModelBytes: 1}, nil
	}, EstimateEmbedding: est}
}

func TestEmbeddingResidentAdmission(t *testing.T) {
	sentinel := errors.New("estimate failure")
	for _, mode := range []string{"disabled", "exhausted", "estimate", "executor"} {
		t.Run(mode, func(t *testing.T) {
			f := &embeddingFake{fail: mode == "executor"}
			rt := newTestRuntime(t, func(o *Options) {
				o.Embedding = f
				o.ResidentMemory = embeddingResidentOptions(func(_ context.Context, req speech.EmbeddingRequest) (int64, error) {
					if req.Input[0] != "input" {
						t.Errorf("unexpected snapshot: %v", req.Input)
					}
					if mode == "estimate" {
						return 0, sentinel
					}
					if mode == "exhausted" {
						return 11, nil
					}
					return 4, nil
				})
				if mode == "disabled" {
					o.ResidentMemory.EstimateEmbedding = nil
				}
			})
			_, err := rt.Embed(context.Background(), embeddingRequest())
			switch mode {
			case "disabled":
				if err != nil || f.calls.Load() != 1 {
					t.Fatalf("%v calls=%d", err, f.calls.Load())
				}
			case "exhausted":
				if speech.CodeOf(err) != speech.CodeResourceExhausted || f.calls.Load() != 0 {
					t.Fatalf("%v calls=%d", err, f.calls.Load())
				}
			case "estimate":
				if !errors.Is(err, sentinel) || f.calls.Load() != 0 {
					t.Fatalf("%v calls=%d", err, f.calls.Load())
				}
			case "executor":
				if err == nil || f.calls.Load() != 1 {
					t.Fatalf("%v calls=%d", err, f.calls.Load())
				}
			}
			if s := rt.residentBudget.Snapshot(); s.Active != 0 {
				t.Fatalf("leak: %+v", s)
			}
		})
	}
}

func TestEmbeddingResidentSharedAndCancellation(t *testing.T) {
	f := &embeddingFake{entered: make(chan speech.EmbeddingRequest, 1), release: make(chan struct{})}
	rt := newTestRuntime(t, func(o *Options) {
		o.Embedding = f
		o.ResidentMemory = embeddingResidentOptions(func(context.Context, speech.EmbeddingRequest) (int64, error) { return 6, nil })
	})
	other, err := rt.residentBudget.Reserve(resource.ResidentEstimate{ModelBytes: 5})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rt.Embed(context.Background(), embeddingRequest()); speech.CodeOf(err) != speech.CodeResourceExhausted || f.calls.Load() != 0 {
		t.Fatalf("shared admission: %v", err)
	}
	other.Release()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := rt.Embed(ctx, embeddingRequest()); done <- err }()
	<-f.entered
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if s := rt.residentBudget.Snapshot(); s.Used.WorkspaceBytes != 6 {
		t.Fatalf("early release: %+v", s)
	}
	if _, err := rt.residentBudget.Reserve(resource.ResidentEstimate{WorkspaceBytes: 5}); speech.CodeOf(err) != speech.CodeResourceExhausted {
		t.Fatalf("competition: %v", err)
	}
	closed := make(chan error, 1)
	go func() { closed <- rt.Close() }()
	select {
	case err := <-closed:
		t.Fatalf("close before executor: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	close(f.release)
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
	if s := rt.residentBudget.Snapshot(); !s.Closed || s.Active != 0 {
		t.Fatalf("close leak: %+v", s)
	}
}

func TestEmbeddingResidentCloseDuringEstimate(t *testing.T) {
	entered, canceled, resume := make(chan struct{}), make(chan struct{}), make(chan struct{})
	f := &embeddingFake{}
	rt := newTestRuntime(t, func(o *Options) {
		o.Embedding = f
		o.ResidentMemory = embeddingResidentOptions(func(ctx context.Context, _ speech.EmbeddingRequest) (int64, error) {
			close(entered)
			<-ctx.Done()
			close(canceled)
			<-resume
			return 4, nil
		})
	})
	done := make(chan error, 1)
	go func() { _, err := rt.Embed(context.Background(), embeddingRequest()); done <- err }()
	<-entered
	closed := make(chan error, 1)
	go func() { closed <- rt.Close() }()
	<-canceled
	close(resume)
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
	<-done
	if f.calls.Load() != 0 {
		t.Fatal("executor called during close")
	}
	if s := rt.residentBudget.Snapshot(); !s.Closed || s.Active != 0 {
		t.Fatalf("close leak: %+v", s)
	}
}

func TestEmbeddingResidentEstimatorSnapshotAndCancel(t *testing.T) {
	rw := &processRewriter{entered: make(chan struct{}), release: make(chan struct{})}
	f := &embeddingFake{}
	seen := make(chan string, 1)
	rt := newTestRuntime(t, func(o *Options) {
		o.Rewriter = rw
		o.Embedding = f
		o.ResidentMemory = embeddingResidentOptions(func(_ context.Context, req speech.EmbeddingRequest) (int64, error) {
			seen <- req.Input[0]
			req.Input[0] = "mutated"
			return 4, nil
		})
	})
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
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := <-seen; got != "input" {
		t.Fatalf("estimator snapshot: %q", got)
	}
}

func TestEmbeddingResidentCanceledEstimate(t *testing.T) {
	entered, resume := make(chan struct{}), make(chan struct{})
	f := &embeddingFake{}
	rt := newTestRuntime(t, func(o *Options) {
		o.Embedding = f
		o.ResidentMemory = embeddingResidentOptions(func(context.Context, speech.EmbeddingRequest) (int64, error) { close(entered); <-resume; return 4, nil })
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := rt.Embed(ctx, embeddingRequest()); done <- err }()
	<-entered
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	close(resume)
	if err := rt.Close(); err != nil {
		t.Fatal(err)
	}
	if f.calls.Load() != 0 {
		t.Fatal("executor called after cancellation")
	}
	if s := rt.residentBudget.Snapshot(); s.Active != 0 {
		t.Fatalf("leak: %+v", s)
	}
}
