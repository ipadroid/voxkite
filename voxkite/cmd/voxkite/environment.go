package main

import (
	"errors"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"runtime"

	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/internal/residentprofile"
	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/pkg/tts"
	"github.com/ipadroid/voxkite/pkg/vad"
	"github.com/ipadroid/voxkite/providers/mock"
	"github.com/ipadroid/voxkite/providers/sherpa"
	"github.com/ipadroid/voxkite/runtime/embedded"
)

// The identifiers of the mock models. They are not catalog entries: the mock
// providers do not read any file.
const (
	mockASRModelID = "mock-asr"
	mockVADModelID = "mock-vad"
	mockTTSModelID = "mock-tts"
)

// mockTTSSampleRate is the rate of the audio of the mock synthesis provider.
const mockTTSSampleRate = 16000

// defaultSpeakVoice is the voice the commands use when the caller names
// none. It is a voice of the Kokoro model, so the same default works with
// the mock provider and with the native one.
const defaultSpeakVoice = "af_maple"

// The provider names of the mock test doubles.
const (
	providerMock   = "mock"
	providerSherpa = "sherpa"
	providerSilero = "silero"
)

// environmentOptions configures the building of an environment.
type environmentOptions struct {
	// ConfigPath is the path of the YAML configuration. An empty value
	// selects the defaults of the package.
	ConfigPath string
	// CatalogPath is the path of the model catalog. An empty value selects
	// the path of the configuration.
	CatalogPath string
	// CacheDir is the root of the model store. An empty value selects the
	// cache directory of the machine.
	CacheDir string
	// ASRProvider is the name of the recognition provider. An empty value
	// selects the provider of the configuration.
	ASRProvider string
	// VADProvider is the name of the detection provider. An empty value
	// selects the provider of the configuration.
	VADProvider string
	// TTSProvider is the name of the synthesis provider. An empty value
	// selects the provider of the configuration.
	TTSProvider string
}

// environment holds everything a command needs: the configuration, the
// providers, the model catalog and the model store.
type environment struct {
	config config.Config
	// configErr holds the error of the configuration file, if it could not
	// be read.
	configErr error
	// catalog is the parsed model catalog. It is nil when the catalog could
	// not be read.
	catalog *model.Catalog
	// catalogPathUsed is the path the catalog was read from.
	catalogPathUsed string
	// catalogErr holds the error of the catalog file.
	catalogErr error
	// store is the model store. It is nil when the store could not be
	// created.
	store *model.Store
	// storeErr holds the error of the model store.
	storeErr error

	asrProvider     asr.ASRProvider
	asrProviderName string
	// asrProviderErr holds the error of the recognition provider.
	asrProviderErr error
	// onlineASRProvider is the provider of the incremental decoders. It is
	// nil when the selected provider family has no online models.
	onlineASRProvider asr.ASRProvider
	vadProvider       vad.VADProvider
	vadProviderName   string
	// vadProviderErr holds the error of the detection provider.
	vadProviderErr  error
	ttsProvider     tts.TTSProvider
	ttsProviderName string
	// ttsProviderErr holds the error of the synthesis provider.
	ttsProviderErr error

	// asrModelID, vadModelID and ttsModelID are the identifiers of the
	// models the providers are asked to load.
	asrModelID string
	vadModelID string
	ttsModelID string
	// synthetic reports that the providers are the mock test doubles: their
	// output is not a recognition result.
	synthetic bool
}

