package embedded

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"log/slog"
	"path"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/ipadroid/voxkite/internal/clock"
	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/internal/observability"
	"github.com/ipadroid/voxkite/internal/resource"
	"github.com/ipadroid/voxkite/internal/scheduler"
	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/rewrite"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/pkg/tts"
	"github.com/ipadroid/voxkite/pkg/vad"
)

// TaskOptionKey is the key of the model specification option that tells the
// default model loader which provider has to load the model.
//
// The key belongs to this package: it is written by the runtime when it
// resolves a model and read by the loader it installs. It never reaches a
// provider, which only sees the remaining options.
const TaskOptionKey = "voxkite.task"

// The values of TaskOptionKey.
const (
	// TaskASR marks a recognition model.
	TaskASR = "asr"
	// TaskVAD marks a voice activity detection model.
	TaskVAD = "vad"
	// TaskASROnline marks an incremental recognition model. It selects the
	// provider of Options.OnlineASR instead of the provider of Options.ASR.
	TaskASROnline = "asr_online"
	// TaskTTS marks a synthesis model.
	TaskTTS = "tts"
	// TaskEmbedding marks an embedding model.
	TaskEmbedding = "embedding"
	// TaskPunctuation marks a local punctuation model.
	TaskPunctuation = "punctuation"
)

// ModelResolver resolves a model identifier into a specification a provider
// can load.
//
// The runtime never guesses a path: a model that cannot be resolved fails
// with speech.CodeModelNotFound before any provider is called.
type ModelResolver interface {
	// Resolve returns the specification of the model. It returns a
	// *speech.Error carrying speech.CodeModelNotFound when the model is
	// unknown and speech.CodeForbidden when the catalog entry may not be
	// used.
	Resolve(ctx context.Context, modelID string) (speech.ModelSpec, error)
}

// StaticResolver resolves model identifiers from a fixed table.
//
// It is the resolver of the tests, of the examples and of the programs that
// ship their models next to the binary.
type StaticResolver struct {
	// Specs maps a model identifier to its specification.
	Specs map[string]speech.ModelSpec
}

// Resolve returns the specification of the model.
func (r StaticResolver) Resolve(ctx context.Context, modelID string) (speech.ModelSpec, error) {
	if err := ctx.Err(); err != nil {
		return speech.ModelSpec{}, err
	}
	spec, ok := r.Specs[modelID]
	if !ok {
		return speech.ModelSpec{}, speech.NewError(speech.CodeModelNotFound,
			"embedded: no model %q is configured", modelID)
	}
	return spec, nil
}

// CatalogResolver resolves model identifiers from the model catalog and the
// local model store.
//
// The resolver applies the license and the verification gate of the catalog
// and its explicit local-use exceptions before it verifies the installed
// files. A blocked ASR entry is always refused. A missing installation is
// reported as speech.CodeModelNotFound.
type CatalogResolver struct {
	// Catalog is the parsed model catalog. It must not be nil.
	Catalog *model.Catalog
	// Store is the local model store. It must not be nil.
	Store *model.Store
	// Policy supplies the default catalog gate. Local-use exceptions only apply here.
	Policy model.Policy
	// LocalEmbeddingID allows one explicitly opted-in embedding entry to be used
	// from a verified local installation. It does not authorize download or distribution.
	LocalEmbeddingID string
	// LocalEmbeddingIDs allows several explicitly opted-in embedding entries
	// (for example every pinned model the provider backs) to be used from a
	// verified local installation. It does not authorize download.
	LocalEmbeddingIDs    []string
	AllowLocalUnverified bool
	// LocalParakeet enables only the bundled Parakeet candidate for local inference.
	LocalParakeet bool
	// ParakeetDisableITN overrides ITN for the local Parakeet entry only.
	ParakeetDisableITN bool
}

// Resolve returns the specification of an installed model.
func (r CatalogResolver) Resolve(ctx context.Context, modelID string) (speech.ModelSpec, error) {
	spec, _, _, err := r.resolveIdentity(ctx, modelID)
	return spec, err
}

