//go:build native

package remote

import (
	"context"
	"errors"
	"math"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/client"
	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestNativeRemoteEmbedding(t *testing.T) {
	endpoint := os.Getenv("VOXKITE_EMBED_TEST_ENDPOINT")
	if endpoint == "" {
		t.Skip("set VOXKITE_EMBED_TEST_ENDPOINT to a Qwen-enabled Voxkite Serve")
	}
	token := os.Getenv("VOXKITE_TOKEN")
	if token == "" {
		t.Fatal("VOXKITE_TOKEN is required")
	}
	opts := client.Options{Endpoint: endpoint, Token: func(context.Context) (string, error) { return token, nil }}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	c, err := client.New(opts)
	if err != nil {
		t.Fatal(err)
	}
	rt, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := rt.Close(); err != nil {
			t.Error(err)
		}
	})
	req := speech.EmbeddingRequest{Model: "qwen3-embedding-0.6b-q8_0", Profile: speech.EmbeddingRawV1,
		Input: []string{"A small synthetic sentence.", "你好，世界。", "Another different test sentence."}}
	if _, err := rt.Embed(ctx, req); !errors.Is(err, speech.ErrUnavailable) {
		t.Fatalf("before start: %v", err)
	}
	if err := rt.Start(ctx); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	got, err := rt.Embed(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	elapsed := time.Since(started)
	direct, err := c.Embed(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, direct) || len(got.Embeddings) != len(req.Input) || got.Dimensions != 1024 ||
		got.Usage == nil || got.Usage.PromptTokens != 17 || got.Usage.TotalTokens != 17 {
		t.Fatalf("native client mismatch: model=%q dimensions=%d count=%d usage=%+v", got.Model, got.Dimensions, len(got.Embeddings), got.Usage)
	}
	for _, v := range got.Embeddings {
		var sum float64
		for _, x := range v {
			sum += float64(x) * float64(x)
		}
		if len(v) != 1024 || math.Abs(math.Sqrt(sum)-1) > 1e-5 {
			t.Fatal("invalid native vector")
		}
	}
	t.Logf("model=%s vectors=%d dimensions=%d usage=%+v first=%v remote=%s", got.Model, len(got.Embeddings), got.Dimensions, got.Usage, got.Embeddings[0][:3], elapsed)
	missing := req
	missing.Model = "absent-model"
	if _, err := rt.Embed(ctx, missing); speech.CodeOf(err) != speech.CodeModelNotFound {
		t.Fatalf("missing model: %v", err)
	}
	badDims := req
	badDims.Dimensions = 256
	if _, err := rt.Embed(ctx, badDims); speech.CodeOf(err) != speech.CodeUnsupported {
		t.Fatalf("dimensions: %v", err)
	}
	canceled, stop := context.WithCancel(ctx)
	stop()
	if _, err := rt.Embed(canceled, req); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled request: %v", err)
	}
	if err := rt.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := rt.Embed(ctx, req); !errors.Is(err, speech.ErrUnavailable) {
		t.Fatalf("after close: %v", err)
	}
}
