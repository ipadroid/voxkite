package main

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/internal/observability"
	"github.com/ipadroid/voxkite/internal/residentprofile"
	"github.com/ipadroid/voxkite/internal/resource"
	"github.com/ipadroid/voxkite/internal/transcript"
	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/speech"
	embeddingprovider "github.com/ipadroid/voxkite/providers/embedding"
	"github.com/ipadroid/voxkite/providers/llamacpp"
	"github.com/ipadroid/voxkite/providers/sherpa"
	"github.com/ipadroid/voxkite/runtime/embedded"
	"github.com/ipadroid/voxkite/runtime/worker"
	"github.com/ipadroid/voxkite/server/httpapi"
	"github.com/ipadroid/voxkite/server/middleware"
	"github.com/ipadroid/voxkite/server/ws"
	"gopkg.in/yaml.v3"
)

type serveRuntimeOptions struct {
	cleanupFactory func(config.TextCleanupConfig, cleanupProviderSeams) (cleanupRewriter, error)
	Mode           string
	// WebDemo enables the loopback-only demo model listing and LLM routes.
	WebDemo        bool
	Environment    environmentOptions
	WorkerPath     string
	Spawner        worker.Spawner
	AdaptiveLogger *slog.Logger
	// Logger receives the structured logs of the parent process. A nil
	// value selects the default logger of the process.
	Logger *slog.Logger
}

type serveRuntime struct {
	speech.Runtime
	config     config.Config
	catalog    *model.Catalog
	store      *model.Store
	cacheDir   string
	metrics    *observability.Registry
	normalizer *transcript.Normalizer
	downloader *model.Downloader
	// processor serves the text cleanup endpoint. External providers run
	// through Runtime, which enforces availability and heavy-lane admission.
	processor  httpapi.TextProcessor
	punctuator httpapi.Punctuator
	embedding  speech.EmbeddingRuntime
	// rewriter is the rewriter of the text cleanup. It owns the managed
	// llama.cpp server or the connections of a remote provider, so it is
	// closed with the runtime.
	rewriter cleanupRewriter
	// webDemo, demoLLM and demoLLMNote back the --web-demo-only routes.
	webDemo     bool
	demoLLM     *llamacpp.DemoGenerator
	demoLLMNote string
	// chatLLM 为 /v1/chat/completions 与 /v1/responses 提供通用纯 LLM 推理能力，
	// 在 worker 与 embedded 模式下均可用。
	chatLLM        *llamacpp.ChatService
	llmControl     llmAdmission
	cleanupFactory func(config.TextCleanupConfig, cleanupProviderSeams) (cleanupRewriter, error)
	closeOnce      sync.Once
	closeErr       error
	ready          func() bool
	status         func(context.Context, string) (model.Status, error)
	load           func(context.Context, model.Entry) error
	unload         func(context.Context, string) error
	budget         func() resource.Snapshot
	queryBudget    func(context.Context) (protocol.AudioBudgetPayload, error)
	configTemp     string
}

// Close stops the runtime and the text cleanup.
//
// The managed llama.cpp server is stopped as well, so a server that this
// process started does not outlive it.
func (r *serveRuntime) Close() error {
	r.closeOnce.Do(func() {
		var err error
		if r.Runtime != nil {
			err = r.Runtime.Close()
		}
		if r.rewriter != nil {
			err = errors.Join(err, r.rewriter.Close())
		}
		if r.demoLLM != nil {
			err = errors.Join(err, r.demoLLM.Close())
		}
		if r.chatLLM != nil {
			err = errors.Join(err, r.chatLLM.Close())
		}
		if r.configTemp != "" {
			err = errors.Join(err, os.Remove(r.configTemp))
		}
		r.closeErr = err
	})
	return r.closeErr
}

