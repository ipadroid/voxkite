//go:build native

package embedding

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	coreembedding "github.com/ipadroid/voxkite/internal/embedding"
	"github.com/ipadroid/voxkite/internal/llmruntime"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// mrlTestModel exercises Core's dimension contract with real native vectors;
// the production provider itself only advertises 1024 dimensions.
type mrlTestModel struct{ *LlamaCPP }

func (m mrlTestModel) Capabilities() speech.EmbeddingCapabilities {
	cap := m.LlamaCPP.Capabilities()
	cap.Dimensions = []int{1024, 256}
	return cap
}

func TestCoreLlamaCPPRealProfiles(t *testing.T) {
	dir, modelPath := os.Getenv("VOXKITE_E07B_RUNTIME"), os.Getenv("VOXKITE_E07B_MODEL")
	if dir == "" && modelPath == "" {
		t.Skip("E07B local runtime and model not configured; native acceptance skipped")
	}
	if dir == "" || modelPath == "" {
		t.Fatal("both E07B runtime and model must be configured")
	}
	for _, p := range []string{filepath.Join(dir, llmruntime.ServerEntrypoint), modelPath} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("configured artifact unavailable: %v", err)
		}
	}
	f, err := os.Open(modelPath)
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.New()
	_, err = io.Copy(h, f)
	closeErr := f.Close()
	if err != nil {
		t.Fatal(err)
	}
	if closeErr != nil {
		t.Fatal(closeErr)
	}
	const digest = "06507c7b42688469c4e7298b0a1e16deff06caf291cf0a5b278c308249c3e439"
	if fmt.Sprintf("%x", h.Sum(nil)) != digest {
		t.Fatal("configured model digest does not match E07B Q8 artifact")
	}
	s, err := llmruntime.NewSupervisor(llmruntime.SupervisorOptions{InstallDir: dir, ModelPath: modelPath, Mode: llmruntime.InstanceModeEmbedding, Threads: 1, StartupTimeout: 60 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	endpoint, err := s.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	released := false
	t.Cleanup(func() {
		if !released {
			if err := s.Release(); err != nil {
				t.Error(err)
			}
		}
	})
	m, err := NewLlamaCPP(LlamaCPPOptions{Endpoint: endpoint.BaseURL, APIKey: endpoint.APIKey, Release: func() error { released = true; return s.Release() }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	})
	id := coreembedding.Identity{Model: "qwen-embedding", Version: "q8", EngineBuild: "b13051", Tokenizer: "qwen3", Templates: "qwen3-embedding-v1", Pooling: "last", Projection: "none", Normalization: "l2-f32-v1", Artifacts: []coreembedding.Artifact{{Path: "qwen-embed.gguf", SHA256: digest}}}
	core, err := coreembedding.New(id, m, coreembedding.Limits{Microbatch: 2})
	if err != nil {
		t.Fatal(err)
	}
	inputs := []string{"A small synthetic sentence.", "你好，世界。", "Another different test sentence."}
	spaces := map[speech.EmbeddingProfile]string{}
	for _, profile := range []speech.EmbeddingProfile{speech.EmbeddingRawV1, speech.EmbeddingRetrievalQueryV1, speech.EmbeddingRetrievalDocumentV1} {
		result, err := core.Embed(ctx, speech.EmbeddingRequest{Model: id.Model, Profile: profile, Input: inputs})
		if err != nil {
			t.Fatalf("%s: %v", profile, err)
		}
		if result.Profile != profile || result.Dimensions != 1024 || len(result.Embeddings) != len(inputs) || result.Usage == nil || result.VectorSpaceID == "" {
			t.Fatalf("%s: invalid response metadata", profile)
		}
		spaces[profile] = result.VectorSpaceID
		total := 0
		for i, input := range inputs {
			formatted := input
			if profile == speech.EmbeddingRetrievalQueryV1 {
				formatted = "Instruct: Given a search query, retrieve relevant passages that answer the query\nQuery:" + input
			}
			var reference struct {
				Data []struct {
					Index     int       `json:"index"`
					Embedding []float32 `json:"embedding"`
				} `json:"data"`
				Usage struct {
					Prompt int `json:"prompt_tokens"`
					Total  int `json:"total_tokens"`
				} `json:"usage"`
			}
			if err := m.post(ctx, "/v1/embeddings", map[string]any{"input": []string{formatted}, "encoding_format": "float"}, &reference); err != nil {
				t.Fatalf("%s item %d reference: %v", profile, i, err)
			}
			if len(reference.Data) != 1 || reference.Data[0].Index != 0 || len(reference.Data[0].Embedding) != 1024 || reference.Usage.Prompt <= 0 || reference.Usage.Prompt != reference.Usage.Total {
				t.Fatalf("%s item %d invalid reference", profile, i)
			}
			total += reference.Usage.Prompt
			v := result.Embeddings[i]
			if len(v) != 1024 {
				t.Fatalf("%s item %d invalid dimensions", profile, i)
			}
			norm, refNorm := 0.0, 0.0
			for j, x := range v {
				norm += float64(x) * float64(x)
				y := reference.Data[0].Embedding[j]
				refNorm += float64(y) * float64(y)
			}
			if !(math.Abs(math.Sqrt(norm)-1) <= 1e-5) || refNorm == 0 || math.IsNaN(refNorm) || math.IsInf(refNorm, 0) {
				t.Fatalf("%s item %d invalid norm", profile, i)
			}
			for j, x := range v {
				if math.Abs(float64(x)-float64(reference.Data[0].Embedding[j])/math.Sqrt(refNorm)) > 1e-4 {
					t.Fatalf("%s item %d differs from ordered service reference", profile, i)
				}
			}
		}
		if result.Usage.PromptTokens != total || result.Usage.TotalTokens != total {
			t.Fatalf("%s usage differs from service: %d/%d vs %d", profile, result.Usage.PromptTokens, result.Usage.TotalTokens, total)
		}
		t.Logf("%s: %d ordered vectors, 1024 dimensions, normalized, service usage %d", profile, len(inputs), total)
	}
	if spaces[speech.EmbeddingRetrievalQueryV1] != spaces[speech.EmbeddingRetrievalDocumentV1] || spaces[speech.EmbeddingRawV1] == spaces[speech.EmbeddingRetrievalQueryV1] {
		t.Fatal("profile vector space identities differ from contract")
	}
	// This wrapper declares a test-only reduced dimension; all inference remains native.
	mrl, err := coreembedding.New(id, mrlTestModel{m}, coreembedding.Limits{Microbatch: 2})
	if err != nil {
		t.Fatal(err)
	}
	request := speech.EmbeddingRequest{Model: id.Model, Profile: speech.EmbeddingRawV1, Input: inputs, Dimensions: 256}
	reduced, err := mrl.Embed(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	native, err := m.Encode(ctx, inputs)
	if err != nil {
		t.Fatal(err)
	}
	if reduced.Dimensions != 256 || len(reduced.Embeddings) != len(inputs) || len(native) != len(inputs) || reduced.Usage == nil || reduced.VectorSpaceID == "" || reduced.VectorSpaceID == spaces[speech.EmbeddingRawV1] {
		t.Fatal("invalid reduced dimension metadata")
	}
	full, err := core.Embed(ctx, speech.EmbeddingRequest{Model: id.Model, Profile: speech.EmbeddingRawV1, Input: inputs})
	if err != nil {
		t.Fatal(err)
	}
	if *reduced.Usage != *full.Usage {
		t.Fatalf("dimension usage differs: %+v vs %+v", reduced.Usage, full.Usage)
	}
	for i, vector := range native {
		if len(vector) != 1024 || len(reduced.Embeddings[i]) != 256 {
			t.Fatal("invalid vector dimensions")
		}
		var squared float64
		for _, x := range vector[:256] {
			squared += float64(x) * float64(x)
		}
		if squared <= 0 || math.IsNaN(squared) || math.IsInf(squared, 0) {
			t.Fatal("invalid reference norm")
		}
		var norm float64
		for j, x := range reduced.Embeddings[i] {
			if math.IsNaN(float64(x)) || math.IsInf(float64(x), 0) || math.Abs(float64(x)-float64(vector[j])/math.Sqrt(squared)) > 1e-4 {
				t.Fatalf("reduced vector %d element %d differs from prefix reference", i, j)
			}
			norm += float64(x) * float64(x)
		}
		if math.Abs(math.Sqrt(norm)-1) > 1e-5 {
			t.Fatalf("reduced vector %d not normalized", i)
		}
	}
	request.Dimensions = 255
	bad, err := mrl.Embed(ctx, request)
	if !errors.Is(err, speech.ErrUnsupported) || !reflect.DeepEqual(bad, speech.EmbeddingResponse{}) {
		t.Fatalf("unsupported dimension: response=%+v error=%v", bad, err)
	}

	const prefix = "Instruct: Given a search query, retrieve relevant passages that answer the query\nQuery:"
	queryInputs := inputs[:2]
	counts := make([]int, len(queryInputs))
	for i, input := range queryInputs {
		counts[i], err = m.CountTokens(ctx, prefix+input)
		if err != nil || counts[i] <= 0 {
			t.Fatalf("query tokenizer %d: count=%d error=%v", i, counts[i], err)
		}
	}
	total := counts[0] + counts[1]
	limited, err := coreembedding.New(id, m, coreembedding.Limits{MaxTokensPerText: max(counts[0], counts[1]), MaxTokens: total, Microbatch: 1})
	if err != nil {
		t.Fatal(err)
	}
	query := speech.EmbeddingRequest{Model: id.Model, Profile: speech.EmbeddingRetrievalQueryV1, Input: queryInputs}
	allowed, err := limited.Embed(ctx, query)
	if err != nil || len(allowed.Embeddings) != 2 || allowed.Usage == nil || allowed.Usage.PromptTokens != total || allowed.Usage.TotalTokens != total {
		t.Fatalf("exact token limit: response=%+v error=%v", allowed, err)
	}
	limited, err = coreembedding.New(id, m, coreembedding.Limits{MaxTokensPerText: max(counts[0], counts[1]), MaxTokens: total - 1, Microbatch: 1})
	if err != nil {
		t.Fatal(err)
	}
	bad, err = limited.Embed(ctx, query)
	if !errors.Is(err, speech.ErrResourceExhausted) || !reflect.DeepEqual(bad, speech.EmbeddingResponse{}) {
		t.Fatalf("batch token limit: response=%+v error=%v", bad, err)
	}
	limited, err = coreembedding.New(id, m, coreembedding.Limits{MaxTokensPerText: counts[0] - 1})
	if err != nil {
		t.Fatal(err)
	}
	bad, err = limited.Embed(ctx, query)
	if !errors.Is(err, speech.ErrResourceExhausted) || !reflect.DeepEqual(bad, speech.EmbeddingResponse{}) {
		t.Fatalf("per-text token limit: response=%+v error=%v", bad, err)
	}
	t.Logf("MRL test-only 256 dimensions and token limits verified; query counts %v", counts)
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	if !released {
		t.Fatal("adapter did not release supervisor")
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	probeCtx, cancelProbe := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelProbe()
	if _, err := m.CountTokens(probeCtx, inputs[0]); !errors.Is(err, speech.ErrUnavailable) {
		t.Fatalf("expected unavailable after supervisor close, got %v", err)
	}
}