func (r CatalogResolver) resolveIdentity(ctx context.Context, modelID string) (speech.ModelSpec, string, string, error) {
	if err := ctx.Err(); err != nil {
		return speech.ModelSpec{}, "", "", err
	}
	entry, err := r.InstalledEntry(modelID)
	if err != nil {
		return speech.ModelSpec{}, "", "", err
	}
	entry.Files, err = r.Store.VerifiedFiles(ctx, entry)
	if err != nil {
		return speech.ModelSpec{}, "", "", err
	}
	task := entry.Task
	if entry.IsOnlineASR() {
		task = TaskASROnline
	}
	if task == TaskPunctuation {
		hasModelFile := false
		for _, f := range entry.Files {
			if f.RelativePath == "model.int8.onnx" {
				hasModelFile = true
				break
			}
		}
		if entry.ID != speech.PunctuationModelID || entry.Version != "2024-04-12" || !hasModelFile {
			return speech.ModelSpec{}, "", "", speech.NewError(speech.CodeModelNotFound,
				"embedded: unsupported punctuation model %q version %q", entry.ID, entry.Version)
		}
	}
	spec := speech.ModelSpec{
		ID:      entry.ID,
		Version: entry.Version,
		Path:    r.Store.Dir(entry.ID, entry.Version),
	}
	if weights := kokoroWeights(entry); weights != "" {
		spec.Options = map[string]string{"kokoro_weights": weights}
	}
	if r.ParakeetITNDisabled(entry) {
		spec.Options = map[string]string{"itn": "false"}
	}
	if entry.ASRFamily != "" || (entry.IsOnlineASR() && entry.Provider == "sherpa-onnx") {
		options, err := entry.ZipformerOptions()
		if err != nil {
			return speech.ModelSpec{}, "", "", err
		}
		spec.Options = options
	}
	return spec, task, catalogDigest(entry), nil
}

// CatalogStaticResolver combines explicitly configured local entries with a catalog.
// Catalog models retain the catalog's installation guard.
type CatalogStaticResolver struct {
	Catalog CatalogResolver
	Static  StaticResolver
}

// Resolve resolves configured static entries and otherwise consults the catalog.
func (r CatalogStaticResolver) Resolve(ctx context.Context, id string) (speech.ModelSpec, error) {
	if err := ctx.Err(); err != nil {
		return speech.ModelSpec{}, err
	}
	if spec, ok := r.Static.Specs[id]; ok {
		return spec, nil
	}
	return r.Catalog.Resolve(ctx, id)
}

func (r CatalogStaticResolver) resolveIdentity(ctx context.Context, id string) (speech.ModelSpec, string, string, error) {
	if err := ctx.Err(); err != nil {
		return speech.ModelSpec{}, "", "", err
	}
	if spec, ok := r.Static.Specs[id]; ok {
		return spec, "", "", nil
	}
	return r.Catalog.resolveIdentity(ctx, id)
}

// catalogDigest fingerprints the verified manifest, independent of file order.
func catalogDigest(entry model.Entry) string {
	files := append([]model.FileEntry(nil), entry.Files...)
	for i := range files {
		files[i].RelativePath = path.Clean(files[i].RelativePath)
		files[i].SHA256 = strings.ToLower(files[i].SHA256)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].RelativePath < files[j].RelativePath })
	archive := ""
	if entry.Archive != nil {
		archive = strings.ToLower(entry.Archive.SHA256)
	}
	appendField := func(data []byte, field string) []byte {
		data = binary.AppendUvarint(data, uint64(len(field)))
		return append(data, field...)
	}
	data := appendField(nil, archive)
	for _, file := range files {
		data = appendField(data, file.RelativePath)
		data = binary.AppendVarint(data, file.Size)
		data = appendField(data, file.SHA256)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (r CatalogStaticResolver) guardLoad(ctx context.Context, spec speech.ModelSpec) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if static, ok := r.Static.Specs[spec.ID]; ok && static.ID == spec.ID && static.Version == spec.Version && static.Path == spec.Path {
		return nil, nil
	}
	return r.Catalog.guardLoad(ctx, spec)
}

