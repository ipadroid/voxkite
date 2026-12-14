//go:build native

package embedding_test

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"math"
	"net/http"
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
	"github.com/ipadroid/voxkite/internal/llmruntime"
	"github.com/ipadroid/voxkite/pkg/client"
	"github.com/ipadroid/voxkite/pkg/speech"
	provider "github.com/ipadroid/voxkite/providers/embedding"
	"github.com/ipadroid/voxkite/providers/mock"
	"github.com/ipadroid/voxkite/runtime/embedded"
	"github.com/ipadroid/voxkite/server/httpapi"
	"github.com/ipadroid/voxkite/server/middleware"
)

const modelID = "qwen3-embedding-0.6b-q8_0"
const version = "370f27d7550e0def9b39c1f16d3fbaa13aa67728"
const digest = "06507c7b42688469c4e7298b0a1e16deff06caf291cf0a5b278c308249c3e439"

// childServers captures only this test process's server children, avoiding other users' processes.
func childServers(t *testing.T, binary string) map[int]bool {
	t.Helper()
	out, err := exec.Command("ps", "-axo", "pid=,ppid=,command=").Output()
	if err != nil {
		t.Fatalf("inspect server processes: %v", err)
	}
	found := map[int]bool{}
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 3 {
			continue
		}
		pid, e1 := strconv.Atoi(f[0])
		parent, e2 := strconv.Atoi(f[1])
		if e1 == nil && e2 == nil && parent == os.Getpid() && f[2] == binary {
			found[pid] = true
		}
	}
	return found
}

func nativeFixture(t *testing.T) (string, string, string) {
	t.Helper()
	dir, path := os.Getenv("VOXKITE_E07B_RUNTIME"), os.Getenv("VOXKITE_E07B_MODEL")
	if dir == "" && path == "" {
		t.Skip("E07B runtime and model not configured; native acceptance skipped")
	}
	if dir == "" || path == "" {
		t.Fatal("both E07B runtime and model must be configured")
	}
	binary := filepath.Join(dir, llmruntime.ServerEntrypoint)
	for _, p := range []string{binary, path} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("configured artifact unavailable: %v", err)
		}
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.New()
	_, readErr := io.Copy(h, f)
	closeErr := f.Close()
	if readErr != nil || closeErr != nil {
		t.Fatalf("hash: %v; close: %v", readErr, closeErr)
	}
	if fmt.Sprintf("%x", h.Sum(nil)) != digest {
		t.Fatal("configured model digest does not match E07B Q8 artifact")
	}
	return dir, path, binary
}

