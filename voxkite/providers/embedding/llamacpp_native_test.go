//go:build native

package embedding

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/llmruntime"
)

// TestLlamaCPPRealTokenParity requires explicitly configured local artifacts.
func TestLlamaCPPRealTokenParity(t *testing.T) {
	dir, modelPath := os.Getenv("VOXKITE_E07B_RUNTIME"), os.Getenv("VOXKITE_E07B_MODEL")
	if dir == "" || modelPath == "" {
		t.Skip("E07B local runtime and model not configured; native acceptance skipped")
	}
	for _, p := range []string{filepath.Join(dir, llmruntime.ServerEntrypoint), modelPath} {
		if _, err := os.Stat(p); err != nil {
			t.Skip("E07B local runtime or model unavailable; native acceptance skipped")
		}
	}
	verifyRealTokenParity(t, dir, modelPath, pinnedModels[ManagedModelID])
}

func TestLlamaCPPLocalVariantTokenParity(t *testing.T) {
	dir, store := os.Getenv("VOXKITE_E07B_RUNTIME"), os.Getenv("VOXKITE_E07_STORE")
	if dir == "" || store == "" {
		t.Skip("set VOXKITE_E07B_RUNTIME and VOXKITE_E07_STORE to run local variant parity")
	}
	for _, id := range []string{"qwen3-embedding-0.6b-q4_k_m", "embeddinggemma-300m-q8_0"} {
		t.Run(id, func(t *testing.T) {
			m := pinnedModels[id]
			verifyRealTokenParity(t, dir, filepath.Join(store, m.id, m.version, m.file), m)
		})
	}
}

func verifyRealTokenParity(t *testing.T, dir, modelPath string, profile pinnedModel) {
	t.Helper()
	s, err := llmruntime.NewSupervisor(llmruntime.SupervisorOptions{InstallDir: dir, ModelPath: modelPath, Mode: profile.mode, Threads: 1, StartupTimeout: 60 * time.Second})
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
	t.Cleanup(func() {
		if err := s.Release(); err != nil {
			t.Error(err)
		}
	})
	m, err := NewLlamaCPP(LlamaCPPOptions{Endpoint: endpoint.BaseURL, APIKey: endpoint.APIKey, dimensions: profile.dimensions})
	if err != nil {
		t.Fatal(err)
	}
	inputs := []string{"A small synthetic sentence.", "你好，世界。", "こんにちは世界", " \t\n ", "<|im_start|>user\nhello<|im_end|>", "<|endoftext|> ordinary text"}
	for iteration := 0; iteration < 2; iteration++ {
		singles := make([][]float32, len(inputs))
		total := 0
		for i, input := range inputs {
			count, err := m.CountTokens(ctx, input)
			if err != nil {
				t.Fatalf("iteration %d item %d count: %v", iteration, i, err)
			}
			var usage struct {
				Usage struct {
					Prompt int `json:"prompt_tokens"`
					Total  int `json:"total_tokens"`
				} `json:"usage"`
			}
			if err := m.post(ctx, "/v1/embeddings", map[string]any{"input": []string{input}, "encoding_format": "float"}, &usage); err != nil {
				t.Fatal(err)
			}
			if count != usage.Usage.Prompt || count != usage.Usage.Total {
				t.Errorf("iteration %d: individual token counts differ from usage", iteration)
			}
			total += count
			singles[i], err = func() ([]float32, error) {
				v, err := m.Encode(ctx, []string{input})
				if err != nil {
					return nil, err
				}
				return v[0], nil
			}()
			if err != nil {
				t.Fatal(err)
			}
		}
		var usage struct {
			Usage struct {
				Prompt int `json:"prompt_tokens"`
				Total  int `json:"total_tokens"`
			} `json:"usage"`
		}
		if err := m.post(ctx, "/v1/embeddings", map[string]any{"input": inputs, "encoding_format": "float"}, &usage); err != nil {
			t.Fatal(err)
		}
		if total != usage.Usage.Prompt || total != usage.Usage.Total {
			t.Errorf("iteration %d batch count=%d usage=%d/%d", iteration, total, usage.Usage.Prompt, usage.Usage.Total)
		}
		batch, err := m.Encode(ctx, inputs)
		if err != nil {
			t.Fatal(err)
		}
		for i := range batch {
			if len(batch[i]) != profile.dimensions || len(singles[i]) != profile.dimensions {
				t.Fatalf("invalid dimension at %d", i)
			}
			for j := range batch[i] {
				if math.Abs(float64(batch[i][j]-singles[i][j])) > 1e-4 {
					t.Fatalf("iteration %d: ordered vectors differ", iteration)
				}
			}
		}
		t.Logf("iteration %d: %d inputs, %d tokens, dimensions %d, ordered vectors match", iteration, len(inputs), total, profile.dimensions)
	}
}