// loadServeConfig applies command-line overrides before validation.
func loadServeConfig(opts serveRuntimeOptions) (config.Config, []byte, error) {
	if opts.Environment.ConfigPath == "" {
		cfg := config.Default()
		if opts.Mode != "" {
			cfg.Runtime.Mode = opts.Mode
		}
		if opts.WorkerPath != "" {
			cfg.Runtime.WorkerPath = opts.WorkerPath
		}
		return cfg, nil, cfg.Validate()
	}
	data, err := os.ReadFile(opts.Environment.ConfigPath)
	if err != nil {
		return config.Config{}, nil, speech.WrapError(speech.CodeInvalidArgument, err, "config: cannot open configuration file")
	}
	if opts.Mode != "" || opts.WorkerPath != "" {
		var doc yaml.Node
		if err = yaml.Unmarshal(data, &doc); err != nil {
			return config.Config{}, nil, speech.WrapError(speech.CodeInvalidArgument, err, "config: invalid YAML")
		}
		if len(doc.Content) == 0 || doc.Content[0].Tag == "!!null" {
			doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}}
		}
		root := doc.Content[0]
		if root.Kind == yaml.MappingNode {
			var runtime *yaml.Node
			for i := 0; i+1 < len(root.Content); i += 2 {
				if root.Content[i].Value == "runtime" {
					runtime = root.Content[i+1]
					break
				}
			}
			if runtime == nil {
				runtime = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
				root.Content = append(root.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "runtime"}, runtime)
			}
			if runtime.Kind == yaml.MappingNode {
				set := func(key, value string) {
					if value == "" {
						return
					}
					for i := 0; i+1 < len(runtime.Content); i += 2 {
						if runtime.Content[i].Value == key {
							runtime.Content[i+1] = &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value}
							return
						}
					}
					runtime.Content = append(runtime.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value})
				}
				set("mode", opts.Mode)
				set("worker_path", opts.WorkerPath)
			}
		}
		data, err = yaml.Marshal(&doc)
		if err != nil {
			return config.Config{}, nil, err
		}
	}
	cfg, err := config.Parse(bytes.NewReader(data))
	return cfg, data, err
}