// newEnvironment builds the environment of a command.
//
// An unusable configuration or an unknown provider name is an error. A
// missing catalog or an unusable model store is not: the doctor reports it
// and the other commands report that the model is not available.
func newEnvironment(opts environmentOptions) (*environment, error) {
	env := &environment{}
	cfg := config.Default()
	if opts.ConfigPath != "" {
		loaded, err := config.Load(opts.ConfigPath)
		if err != nil {
			return nil, err
		}
		cfg = loaded
	}
	env.config = cfg

	env.asrProviderName = firstNonEmpty(opts.ASRProvider, cfg.ASR.Provider)
	env.vadProviderName = firstNonEmpty(opts.VADProvider, cfg.VAD.Provider)

	asrProvider, err := newASRProvider(env.asrProviderName, cfg)
	if err != nil {
		// An unknown provider name is a usage error; a provider that is
		// not available in this build is reported by the doctor and by
		// the command that needs it.
		if speech.CodeOf(err) == speech.CodeInvalidArgument {
			return nil, err
		}
		env.asrProviderErr = err
	} else {
		env.asrProvider = asrProvider
	}

	vadProvider, err := newVADProvider(env.vadProviderName, cfg)
	if err != nil {
		if speech.CodeOf(err) == speech.CodeInvalidArgument {
			return nil, err
		}
		env.vadProviderErr = err
	} else {
		env.vadProvider = vadProvider
	}

	// The online provider is optional: a family without online models keeps
	// the sessions on the offline pipeline.
	env.onlineASRProvider = newOnlineASRProvider(env.asrProviderName)

	env.synthetic = env.asrProviderName == providerMock && env.vadProviderName == providerMock
	env.asrModelID = cfg.ASR.Model
	env.vadModelID = defaultVADModelID
	if env.asrProviderName == providerMock {
		env.asrModelID = mockASRModelID
	}
	if env.vadProviderName == providerMock {
		env.vadModelID = mockVADModelID
	}

	// The synthesis provider follows the configuration. A synthetic
	// environment — the mock test doubles of the recognition and of the
	// detection — uses the mock synthesis provider as well, unless the
	// caller names another one: the environment of the test doubles holds
	// no real model.
	switch {
	case opts.TTSProvider != "":
		env.ttsProviderName = opts.TTSProvider
	case env.synthetic:
		env.ttsProviderName = providerMock
	default:
		env.ttsProviderName = firstNonEmpty(cfg.TTS.Provider, providerSherpa)
	}
	ttsProvider, err := newTTSProvider(env.ttsProviderName, cfg)
	if err != nil {
		if speech.CodeOf(err) == speech.CodeInvalidArgument {
			return nil, err
		}
		env.ttsProviderErr = err
	} else {
		env.ttsProvider = ttsProvider
	}
	if env.ttsProviderName == providerMock {
		env.ttsModelID = mockTTSModelID
	} else {
		env.ttsModelID = cfg.TTS.Model
	}

	catalogPath := resolveCatalogPath(opts.CatalogPath, cfg.Models.Catalog)
	env.catalogPathUsed = catalogPath
	env.catalog, env.catalogErr = model.Load(catalogPath)

	cacheDir := firstNonEmpty(opts.CacheDir, defaultCacheDir())
	store, err := model.NewStore(model.StoreOptions{Root: cacheDir})
	if err != nil {
		env.storeErr = err
	} else {
		env.store = store
	}
	return env, nil
}

// resolver builds the model resolver of the environment.
//
// The mock providers need no file, so they get a resolver with a fixed
// table. The other providers get the catalog resolver, which applies the
// license and the verification gate of the catalog.
func (e *environment) resolver() embedded.ModelResolver {
	return e.resolverWithLocalEmbedding("")
}

func (e *environment) resolverWithLocalEmbedding(modelID string) embedded.ModelResolver {
	ids := []string(nil)
	if modelID != "" {
		ids = []string{modelID}
	}
	return e.resolverWithLocalEmbeddings(ids)
}

func (e *environment) resolverWithLocalEmbeddings(modelIDs []string) embedded.ModelResolver {
	specs := map[string]speech.ModelSpec{}
	if e.asrProviderName == providerMock {
		specs[mockASRModelID] = speech.ModelSpec{ID: mockASRModelID, Version: "v1", Path: "mock"}
	}
	if e.vadProviderName == providerMock {
		specs[mockVADModelID] = speech.ModelSpec{ID: mockVADModelID, Version: "v1", Path: "mock"}
	}
	if e.ttsProviderName == providerMock {
		specs[mockTTSModelID] = speech.ModelSpec{ID: mockTTSModelID, Version: "v1", Path: "mock"}
	}
	catalog := embedded.CatalogResolver{Catalog: e.catalog, Store: e.store, AllowLocalUnverified: e.config.Models.AllowLocalUnverified, LocalParakeet: e.config.Models.LocalParakeet, ParakeetDisableITN: e.config.Models.ParakeetDisableITN, Policy: model.Policy{AllowUnverified: e.config.Models.AllowUnverified}, LocalEmbeddingIDs: modelIDs}
	if len(specs) == 0 {
		return catalog
	}
	if e.synthetic && e.ttsProviderName == providerMock && len(modelIDs) == 0 {
		return embedded.StaticResolver{Specs: specs}
	}
	return embedded.CatalogStaticResolver{Catalog: catalog, Static: embedded.StaticResolver{Specs: specs}}
}

