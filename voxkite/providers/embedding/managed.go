package embedding

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"

	"github.com/ipadroid/voxkite/internal/llmruntime"
	"github.com/ipadroid/voxkite/pkg/speech"
)

const (
	// ManagedModelID names the supported local Qwen Q8 model.
	ManagedModelID = "qwen3-embedding-0.6b-q8_0"
	// ManagedModelVersion pins the checked revision.
	ManagedModelVersion = "370f27d7550e0def9b39c1f16d3fbaa13aa67728"
	// ManagedModelFile is the file in a catalog-backed installation.
	ManagedModelFile = "Qwen3-Embedding-0.6B-Q8_0.gguf"
	// ManagedModelSHA256 is the digest of the tested Q8 model artifact.
	ManagedModelSHA256 = "06507c7b42688469c4e7298b0a1e16deff06caf291cf0a5b278c308249c3e439"
)

// ManagedOptions identifies the locally installed runtime and CPU thread count.
// Threads defaults to one when zero.
type ManagedOptions struct {
	RuntimeDir string
	Threads    int
	// WorkerPath starts a Darwin owner using this absolute voxkite-worker executable.
	WorkerPath string
}
type managedSupervisor interface {
	Acquire(context.Context) (llmruntime.Endpoint, error)
	Release() error
	Close() error
}

// ManagedProvider starts an owned local llama-server for each loaded model.
type ManagedProvider struct {
	options       ManagedOptions
	model         pinnedModel
	newSupervisor func(llmruntime.SupervisorOptions) (managedSupervisor, error)
}

var _ speech.EmbeddingProvider = (*ManagedProvider)(nil)

// NewManagedProvider configures a local runtime; it does not download artifacts.
func NewManagedProvider(o ManagedOptions) (*ManagedProvider, error) {
	if o.WorkerPath != "" && runtime.GOOS != "darwin" {
		return nil, speech.ErrUnsupported
	}
	if !filepath.IsAbs(o.RuntimeDir) || o.Threads < 0 || (o.WorkerPath != "" && !filepath.IsAbs(o.WorkerPath)) {
		return nil, speech.NewError(speech.CodeInvalidArgument, "invalid runtime directory or thread count")
	}
	if o.Threads == 0 {
		o.Threads = 1
	}
	return &ManagedProvider{options: o, model: pinnedModels[ManagedModelID], newSupervisor: func(o llmruntime.SupervisorOptions) (managedSupervisor, error) { return llmruntime.NewSupervisor(o) }}, nil
}

// Name returns the stable provider identifier.
func (*ManagedProvider) Name() string { return "llama.cpp" }

// Load starts the verified model supplied by a trusted local resolver.
//
// The model is selected by spec.ID: every pinned model this provider backs
// loads with its own file, instance mode and native dimensions. An unknown
// or mismatched id is refused instead of silently loading the default model.
func (p *ManagedProvider) Load(ctx context.Context, spec speech.ModelSpec) (speech.EmbeddingModel, error) {
	pinned, ok := pinnedModels[spec.ID]
	if !ok && p.model.id != "" && spec.ID == p.model.id {
		pinned, ok = p.model, true
	}
	if !ok || spec.Version != pinned.version || !filepath.IsAbs(spec.Path) {
		return nil, speech.NewError(speech.CodeInvalidArgument, "unsupported model or invalid model path")
	}
	modelPath := spec.Path
	info, err := os.Stat(modelPath)
	if err == nil && info.IsDir() {
		modelPath = filepath.Join(modelPath, pinned.file)
		info, err = os.Lstat(modelPath)
	}
	if err != nil || !info.Mode().IsRegular() {
		return nil, speech.NewError(speech.CodeInvalidArgument, "model must be a local regular file")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, managedError(err)
	}
	opts := llmruntime.SupervisorOptions{InstallDir: p.options.RuntimeDir, ModelPath: modelPath, Mode: pinned.mode, Threads: p.options.Threads}
	if p.options.WorkerPath != "" {
		return startOwnedEmbedding(ctx, p.options.WorkerPath, opts, pinned.dimensions)
	}
	s, err := p.newSupervisor(opts)
	if err != nil {
		return nil, managedError(err)
	}
	endpoint, err := s.Acquire(ctx)
	if err != nil {
		return nil, managedCleanupError(err, s.Close())
	}
	m, err := NewLlamaCPP(LlamaCPPOptions{Endpoint: endpoint.BaseURL, APIKey: endpoint.APIKey, dimensions: pinned.dimensions, Release: func() error { return errors.Join(s.Release(), s.Close()) }})
	if err != nil {
		return nil, managedCleanupError(err, errors.Join(s.Release(), s.Close()))
	}
	if err := ctx.Err(); err != nil {
		return nil, managedCleanupError(err, m.Close())
	}
	return m, nil
}
func managedError(err error) error {
	if errors.Is(err, context.Canceled) {
		return speech.WrapError(speech.CodeCanceled, context.Canceled, "managed embedding canceled")
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return speech.WrapError(speech.CodeDeadlineExceeded, context.DeadlineExceeded, "managed embedding deadline exceeded")
	}
	return speech.NewError(speech.CodeOf(err), "managed embedding operation failed")
}
func managedCleanupError(err, cleanup error) error {
	if cleanup != nil {
		return errors.Join(managedError(err), speech.NewError(speech.CodeInternal, "managed embedding cleanup failed"))
	}
	return managedError(err)
}
