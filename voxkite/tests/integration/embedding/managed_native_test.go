//go:build native

package embedding_test

import (
	"context"
	"fmt"
	"math"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/config"
	coreembedding "github.com/ipadroid/voxkite/internal/embedding"
	"github.com/ipadroid/voxkite/pkg/speech"
	provider "github.com/ipadroid/voxkite/providers/embedding"
	"github.com/ipadroid/voxkite/providers/mock"
	"github.com/ipadroid/voxkite/runtime/embedded"
)

func TestNativeManagedEmbeddingLifecycle(t *testing.T) {
	dir, path, binary := nativeFixture(t)
	path, err := filepath.Abs(path)
	if err != nil {
		t.Fatal(err)
	}
	spec := speech.ModelSpec{ID: modelID, Version: version, Path: path, Options: map[string]string{embedded.TaskOptionKey: embedded.TaskEmbedding}}
	identity := coreembedding.Identity{Model: modelID, Version: version, EngineBuild: "b13051", Tokenizer: "qwen3", Templates: "qwen3-embedding-v1", Pooling: "last", Projection: "none", Normalization: "l2-f32-v1", Artifacts: []coreembedding.Artifact{{Path: "qwen-embed.gguf", SHA256: digest}}}
	p, err := provider.NewManagedProvider(provider.ManagedOptions{RuntimeDir: dir, Threads: 1})
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Runtime.Mode, cfg.ASR.Provider, cfg.ASR.Model, cfg.ASR.Language, cfg.VAD.Provider = "embedded", "mock", "mock-asr", "", "mock"
	bindings := 0
	rt, err := embedded.New(embedded.Options{
		Config: &cfg, ASR: mock.NewASRProvider(mock.ASROptions{Capabilities: speech.ModelCapabilities{ID: "mock-asr", Task: "asr", Streaming: speech.StreamingOffline}}), VAD: mock.NewVADProvider(mock.VADOptions{Mode: mock.VADFrameProbability}), VADModelID: "mock-vad",
		Resolver: embedded.StaticResolver{Specs: map[string]speech.ModelSpec{"mock-asr": {ID: "mock-asr", Version: "v1", Path: "/models/mock-asr"}, "mock-vad": {ID: "mock-vad", Version: "v1", Path: "/models/mock-vad"}, modelID: spec}}, EmbeddingProvider: p,
		BindEmbedding: func(_ context.Context, got speech.ModelSpec, model speech.EmbeddingModel) (speech.EmbeddingRuntime, error) {
			if !reflect.DeepEqual(got, spec) {
				return nil, fmt.Errorf("leased spec mismatch: got %+v want %+v", got, spec)
			}
			bindings++
			return coreembedding.New(identity, model, coreembedding.Limits{Microbatch: 2})
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := rt.Close(); err != nil {
			t.Error(err)
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	before := childServers(t, binary)
	if err := rt.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if got := childServers(t, binary); !reflect.DeepEqual(got, before) {
		t.Fatalf("Start launched server: before %v after %v", before, got)
	}
	request := speech.EmbeddingRequest{Model: modelID, Profile: speech.EmbeddingRawV1, Input: []string{"A small synthetic sentence.", "你好，世界。", "Another different test sentence."}}
	wantSpace, err := coreembedding.SpaceID(identity, 1024, request.Profile)
	if err != nil {
		t.Fatal(err)
	}
	check := func() speech.EmbeddingResponse {
		t.Helper()
		got, err := rt.Embed(ctx, request)
		if err != nil {
			t.Fatal(err)
		}
		if got.Model != modelID || got.Version != version || got.Profile != request.Profile || got.Dimensions != 1024 || got.VectorSpaceID != wantSpace || len(got.Embeddings) != len(request.Input) || got.Usage == nil || got.Usage.PromptTokens != 17 || got.Usage.TotalTokens != 17 {
			t.Fatalf("invalid response metadata: %+v", got)
		}
		for i, v := range got.Embeddings {
			if len(v) != 1024 {
				t.Fatalf("vector %d dimensions %d", i, len(v))
			}
			norm := 0.0
			for _, x := range v {
				norm += float64(x) * float64(x)
			}
			if math.IsNaN(norm) || math.Abs(math.Sqrt(norm)-1) > 1e-5 {
				t.Fatalf("vector %d norm %g", i, norm)
			}
		}
		return got
	}
	first := check()
	children := childServers(t, binary)
	for pid := range before {
		delete(children, pid)
	}
	if len(children) != 1 {
		t.Fatalf("first request: expected one new child, got %v", children)
	}
	second := check()
	if !reflect.DeepEqual(first.Embeddings, second.Embeddings) {
		t.Fatal("repeated request changed embeddings")
	}
	current := childServers(t, binary)
	for pid := range before {
		delete(current, pid)
	}
	if !reflect.DeepEqual(current, children) {
		t.Fatalf("server not reused: %v then %v", children, current)
	}
	if err := rt.UnloadModel(ctx, modelID); err != nil {
		t.Fatal(err)
	}
	current = childServers(t, binary)
	for pid := range children {
		if current[pid] {
			t.Fatalf("child %d survived unload", pid)
		}
	}
	third := check()
	if !reflect.DeepEqual(first.Embeddings, third.Embeddings) {
		t.Fatal("reloaded model changed embeddings")
	}
	reloaded := childServers(t, binary)
	for pid := range before {
		delete(reloaded, pid)
	}
	if len(reloaded) != 1 {
		t.Fatalf("reload: expected one new child, got %v", reloaded)
	}
	for pid := range children {
		if reloaded[pid] {
			t.Fatalf("unloaded child %d reused", pid)
		}
	}
	if bindings != 3 {
		t.Fatalf("binder calls %d, want 3", bindings)
	}
	if err := rt.Close(); err != nil {
		t.Fatal(err)
	}
	current = childServers(t, binary)
	for pid := range reloaded {
		if current[pid] {
			t.Fatalf("child %d survived runtime close", pid)
		}
	}
	t.Log("lazy load, reuse, unload, reload and runtime-owned close verified; 1024 dimensions and 17 tokens")
}
