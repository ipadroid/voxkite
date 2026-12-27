package rewriter

import (
	"context"
	"path/filepath"
	"sync"
	"time"

	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/llamacpp"
)

const qwen35ModelID = "qwen3.5-0.8b-q4-k-m"

type installedRewriter struct {
	Rewriter
	unlock func()
	once   sync.Once
}

func (r *installedRewriter) Close() error {
	if err := r.Rewriter.Close(); err != nil {
		return err
	}
	r.once.Do(r.unlock)
	return nil
}

// ManagedStatus forwards the residency of the owned managed server when the
// wrapped rewriter exposes it.
func (r *installedRewriter) ManagedStatus(modelID string) (state string, refCount int, loadedAt, lastUsed time.Time) {
	if control, ok := r.Rewriter.(interface {
		ManagedStatus(string) (string, int, time.Time, time.Time)
	}); ok {
		return control.ManagedStatus(modelID)
	}
	return "ABSENT", 0, time.Time{}, time.Time{}
}

// UnloadManaged forwards the idle unload of the owned managed server when the
// wrapped rewriter exposes it.
func (r *installedRewriter) UnloadManaged(ctx context.Context, modelID string) error {
	if control, ok := r.Rewriter.(interface {
		UnloadManaged(context.Context, string) error
	}); ok {
		return control.UnloadManaged(ctx, modelID)
	}
	return nil
}

// ManagedCapable reports whether the wrapped rewriter owns a managed server
// for modelID.
func (r *installedRewriter) ManagedCapable(modelID string) bool {
	if capable, ok := r.Rewriter.(interface{ ManagedCapable(string) bool }); ok {
		return capable.ManagedCapable(modelID)
	}
	_, hasStatus := r.Rewriter.(interface {
		ManagedStatus(string) (string, int, time.Time, time.Time)
	})
	_, hasUnload := r.Rewriter.(interface {
		UnloadManaged(context.Context, string) error
	})
	return hasStatus && hasUnload
}

func pinnedQwen35Rewriter(cfg config.TextCleanupConfig, catalog *model.Catalog, cacheDir, workerPath string) (Rewriter, error) {
	missing := speech.NewError(speech.CodeModelNotReady, "managed Qwen3.5 requires the verified local installation")
	if catalog == nil {
		return nil, missing
	}
	entry, ok := catalog.Find(qwen35ModelID, "")
	if !ok || entry.Task != "llm" || entry.Provider != "llama.cpp" || entry.Version != "6ab461498e2023f6e3c1baea90a8f0fe38ab64d0" ||
		len(entry.Files) != 1 || entry.Files[0].RelativePath != "Qwen3.5-0.8B-Q4_K_M.gguf" || entry.Files[0].Size != 532517120 ||
		entry.Files[0].SHA256 != "bd258782e35f7f458f8aced1adc053e6e92e89bc735ba3be89d38a06121dc517" {
		return nil, missing
	}
	store, err := model.NewStore(model.StoreOptions{Root: cacheDir})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	unlock, err := store.LockShared(ctx, entry.ID, entry.Version)
	if err != nil {
		return nil, err
	}
	success := false
	defer func() {
		if !success {
			unlock()
		}
	}()
	if err := store.Verify(ctx, entry); err != nil {
		return nil, missing
	}
	runtimeDir, err := cleanupRuntimeDir()
	if err != nil {
		return nil, err
	}
	modelPath := filepath.Join(store.Dir(entry.ID, entry.Version), entry.Files[0].RelativePath)
	opts, err := llamacpp.OptionsFromConfig(cfg, llamacpp.ConfigPaths{RuntimeDir: runtimeDir, ModelPath: modelPath})
	if err != nil {
		return nil, err
	}
	opts.WorkerPath = workerPath
	r, err := llamacpp.New(opts)
	if err != nil {
		return nil, err
	}
	success = true
	return &installedRewriter{Rewriter: r, unlock: unlock}, nil
}
