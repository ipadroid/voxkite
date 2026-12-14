//go:build native

package embedding_test

import (
	"context"
	"math"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/config"
	coreembedding "github.com/ipadroid/voxkite/internal/embedding"
	"github.com/ipadroid/voxkite/pkg/speech"
	provider "github.com/ipadroid/voxkite/providers/embedding"
	"github.com/ipadroid/voxkite/providers/mock"
	"github.com/ipadroid/voxkite/runtime/embedded"
	"github.com/ipadroid/voxkite/server/httpapi"
	"github.com/ipadroid/voxkite/server/middleware"
)

func TestNativeEmbeddingExample(t *testing.T) {
	dir, path, binary := nativeFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	exe := filepath.Join(t.TempDir(), "embedding")
	build := exec.CommandContext(ctx, "go", "build", "-o", exe, "./examples/embedding")
	build.Dir = filepath.Join("..", "..", "..")
	build.Env = append(os.Environ(), "CGO_ENABLED=0", "GOPROXY=off")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build example: %v: %s", err, out)
	}
	before := childServers(t, binary)
	p, err := provider.NewManagedProvider(provider.ManagedOptions{RuntimeDir: dir, Threads: 1})
	if err != nil {
		t.Fatal(err)
	}
	m, err := p.Load(ctx, speech.ModelSpec{ID: modelID, Version: version, Path: path})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := m.Close(); err != nil {
			t.Errorf("close model: %v", err)
		}
		after := childServers(t, binary)
		for pid := range after {
			if !before[pid] {
				t.Errorf("server child %d survived close", pid)
			}
		}
	})
	children := childServers(t, binary)
	for pid := range before {
		delete(children, pid)
	}
	if len(children) != 1 {
		t.Fatalf("expected one new server child, got %v", children)
	}
	identity := coreembedding.Identity{Model: modelID, Version: version, EngineBuild: "b13051", Tokenizer: "qwen3", Templates: "qwen3-embedding-v1", Pooling: "last", Projection: "none", Normalization: "l2-f32-v1", Artifacts: []coreembedding.Artifact{{Path: "qwen-embed.gguf", SHA256: digest}}}
	core, err := coreembedding.New(identity, m, coreembedding.Limits{Microbatch: 2})
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Runtime.Mode, cfg.ASR.Provider, cfg.ASR.Model, cfg.ASR.Language, cfg.VAD.Provider = "embedded", "mock", "mock-asr", "", "mock"
	rt, err := embedded.New(embedded.Options{Config: &cfg, ASR: mock.NewASRProvider(mock.ASROptions{Capabilities: speech.ModelCapabilities{ID: "mock-asr", Task: "asr", Streaming: speech.StreamingOffline}}), VAD: mock.NewVADProvider(mock.VADOptions{Mode: mock.VADFrameProbability}), Resolver: embedded.StaticResolver{Specs: map[string]speech.ModelSpec{"mock-asr": {ID: "mock-asr", Version: "v1", Path: "/models/mock-asr"}, "mock-vad": {ID: "mock-vad", Version: "v1", Path: "/models/mock-vad"}}}, VADModelID: "mock-vad", Embedding: core})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := rt.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := rt.Start(ctx); err != nil {
		t.Fatal(err)
	}
	auth := func(_ context.Context, token string) (middleware.Scopes, error) {
		if token == "inference" {
			return middleware.NewScopes(middleware.ScopeInference), nil
		}
		return nil, speech.ErrUnauthenticated
	}
	server := httptest.NewUnstartedServer(nil)
	server.Config.Handler = httpapi.ServiceHandler(httpapi.ServiceOptions{AllowedHosts: []string{server.Listener.Addr().String()}, Auth: auth, Embedding: rt})
	server.Start()
	t.Cleanup(server.Close)
	run := func(token string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, exe, "-endpoint", server.URL, "-model", modelID, "-query", "find the weather forecast")
		cmd.Env = append(os.Environ(), "VOXKITE_TOKEN="+token)
		return cmd.CombinedOutput()
	}
	if out, err := run("bad"); err == nil || !strings.Contains(string(out), string(speech.CodeUnauthenticated)) {
		t.Fatalf("bad token: err=%v output=%s", err, out)
	}
	out, err := run("inference")
	if err != nil {
		t.Fatalf("example: %v: %s", err, out)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected three results: %q", out)
	}
	known := strings.Fields("calendar weather calculator dictionary translate clock timer notes contacts maps directions recipes books music photos files tasks currency units news")
	allowed := map[string]bool{}
	for _, id := range known {
		allowed[id] = true
	}
	seen := map[string]bool{}
	previous := math.Inf(1)
	for _, line := range lines {
		fields := strings.Split(line, "\t")
		if len(fields) != 3 || !allowed[fields[0]] || seen[fields[0]] || strings.TrimSpace(fields[1]) == "" {
			t.Fatalf("invalid result: %q", line)
		}
		seen[fields[0]] = true
		score, err := strconv.ParseFloat(fields[2], 64)
		if err != nil || math.IsNaN(score) || math.IsInf(score, 0) || score > previous {
			t.Fatalf("invalid or unordered score: %q", line)
		}
		previous = score
	}
	t.Log("authenticated example returned three distinct known tools with finite descending scores; rejected bad token")
}