func newServeRuntime(opts serveRuntimeOptions) (_ *serveRuntime, retErr error) {
	cfg, data, err := loadServeConfig(opts)
	if err != nil {
		return nil, err
	}
	resident, err := residentprofile.Build(cfg.Resources.ResidentMemory)
	if err != nil {
		return nil, err
	}
	for _, selection := range []struct{ configured, explicit, name string }{
		{cfg.ASR.Provider, opts.Environment.ASRProvider, "ASR"},
		{cfg.VAD.Provider, opts.Environment.VADProvider, "VAD"},
		{cfg.TTS.Provider, opts.Environment.TTSProvider, "TTS"},
	} {
		if selection.configured == providerMock && selection.explicit == "" {
			return nil, speech.NewError(speech.CodeInvalidArgument, "%s mock provider must be explicitly selected", selection.name)
		}
	}
	mode := cfg.Runtime.Mode
	if mode != "worker" && mode != "embedded" {
		return nil, speech.NewError(speech.CodeInvalidArgument, "unknown serve runtime mode %q", mode)
	}
	if mode == "worker" && (cfg.Runtime.Transport != "stdio" || cfg.Runtime.TransportPath != "") {
		return nil, speech.NewError(speech.CodeInvalidArgument, "serve worker requires stdio transport and an empty transport_path")
	}
	var configTemp string
	if opts.Environment.ConfigPath != "" {
		opts.Environment.ConfigPath, err = filepath.Abs(opts.Environment.ConfigPath)
		if err != nil {
			return nil, err
		}
		if opts.Mode != "" || opts.WorkerPath != "" {
			f, err := os.CreateTemp("", "voxkite-serve-*.yaml")
			if err != nil {
				return nil, err
			}
			configTemp = f.Name()
			if _, err = f.Write(data); err != nil {
				return nil, errors.Join(err, f.Close(), os.Remove(configTemp))
			}
			if err = f.Close(); err != nil {
				return nil, errors.Join(err, os.Remove(configTemp))
			}
			opts.Environment.ConfigPath = configTemp
		}
	}
	success := false
	defer func() {
		if !success && configTemp != "" {
			retErr = errors.Join(retErr, os.Remove(configTemp))
		}
	}()
	catalogPath, err := filepath.Abs(resolveCatalogPath(opts.Environment.CatalogPath, cfg.Models.Catalog))
	if err != nil {
		return nil, err
	}
	catalog, err := model.Load(catalogPath)
	if err != nil {
		return nil, err
	}
	cache, err := filepath.Abs(firstNonEmpty(opts.Environment.CacheDir, defaultCacheDir()))
	if err != nil {
		return nil, err
	}
	store, err := model.NewStore(model.StoreOptions{Root: cache})
	if err != nil {
		return nil, err
	}
	policy := model.Policy{AllowUnverified: cfg.Models.AllowUnverified}
	downloader, err := model.NewDownloader(model.DownloadOptions{Store: store, Policy: policy})
	if err != nil {
		return nil, err
	}
	normalizer, err := transcript.NewNormalizer(transcript.NormalizeOptions{})
	if err != nil {
		return nil, err
	}
	r := &serveRuntime{cleanupFactory: opts.cleanupFactory, webDemo: opts.WebDemo, configTemp: configTemp, config: cfg, catalog: catalog, store: store, cacheDir: cache, metrics: observability.NewRegistry(), normalizer: normalizer, downloader: downloader}
	defer func() {
		if !success {
			r.configTemp = "" // The outer rollback removes the temporary configuration.
			retErr = errors.Join(retErr, r.Close())
		}
	}()
	logger := opts.AdaptiveLogger
	if logger == nil {
		logger = slog.Default()
	}
	cleanupLogger := opts.Logger
	if cleanupLogger == nil {
		cleanupLogger = logger
	}
	if mode == "embedded" {
		r.buildCleanupRewriter(cleanupLogger, cleanupProviderSeams{})
		env, err := newEnvironment(opts.Environment)
		if err != nil {
			return nil, err
		}
		if env.catalogErr != nil {
			return nil, env.catalogErr
		}
		if env.storeErr != nil {
			return nil, env.storeErr
		}
		if env.asrProviderErr != nil {
			return nil, env.asrProviderErr
		}
		if env.vadProviderErr != nil {
			return nil, env.vadProviderErr
		}
		if env.ttsProviderErr != nil {
			return nil, env.ttsProviderErr
		}
		if env.asrProviderName == providerMock || env.vadProviderName == providerMock || env.ttsProviderName == providerMock {
			logger.Warn("mock providers produce synthetic output")
		}
		// Use the same catalog and cache for the resolver and HTTP management.
		env.catalog, env.store = catalog, store
		var embedOptions embeddingprovider.PinnedRuntime
		localEmbeddingIDs := []string(nil)
		if cfg.Embedding.Enabled {
			embedOptions, err = embeddingprovider.NewPinnedRuntimeForModel(catalog, desktopOwnerPath(), cfg.Embedding.Model)
			if err != nil {
				return nil, err
			}
			// The provider backs every pinned model, so the resolver admits
			// each pinned id; the configured model remains the default.
			localEmbeddingIDs = embeddingprovider.SupportedModelIDs(catalog)
		}
		rt, err := embedded.New(embedded.Options{
			ResidentMemory: resident, Config: &cfg, ASR: env.asrProvider, OnlineASR: env.onlineASRProvider,
			VAD: env.vadProvider, TTS: env.ttsProvider, Resolver: env.resolverWithLocalEmbeddings(localEmbeddingIDs),
			VADModelID: env.vadModelID, AdaptiveMetrics: r.metrics, AdaptiveLogger: opts.AdaptiveLogger,
			Rewriter: r.inferenceRewriter(), EmbeddingProvider: embedOptions.Provider, BindEmbedding: embedOptions.Bind,
			Punctuation: sherpaPunctuationProvider{inner: sherpa.NewPunctuationProvider(sherpa.PunctuationOptions{})},
		})
		if err != nil {
			return nil, err
		}
		r.Runtime = rt
		r.punctuator = rt
		if cfg.Embedding.Enabled {
			r.embedding = rt
		}
		if r.rewriter != nil {
			r.processor = rt
		}
		r.ready = rt.Ready
		r.status = rt.ModelStatus
		r.load = func(ctx context.Context, e model.Entry) error {
			if e.IsOnlineASR() {
				return rt.LoadModel(ctx, e.ID, embedded.TaskASROnline)
			}
			return rt.LoadModel(ctx, e.ID, e.Task)
		}
		r.unload = rt.UnloadModel
		r.budget = rt.BudgetSnapshot
	} else {
		path, err := filepath.Abs(firstNonEmpty(opts.WorkerPath, cfg.Runtime.WorkerPath))
		if err != nil {
			return nil, err
		}
		args := []string{"--catalog", catalogPath, "--model-cache", cache}
		if opts.Environment.ConfigPath != "" {
			args = append(args, "--config", opts.Environment.ConfigPath)
		}
		if opts.Environment.ASRProvider != "" {
			args = append(args, "--asr-provider", opts.Environment.ASRProvider)
		}
		if opts.Environment.VADProvider != "" {
			args = append(args, "--vad-provider", opts.Environment.VADProvider)
		}
		if opts.Environment.TTSProvider != "" {
			args = append(args, "--tts-provider", opts.Environment.TTSProvider)
		}
		cleanup := cfg.Text.Cleanup
		spec := worker.Spec{
			Binary: path, Args: args,
			TrackManagedOwners: runtime.GOOS == "darwin" && opts.Spawner == nil && cleanup.Enabled &&
				cleanup.Provider == config.CleanupProviderLlamacpp && strings.TrimSpace(cleanup.Endpoint) == "",
		}
		supervisorOptions := serveSupervisorOptions(cfg.Runtime, spec, opts.Spawner)
		// The supervisor reports the transitions of the adaptive state
		// machine of the worker at the info level, so it needs the logger
		// of the parent process. A parent that holds no logger keeps the
		// default of the supervisor, which discards the records.
		if opts.Logger != nil {
			supervisorOptions.Logger = opts.Logger
		}
		rt, err := worker.NewServiceRuntime(supervisorOptions, worker.RuntimeOptions{})
		if err != nil {
			return nil, err
		}
		r.Runtime = rt
		if cfg.Embedding.Enabled {
			r.embedding = rt
		}
		if cleanup.Enabled {
			if runtime.GOOS != "darwin" && cleanup.Provider == config.CleanupProviderLlamacpp && cleanup.Endpoint == "" {
				// Keep parent-managed standalone compatibility on other platforms.
				r.processor = r.rewriteProcessor(cleanupLogger)
			} else {
				r.processor = rt
			}
		}
		r.ready = rt.Ready
		r.unload = rt.UnloadModel
		r.load = func(ctx context.Context, e model.Entry) error { return rt.LoadModel(ctx, e.ID) }
		r.status = func(ctx context.Context, id string) (model.Status, error) {
			status, err := rt.ModelStatus(ctx, id)
			if err != nil {
				return model.Status{}, err
			}
			out := model.Status{ModelID: status.Model, State: model.ModelState(status.State), RefCount: status.RefCount, Retryable: status.Retryable}
			if status.LoadedAt != nil {
				out.LoadedAt = *status.LoadedAt
			}
			if status.LastUsed != nil {
				out.LastUsed = *status.LastUsed
			}
			if status.ErrorCode.Valid() {
				out.LastErr = speech.NewError(status.ErrorCode, "worker model operation failed")
			}
			return out, nil
		}
		r.queryBudget = rt.QueryBudget
	}
	r.buildDemoLLM()
	r.buildChatLLM()
	r.wireLLMModelControl()
	success = true
	return r, nil
}

