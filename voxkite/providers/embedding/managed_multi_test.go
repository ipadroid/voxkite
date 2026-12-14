package embedding

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/ipadroid/voxkite/internal/llmruntime"
	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/pkg/speech"
)

func pinnedTestCatalog(t *testing.T) *model.Catalog {
	t.Helper()
	entries := make([]model.Entry, 0, len(pinnedOrder))
	for _, id := range pinnedOrder {
		p := pinnedModels[id]
		entries = append(entries, model.Entry{
			ID: p.id, Version: p.version, Task: "embedding", Provider: "llama.cpp",
			Files: []model.FileEntry{{RelativePath: p.file, Size: p.size, SHA256: p.sha256}},
		})
	}
	return &model.Catalog{Entries: entries}
}

func TestManagedLoadDispatchesPinnedModel(t *testing.T) {
	for _, tc := range []struct {
		id, version, file string
		mode              llmruntime.InstanceMode
		dimensions        int
	}{
		{"qwen3-embedding-0.6b-q4_k_m", "4e668f777b6ac56e0a0eaeae971b29c562dd762a", "Qwen3-Embedding-0.6B-Q4_K_M.gguf", llmruntime.InstanceModeEmbedding, 1024},
		{"embeddinggemma-300m-q8_0", "0f741b5a6585bd53aeb15cd1372c56f2a0f65e12", "embeddinggemma-300M-Q8_0.gguf", llmruntime.InstanceModeEmbeddingGemma, 768},
	} {
		t.Run(tc.id, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, tc.file)
			if err := os.WriteFile(path, []byte("model"), 0600); err != nil {
				t.Fatal(err)
			}
			p, err := NewManagedProvider(ManagedOptions{RuntimeDir: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			var got llmruntime.SupervisorOptions
			f := &managedFake{endpoint: llmruntime.Endpoint{BaseURL: "http://127.0.0.1:1234", APIKey: "key"}}
			p.newSupervisor = func(o llmruntime.SupervisorOptions) (managedSupervisor, error) {
				got = o
				return f, nil
			}
			m, err := p.Load(context.Background(), speech.ModelSpec{ID: tc.id, Version: tc.version, Path: dir})
			if err != nil {
				t.Fatal(err)
			}
			defer m.Close()
			if got.Mode != tc.mode || got.ModelPath != path {
				t.Fatalf("options: %+v", got)
			}
			if caps := m.Capabilities(); caps.NativeDimensions != tc.dimensions {
				t.Fatalf("dimensions: %d want %d", caps.NativeDimensions, tc.dimensions)
			}
			// A mismatched version must not fall back to another model.
			if _, err := p.Load(context.Background(), speech.ModelSpec{ID: tc.id, Version: "wrong", Path: dir}); speech.CodeOf(err) != speech.CodeInvalidArgument {
				t.Fatalf("wrong version: %v", err)
			}
		})
	}
}

func TestPinnedIdentityDispatchesByModel(t *testing.T) {
	catalog := pinnedTestCatalog(t)
	for _, id := range SupportedModelIDs(catalog) {
		identity, pinned, ok := pinnedIdentity(catalog, "b13051", id)
		if !ok || identity.Model != id || pinned.id != id || identity.Version != pinned.version {
			t.Fatalf("%s: %+v %v", id, identity, ok)
		}
	}
	if _, _, ok := pinnedIdentity(catalog, "b13051", "qwen3-0.6b-q4-k-m"); ok {
		t.Fatal("generation model accepted as embedding")
	}
}

func TestManagedLoadRejectsUnknownModel(t *testing.T) {
	p, err := NewManagedProvider(ManagedOptions{RuntimeDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "model.gguf")
	if err := os.WriteFile(path, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Load(context.Background(), speech.ModelSpec{ID: "other", Version: ManagedModelVersion, Path: path}); speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("unknown model: %v", err)
	}
}
