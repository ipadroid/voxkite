package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/middleware"
)

func TestServeEmbeddingIsOptIn(t *testing.T) {
	ctx := context.Background()
	r := &serveRuntime{config: config.Default()}
	r.config.Server.AllowedHosts = []string{"127.0.0.1"}
	auth := func(context.Context, string) (middleware.Scopes, error) {
		return middleware.NewScopes(middleware.ScopeInference), nil
	}
	for _, tc := range []struct {
		name      string
		embedding speech.EmbeddingRuntime
		status    int
	}{
		{name: "disabled", status: http.StatusNotFound},
		{name: "enabled", embedding: echoServeEmbedding{}, status: http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r.embedding = tc.embedding
			body := `{"model":"qwen3-embedding-0.6b-q8_0","input":"hello","profile":"raw-v1"}`
			req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/v1/embedding/encode", strings.NewReader(body))
			req.Header.Set("Authorization", "Bearer inference")
			req.Header.Set("Content-Type", "application/json")
			w := &uploadDeadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
			r.handler(ctx, auth, nil).ServeHTTP(w, req)
			if w.Code != tc.status {
				t.Fatalf("status = %d, want %d, body = %s", w.Code, tc.status, w.Body.String())
			}
		})
	}
}

type echoServeEmbedding struct{}

func (echoServeEmbedding) Embed(_ context.Context, req speech.EmbeddingRequest) (speech.EmbeddingResponse, error) {
	return speech.EmbeddingResponse{Model: req.Model, Embeddings: [][]float32{{1}}, Dimensions: 1, Profile: req.Profile}, nil
}

func TestServeEmbeddingRuntimeModes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "serve.yaml")
	if err := os.WriteFile(path, []byte("embedding:\n  enabled: true\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"embedded", "worker"} {
		cfg, _, err := loadServeConfig(serveRuntimeOptions{Mode: mode, Environment: environmentOptions{ConfigPath: path}})
		if mode == "embedded" || runtime.GOOS == "darwin" {
			if err != nil || !cfg.Embedding.Enabled {
				t.Fatalf("enabled %s config: %v", mode, err)
			}
		} else if !errors.Is(err, speech.ErrInvalidArgument) || !strings.Contains(err.Error(), "macOS Worker") {
			t.Fatalf("expected an explicit mode error, got %v", err)
		}
	}
	if config.Default().Embedding.Enabled {
		t.Fatal("embedding enabled by default")
	}
}
