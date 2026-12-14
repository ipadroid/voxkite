package embedded

import (
	"context"
	"errors"
	"io"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/resource"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/mock"
)

func TestResidentAdmissionLifecycle(t *testing.T) {
	var estimates, loads atomic.Int32
	options := &ResidentMemoryOptions{LimitBytes: 10, EstimateModel: func(context.Context, speech.ModelSpec) (resource.ResidentEstimate, error) {
		estimates.Add(1)
		return resource.ResidentEstimate{ModelBytes: 6}, nil
	}}
	rt := newTestRuntime(t, func(o *Options) {
		o.ResidentMemory = options
		o.Loader = func(context.Context, speech.ModelSpec) (io.Closer, error) { loads.Add(1); return &mock.ASRModel{}, nil }
	})
	options.LimitBytes = 100
	ctx := context.Background()
	if err := rt.LoadModel(ctx, mockASRModelID, TaskASR); err != nil {
		t.Fatal(err)
	}
	if err := rt.LoadModel(ctx, mockASRModelID, TaskASR); err != nil {
		t.Fatal(err)
	}
	if estimates.Load() != 1 || loads.Load() != 1 {
		t.Fatalf("estimates=%d loads=%d", estimates.Load(), loads.Load())
	}
	held, err := rt.acquire(ctx, mockASRModelID, TaskASR)
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.LoadModel(ctx, mockVADModelID, TaskASR); speech.CodeOf(err) != speech.CodeResourceExhausted {
		t.Fatalf("admission: %v", err)
	}
	held.Release()
	if loads.Load() != 1 {
		t.Fatal("provider called on exhaustion")
	}
	if got := rt.residentBudget.Snapshot(); got.Active != 1 || got.Used.ModelBytes != 6 || got.LimitBytes != 10 {
		t.Fatalf("snapshot: %+v", got)
	}
	if err := rt.UnloadModel(ctx, mockASRModelID); err != nil {
		t.Fatal(err)
	}
	if got := rt.residentBudget.Snapshot(); got.Active != 0 {
		t.Fatalf("unload: %+v", got)
	}
	if err := rt.LoadModel(ctx, mockVADModelID, TaskASR); err != nil {
		t.Fatal(err)
	}
	budget := rt.residentBudget
	if err := rt.Close(); err != nil {
		t.Fatal(err)
	}
	if got := budget.Snapshot(); !got.Closed || got.Active != 0 {
		t.Fatalf("close: %+v", got)
	}
}

func TestResidentFailuresAndCancellation(t *testing.T) {
	for _, mode := range []string{"estimate", "load", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			var loads atomic.Int32
			rt := newTestRuntime(t, func(o *Options) {
				o.ResidentMemory = &ResidentMemoryOptions{LimitBytes: 10, EstimateModel: func(ctx context.Context, _ speech.ModelSpec) (resource.ResidentEstimate, error) {
					if mode == "estimate" {
						return resource.ResidentEstimate{}, errors.New("estimate failed")
					}
					if mode == "cancel" {
						<-ctx.Done()
					}
					return resource.ResidentEstimate{ModelBytes: 5}, nil
				}}
				o.Loader = func(context.Context, speech.ModelSpec) (io.Closer, error) {
					loads.Add(1)
					return nil, errors.New("load failed")
				}
			})
			if mode == "cancel" {
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				_ = rt.LoadModel(ctx, mockASRModelID, TaskASR)
			} else if err := rt.LoadModel(context.Background(), mockASRModelID, TaskASR); err == nil {
				t.Fatal("expected failure")
			}
			if mode != "load" && loads.Load() != 0 {
				t.Fatal("unexpected provider call")
			}
			if got := rt.residentBudget.Snapshot(); got.Active != 0 {
				t.Fatalf("leaked: %+v", got)
			}
		})
	}
}

