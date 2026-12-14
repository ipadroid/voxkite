package main

import (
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

// mockTTSSampleRate 为 mock 语音合成 provider 的输出采样率。
const mockTTSSampleRate = 16000

// defaultSpeakVoice 为语音合成的默认音色标识（与 Kokoro 模型一致）。
const defaultSpeakVoice = "af_maple"

// defaultVADModelID is the identifier of the detection model of the shipped
// catalog. It is the identifier of the Silero model.
const defaultVADModelID = "silero-vad"

// The capabilities that the worker advertises in the handshake.
//
// The capability "synthetic" tells the peer that a mock provider is in use,
// so a transcript of the worker is never taken for a recognition result.
const (
	capabilityASR       = "asr"
	capabilityVAD       = "vad"
	capabilitySynthetic = "synthetic"
)

// environment holds the configuration, the providers and the resolver of the
// worker.
//
// The selection of the providers follows the composition root of the
// command-line interface (cmd/voxkite/environment.go): the same names, the
// same defaults and the same rules.
type environment struct {
	residentMemory *embedded.ResidentMemoryOptions
	// config is the configuration of the runtime.
	config config.Config
	// asrProvider is the recognition provider.
	asrProvider asr.ASRProvider
	// asrProviderName is the name of the recognition provider.
	asrProviderName string
	// vadProvider is the detection provider.
	vadProvider vad.VADProvider
	// vadProviderName is the name of the detection provider.
	vadProviderName string
	// ttsProvider 为语音合成 provider。
	ttsProvider tts.TTSProvider
	// ttsProviderName 为语音合成 provider 的名称。
	ttsProviderName string
	// asrModelID is the identifier of the recognition model.
	asrModelID string
	// vadModelID is the identifier of the detection model.
	vadModelID string
	// ttsModelID 为语音合成模型的标识。
	ttsModelID string
	// synthetic reports that the providers are the mock test doubles: their
	// output is not a recognition result.
	synthetic bool
	// mock reports that at least one provider is a mock test double.
	mock bool
	// catalog is the model catalog. It is nil when the worker does not need
	// one.
	catalog *model.Catalog
	// store is the model store. It is nil when the worker does not need one.
	store *model.Store
}

// newEnvironment builds the environment of the worker.
//
// The providers are selected the way the command-line interface selects them.
// A mock provider is only used when the operator asked for it explicitly:
// a configuration that names a mock provider is refused, so the mock output
// can never pass for a recognition result by accident.
//
// The Silero detection is the provider of the sherpa runtime (G06-3, G06-4).
// A build without the native runtime has the stub of the same provider: the
// stub refuses every load with UNSUPPORTED, so the worker says that it cannot
// detect speech instead of pretending that it did.
func newEnvironment(opts options) (*environment, error) {
	env := &environment{}

	cfg := config.Default()
	if opts.ConfigPath != "" {
		loaded, err := config.Load(opts.ConfigPath)
		if err != nil {
			return nil, err
		}
		cfg = loaded
	}
	resident, err := residentprofile.Build(cfg.Resources.ResidentMemory)
	if err != nil {
		return nil, err
	}
	env.residentMemory = resident
	env.config = cfg

	if opts.Mock {
		// The mock switch names both providers of the test doubles. The
		// command line that contradicts the switch was already refused.
		env.asrProviderName = providerMock
		env.vadProviderName = providerMock
	} else {
		env.asrProviderName = firstNonEmpty(opts.ASRProvider, cfg.ASR.Provider)
		env.vadProviderName = firstNonEmpty(opts.VADProvider, cfg.VAD.Provider)
	}

	if err := env.checkMockSwitch(opts); err != nil {
		return nil, err
	}

	asrProvider, err := newASRProvider(env.asrProviderName, cfg)
	if err != nil {
		return nil, err
	}
	env.asrProvider = asrProvider

	vadProvider, err := newVADProvider(env.vadProviderName, cfg)
	if err != nil {
		return nil, err
	}
	env.vadProvider = vadProvider

	env.synthetic = env.asrProviderName == providerMock && env.vadProviderName == providerMock
	env.mock = env.asrProviderName == providerMock || env.vadProviderName == providerMock

	// 参照 cmd/voxkite/environment.go 装配 TTS provider：纯 mock 环境默认使用 mock TTS，
	// 非 mock 环境按配置（默认 sherpa）构造真实 sherpa TTSProvider（懒加载，仅在 LoadModel 时读取模型）。
	switch {
	case opts.TTSProvider != "":
		env.ttsProviderName = opts.TTSProvider
	case opts.Mock || env.synthetic:
		env.ttsProviderName = providerMock
	default:
		env.ttsProviderName = firstNonEmpty(cfg.TTS.Provider, providerSherpa)
	}
	if err := env.checkTTSMockSwitch(opts); err != nil {
		return nil, err
	}
	ttsProvider, err := newTTSProvider(env.ttsProviderName, cfg)
	if err != nil {
		return nil, err
	}
	env.ttsProvider = ttsProvider
	if env.ttsProviderName == providerMock {
		env.mock = true
		env.ttsModelID = mockTTSModelID
	} else {
		env.ttsModelID = cfg.TTS.Model
	}

	env.asrModelID = firstNonEmpty(opts.ModelID, cfg.ASR.Model)
	env.vadModelID = firstNonEmpty(opts.VADModelID, defaultVADModelID)
	if env.asrProviderName == providerMock {
		env.asrModelID = mockASRModelID
	}
	if env.vadProviderName == providerMock {
		env.vadModelID = mockVADModelID
	}
	if err := validateIdentifier("the recognition model", env.asrModelID); err != nil {
		return nil, err
	}
	if err := validateIdentifier("the detection model", env.vadModelID); err != nil {
		return nil, err
	}

	if !env.synthetic || cfg.Embedding.Enabled {
		if err := env.loadCatalog(opts); err != nil {
			return nil, err
		}
	}
	return env, nil
}

// checkMockSwitch refuses a mock provider that the operator did not ask for.
//
// The mock providers are test doubles. They are only used when the command
// line names them, so a configuration that names a mock provider cannot make
// the worker return synthetic transcripts silently.
func (e *environment) checkMockSwitch(opts options) error {
	if opts.Mock {
		return nil
	}
	if opts.ASRProvider == "" && e.asrProviderName == providerMock {
		return speech.NewError(speech.CodeInvalidArgument,
			"the configuration names the mock recognition provider: the mock switch is required")
	}
	if opts.VADProvider == "" && e.vadProviderName == providerMock {
		return speech.NewError(speech.CodeInvalidArgument,
			"the configuration names the mock detection provider: the mock switch is required")
	}
	return nil
}

func (e *environment) checkTTSMockSwitch(opts options) error {
	if opts.Mock || e.synthetic {
		return nil
	}
	if opts.TTSProvider == "" && e.ttsProviderName == providerMock {
		return speech.NewError(speech.CodeInvalidArgument,
			"the configuration names the mock synthesis provider: the mock switch is required")
	}
	return nil
}

// loadCatalog reads the model catalog and opens the model store.
//
// The worker needs both to resolve a model of the catalog. A catalog that
// cannot be read is an error: the worker says so at startup instead of
// failing every session later.
func (e *environment) loadCatalog(opts options) error {
	catalogPath := resolveCatalogPath(opts.CatalogPath, e.config.Models.Catalog)
	// The path of the catalog may come from the environment of the process, so
	// it is checked again: a value that walks out of its directory is never
	// read.
	if err := validatePath("the catalog", catalogPath); err != nil {
		return err
	}
	catalog, err := model.Load(catalogPath)
	if err != nil {
		return err
	}
	e.catalog = catalog

	cacheDir := firstNonEmpty(opts.CacheDir, defaultCacheDir())
	if err := validatePath("the model cache", cacheDir); err != nil {
		return err
	}
	store, err := model.NewStore(model.StoreOptions{Root: cacheDir})
	if err != nil {
		return err
	}
	e.store = store
	return nil
}

// resolver builds the model resolver of the environment.
//
// The mock providers need no file, so they get a resolver with a fixed table.
// The other providers get the catalog resolver, which applies the license and
// the verification gate of the catalog.
func (e *environment) resolver() embedded.ModelResolver {
	return e.resolverWithLocalEmbedding("")
}

func (e *environment) resolverWithLocalEmbedding(id string) embedded.ModelResolver {
	ids := []string(nil)
	if id != "" {
		ids = []string{id}
	}
	return e.resolverWithLocalEmbeddings(ids)
}

func (e *environment) resolverWithLocalEmbeddings(ids []string) embedded.ModelResolver {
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
	if e.synthetic && (e.ttsProviderName == providerMock || e.ttsProviderName == "") && len(ids) == 0 {
		return embedded.StaticResolver{Specs: specs}
	}
	catalog := embedded.CatalogResolver{Catalog: e.catalog, Store: e.store, AllowLocalUnverified: e.config.Models.AllowLocalUnverified, LocalParakeet: e.config.Models.LocalParakeet, ParakeetDisableITN: e.config.Models.ParakeetDisableITN, LocalEmbeddingIDs: ids, Policy: model.Policy{AllowUnverified: e.config.Models.AllowUnverified}}
	if len(specs) == 0 {
		return catalog
	}
	return embedded.CatalogStaticResolver{Catalog: catalog, Static: embedded.StaticResolver{Specs: specs}}
}

// capabilities returns the capabilities that the worker advertises.
//
// The capability "synthetic" is advertised when a mock provider is in use, so
// the peer of the handshake knows that a transcript of the worker is not a
// recognition result.
func (e *environment) capabilities() []string {
	capabilities := []string{capabilityASR, capabilityVAD}
	if e.mock {
		capabilities = append(capabilities, capabilitySynthetic)
	}
	return capabilities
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
// exposes the same surface and refuses every load with UNSUPPORTED.
//
// The worker never falls back to the mock provider: a mock detector would
// segment the audio with invented probabilities, and the segments would pass
// for real ones.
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

// newTTSProvider 根据名称构造语音合成 provider。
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

// resolveCatalogPath finds the model catalog.
//
// The explicit path wins. Without one the environment variable VOXKITE_CATALOG
// is used. Without that the path of the configuration is tried, relative to the
// working directory, and then relative to the directory of the binary. The
// first path that exists wins; when none exists the path of the configuration
// is returned, so that the error names the file the user is expected to
// provide.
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
// The environment variable VOXKITE_MODEL_CACHE wins. Without it the cache of
// the platform is used, as documented in docs/upstream-lock.md.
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