// guardLoad protects the exact resolved installation throughout its residency.
func (r CatalogResolver) guardLoad(ctx context.Context, spec speech.ModelSpec) (func(), error) {
	if r.Catalog == nil || r.Store == nil {
		return nil, speech.NewError(speech.CodeInvalidArgument, "embedded: the catalog resolver needs a catalog and a store")
	}
	if spec.Version == "" {
		return nil, speech.NewError(speech.CodeModelNotFound, "embedded: model version is missing")
	}
	entry, ok := r.Catalog.Find(spec.ID, spec.Version)
	if !ok {
		return nil, speech.NewError(speech.CodeModelNotFound, "embedded: the requested model version is not in the catalog")
	}
	if spec.Path != r.Store.Dir(entry.ID, entry.Version) {
		return nil, speech.NewError(speech.CodeInvalidArgument, "embedded: the model path does not match the installed version")
	}
	release, err := r.Store.LockShared(ctx, entry.ID, entry.Version)
	// Store mutations also require file locks. On platforms without that
	// facility, keep supporting verified reads of an existing installation.
	if err != nil && !errors.Is(err, speech.ErrUnsupported) {
		return nil, err
	}
	if err := r.Store.Verify(ctx, entry); err != nil {
		if release != nil {
			release()
		}
		return nil, err
	}
	return release, nil
}

// ResidentMemoryOptions configures opt-in estimated model residency admission.
type ResidentMemoryOptions struct {
	// LimitBytes is the maximum estimated resident size for this runtime.
	LimitBytes int64
	// EstimateModel returns the estimated resident size of a resolved model.
	EstimateModel func(context.Context, speech.ModelSpec) (resource.ResidentEstimate, error)
	// EstimateSynthesis optionally estimates the workspace held by a synthesis stream.
	EstimateSynthesis func(context.Context, speech.ModelSpec, speech.SynthesizeRequest) (int64, error)
	// EstimateOnlineASRStream optionally estimates the workspace of an online stream.
	EstimateOnlineASRStream func(context.Context, speech.ModelSpec, asr.DecodeOptions) (int64, error)
	// EstimateVADSession optionally estimates workspace held by a VAD session.
	EstimateVADSession func(context.Context, speech.ModelSpec, vad.VADConfig) (int64, error)
	// EstimateASRDecode optionally estimates the workspace of an offline decode.
	EstimateASRDecode func(context.Context, speech.ModelSpec, speech.AudioFormat, int) (int64, error)
	// EstimateEmbedding optionally estimates workspace held during an embedding call.
	EstimateEmbedding func(context.Context, speech.EmbeddingRequest) (int64, error)
	// EstimatePunctuation optionally estimates workspace held during a punctuation call.
	EstimatePunctuation func(context.Context, speech.ModelSpec, speech.PunctuationRequest) (int64, error)
}

// Options configures an embedded Runtime.
type Options struct {
	// Config is the runtime configuration. A nil pointer selects
	// config.Default().
	Config *config.Config
	// ASR is the recognition provider. It must not be nil.
	ASR asr.ASRProvider
	// VAD is the detection provider. It must not be nil.
	VAD vad.VADProvider
	// TTS is the optional synthesis provider. A nil provider makes
	// Synthesize return speech.ErrUnsupported.
	TTS tts.TTSProvider
	// OnlineASR is the optional provider of the incremental decoders. A nil
	// provider makes every session that asks for StreamingTrue fail with
	// UNSUPPORTED; the offline sessions are not affected.
	OnlineASR asr.ASRProvider
	// Resolver resolves a model identifier into a loadable specification. It
	// must not be nil.
	Resolver ModelResolver
	// VADModelID is the identifier of the detection model. An empty value
	// selects "silero-vad".
	VADModelID string
	// Loader overrides the model loader of the runtime. A nil loader uses
	// the default loader, which dispatches on the task of the model.
	// Cold loads and any synchronous warmup run on the shared heavy lane.
	Loader model.Loader
	// Rewriter is borrowed; the caller retains responsibility for closing it.
	// A nil rewriter degrades the
	// modes that need one to the raw text, with a warning.
	Rewriter rewrite.Rewriter
	// EmbeddingProvider optionally loads managed embedding models.
	EmbeddingProvider speech.EmbeddingProvider
	// BindEmbedding creates an executor from the exact leased model specification.
	// It must only borrow the model: it must not close, retain, transfer, or
	// recursively schedule it. The manager remains the model owner.
	BindEmbedding func(context.Context, speech.ModelSpec, speech.EmbeddingModel) (speech.EmbeddingRuntime, error)
	// Embedding is borrowed; the caller remains responsible for closing it.
	Embedding speech.EmbeddingRuntime
	// Punctuation optionally loads managed local punctuation models.
	Punctuation PunctuationProvider
	// Clock is the time source of the runtime. A nil clock selects
	// clock.New().
	Clock clock.Clock
	// SchedulerEvent observes internal scheduler events; it must not block.
	SchedulerEvent func(scheduler.Event)
	// AdaptiveMetrics optionally records adaptive state and transition metrics.
	// A registry must be owned by one adaptive state machine.
	AdaptiveMetrics *observability.Registry
	// AdaptiveLogger optionally records adaptive state transitions.
	AdaptiveLogger *slog.Logger
	// Budget overrides the audio budget of the runtime. A nil pointer
	// derives it from the resource configuration.
	Budget *resource.Options
	// ResidentMemory enables estimated model residency admission when non-nil.
	ResidentMemory *ResidentMemoryOptions
	// MaxAudioDuration bounds the length of the audio a single
	// transcription accepts. A zero value derives it from the resource
	// configuration.
	MaxAudioDuration time.Duration
}