func TestNativeEmbeddingHTTPChain(t *testing.T) {
	dir, path, binary := nativeFixture(t)
	before := childServers(t, binary)
	p, err := provider.NewManagedProvider(provider.ManagedOptions{RuntimeDir: dir, Threads: 1})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	m, err := p.Load(ctx, speech.ModelSpec{ID: modelID, Version: version, Path: path})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := m.Close(); err != nil {
			t.Error(err)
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
	cfg.Runtime.Mode = "embedded"
	cfg.ASR.Provider = "mock"
	cfg.ASR.Model = "mock-asr"
	cfg.ASR.Language = ""
	cfg.VAD.Provider = "mock"
	rt, err := embedded.New(embedded.Options{Config: &cfg, ASR: mock.NewASRProvider(mock.ASROptions{Capabilities: speech.ModelCapabilities{ID: "mock-asr", Task: "asr", Streaming: speech.StreamingOffline}}), VAD: mock.NewVADProvider(mock.VADOptions{Mode: mock.VADFrameProbability}), Resolver: embedded.StaticResolver{Specs: map[string]speech.ModelSpec{"mock-asr": {ID: "mock-asr", Version: "v1", Path: "/models/mock-asr"}, "mock-vad": {ID: "mock-vad", Version: "v1", Path: "/models/mock-vad"}}}, VADModelID: "mock-vad", Embedding: core})
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := rt.Close(); err != nil {
			t.Error(err)
		}
	})
	auth := func(_ context.Context, token string) (middleware.Scopes, error) {
		switch token {
		case "inference":
			return middleware.NewScopes(middleware.ScopeInference), nil
		case "admin":
			return middleware.NewScopes(middleware.ScopeAdmin), nil
		default:
			return nil, speech.ErrUnauthenticated
		}
	}
	server := httptest.NewUnstartedServer(nil)
	server.Config.Handler = httpapi.ServiceHandler(httpapi.ServiceOptions{AllowedHosts: []string{server.Listener.Addr().String()}, Auth: auth, Embedding: rt})
	server.Start()
	t.Cleanup(server.Close)
	sdk := func(token string) *client.Client {
		c, e := client.New(client.Options{Endpoint: server.URL, RequestTimeout: 90 * time.Second, Token: func(context.Context) (string, error) { return token, nil }})
		if e != nil {
			t.Fatal(e)
		}
		return c
	}
	request := speech.EmbeddingRequest{Model: modelID, Input: []string{"A small synthetic sentence.", "你好，世界。", "Another different test sentence."}}
	for _, tc := range []struct {
		token string
		code  speech.Code
	}{{"bad", speech.CodeUnauthenticated}, {"admin", speech.CodeForbidden}} {
		request.Profile = speech.EmbeddingRawV1
		_, err := sdk(tc.token).Embed(ctx, request)
		if speech.CodeOf(err) != tc.code {
			t.Fatalf("%s authorization: %v", tc.token, err)
		}
	}
	spaces := map[speech.EmbeddingProfile]string{}
	for _, profile := range []speech.EmbeddingProfile{speech.EmbeddingRawV1, speech.EmbeddingRetrievalQueryV1, speech.EmbeddingRetrievalDocumentV1} {
		request.Profile = profile
		got, err := sdk("inference").Embed(ctx, request)
		if err != nil {
			t.Fatalf("%s: %v", profile, err)
		}
		if got.Model != modelID || got.Version != version || got.Profile != profile || got.Dimensions != 1024 || len(got.Embeddings) != len(request.Input) || got.Usage == nil {
			t.Fatalf("%s: invalid response metadata", profile)
		}
		want, err := coreembedding.SpaceID(identity, 1024, profile)
		if err != nil || got.VectorSpaceID != want {
			t.Fatalf("%s: space %q want %q: %v", profile, got.VectorSpaceID, want, err)
		}
		spaces[profile] = got.VectorSpaceID
		total := 0
		for i, input := range request.Input {
			if profile == speech.EmbeddingRetrievalQueryV1 {
				input = "Instruct: Given a search query, retrieve relevant passages that answer the query\nQuery:" + input
			}
			n, err := m.CountTokens(ctx, input)
			if err != nil {
				t.Fatal(err)
			}
			total += n
			v := got.Embeddings[i]
			if len(v) != 1024 {
				t.Fatalf("%s vector %d dimensions %d", profile, i, len(v))
			}
			norm := 0.0
			for _, x := range v {
				norm += float64(x) * float64(x)
			}
			if math.Abs(math.Sqrt(norm)-1) > 1e-5 || math.IsNaN(norm) {
				t.Fatalf("%s vector %d norm %g", profile, i, norm)
			}
		}
		expectedTokens := map[speech.EmbeddingProfile]int{speech.EmbeddingRawV1: 17, speech.EmbeddingRetrievalQueryV1: 70, speech.EmbeddingRetrievalDocumentV1: 17}
		if total != expectedTokens[profile] {
			t.Fatalf("%s token count %d, want %d", profile, total, expectedTokens[profile])
		}
		if got.Usage.PromptTokens != total || got.Usage.TotalTokens != total {
			t.Fatalf("%s usage %+v want %d", profile, got.Usage, total)
		}
		t.Logf("%s: %d vectors, 1024 dimensions, %d tokens", profile, len(got.Embeddings), total)
	}
	if spaces[speech.EmbeddingRetrievalQueryV1] != spaces[speech.EmbeddingRetrievalDocumentV1] || spaces[speech.EmbeddingRawV1] == spaces[speech.EmbeddingRetrievalQueryV1] {
		t.Fatal("profile space identities do not match contract")
	}
	server.Close()
	resp, err := http.Get(server.URL)
	if err == nil {
		if closeErr := resp.Body.Close(); closeErr != nil {
			t.Error(closeErr)
		}
		t.Fatal("HTTP listener survived close")
	}
	if err := rt.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CountTokens(ctx, request.Input[0]); err != nil {
		t.Fatalf("borrowed provider closed by runtime: %v", err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	after := childServers(t, binary)
	for pid := range children {
		if after[pid] {
			t.Fatalf("server child %d survived provider close", pid)
		}
	}
	probeCtx, probeCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer probeCancel()
	if _, err := m.CountTokens(probeCtx, request.Input[0]); speech.CodeOf(err) != speech.CodeUnavailable {
		t.Fatalf("provider after close: %v", err)
	}
}