// managedCleanupControl 是文本润色自有托管 llama-server 的可选管理能力。
// 外部或非自有的 rewriter 不提供该能力，不会被计入或触碰。
type managedCleanupControl interface {
	ManagedStatus(modelID string) (state string, refCount int, loadedAt, lastUsed time.Time)
	UnloadManaged(ctx context.Context, modelID string) error
}

// managedCleanupCapability 标记 rewriter 是否真正拥有该模型的托管服务。
type managedCleanupCapability interface {
	ManagedCapable(modelID string) bool
}

func (r *serveRuntime) managedCleanupControl() managedCleanupControl {
	if r.rewriter == nil {
		return nil
	}
	control, _ := r.rewriter.(managedCleanupControl)
	return control
}

func managedCleanupCapable(control managedCleanupControl, modelID string) bool {
	if control == nil {
		return false
	}
	if capability, ok := control.(managedCleanupCapability); ok {
		return capability.ManagedCapable(modelID)
	}
	return true
}

// wireLLMModelControl 统一包装 embedded 与 worker 模式的 load/unload/status，
// 使 task == "llm" 的模型合并父进程 chatLLM（llama.cpp）与文本润色自有托管服务的
// 驻留状态，避免下发给不处理 LLM 的 runtime，也避免状态查询漏报润色进程。
func (r *serveRuntime) wireLLMModelControl() {
	baseLoad := r.load
	baseUnload := r.unload
	baseStatus := r.status

	isLLM := func(id string) bool {
		if r.catalog == nil {
			return false
		}
		entry, ok := r.catalog.Find(id, "")
		return ok && entry.Task == "llm"
	}

	r.load = func(ctx context.Context, e model.Entry) error {
		if e.Task == "llm" {
			if !r.llmControl.begin(e.ID, model.StateLoading) {
				return speech.ErrModelNotReady
			}
			defer r.llmControl.finish(e.ID)
			if control := r.managedCleanupControl(); control != nil && managedCleanupCapable(control, e.ID) {
				if state, _, _, _ := control.ManagedStatus(e.ID); state == string(model.StateReady) {
					if r.chatLLM != nil {
						if err := r.chatLLM.Validate(ctx, e.ID); err != nil {
							return err
						}
					}
					return nil
				}
			}
			if r.chatLLM == nil {
				return speech.NewError(speech.CodeUnavailable, "llama.cpp runtime is not installed")
			}
			return r.chatLLM.Load(ctx, e.ID)
		}
		if baseLoad == nil {
			return speech.ErrUnsupported
		}
		return baseLoad(ctx, e)
	}

	r.unload = func(ctx context.Context, id string) error {
		if isLLM(id) {
			if !r.llmControl.begin(id, model.StateUnloading) {
				return speech.ErrModelNotReady
			}
			defer r.llmControl.finish(id)
			control := r.managedCleanupControl()
			cleanupAvailable := control != nil && managedCleanupCapable(control, id)
			chatAvailable := r.chatLLM != nil
			if !chatAvailable && !cleanupAvailable {
				return speech.NewError(speech.CodeUnavailable, "llama.cpp runtime is not installed")
			}
			if chatAvailable {
				if state, refCount, _, _ := r.chatLLM.Status(id); state == string(model.StateReady) && refCount > 0 {
					return speech.NewError(speech.CodeModelNotReady, "model %q is in use", id)
				}
			}
			if cleanupAvailable {
				if state, refCount, _, _ := control.ManagedStatus(id); state == string(model.StateReady) && refCount > 0 {
					return speech.NewError(speech.CodeModelNotReady, "model %q is in use", id)
				}
			}
			var err error
			if chatAvailable {
				err = errors.Join(err, r.chatLLM.Unload(ctx, id))
			}
			if cleanupAvailable {
				err = errors.Join(err, control.UnloadManaged(ctx, id))
			}
			return err
		}
		if baseUnload == nil {
			return speech.ErrUnsupported
		}
		return baseUnload(ctx, id)
	}

	r.status = func(ctx context.Context, id string) (model.Status, error) {
		if isLLM(id) {
			if st, busy := r.llmControl.status(id); busy {
				return st, nil
			}
			control := r.managedCleanupControl()
			cleanupAvailable := control != nil && managedCleanupCapable(control, id)
			chatAvailable := r.chatLLM != nil
			if !chatAvailable && !cleanupAvailable {
				return model.Status{}, speech.NewError(speech.CodeUnavailable, "llama.cpp runtime is not installed")
			}
			out := model.Status{ModelID: id, State: model.StateAbsent}
			merge := func(state string, refCount int, loadedAt, lastUsed time.Time) {
				if state != string(model.StateReady) {
					return
				}
				out.State = model.StateReady
				out.RefCount += refCount
				if !loadedAt.IsZero() && (out.LoadedAt.IsZero() || loadedAt.Before(out.LoadedAt)) {
					out.LoadedAt = loadedAt
				}
				if lastUsed.After(out.LastUsed) {
					out.LastUsed = lastUsed
				}
			}
			if chatAvailable {
				state, refCount, loadedAt, lastUsed := r.chatLLM.Status(id)
				merge(state, refCount, loadedAt, lastUsed)
			}
			if cleanupAvailable {
				state, refCount, loadedAt, lastUsed := control.ManagedStatus(id)
				merge(state, refCount, loadedAt, lastUsed)
			}
			return out, nil
		}
		if baseStatus == nil {
			return model.Status{}, speech.ErrUnsupported
		}
		return baseStatus(ctx, id)
	}
}