// defaultVADModelID is the identifier of the detection model the runtime
// uses when the caller does not name one. It is the id of the Silero model
// of the shipped catalog.
const defaultVADModelID = "silero-vad"

// normalize applies the defaults of the options and returns the resolved
// configuration and the options.
func (o Options) normalize() (Options, config.Config, error) {
	cfg := config.Default()
	if o.Config != nil {
		cfg = *o.Config
	}
	if o.ASR == nil {
		return o, cfg, speech.NewError(speech.CodeInvalidArgument,
			"embedded: the recognition provider must not be nil")
	}
	if o.VAD == nil {
		return o, cfg, speech.NewError(speech.CodeInvalidArgument,
			"embedded: the detection provider must not be nil")
	}
	if o.Resolver == nil {
		return o, cfg, speech.NewError(speech.CodeInvalidArgument,
			"embedded: the model resolver must not be nil")
	}
	if o.ResidentMemory != nil {
		copy := *o.ResidentMemory
		if copy.LimitBytes <= 0 || copy.EstimateModel == nil {
			return o, cfg, speech.NewError(speech.CodeInvalidArgument, "embedded: resident memory needs a positive limit and estimator")
		}
		o.ResidentMemory = &copy
	}
	if o.VADModelID == "" {
		o.VADModelID = defaultVADModelID
	}
	if o.Clock == nil {
		o.Clock = clock.New()
	}
	if o.MaxAudioDuration <= 0 {
		o.MaxAudioDuration = cfg.Server.MaxAudioDuration.Std()
	}
	if o.Budget == nil {
		o.Budget = &resource.Options{
			TotalBytes:         int64(cfg.Resources.AudioBudgetBytes),
			MaxSessionBytes:    int64(cfg.Resources.MaxSessionAudioBytes),
			ProviderCopyFactor: cfg.Resources.ProviderCopyFactor,
		}
	}
	if err := cfg.Validate(); err != nil {
		return o, cfg, err
	}
	return o, cfg, nil
}

// kokoroWeights accepts only the declared v1.1 voice layout with one root ONNX file.
func kokoroWeights(e model.Entry) string {
	if e.Task != "tts" || e.Provider != "sherpa-onnx" || !slices.Contains(e.Capabilities, "kokoro:v1_1") || !slices.Contains(e.Capabilities, "voices:103") || !slices.Contains(e.Capabilities, "sample_rate:24000") {
		return ""
	}
	var name string
	for _, f := range e.Files {
		if path.Ext(f.RelativePath) != ".onnx" {
			continue
		}
		if name != "" || path.Base(f.RelativePath) != f.RelativePath {
			return ""
		}
		name = f.RelativePath
	}
	return name
}

func (r CatalogResolver) kokoroVariants() []string {
	if r.Catalog == nil {
		return nil
	}
	var ids []string
	for _, e := range r.Catalog.Entries {
		if kokoroWeights(e) == "" {
			continue
		}
		if current, err := r.InstalledEntry(e.ID); err == nil && current.Version == e.Version {
			ids = append(ids, e.ID)
		}
	}
	return ids
}
func (r CatalogStaticResolver) kokoroVariants() []string { return r.Catalog.kokoroVariants() }
