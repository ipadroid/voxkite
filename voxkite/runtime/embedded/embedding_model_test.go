package embedded

import (
	"context"
	"errors"
	"io"
	"sync/atomic"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
)

type embeddingModelProbe struct{ closes atomic.Int32 }

func (*embeddingModelProbe) Capabilities() speech.EmbeddingCapabilities {
	return speech.EmbeddingCapabilities{}
}
func (*embeddingModelProbe) CountTokens(context.Context, string) (int, error)      { return 0, nil }
func (*embeddingModelProbe) Encode(context.Context, []string) ([][]float32, error) { return nil, nil }
func (m *embeddingModelProbe) Close() error                                        { m.closes.Add(1); return nil }

type embeddingProviderProbe struct {
	calls atomic.Int32
	model *embeddingModelProbe
	err   error
	spec  speech.ModelSpec
}

func (*embeddingProviderProbe) Name() string { return "embedding-probe" }
func (p *embeddingProviderProbe) Load(_ context.Context, s speech.ModelSpec) (speech.EmbeddingModel, error) {
	p.calls.Add(1)
	p.spec = s
	return p.model, p.err
}
func embeddingModelRuntime(t *testing.T, p speech.EmbeddingProvider, declared string) *Runtime {
	return newTestRuntime(t, func(o *Options) {
		o.EmbeddingProvider = p
		o.Resolver = StaticResolver{Specs: map[string]speech.ModelSpec{"shared": {ID: "shared", Options: map[string]string{TaskOptionKey: declared}}}}
	})
}
func TestEmbeddingModelLease(t *testing.T) {
	p := &embeddingProviderProbe{model: &embeddingModelProbe{}}
	rt := embeddingModelRuntime(t, p, TaskEmbedding)
	ctx := context.Background()
	a, err := rt.acquire(ctx, "shared", TaskEmbedding)
	if err != nil {
		t.Fatal(err)
	}
	b, err := rt.acquire(ctx, "shared", TaskEmbedding)
	if err != nil {
		t.Fatal(err)
	}
	if a.Model() != b.Model() || p.calls.Load() != 1 || p.spec.Options[TaskOptionKey] != TaskEmbedding {
		t.Fatal("model not shared or incorrect task")
	}
	if _, err = rt.acquire(ctx, "shared", TaskASR); speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("cross task: %v", err)
	}
	a.Release()
	b.Release()
	if err = rt.manager.Unload(ctx, "shared"); err != nil {
		t.Fatal(err)
	}
	if p.model.closes.Load() != 1 {
		t.Fatalf("closes: %d", p.model.closes.Load())
	}
	if err = rt.Close(); err != nil {
		t.Fatal(err)
	}
	if p.model.closes.Load() != 1 {
		t.Fatal("double close")
	}
}
func TestEmbeddingModelErrors(t *testing.T) {
	ctx := context.Background()
	sentinel := errors.New("load failure")
	for _, tc := range []struct {
		name     string
		p        *embeddingProviderProbe
		declared string
		code     speech.Code
		want     error
	}{
		{name: "missing", declared: TaskEmbedding, code: speech.CodeUnsupported},
		{name: "wrong task", p: &embeddingProviderProbe{}, declared: TaskASR, code: speech.CodeInvalidArgument},
		{name: "provider error", p: &embeddingProviderProbe{err: sentinel}, declared: TaskEmbedding, want: sentinel},
		{name: "typed nil", p: &embeddingProviderProbe{}, declared: TaskEmbedding, code: speech.CodeUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var p speech.EmbeddingProvider
			if tc.p != nil {
				p = tc.p
			}
			rt := embeddingModelRuntime(t, p, tc.declared)
			lease, err := rt.acquire(ctx, "shared", TaskEmbedding)
			if lease != nil {
				lease.Release()
				t.Fatal("unexpected lease")
			}
			if tc.want != nil && !errors.Is(err, tc.want) || tc.code != "" && speech.CodeOf(err) != tc.code {
				t.Fatalf("error: %v", err)
			}
			if tc.name == "wrong task" && tc.p.calls.Load() != 0 {
				t.Fatal("provider called")
			}
		})
	}
}

func TestEmbeddingTaskIdentityAndCustomNil(t *testing.T) {
	ctx := context.Background()
	t.Run("task identity", func(t *testing.T) {
		var calls atomic.Int32
		rt := newTestRuntime(t, func(o *Options) {
			o.Resolver = StaticResolver{Specs: map[string]speech.ModelSpec{"shared": {ID: "shared"}}}
			o.Loader = func(_ context.Context, _ speech.ModelSpec) (io.Closer, error) {
				calls.Add(1)
				return &embeddingModelProbe{}, nil
			}
		})
		a, err := rt.acquire(ctx, "shared", TaskEmbedding)
		if err != nil {
			t.Fatal(err)
		}
		defer a.Release()
		b, err := rt.acquire(ctx, "shared", TaskASR)
		if err != nil {
			t.Fatal(err)
		}
		defer b.Release()
		if a.Model() == b.Model() || calls.Load() != 2 {
			t.Fatalf("tasks shared a model: %d", calls.Load())
		}
	})
	t.Run("custom typed nil", func(t *testing.T) {
		rt := newTestRuntime(t, func(o *Options) {
			o.Resolver = StaticResolver{Specs: map[string]speech.ModelSpec{"shared": {ID: "shared", Options: map[string]string{TaskOptionKey: TaskEmbedding}}}}
			o.Loader = func(context.Context, speech.ModelSpec) (io.Closer, error) { var m *embeddingModelProbe; return m, nil }
		})
		lease, err := rt.acquire(ctx, "shared", TaskEmbedding)
		if lease != nil {
			lease.Release()
			t.Fatal("unexpected lease")
		}
		if speech.CodeOf(err) != speech.CodeUnavailable {
			t.Fatalf("error: %v", err)
		}
	})
	t.Run("close resident", func(t *testing.T) {
		p := &embeddingProviderProbe{model: &embeddingModelProbe{}}
		rt := embeddingModelRuntime(t, p, TaskEmbedding)
		lease, err := rt.acquire(ctx, "shared", TaskEmbedding)
		if err != nil {
			t.Fatal(err)
		}
		lease.Release()
		if err := rt.Close(); err != nil {
			t.Fatal(err)
		}
		if p.model.closes.Load() != 1 {
			t.Fatalf("closes: %d", p.model.closes.Load())
		}
	})
}