func serveSupervisorOptions(cfg config.RuntimeConfig, spec worker.Spec, spawner worker.Spawner) worker.Options {
	return worker.Options{
		Spec:               spec,
		Spawner:            spawner,
		StartupTimeout:     cfg.HandshakeTimeout.Std(),
		HeartbeatInterval:  cfg.HeartbeatInterval.Std(),
		HeartbeatMissLimit: cfg.HeartbeatMisses,
		ShutdownTimeout:    cfg.ShutdownGrace.Std(),
		CancelGrace:        cfg.CancelGrace.Std(),
	}
}

// metricsMirror returns the mirror of the metrics of the worker.
//
// The state of the adaptive slicing state machine lives in the worker
// process, so the parent process pulls it over the IPC connection and
// mirrors it on its own metrics endpoint (ADR 0001-BW).
//
// The pull fails when no worker is connected, when the worker does not answer
// in time, when the worker answers with an error and when the answer belongs
// to another generation. The mirror is empty then: the endpoint omits the
// series of the mirror instead of exposing an outdated value.
func (r *serveRuntime) metricsMirror(ctx context.Context) *observability.Registry {
	puller, ok := r.Runtime.(worker.MetricsPuller)
	if !ok {
		// The embedded runtime holds the state machine itself and
		// writes its series into the registry of the parent process.
		return nil
	}
	payload, err := puller.PullRuntimeMetrics(ctx)
	if err != nil {
		return nil
	}
	if payload.AdaptiveState == nil {
		// The worker holds no state machine.
		return nil
	}
	return worker.AdaptiveStateRegistry(*payload.AdaptiveState)
}