func TestResidentInvalidOptions(t *testing.T) {
	for _, opt := range []*ResidentMemoryOptions{{}, {LimitBytes: 1}, {EstimateModel: func(context.Context, speech.ModelSpec) (resource.ResidentEstimate, error) {
		return resource.ResidentEstimate{ModelBytes: 1}, nil
	}}} {
		_, _, err := (Options{ASR: mock.NewASRProvider(mock.ASROptions{}), VAD: mock.NewVADProvider(mock.VADOptions{}), Resolver: testResolver(), ResidentMemory: opt}).normalize()
		if speech.CodeOf(err) != speech.CodeInvalidArgument {
			t.Fatalf("invalid options: %v", err)
		}
	}
}

func TestResidentGuardRetainsVerifiedInstall(t *testing.T) {
	resolver, other, entry := guardFixture(t)
	rt := newTestRuntime(t, func(o *Options) {
		o.Resolver = resolver
		o.ResidentMemory = &ResidentMemoryOptions{LimitBytes: 10, EstimateModel: func(context.Context, speech.ModelSpec) (resource.ResidentEstimate, error) {
			return resource.ResidentEstimate{ModelBytes: 5}, nil
		}}
		o.Loader = func(context.Context, speech.ModelSpec) (io.Closer, error) { return &mock.ASRModel{}, nil }
	})
	ctx := context.Background()
	if err := rt.LoadModel(ctx, entry.ID, TaskASR); err != nil {
		t.Fatal(err)
	}
	guardCode(t, other.Remove(ctx, entry, nil), speech.CodeResourceExhausted)
	if err := rt.UnloadModel(ctx, entry.ID); err != nil {
		t.Fatal(err)
	}
	if err := other.Remove(ctx, entry, nil); err != nil {
		t.Fatal(err)
	}
	if got := rt.residentBudget.Snapshot(); got.Active != 0 {
		t.Fatalf("unload: %+v", got)
	}
}

func TestResidentCloseCancelsEstimator(t *testing.T) {
	entered, resume, canceled := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var loads atomic.Int32
	rt := newTestRuntime(t, func(o *Options) {
		o.ResidentMemory = &ResidentMemoryOptions{LimitBytes: 10, EstimateModel: func(ctx context.Context, _ speech.ModelSpec) (resource.ResidentEstimate, error) {
			close(entered)
			<-ctx.Done()
			close(canceled)
			<-resume
			return resource.ResidentEstimate{ModelBytes: 5}, nil
		}}
		o.Loader = func(context.Context, speech.ModelSpec) (io.Closer, error) { loads.Add(1); return &mock.ASRModel{}, nil }
	})
	loadDone := make(chan error, 1)
	go func() { loadDone <- rt.LoadModel(context.Background(), mockASRModelID, TaskASR) }()
	guardWait(t, entered)
	budget := rt.residentBudget
	closeDone := make(chan error, 1)
	go func() { closeDone <- rt.Close() }()
	// Manager cancellation occurs before the estimator is allowed to return.
	guardWait(t, canceled)
	if got := budget.Snapshot(); !got.Closed {
		t.Errorf("resident budget still admits reservations during shutdown: %+v", got)
	}
	close(resume)
	if err := <-closeDone; err != nil {
		t.Fatal(err)
	}
	<-loadDone
	if loads.Load() != 0 {
		t.Fatal("provider called after close")
	}
	if got := budget.Snapshot(); got.Active != 0 || !got.Closed {
		t.Fatalf("close: %+v", got)
	}
}

