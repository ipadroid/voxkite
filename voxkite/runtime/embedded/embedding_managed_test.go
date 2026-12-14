package embedded

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	core "github.com/ipadroid/voxkite/internal/embedding"
	"github.com/ipadroid/voxkite/internal/resource"
	"github.com/ipadroid/voxkite/internal/scheduler"
	"github.com/ipadroid/voxkite/pkg/speech"
)

type managedModel struct{ closes atomic.Int32 }

func (*managedModel) Capabilities() speech.EmbeddingCapabilities {
	return speech.EmbeddingCapabilities{NativeDimensions: 2, Dimensions: []int{2}, Profiles: []speech.EmbeddingProfile{speech.EmbeddingRawV1}}
}
func (*managedModel) CountTokens(context.Context, string) (int, error) { return 1, nil }
func (*managedModel) Encode(_ context.Context, in []string) ([][]float32, error) {
	out := make([][]float32, len(in))
	for i := range out {
		out[i] = []float32{3, 4}
	}
	return out, nil
}
func (m *managedModel) Close() error { m.closes.Add(1); return nil }

type managedProvider struct {
	model            *managedModel
	calls            atomic.Int32
	entered, release chan struct{}
	err              error
	nilModel         bool
}

func (*managedProvider) Name() string { return "managed" }
func (p *managedProvider) Load(context.Context, speech.ModelSpec) (speech.EmbeddingModel, error) {
	p.calls.Add(1)
	if p.entered != nil {
		close(p.entered)
		<-p.release
	}
	if p.nilModel {
		var m *managedModel
		return m, p.err
	}
	return p.model, p.err
}
func managedBind(_ context.Context, spec speech.ModelSpec, m speech.EmbeddingModel) (speech.EmbeddingRuntime, error) {
	id := core.Identity{Model: spec.ID, Version: "v1", EngineBuild: "test", Tokenizer: "test", Templates: "qwen3-embedding-v1", Pooling: "last", Projection: "identity", Normalization: "l2-f32-v1", Artifacts: []core.Artifact{{Path: "model", SHA256: strings.Repeat("a", 64)}}}
	return core.New(id, m, core.Limits{})
}
func managedRuntime(t *testing.T, p *managedProvider, bind func(context.Context, speech.ModelSpec, speech.EmbeddingModel) (speech.EmbeddingRuntime, error), borrowed speech.EmbeddingRuntime) *Runtime {
	t.Helper()
	return newTestRuntime(t, func(o *Options) {
		o.EmbeddingProvider = p
		o.BindEmbedding = bind
		o.Embedding = borrowed
		o.Resolver = StaticResolver{Specs: map[string]speech.ModelSpec{"model": {ID: "model", Options: map[string]string{TaskOptionKey: TaskEmbedding}}}}
		o.ResidentMemory = embeddingResidentOptions(func(context.Context, speech.EmbeddingRequest) (int64, error) { return 6, nil })
	})
}
func TestManagedEmbeddingCoreReuseAndClose(t *testing.T) {
	p := &managedProvider{model: &managedModel{}}
	rt := managedRuntime(t, p, managedBind, nil)
	for i := 0; i < 2; i++ {
		got, err := rt.Embed(context.Background(), embeddingRequest())
		if err != nil || len(got.Embeddings) != 1 || got.Embeddings[0][0] != 0.6 {
			t.Fatalf("result %+v error %v", got, err)
		}
	}
	if p.calls.Load() != 1 {
		t.Fatalf("loads %d", p.calls.Load())
	}
	if err := rt.Close(); err != nil {
		t.Fatal(err)
	}
	if p.model.closes.Load() != 1 {
		t.Fatalf("closes %d", p.model.closes.Load())
	}
}
func TestManagedEmbeddingCancelLoadDrains(t *testing.T) {
	p := &managedProvider{model: &managedModel{}, entered: make(chan struct{}), release: make(chan struct{})}
	rt := managedRuntime(t, p, managedBind, nil)
	var once sync.Once
	release := func() { once.Do(func() { close(p.release) }) }
	defer release()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := rt.Embed(ctx, embeddingRequest()); done <- err }()
	<-p.entered
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("caller did not return")
	}
	if s := rt.residentBudget.Snapshot(); s.Used.ModelBytes != 1 || s.Used.WorkspaceBytes != 0 {
		t.Fatalf("cold load must retain its model budget, with no inference workspace: %+v", s)
	}
	if _, err := rt.residentBudget.Reserve(resource.ResidentEstimate{WorkspaceBytes: 10}); speech.CodeOf(err) != speech.CodeResourceExhausted {
		t.Fatalf("budget: %v", err)
	}
	afterLoad, err := rt.sched.Submit(context.Background(), scheduler.Task{
		ID: "after-embedding-load", Lane: scheduler.LaneHeavy,
		Run: func(context.Context) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if afterLoad.Started() {
		t.Fatal("heavy slot was released before the loader returned")
	}
	next := make(chan error, 1)
	go func() { _, err := rt.Embed(context.Background(), embeddingRequest()); next <- err }()
	release()
	await(t, afterLoad.Done())
	if err := loadTestResult(t, next); err != nil {
		t.Fatal(err)
	}
	if err := rt.Close(); err != nil {
		t.Fatal(err)
	}
	if p.model.closes.Load() != 1 {
		t.Fatalf("closes %d", p.model.closes.Load())
	}
}
func TestManagedEmbeddingErrorsAndPriority(t *testing.T) {
	sentinel := errors.New("bind failure")
	for _, mode := range []string{"bind error", "bind nil", "provider error", "provider nil", "borrowed"} {
		t.Run(mode, func(t *testing.T) {
			p := &managedProvider{model: &managedModel{}}
			bind := managedBind
			var borrowed speech.EmbeddingRuntime
			switch mode {
			case "bind error":
				bind = func(context.Context, speech.ModelSpec, speech.EmbeddingModel) (speech.EmbeddingRuntime, error) {
					return &embeddingFake{}, sentinel
				}
			case "bind nil":
				bind = func(context.Context, speech.ModelSpec, speech.EmbeddingModel) (speech.EmbeddingRuntime, error) {
					var f *embeddingFake
					return f, nil
				}
			case "provider error":
				p.err = sentinel
			case "provider nil":
				p.nilModel = true
			case "borrowed":
				borrowed = &embeddingFake{}
			}
			rt := managedRuntime(t, p, bind, borrowed)
			got, err := rt.Embed(context.Background(), embeddingRequest())
			if mode == "borrowed" {
				if err != nil || p.calls.Load() != 0 {
					t.Fatalf("%+v %v loads %d", got, err, p.calls.Load())
				}
			} else if err == nil || len(got.Embeddings) != 0 || got.Model != "" {
				t.Fatalf("partial result %+v error %v", got, err)
			}
			if (mode == "bind error" || mode == "provider error") && !errors.Is(err, sentinel) {
				t.Fatal(err)
			}
			if err := rt.Close(); err != nil {
				t.Fatal(err)
			}
			if (mode == "bind error" || mode == "bind nil") && p.model.closes.Load() != 1 {
				t.Fatalf("closes %d", p.model.closes.Load())
			}
		})
	}
}

func TestManagedEmbeddingCancelDuringBind(t *testing.T) {
	p := &managedProvider{model: &managedModel{}}
	entered, release := make(chan struct{}), make(chan struct{})
	executor := &embeddingFake{}
	rt := managedRuntime(t, p, func(context.Context, speech.ModelSpec, speech.EmbeddingModel) (speech.EmbeddingRuntime, error) {
		close(entered)
		<-release
		return executor, nil
	}, nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := rt.Embed(ctx, embeddingRequest()); done <- err }()
	<-entered
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if s := rt.residentBudget.Snapshot(); s.Used.WorkspaceBytes != 6 {
		t.Fatalf("workspace released during bind: %+v", s)
	}
	closed := make(chan error, 1)
	go func() { closed <- rt.Close() }()
	select {
	case err := <-closed:
		t.Fatalf("closed during bind: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
	if executor.calls.Load() != 0 || p.model.closes.Load() != 1 {
		t.Fatalf("calls %d closes %d", executor.calls.Load(), p.model.closes.Load())
	}
}