// adaptiveRetryAfter returns the delay a client has to wait before it
// repeats a request that the adaptive slicing state machine refused.
//
// The overload state of the state machine cannot be left before it was held
// for the minimum dwell of the configuration, so the dwell is the earliest
// delay at which a retry can succeed. The delay is only reported for the
// refusal of the state machine: the header is omitted when the server
// cannot determine a delay, as the contract of the endpoint requires.
func adaptiveRetryAfter(cfg config.Config) func(error) time.Duration {
	delay := cfg.Adaptive.MinDwell.Std()
	return func(err error) time.Duration {
		if !cfg.Adaptive.Enabled {
			return 0
		}
		if speech.CodeOf(err) != speech.CodeBackpressure {
			return 0
		}
		return delay
	}
}

// openAIModels only advertises models backed by the current transcription runtime.
func (r *serveRuntime) openAIModels(ctx context.Context) ([]string, error) {
	caps, err := r.Runtime.Capabilities(ctx)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, entry := range r.callableASRModels(caps, false) {
		ids = append(ids, entry.ID)
	}
	return ids, nil
}

func (r *serveRuntime) handler(lifecycle context.Context, auth middleware.Authenticator, logger *slog.Logger) http.Handler {
	cfg := r.config.Server
	var demo *httpapi.DemoOptions
	if r.webDemo {
		demo = &httpapi.DemoOptions{Models: r.demoModels}
		if r.demoLLM != nil {
			demo.LLM = r.demoLLM
		}
	}
	var llmRuntime httpapi.LLMChatRuntime
	if r.chatLLM != nil {
		llmRuntime = chatLLMRuntimeAdapter{svc: r.chatLLM, gate: &r.llmControl}
	}
	return httpapi.ServiceHandler(httpapi.ServiceOptions{AllowedHosts: cfg.AllowedHosts, AllowedOrigins: cfg.AllowedOrigins, Auth: auth, Logger: logger, Lifecycle: lifecycle, MaxUploadBytes: int64(cfg.MaxUploadBytes), AudioUploadReadTimeout: cfg.AudioUploadReadTimeout.Std(), Demo: demo, LLM: llmRuntime,
		Transcriptions: httpapi.TranscriptionsOptions{ResponseWriteTimeout: cfg.AudioResponseWriteTimeout.Std(), Runtime: r.Runtime, MaxAudioDuration: cfg.MaxAudioDuration.Std(), RetryAfter: adaptiveRetryAfter(r.config)}, Realtime: ws.RealtimeSessionOptions{Runtime: r.Runtime, MaxAudioDuration: cfg.MaxAudioDuration.Std()},
		Speech:    httpapi.SpeechOptions{DefaultModel: r.config.TTS.Model, ResponseWriteTimeout: cfg.AudioResponseWriteTimeout.Std(), Enabled: r.config.TTS.Enabled, Runtime: r.Runtime, MaxInputBytes: r.config.TTS.MaxInputBytes, MaxChunkBytes: r.config.TTS.MaxChunkBytes, GapMS: r.config.TTS.GapMS},
		Health:    httpapi.HealthOptions{Ready: func(context.Context) bool { return lifecycle != nil && lifecycle.Err() == nil && r.ready() }, Metrics: r.metrics, Mirror: r.metricsMirror},
		Normalize: httpapi.NormalizeOptions{Default: r.normalizer}, ModelRead: httpapi.ModelReadOptions{Catalog: r.catalog, Status: r.status, CallableModels: r.openAIModels},
		Rewrite: httpapi.RewriteOptions{Processor: r.processor}, Punctuate: httpapi.PunctuateOptions{Punctuator: r.punctuator}, Embedding: r.embedding,
		ModelAdmin: httpapi.ModelAdminOptions{Catalog: r.catalog, Policy: model.Policy{AllowUnverified: r.config.Models.AllowUnverified}, Download: r.downloader.Pull, Load: r.load, Unload: r.unload}, Resources: httpapi.ResourcesOptions{BudgetSnapshot: r.budget, QueryBudget: r.queryBudget, Metrics: r.metrics},
	})
}

