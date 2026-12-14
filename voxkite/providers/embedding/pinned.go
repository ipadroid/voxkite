package embedding

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"sort"

	coreembedding "github.com/ipadroid/voxkite/internal/embedding"
	"github.com/ipadroid/voxkite/internal/llmruntime"
	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// PinnedRuntime supplies the verified Qwen model provider and binder.
type PinnedRuntime struct {
	ModelID  string
	Provider speech.EmbeddingProvider
	Bind     func(context.Context, speech.ModelSpec, speech.EmbeddingModel) (speech.EmbeddingRuntime, error)
}

type pinnedModel struct {
	id, version, file, sha256                 string
	size                                      int64
	dimensions                                int
	tokenizer, templates, pooling, projection string
	mode                                      llmruntime.InstanceMode
}

var pinnedModels = map[string]pinnedModel{
	ManagedModelID: {ManagedModelID, ManagedModelVersion, ManagedModelFile, ManagedModelSHA256,
		639150592, 1024, "qwen3", "qwen3-embedding-v1", "last", "none", llmruntime.InstanceModeEmbedding},
	"qwen3-embedding-0.6b-q4_k_m": {"qwen3-embedding-0.6b-q4_k_m", "4e668f777b6ac56e0a0eaeae971b29c562dd762a", "Qwen3-Embedding-0.6B-Q4_K_M.gguf", "17c3e3f2eaabc6e321702b4a13680d042e72afc5d602f359f27a670c3e54718c",
		396474560, 1024, "qwen3", "qwen3-embedding-v1", "last", "none", llmruntime.InstanceModeEmbedding},
	"embeddinggemma-300m-q8_0": {"embeddinggemma-300m-q8_0", "0f741b5a6585bd53aeb15cd1372c56f2a0f65e12", "embeddinggemma-300M-Q8_0.gguf", "b5ce9d77a3fc4b3b39ccb5643c36777911cc4eb46a66962eadfa3f5f60490d63",
		333590944, 768, "gemma", "embeddinggemma-v1", "mean", "gguf-dense", llmruntime.InstanceModeEmbeddingGemma},
}

// pinnedOrder is the deterministic display order of the pinned models: the
// configured default first, then the remaining verified variants.
var pinnedOrder = []string{ManagedModelID, "qwen3-embedding-0.6b-q4_k_m", "embeddinggemma-300m-q8_0"}

// pinnedCatalogEntry reports whether catalog holds exactly the pinned entry
// for pinned, and returns that entry.
func pinnedCatalogEntry(catalog *model.Catalog, pinned pinnedModel) (model.Entry, bool) {
	if catalog == nil {
		return model.Entry{}, false
	}
	entry, ok := catalog.Find(pinned.id, "")
	if !ok || entry.Version != pinned.version || entry.Task != "embedding" ||
		entry.Provider != "llama.cpp" || len(entry.Files) != 1 || entry.Files[0].RelativePath != pinned.file ||
		entry.Files[0].SHA256 != pinned.sha256 || entry.Files[0].Size != pinned.size {
		return model.Entry{}, false
	}
	return entry, true
}

// SupportedModelIDs returns the pinned embedding models whose catalog entry
// matches the pinned description exactly, in display order.
func SupportedModelIDs(catalog *model.Catalog) []string {
	ids := make([]string, 0, len(pinnedOrder))
	for _, id := range pinnedOrder {
		if _, ok := pinnedCatalogEntry(catalog, pinnedModels[id]); ok {
			ids = append(ids, id)
		}
	}
	return ids
}

// SupportedModelIDsSorted is SupportedModelIDs for callers that prefer a
// name-sorted list. It is kept deterministic for tests and listings.
func SupportedModelIDsSorted(catalog *model.Catalog) []string {
	ids := SupportedModelIDs(catalog)
	sort.Strings(ids)
	return ids
}

func pinnedIdentity(catalog *model.Catalog, build, modelID string) (coreembedding.Identity, pinnedModel, bool) {
	pinned, ok := pinnedModels[modelID]
	if !ok {
		return coreembedding.Identity{}, pinnedModel{}, false
	}
	entry, ok := pinnedCatalogEntry(catalog, pinned)
	if !ok {
		return coreembedding.Identity{}, pinnedModel{}, false
	}
	return coreembedding.Identity{
		Model: entry.ID, Version: entry.Version, EngineBuild: build, Tokenizer: pinned.tokenizer,
		Templates: pinned.templates, Pooling: pinned.pooling, Projection: pinned.projection, Normalization: "l2-f32-v1",
		Artifacts: []coreembedding.Artifact{{Path: entry.Files[0].RelativePath, SHA256: entry.Files[0].SHA256}},
	}, pinned, true
}

// NewPinnedRuntime resolves the installed engine and the default Qwen Q8 vector identity.
// A worker executable selects a separate Darwin lifeline owner.
func NewPinnedRuntime(catalog *model.Catalog, workerPath string) (PinnedRuntime, error) {
	return NewPinnedRuntimeForModel(catalog, workerPath, "")
}

// NewPinnedRuntimeForModel resolves an explicitly selected local model.
// An empty model ID preserves the default Qwen Q8 configuration.
//
// The returned provider and binder dispatch on the requested model id, so
// every pinned model whose catalog entry matches exactly can be selected
// per request; the configured model stays the default and must still match
// its pinned entry here, so a broken default fails at startup.
func NewPinnedRuntimeForModel(catalog *model.Catalog, workerPath, modelID string) (PinnedRuntime, error) {
	if modelID == "" {
		modelID = ManagedModelID
	}
	pinned, supported := pinnedModels[modelID]
	if !supported {
		return PinnedRuntime{}, speech.NewError(speech.CodeModelNotFound, "unsupported embedding model")
	}
	if catalog == nil {
		return PinnedRuntime{}, speech.ErrModelNotReady
	}
	entry, ok := pinnedCatalogEntry(catalog, pinned)
	if !ok {
		return PinnedRuntime{}, speech.NewError(speech.CodeModelNotReady, "embedding requires the pinned model catalog entry")
	}
	installer, err := llmruntime.NewInstaller(llmruntime.InstallerOptions{})
	if err != nil {
		return PinnedRuntime{}, err
	}
	manifest := installer.Manifest()
	asset, err := manifest.Asset(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return PinnedRuntime{}, err
	}
	build := manifest.Build
	dir := filepath.Join(installer.Root(), build, asset.ArchiveDir)
	info, err := os.Stat(filepath.Join(dir, llmruntime.ServerEntrypoint))
	if err != nil || !info.Mode().IsRegular() {
		return PinnedRuntime{}, speech.NewError(speech.CodeUnavailable, "embedding requires the installed llama.cpp %s runtime", build)
	}
	managed, err := NewManagedProvider(ManagedOptions{RuntimeDir: dir, WorkerPath: workerPath})
	if err != nil {
		return PinnedRuntime{}, err
	}
	managed.model = pinned
	return PinnedRuntime{ModelID: entry.ID, Provider: managed,
		Bind: func(_ context.Context, spec speech.ModelSpec, m speech.EmbeddingModel) (speech.EmbeddingRuntime, error) {
			identity, _, ok := pinnedIdentity(catalog, build, spec.ID)
			if !ok || spec.ID != identity.Model || spec.Version != identity.Version {
				return nil, speech.NewError(speech.CodeModelNotReady, "embedding model does not match its pinned vector space")
			}
			return coreembedding.New(identity, m, coreembedding.Limits{Microbatch: 2})
		}}, nil
}