func TestResidentConcurrentSingleflightAndContention(t *testing.T) {
	entered, resume := make(chan struct{}), make(chan struct{})
	var loads, estimates atomic.Int32
	rt := newTestRuntime(t, func(o *Options) {
		o.ResidentMemory = &ResidentMemoryOptions{LimitBytes: 10, EstimateModel: func(context.Context, speech.ModelSpec) (resource.ResidentEstimate, error) {
			estimates.Add(1)
			return resource.ResidentEstimate{ModelBytes: 6}, nil
		}}
		o.Loader = func(context.Context, speech.ModelSpec) (io.Closer, error) {
			loads.Add(1)
			close(entered)
			<-resume
			return &mock.ASRModel{}, nil
		}
	})
	defer func() {
		select {
		case <-resume:
		default:
			close(resume)
		}
	}()
	results := make(chan error, 2)
	go func() { results <- rt.LoadModel(context.Background(), mockASRModelID, TaskASR) }()
	guardWait(t, entered)
	go func() { results <- rt.LoadModel(context.Background(), mockASRModelID, TaskASR) }()
	if err := rt.LoadModel(context.Background(), mockVADModelID, TaskASR); speech.CodeOf(err) != speech.CodeResourceExhausted {
		t.Fatalf("competing admission: %v", err)
	}
	if loads.Load() != 1 {
		t.Fatalf("provider calls: %d", loads.Load())
	}
	close(resume)
	for i := 0; i < 2; i++ {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	if estimates.Load() != 2 || loads.Load() != 1 {
		t.Fatalf("estimates=%d loads=%d", estimates.Load(), loads.Load())
	}
	if got := rt.residentBudget.Snapshot(); got.Active != 1 {
		t.Fatalf("snapshot: %+v", got)
	}
}

func TestResidentEvictionAdmission(t *testing.T) {
	ctx := context.Background()
	var loads, closes atomic.Int32
	sizes := map[string]int64{"a": 3, "b": 3, "active": 3, "new": 6, "huge": 11}
	specs := map[string]speech.ModelSpec{}
	for id := range sizes {
		specs[id] = speech.ModelSpec{ID: id, Version: "v1", Path: "/models/" + id}
	}
	rt := newTestRuntime(t, func(o *Options) {
		o.Resolver = StaticResolver{Specs: specs}
		o.ResidentMemory = &ResidentMemoryOptions{LimitBytes: 10, EstimateModel: func(_ context.Context, s speech.ModelSpec) (resource.ResidentEstimate, error) {
			return resource.ResidentEstimate{ModelBytes: sizes[s.ID]}, nil
		}}
		o.Loader = func(context.Context, speech.ModelSpec) (io.Closer, error) {
			loads.Add(1)
			return residentTestCloser{close: func() { closes.Add(1) }}, nil
		}
	})
	for _, id := range []string{"a", "b"} {
		if err := residentTestLoad(rt, ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	active, err := rt.acquire(ctx, "active", TaskASR)
	if err != nil {
		t.Fatal(err)
	}
	defer active.Release()
	if err := residentTestLoad(rt, ctx, "huge"); speech.CodeOf(err) != speech.CodeResourceExhausted {
		t.Fatalf("oversized: %v", err)
	}
	if closes.Load() != 0 {
		t.Fatal("oversized request evicted a model")
	}
	if err := residentTestLoad(rt, ctx, "new"); err != nil {
		t.Fatalf("eviction admission: %v", err)
	}
	if closes.Load() != 2 || loads.Load() != 4 {
		t.Fatalf("closes=%d loads=%d", closes.Load(), loads.Load())
	}
	if got := rt.residentBudget.Snapshot(); got.Active != 2 || got.Used.ModelBytes != 9 {
		t.Fatalf("snapshot: %+v", got)
	}
	if err := residentTestLoad(rt, ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if closes.Load() != 3 {
		t.Fatalf("active model evicted or idle model retained: %d", closes.Load())
	}
}

type residentTestCloser struct{ close func() }

func (c residentTestCloser) Close() error { c.close(); return nil }

func TestResidentEvictionCloseCancellation(t *testing.T) {
	entered, resume := make(chan struct{}), make(chan struct{})
	var loads atomic.Int32
	defer func() {
		select {
		case <-resume:
		default:
			close(resume)
		}
	}()
	rt := newTestRuntime(t, func(o *Options) {
		o.ResidentMemory = &ResidentMemoryOptions{LimitBytes: 10, EstimateModel: func(context.Context, speech.ModelSpec) (resource.ResidentEstimate, error) {
			return resource.ResidentEstimate{ModelBytes: 6}, nil
		}}
		o.Loader = func(_ context.Context, s speech.ModelSpec) (io.Closer, error) {
			loads.Add(1)
			if s.ID == mockASRModelID {
				return residentTestCloser{close: func() { close(entered); <-resume }}, nil
			}
			return residentTestCloser{close: func() {}}, nil
		}
	})
	if err := residentTestLoad(rt, context.Background(), mockASRModelID); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() { result <- residentTestLoad(rt, context.Background(), mockVADModelID) }()
	guardWait(t, entered)
	closed := make(chan error, 1)
	go func() { closed <- rt.Close() }()
	// Wait until shutdown has closed admission before allowing eviction to finish.
	deadline := time.After(5 * time.Second)
	for !rt.residentBudget.Snapshot().Closed {
		select {
		case <-deadline:
			t.Fatal("budget did not close")
		default:
			runtime.Gosched()
		}
	}
	close(resume)
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
	if err := <-result; err == nil {
		t.Fatal("load succeeded during shutdown")
	}
	if loads.Load() != 1 {
		t.Fatalf("loader called after cancellation: %d", loads.Load())
	}
}

func residentTestLoad(rt *Runtime, ctx context.Context, id string) error {
	lease, err := rt.acquire(ctx, id, TaskASR)
	if err == nil {
		lease.Release()
	}
	return err
}

func TestResidentGuardCancellationAndClosedBudget(t *testing.T) {
	for _, mode := range []string{"cancel", "closed"} {
		t.Run(mode, func(t *testing.T) {
			budget, err := resource.NewResidentBudget(10)
			if err != nil {
				t.Fatal(err)
			}
			held, err := budget.Reserve(resource.ResidentEstimate{ModelBytes: 6})
			if err != nil {
				t.Fatal(err)
			}
			defer held.Release()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var released, evictions int
			guard := residentLoadGuard(func(context.Context, speech.ModelSpec) (func(), error) { return func() { released++ }, nil }, budget, func(context.Context, speech.ModelSpec) (resource.ResidentEstimate, error) {
				return resource.ResidentEstimate{ModelBytes: 6}, nil
			}, func(context.Context) (bool, error) {
				evictions++
				if mode == "cancel" {
					cancel()
				} else {
					_ = budget.Close()
				}
				return true, nil
			})
			_, err = guard(ctx, speech.ModelSpec{})
			if err == nil || released != 1 || evictions != 1 {
				t.Fatalf("err=%v released=%d evictions=%d", err, released, evictions)
			}
			if mode == "cancel" && !errors.Is(err, context.Canceled) {
				t.Fatalf("cancellation: %v", err)
			}
			if mode == "closed" && speech.CodeOf(err) != speech.CodeUnavailable {
				t.Fatalf("closed budget: %v", err)
			}
		})
	}
}

func TestResidentEvictionConcurrentSameKey(t *testing.T) {
	entered, resume := make(chan struct{}), make(chan struct{})
	defer func() {
		select {
		case <-resume:
		default:
			close(resume)
		}
	}()
	var loads atomic.Int32
	rt := newTestRuntime(t, func(o *Options) {
		o.ResidentMemory = &ResidentMemoryOptions{LimitBytes: 10, EstimateModel: func(context.Context, speech.ModelSpec) (resource.ResidentEstimate, error) {
			return resource.ResidentEstimate{ModelBytes: 6}, nil
		}}
		o.Loader = func(_ context.Context, s speech.ModelSpec) (io.Closer, error) {
			loads.Add(1)
			if s.ID == mockASRModelID {
				return residentTestCloser{close: func() { close(entered); <-resume }}, nil
			}
			return residentTestCloser{close: func() {}}, nil
		}
	})
	if err := residentTestLoad(rt, context.Background(), mockASRModelID); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 2)
	go func() { result <- residentTestLoad(rt, context.Background(), mockVADModelID) }()
	guardWait(t, entered)
	go func() { result <- residentTestLoad(rt, context.Background(), mockVADModelID) }()
	close(resume)
	for i := 0; i < 2; i++ {
		if err := <-result; err != nil {
			t.Fatal(err)
		}
	}
	if loads.Load() != 2 {
		t.Fatalf("loader calls: %d", loads.Load())
	}
}