// buildChatLLM 初始化通用纯 LLM 推理服务，同时支持 worker 与 embedded 模式。
// 当本机未安装 llama.cpp 运行时时保持 r.chatLLM 为 nil，由 HTTP 接口返回 503。
func (r *serveRuntime) buildChatLLM() {
	dir, err := demoRuntimeDir()
	if err != nil {
		return
	}
	ctxSize := r.config.Text.Cleanup.CtxSize
	if ctxSize < 2048 {
		ctxSize = 2048
	}
	if ctxSize > 8192 {
		ctxSize = 8192
	}
	svc, err := llamacpp.NewChatService(llamacpp.ChatOptions{
		WorkerPath:   desktopOwnerPath(),
		RuntimeDir:   dir,
		Threads:      r.config.Text.Cleanup.Threads,
		CtxSize:      ctxSize,
		IdleUnload:   r.config.Text.Cleanup.IdleUnload.Std(),
		ResolveModel: r.resolveDemoLLMModel,
	})
	if err != nil {
		return
	}
	r.chatLLM = svc
}

type chatLLMRuntimeAdapter struct {
	svc  *llamacpp.ChatService
	gate *llmAdmission
}

func (a chatLLMRuntimeAdapter) Complete(ctx context.Context, req httpapi.LLMChatRequest) (httpapi.LLMChatResponse, error) {
	if a.gate != nil {
		if !a.gate.acquire(req.Model) {
			return httpapi.LLMChatResponse{}, speech.ErrModelNotReady
		}
		defer a.gate.release(req.Model)
	}
	resp, err := a.svc.Complete(ctx, toLlamaChatRequest(req))
	if err != nil {
		return httpapi.LLMChatResponse{}, err
	}
	return fromLlamaChatResponse(resp), nil
}