// newOnlineASRProvider builds the provider of the incremental decoders with
// the given name. It returns nil when the family has no online models: the
// sessions that ask for StreamingTrue then fail with UNSUPPORTED.
func newOnlineASRProvider(name string) asr.ASRProvider {
	switch name {
	case providerSherpa, "sherpa-onnx":
		return sherpa.NewOnlineProvider()
	default:
		return nil
	}
}

// newASRProvider builds the recognition provider with the given name.
//
// The mock provider is a test double: its transcripts are synthetic and are
// never a recognition result.
func newASRProvider(name string, cfg config.Config) (asr.ASRProvider, error) {
	switch name {
	case providerSherpa, "sherpa-onnx":
		return sherpa.NewProvider(sherpa.Options{
			NumThreads: cfg.ASR.Threads,
			Language:   cfg.ASR.Language,
			ITN:        cfg.ASR.ITN,
			Device:     cfg.ASR.Device,
		}), nil
	case providerMock:
		return mock.NewASRProvider(mock.ASROptions{
			Capabilities: speech.ModelCapabilities{
				ID:        mockASRModelID,
				Task:      "asr",
				Streaming: speech.StreamingOffline,
			},
		}), nil
	default:
		return nil, speech.NewError(speech.CodeInvalidArgument,
			"unknown recognition provider %q", name)
	}
}

// newVADProvider builds the detection provider with the given name.
//
// The Silero detection is the provider of the sherpa runtime: the adapter
// loads the Silero VAD model. The provider is the same with and without the
// "native" build tag, because the stub of a build without native support
// exposes the same surface and refuses every load with UNSUPPORTED. A binary
// without the native runtime therefore says that it cannot detect speech
// instead of pretending that it did.
func newVADProvider(name string, cfg config.Config) (vad.VADProvider, error) {
	switch name {
	case providerSilero, providerSherpa, "sherpa-onnx":
		return sherpa.NewVADProvider(sherpaVADOptions(cfg)), nil
	case providerMock:
		return mock.NewVADProvider(mock.VADOptions{
			Mode: mock.VADFrameProbability,
		}), nil
	default:
		return nil, speech.NewError(speech.CodeInvalidArgument,
			"unknown detection provider %q", name)
	}
}

// newTTSProvider builds the synthesis provider with the given name.
//
// The mock provider is a test double: the audio it produces is not speech.
// The sherpa provider is the same with and without the "native" build tag,
// because the stub of a build without native support exposes the same surface
// and refuses every load with UNSUPPORTED. A binary without the native
// runtime therefore says that it cannot speak instead of pretending that it
// did.
func newTTSProvider(name string, cfg config.Config) (tts.TTSProvider, error) {
	switch name {
	case providerSherpa, "sherpa-onnx":
		return sherpa.NewTTSProvider(sherpa.TTSOptions{
			NumThreads: cfg.TTS.Threads,
		}), nil
	case providerMock:
		return mock.NewTTSProvider(mock.TTSOptions{
			SampleRate: mockTTSSampleRate,
			Voices:     []speech.Voice{{ID: defaultSpeakVoice}},
			Capabilities: speech.ModelCapabilities{
				ID:          mockTTSModelID,
				Task:        "tts",
				Streaming:   speech.StreamingOffline,
				SampleRates: []int{mockTTSSampleRate},
				Voices:      []speech.Voice{{ID: defaultSpeakVoice}},
			},
		}), nil
	default:
		return nil, speech.NewError(speech.CodeInvalidArgument,
			"unknown synthesis provider %q", name)
	}
}