func (a chatLLMRuntimeAdapter) Stream(ctx context.Context, req httpapi.LLMChatRequest, onDelta func(httpapi.LLMStreamDelta) error) (httpapi.LLMChatResponse, error) {
	if a.gate != nil {
		if !a.gate.acquire(req.Model) {
			return httpapi.LLMChatResponse{}, speech.ErrModelNotReady
		}
		defer a.gate.release(req.Model)
	}
	resp, err := a.svc.Stream(ctx, toLlamaChatRequest(req), func(d llamacpp.ChatStreamDelta) error {
		if onDelta == nil {
			return nil
		}
		var usage *httpapi.LLMUsage
		if d.Usage != nil {
			usage = &httpapi.LLMUsage{
				PromptTokens:     d.Usage.PromptTokens,
				CompletionTokens: d.Usage.CompletionTokens,
				TotalTokens:      d.Usage.TotalTokens,
			}
		}
		return onDelta(httpapi.LLMStreamDelta{
			ID:           d.ID,
			Model:        d.Model,
			Created:      d.Created,
			Role:         d.Role,
			Content:      d.Content,
			FinishReason: d.FinishReason,
			Usage:        usage,
		})
	})
	if err != nil {
		return httpapi.LLMChatResponse{}, err
	}
	return fromLlamaChatResponse(resp), nil
}

func toLlamaChatRequest(req httpapi.LLMChatRequest) llamacpp.ChatRequest {
	msgs := make([]llamacpp.ChatMessage, len(req.Messages))
	for i, m := range req.Messages {
		msgs[i] = llamacpp.ChatMessage{Role: m.Role, Content: m.Content}
	}
	return llamacpp.ChatRequest{
		Model:       req.Model,
		Messages:    msgs,
		Temperature: req.Temperature,
		TopP:        req.TopP,
		MaxTokens:   req.MaxTokens,
		Stop:        req.Stop,
		Stream:      req.Stream,
	}
}

func fromLlamaChatResponse(resp llamacpp.ChatResponse) httpapi.LLMChatResponse {
	return httpapi.LLMChatResponse{
		ID:           resp.ID,
		Model:        resp.Model,
		Created:      resp.Created,
		Content:      resp.Content,
		FinishReason: resp.FinishReason,
		Usage: httpapi.LLMUsage{
			PromptTokens:     resp.Usage.PromptTokens,
			CompletionTokens: resp.Usage.CompletionTokens,
			TotalTokens:      resp.Usage.TotalTokens,
		},
	}
}

type sherpaPunctuationProvider struct {
	inner *sherpa.PunctuationProvider
}

func (p sherpaPunctuationProvider) Name() string { return p.inner.Name() }

func (p sherpaPunctuationProvider) Load(ctx context.Context, spec speech.ModelSpec) (embedded.PunctuationModel, error) {
	return p.inner.Load(ctx, spec)
}