// sherpaVADOptions maps the VAD section of the configuration onto the options
// of the sherpa detection provider.
//
// The thread count and the longest segment come from the configuration. The
// device is not configurable for the detection in v1: the provider only
// supports the CPU, and it takes the empty device for it.
func sherpaVADOptions(cfg config.Config) sherpa.VADOptions {
	return sherpa.VADOptions{
		NumThreads:        cfg.VAD.Threads,
		MaxSegmentSeconds: maxSegmentSeconds(cfg.VAD.MaxSegment),
	}
}

// maxSegmentSeconds converts the longest segment of the configuration into the
// whole seconds of the option of the provider.
//
// The option counts seconds, so a segment that is not a whole number of
// seconds is rounded up: the limit of the provider is never shorter than the
// one the configuration asks for. A value of zero leaves the choice to the
// provider, which takes its own default.
func maxSegmentSeconds(maxSegment config.Duration) int {
	if maxSegment <= 0 {
		return 0
	}
	return int(math.Ceil(maxSegment.Std().Seconds()))
}

// defaultVADModelID is the identifier of the detection model of the shipped
// catalog.
const defaultVADModelID = "silero-vad"

// resolveCatalogPath finds the model catalog.
//
// The explicit path wins. Without one the environment variable
// VOXKITE_CATALOG is used. Without that the path of the configuration is
// tried, relative to the working directory, and then relative to the
// directory of the binary. The first path that exists wins; when none
// exists the path of the configuration is returned, so that the error names
// the file the user is expected to provide.
func resolveCatalogPath(explicit, configured string) string {
	if explicit != "" {
		return explicit
	}
	if fromEnv := os.Getenv("VOXKITE_CATALOG"); fromEnv != "" {
		return fromEnv
	}
	candidates := []string{}
	if configured != "" {
		candidates = append(candidates, configured)
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(dir, "models", "catalog.json"),
			filepath.Join(dir, "..", "models", "catalog.json"),
		)
	}
	for _, candidate := range candidates {
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	if configured != "" {
		return configured
	}
	if len(candidates) > 0 {
		return candidates[0]
	}
	return "models/catalog.json"
}

// defaultCacheDir returns the root of the model cache of the machine.
//
// The environment variable VOXKITE_MODEL_CACHE wins. Without it the cache
// of the platform is used, as documented in docs/upstream-lock.md.
func defaultCacheDir() string {
	if dir := os.Getenv("VOXKITE_MODEL_CACHE"); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return filepath.Join(os.TempDir(), "voxkite-models")
	}
	if runtime.GOOS == "darwin" {
		return filepath.Join(home, "Library", "Caches", "voxkite", "models")
	}
	if dir := os.Getenv("XDG_CACHE_HOME"); dir != "" {
		return filepath.Join(dir, "voxkite", "models")
	}
	return filepath.Join(home, ".cache", "voxkite", "models")
}

// firstNonEmpty returns the first value that is not empty.
func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// newCommandRuntime owns the cleanup provider and lends it to embedded.
func newCommandRuntime(e *environment) (*serveRuntime, error) {
	return newCommandRuntimeWithFactory(e, nil)
}

func newCommandRuntimeWithFactory(e *environment, factory func(config.TextCleanupConfig, cleanupProviderSeams) (cleanupRewriter, error)) (*serveRuntime, error) {
	resident, err := residentprofile.Build(e.config.Resources.ResidentMemory)
	if err != nil {
		return nil, err
	}
	owner := &serveRuntime{config: e.config, catalog: e.catalog, cacheDir: e.cacheDir(), cleanupFactory: factory}
	owner.rewriteProcessor(slog.Default())
	rt, err := embedded.New(embedded.Options{ResidentMemory: resident, Config: &e.config, ASR: e.asrProvider, OnlineASR: e.onlineASRProvider, VAD: e.vadProvider, Resolver: e.resolver(), VADModelID: e.vadModelID, Rewriter: owner.rewriter})
	if err != nil {
		return nil, errors.Join(err, owner.Close())
	}
	owner.Runtime = rt
	return owner, nil
}
