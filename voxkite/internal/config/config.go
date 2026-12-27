package config

import (
	"io"
	"os"
	"reflect"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// Config is the complete Voxkite runtime configuration.
//
// The key names, the nesting and the default values mirror
// configs/eco.yaml, which is the authoritative sample of the schema.
type Config struct {
	// Runtime selects the process topology and the worker handshake.
	Runtime RuntimeConfig `yaml:"runtime"`
	// ASR configures the speech recognition provider.
	ASR ASRConfig `yaml:"asr"`
	// VAD configures voice activity detection and segmentation.
	VAD VADConfig `yaml:"vad"`
	// Resources bounds sessions, audio memory and queue occupancy.
	Resources ResourcesConfig `yaml:"resources"`
	// Timeouts holds the dynamic and the fixed deadlines.
	Timeouts TimeoutsConfig `yaml:"timeouts"`
	// Adaptive holds the thresholds of the adaptive slicing state machine.
	Adaptive AdaptiveConfig `yaml:"adaptive"`
	// Text selects the transcription post-processing mode.
	Text TextConfig `yaml:"text"`
	// TTS configures optional speech synthesis.
	TTS TTSConfig `yaml:"tts"`
	// Embedding enables local vector encoding.
	Embedding EmbeddingConfig `yaml:"embedding,omitempty"`
	// Server configures the HTTP and WebSocket server.
	Server ServerConfig `yaml:"server"`
	// Models points at the model catalog.
	Models ModelsConfig `yaml:"models"`
	// Privacy holds the v1 privacy switches.
	Privacy PrivacyConfig `yaml:"privacy"`
}

// EmbeddingConfig opts Embedded or a macOS Worker into local embedding inference.
type EmbeddingConfig struct {
	Enabled bool   `yaml:"enabled"`
	Model   string `yaml:"model"`
}

// RuntimeConfig describes the process topology and the worker handshake.
type RuntimeConfig struct {
	// Mode selects the topology: embedded, worker or remote.
	Mode string `yaml:"mode"`
	// WorkerPath is the path of the worker binary; required when Mode is worker.
	WorkerPath string `yaml:"worker_path"`
	// Transport selects the IPC transport: uds, namedpipe or stdio.
	Transport string `yaml:"transport"`
	// TransportPath overrides the automatically chosen transport endpoint.
	TransportPath string `yaml:"transport_path"`
	// HandshakeTimeout bounds the worker handshake.
	HandshakeTimeout Duration `yaml:"handshake_timeout"`
	// HeartbeatInterval is the interval between two worker heartbeats.
	HeartbeatInterval Duration `yaml:"heartbeat_interval"`
	// HeartbeatMisses is the number of missed heartbeats tolerated.
	HeartbeatMisses int `yaml:"heartbeat_misses"`
	// CancelGrace bounds the graceful cancellation of a running task.
	CancelGrace Duration `yaml:"cancel_grace"`
	// ShutdownGrace bounds the graceful shutdown of the worker.
	ShutdownGrace Duration `yaml:"shutdown_grace"`
}

// ASRConfig configures the speech recognition provider.
type ASRConfig struct {
	// Provider selects the ASR implementation.
	Provider string `yaml:"provider"`
	// Model names the ASR model.
	Model string `yaml:"model"`
	// Device selects the compute device; v1 only supports cpu.
	Device string `yaml:"device"`
	// Threads is the number of inference threads.
	Threads int `yaml:"threads"`
	// Language selects the recognition language; auto detects it.
	Language string `yaml:"language"`
	// ITN enables inverse text normalization.
	ITN bool `yaml:"itn"`
}

// VADConfig configures voice activity detection and segmentation.
type VADConfig struct {
	// Provider selects the VAD implementation.
	Provider string `yaml:"provider"`
	// Threads is the number of VAD threads.
	Threads int `yaml:"threads"`
	// Segmentation selects the segmentation mode: auto, native or custom.
	Segmentation string `yaml:"segmentation"`
	// EnterThreshold is the speech probability that opens a segment.
	EnterThreshold float64 `yaml:"enter_threshold"`
	// ExitThreshold is the speech probability that closes a segment.
	ExitThreshold float64 `yaml:"exit_threshold"`
	// MinSpeech is the minimum length of a speech segment.
	MinSpeech Duration `yaml:"min_speech"`
	// SilenceEnd is the silence that closes a segment.
	SilenceEnd Duration `yaml:"silence_end"`
	// PreRoll is the audio kept before the speech onset.
	PreRoll Duration `yaml:"pre_roll"`
	// MaxSegment is the maximum length of a segment, pre-roll included.
	MaxSegment Duration `yaml:"max_segment"`
	// Preview enables the low latency preview events.
	Preview bool `yaml:"preview"`
}

// ResourcesConfig bounds sessions, audio memory and queue occupancy.
type ResourcesConfig struct {
	// ResidentMemory configures optional estimated resident admission.
	ResidentMemory ResidentMemoryConfig `yaml:"resident_memory"`
	// Profile names the resource profile, for example eco.
	Profile string `yaml:"profile"`
	// HeavySlots is the number of heavy inference slots; v1 fixes it to 1.
	HeavySlots int `yaml:"heavy_slots"`
	// MaxSessions is the maximum number of concurrent sessions.
	MaxSessions int `yaml:"max_sessions"`
	// MaxPendingSegments is the global maximum of queued segments.
	MaxPendingSegments int `yaml:"max_pending_segments"`
	// MaxSessionPendingSegments is the per session maximum of queued segments.
	MaxSessionPendingSegments int `yaml:"max_session_pending_segments"`
	// MaxSessionAudioBytes is the per session audio budget in bytes.
	MaxSessionAudioBytes int `yaml:"max_session_audio_bytes"`
	// AudioBudgetBytes is the global audio budget in bytes.
	AudioBudgetBytes int `yaml:"audio_budget_bytes"`
	// MaxSessionBuffer is the per session ring buffer limit.
	MaxSessionBuffer Duration `yaml:"max_session_buffer"`
	// MaxSessionDuration is the maximum lifetime of a session.
	MaxSessionDuration Duration `yaml:"max_session_duration"`
	// SessionIdleTimeout closes a session that receives no audio.
	SessionIdleTimeout Duration `yaml:"session_idle_timeout"`
	// ModelIdleTimeout unloads a model that has not been used.
	ModelIdleTimeout Duration `yaml:"model_idle_timeout"`
	// SlowConsumerTimeout aborts a session whose consumer is too slow.
	SlowConsumerTimeout Duration `yaml:"slow_consumer_timeout"`
	// ProviderCopyFactor is the number of internal copies a provider makes.
	ProviderCopyFactor float64 `yaml:"provider_copy_factor"`
}

// TimeoutsConfig holds the dynamic and the fixed deadlines.
type TimeoutsConfig struct {
	// QueueWait bounds the time a task waits in the heavy queue.
	QueueWait QueueWaitTimeout `yaml:"queue_wait"`
	// ModelLoad bounds the model loading.
	ModelLoad ModelLoadTimeout `yaml:"model_load"`
	// Warmup bounds the model warmup.
	Warmup Duration `yaml:"warmup"`
	// Decode bounds the decoding of one segment.
	Decode AudioTimeout `yaml:"decode"`
	// FinishDrain bounds the drain of the remaining audio on Finish.
	FinishDrain AudioTimeout `yaml:"finish_drain"`
}

// QueueWaitTimeout is the dynamic timeout of the heavy queue.
//
// The deadline is base plus PerAheadAudioSecond times the audio seconds
// queued ahead of the task, capped at Max.
type QueueWaitTimeout struct {
	// Base is the constant part of the deadline.
	Base Duration `yaml:"base"`
	// PerAheadAudioSecond is the coefficient per queued audio second.
	PerAheadAudioSecond Duration `yaml:"per_ahead_audio_second"`
	// Max caps the deadline.
	Max Duration `yaml:"max"`
}

// AudioTimeout is the dynamic timeout of an audio task.
//
// The deadline is base plus PerAudioSecond times the audio seconds of the
// task, capped at Max.
type AudioTimeout struct {
	// Base is the constant part of the deadline.
	Base Duration `yaml:"base"`
	// PerAudioSecond is the coefficient per audio second.
	PerAudioSecond Duration `yaml:"per_audio_second"`
	// Max caps the deadline.
	Max Duration `yaml:"max"`
}

// ModelLoadTimeout is the deadline of a model load.
type ModelLoadTimeout struct {
	// Base is the nominal deadline.
	Base Duration `yaml:"base"`
	// Max caps the deadline.
	Max Duration `yaml:"max"`
}

// AdaptiveConfig holds the thresholds of the adaptive slicing state machine.
type AdaptiveConfig struct {
	// Enabled turns the state machine on.
	Enabled bool `yaml:"enabled"`
	// RTFDegraded is the real time factor that degrades the pipeline.
	RTFDegraded float64 `yaml:"rtf_degraded"`
	// RTFOverloaded is the real time factor that overloads the pipeline.
	RTFOverloaded float64 `yaml:"rtf_overloaded"`
	// RTFRecover is the real time factor the pipeline recovers below.
	RTFRecover float64 `yaml:"rtf_recover"`
	// PendingAudioDegraded is the queued audio that degrades the pipeline.
	PendingAudioDegraded Duration `yaml:"pending_audio_degraded"`
	// PendingAudioOverloaded is the queued audio that overloads the pipeline.
	PendingAudioOverloaded Duration `yaml:"pending_audio_overloaded"`
	// QueueAgeDegraded is the queue age that degrades the pipeline.
	QueueAgeDegraded Duration `yaml:"queue_age_degraded"`
	// QueueAgeOverloaded is the queue age that overloads the pipeline.
	QueueAgeOverloaded Duration `yaml:"queue_age_overloaded"`
	// BufferUtilDegraded is the buffer utilisation that degrades the pipeline.
	BufferUtilDegraded float64 `yaml:"buffer_util_degraded"`
	// BufferUtilOverloaded is the buffer utilisation that overloads the pipeline.
	BufferUtilOverloaded float64 `yaml:"buffer_util_overloaded"`
	// PendingAudioRecoverNormal is the queued audio level of the normal state.
	PendingAudioRecoverNormal Duration `yaml:"pending_audio_recover_normal"`
	// PendingAudioRecoverDegraded is the queued audio level of the degraded state.
	PendingAudioRecoverDegraded Duration `yaml:"pending_audio_recover_degraded"`
	// QueueAgeRecoverNormal is the queue age level of the normal state.
	QueueAgeRecoverNormal Duration `yaml:"queue_age_recover_normal"`
	// QueueAgeRecoverDegraded is the queue age level of the degraded state.
	QueueAgeRecoverDegraded Duration `yaml:"queue_age_recover_degraded"`
	// BufferUtilRecoverNormal is the buffer utilisation level of the normal state.
	BufferUtilRecoverNormal float64 `yaml:"buffer_util_recover_normal"`
	// BufferUtilRecoverDegraded is the buffer utilisation level of the degraded state.
	BufferUtilRecoverDegraded float64 `yaml:"buffer_util_recover_degraded"`
	// RecoverConsecutive is the number of consecutive good segments a recovery needs.
	RecoverConsecutive int `yaml:"recover_consecutive"`
	// MinDwell is the minimum time a state is held.
	MinDwell Duration `yaml:"min_dwell"`
}

// TextConfig selects the transcription post-processing mode.
type TextConfig struct {
	// Mode selects the text pipeline: raw, fast, smart or rewrite.
	Mode string `yaml:"mode"`
	// Vocabulary holds the hot words passed to the recognizer.
	Vocabulary []string `yaml:"vocabulary"`
	// Cleanup configures the optional text cleanup.
	Cleanup TextCleanupConfig `yaml:"cleanup"`
}

// TextCleanupConfig configures the optional text cleanup.
//
// The endpoint decides the mode of the cleanup: an empty endpoint selects the
// managed mode, in which Voxkite starts and stops the llama.cpp server
// itself; a non-empty endpoint selects the external mode, in which Voxkite
// only sends requests to a server it does not own.
type TextCleanupConfig struct {
	// Enabled turns the text cleanup on.
	Enabled bool `yaml:"enabled"`
	// Provider selects the cleanup implementation. The closed set is
	// "llamacpp", "openai" and "agent".
	Provider string `yaml:"provider"`
	// Endpoint is the address of the cleanup provider. An empty endpoint
	// selects the managed mode, in which Voxkite starts and stops the
	// llama.cpp server itself.
	Endpoint string `yaml:"endpoint"`
	// Timeout bounds one cleanup request.
	Timeout Duration `yaml:"timeout"`
	// Threads is the number of cleanup threads.
	Threads int `yaml:"threads"`
	// CtxSize is the context size of the cleanup model.
	CtxSize int `yaml:"ctx_size"`
	// AllowCloud permits sending text to a remote provider.
	AllowCloud bool `yaml:"allow_cloud"`
	// AllowLocalEndpoint permits an endpoint that the operator runs on
	// the device itself or in the local network. It is the opt-in of the
	// private networks and of the insecure scheme of the remote
	// providers: the data then never leaves the device.
	AllowLocalEndpoint bool `yaml:"allow_local_endpoint"`
	// AllowedHosts lists the host names the endpoint of a remote provider
	// may use. An empty list lets the address policy of the provider
	// decide; the agent provider always names its destination.
	AllowedHosts []string `yaml:"allowed_hosts"`
	// AllowedPorts lists the ports the endpoint of a remote provider may
	// use. An empty list allows the port 443 only.
	AllowedPorts []int `yaml:"allowed_ports"`
	// Model names the catalog entry of the cleanup model.
	Model string `yaml:"model"`
	// IdleUnload is the idle time after which the managed server is
	// unloaded again.
	IdleUnload Duration `yaml:"idle_unload"`
	// Temperature is the sampling temperature of the cleanup model.
	Temperature float64 `yaml:"temperature"`
	// APIKeyEnv names the environment variable that holds the API key of
	// an external server. The key itself is never part of the
	// configuration.
	APIKeyEnv string `yaml:"api_key_env"`
	// Protection selects the rewrite safety protection policy ("strict",
	// "balanced" or "off"). Empty defaults to "strict".
	Protection string `yaml:"protection,omitempty"`
}

// RewriteProtection names the deterministic rewrite protection policies.
const (
	// RewriteProtectionStrict preserves the legacy strict negation check.
	RewriteProtectionStrict = "strict"
	// RewriteProtectionBalanced allows paired clause-local Chinese equivalent
	// expressions while keeping all other checks intact.
	RewriteProtectionBalanced = "balanced"
	// RewriteProtectionOff explicitly disables the content consistency checks
	// (protected tokens, negation and vocabulary) while keeping format, length
	// and thinking residue checks.
	RewriteProtectionOff = "off"
)

// CleanupProvider names the providers of the optional text cleanup.
//
// The set is closed: a configuration that names another provider is
// refused.
const (
	// CleanupProviderLlamacpp is the managed llama.cpp server. It is the
	// default and the only provider that needs no endpoint.
	CleanupProviderLlamacpp = "llamacpp"
	// CleanupProviderOpenAI is an OpenAI compatible service. It is a
	// cloud service or a service the operator runs.
	CleanupProviderOpenAI = "openai"
	// CleanupProviderAgent is an agent endpoint that the user selected.
	// It always names its destination.
	CleanupProviderAgent = "agent"
)

// validateTextCleanup checks the settings of the optional text cleanup.
//
// The provider decides the destination of the transcript: the managed
// llama.cpp server, an OpenAI compatible service or an agent endpoint that
// the user selected. The rules of the provider are therefore the rules of
// the cleanup: a remote provider needs an endpoint and a model, and the
// agent provider must name its destination.
func (c TextCleanupConfig) validateTextCleanup(report func(string, string, ...any)) {
	switch c.Provider {
	case CleanupProviderLlamacpp:
		if c.Model == "" {
			report("text.cleanup.model", "must not be empty")
		}
		if c.Threads < 1 {
			report("text.cleanup.threads", "must be at least 1")
		}
		if c.CtxSize < 1 {
			report("text.cleanup.ctx_size", "must be at least 1")
		}
		if c.IdleUnload.Std() <= 0 {
			report("text.cleanup.idle_unload", "must be greater than zero")
		}
		if c.Endpoint != "" && !c.AllowCloud && !isLoopbackEndpoint(c.Endpoint) {
			report("text.cleanup.endpoint",
				"must be a loopback address unless text.cleanup.allow_cloud is true (got %q)",
				c.Endpoint)
		}
	case CleanupProviderOpenAI, CleanupProviderAgent:
		if c.Endpoint == "" {
			report("text.cleanup.endpoint",
				"must not be empty when text.cleanup.provider is %q", c.Provider)
		}
		if c.Model == "" {
			report("text.cleanup.model",
				"must not be empty when text.cleanup.provider is %q", c.Provider)
		}
		if c.Provider == CleanupProviderAgent && len(c.AllowedHosts) == 0 {
			report("text.cleanup.allowed_hosts",
				"must name at least one host when text.cleanup.provider is %q", c.Provider)
		}
	default:
		report("text.cleanup.provider",
			"must be one of llamacpp, openai, agent (got %q)", c.Provider)
	}
	if c.Temperature < 0 || c.Temperature > 2 {
		report("text.cleanup.temperature", "must be between 0 and 2")
	}
}

func (c TextCleanupConfig) validateProtection(report func(string, string, ...any)) {
	switch c.Protection {
	case "", RewriteProtectionStrict, RewriteProtectionBalanced, RewriteProtectionOff:
	default:
		report("text.cleanup.protection",
			"must be one of strict, balanced, off (got %q)", c.Protection)
	}
}

// TTSConfig configures optional speech synthesis.
type TTSConfig struct {
	// Enabled turns speech synthesis on.
	Enabled bool `yaml:"enabled"`
	// Provider selects the synthesis implementation.
	Provider string `yaml:"provider"`
	// Model names the synthesis model.
	Model string `yaml:"model"`
	// Threads is the number of synthesis threads.
	Threads int `yaml:"threads"`
	// MaxInputBytes is the largest synthesis text one request may carry.
	MaxInputBytes int `yaml:"max_input_bytes"`
	// MaxChunkBytes is the largest text handed to the provider at once. It
	// must not exceed MaxInputBytes.
	MaxChunkBytes int `yaml:"max_chunk_bytes"`
	// GapMS is the silence inserted between two synthesised chunks, in
	// milliseconds. 0 inserts no silence.
	GapMS int `yaml:"gap_ms"`
}

// ServerConfig configures the HTTP and WebSocket server.
type ServerConfig struct {
	// Host is the listen address of the server.
	Host string `yaml:"host"`
	// Port is the listen port of the server.
	Port int `yaml:"port"`
	// AllowedHosts holds the Host header values the server accepts.
	AllowedHosts []string `yaml:"allowed_hosts"`
	// AllowedOrigins holds the browser origins the server accepts.
	AllowedOrigins []string `yaml:"allowed_origins"`
	// MaxUploadBytes is the maximum size of an HTTP body.
	MaxUploadBytes int `yaml:"max_upload_bytes"`
	// MaxAudioDuration is the maximum duration of the decoded audio.
	MaxAudioDuration Duration `yaml:"max_audio_duration"`
	// AudioUploadReadTimeout limits audio REST body reads; zero disables the limit.
	AudioUploadReadTimeout Duration `yaml:"audio_upload_read_timeout"`
	// AudioResponseWriteTimeout limits audio REST response writes; zero disables the limit.
	AudioResponseWriteTimeout Duration `yaml:"audio_response_write_timeout"`
	// Auth selects the authentication mode; v1 only supports required.
	Auth string `yaml:"auth"`
}

// ModelsConfig points at the model catalog.
type ModelsConfig struct {
	// Catalog is the path of the model catalog.
	Catalog string `yaml:"catalog"`
	// AllowUnverified permits models whose verification is not verified.
	AllowUnverified bool `yaml:"allow_unverified"`
	// AllowLocalUnverified permits local inference only. Downloads retain their own policy.
	AllowLocalUnverified bool `yaml:"allow_local_unverified"`
	// LocalParakeet allows inference from a verified local Parakeet installation.
	LocalParakeet bool `yaml:"local_parakeet"`
	// ParakeetDisableITN applies only to the explicitly enabled local Parakeet model.
	ParakeetDisableITN bool `yaml:"parakeet_disable_itn"`
}

// PrivacyConfig holds the v1 privacy switches.
type PrivacyConfig struct {
	// PersistAudio allows writing audio to disk.
	PersistAudio bool `yaml:"persist_audio"`
	// PersistTranscript allows writing transcripts to disk.
	PersistTranscript bool `yaml:"persist_transcript"`
	// Telemetry allows sending usage metrics.
	Telemetry bool `yaml:"telemetry"`
}

// Default returns the configuration that is identical to
// configs/eco.yaml.
//
// The returned value is a copy: changing it never changes the defaults of
// the package.
func Default() Config {
	return Config{
		Runtime: RuntimeConfig{
			Mode:              "worker",
			WorkerPath:        "./voxkite-worker",
			Transport:         "stdio",
			TransportPath:     "",
			HandshakeTimeout:  Duration(10 * time.Second),
			HeartbeatInterval: Duration(5 * time.Second),
			HeartbeatMisses:   3,
			CancelGrace:       Duration(2 * time.Second),
			ShutdownGrace:     Duration(5 * time.Second),
		},
		ASR: ASRConfig{
			Provider: "sherpa",
			Model:    "sensevoice-int8",
			Device:   "cpu",
			Threads:  1,
			Language: "auto",
			ITN:      true,
		},
		VAD: VADConfig{
			Provider:       "silero",
			Threads:        1,
			Segmentation:   "auto",
			EnterThreshold: 0.5,
			ExitThreshold:  0.35,
			MinSpeech:      Duration(250 * time.Millisecond),
			SilenceEnd:     Duration(600 * time.Millisecond),
			PreRoll:        Duration(400 * time.Millisecond),
			MaxSegment:     Duration(30 * time.Second),
			Preview:        false,
		},
		Resources: ResourcesConfig{
			Profile:                   "eco",
			HeavySlots:                1,
			MaxSessions:               4,
			MaxPendingSegments:        8,
			MaxSessionPendingSegments: 2,
			MaxSessionAudioBytes:      4800000,
			AudioBudgetBytes:          33554432,
			MaxSessionBuffer:          Duration(30 * time.Second),
			MaxSessionDuration:        Duration(10 * time.Minute),
			SessionIdleTimeout:        Duration(30 * time.Second),
			ModelIdleTimeout:          Duration(30 * time.Minute),
			SlowConsumerTimeout:       Duration(2 * time.Second),
			ProviderCopyFactor:        1.0,
		},
		Timeouts: TimeoutsConfig{
			QueueWait: QueueWaitTimeout{
				Base:                Duration(5 * time.Second),
				PerAheadAudioSecond: Duration(1 * time.Second),
				Max:                 Duration(300 * time.Second),
			},
			ModelLoad: ModelLoadTimeout{
				Base: Duration(10 * time.Second),
				Max:  Duration(60 * time.Second),
			},
			Warmup: Duration(10 * time.Second),
			Decode: AudioTimeout{
				Base:           Duration(2 * time.Second),
				PerAudioSecond: Duration(1500 * time.Millisecond),
				Max:            Duration(60 * time.Second),
			},
			FinishDrain: AudioTimeout{
				Base:           Duration(2 * time.Second),
				PerAudioSecond: Duration(1500 * time.Millisecond),
				Max:            Duration(15 * time.Minute),
			},
		},
		Adaptive: AdaptiveConfig{
			Enabled:                     true,
			RTFDegraded:                 0.8,
			RTFOverloaded:               1.0,
			RTFRecover:                  0.7,
			PendingAudioDegraded:        Duration(15 * time.Second),
			PendingAudioOverloaded:      Duration(30 * time.Second),
			QueueAgeDegraded:            Duration(3 * time.Second),
			QueueAgeOverloaded:          Duration(8 * time.Second),
			BufferUtilDegraded:          0.6,
			BufferUtilOverloaded:        0.85,
			PendingAudioRecoverNormal:   Duration(5 * time.Second),
			PendingAudioRecoverDegraded: Duration(10 * time.Second),
			QueueAgeRecoverNormal:       Duration(1 * time.Second),
			QueueAgeRecoverDegraded:     Duration(2 * time.Second),
			BufferUtilRecoverNormal:     0.4,
			BufferUtilRecoverDegraded:   0.5,
			RecoverConsecutive:          3,
			MinDwell:                    Duration(5 * time.Second),
		},
		Text: TextConfig{
			Mode:       "fast",
			Vocabulary: []string{},
			Cleanup: TextCleanupConfig{
				Enabled:            false,
				Provider:           "llamacpp",
				Endpoint:           "",
				Timeout:            Duration(3 * time.Second),
				Threads:            4,
				CtxSize:            2048,
				AllowCloud:         false,
				AllowLocalEndpoint: false,
				AllowedHosts:       []string{},
				AllowedPorts:       []int{},
				Model:              "qwen3-0.6b-q4-k-m",
				IdleUnload:         Duration(300 * time.Second),
				Temperature:        0.1,
				APIKeyEnv:          "",
			},
		},
		TTS: TTSConfig{
			Enabled:       false,
			Provider:      "sherpa",
			Model:         "kokoro-int8-multi-lang-v1_1",
			Threads:       1,
			MaxInputBytes: 8192,
			MaxChunkBytes: 512,
			GapMS:         0,
		},
		Server: ServerConfig{
			Host:                      "127.0.0.1",
			Port:                      18080,
			AllowedHosts:              []string{"127.0.0.1:18080", "localhost:18080", "[::1]:18080"},
			AllowedOrigins:            []string{},
			MaxUploadBytes:            33554432,
			MaxAudioDuration:          Duration(10 * time.Minute),
			AudioUploadReadTimeout:    Duration(5 * time.Minute),
			AudioResponseWriteTimeout: Duration(5 * time.Minute),
			Auth:                      "required",
		},
		Models: ModelsConfig{
			Catalog:         "models/catalog.json",
			AllowUnverified: false,
		},
		Privacy: PrivacyConfig{
			PersistAudio:      false,
			PersistTranscript: false,
			Telemetry:         false,
		},
	}
}

// Parse reads a YAML configuration from r and applies it on top of Default.
//
// Keys that the document omits keep their default value. Unknown keys are
// rejected with a *speech.Error carrying speech.CodeInvalidArgument that
// names the offending key. The parsed configuration is validated before it
// is returned.
func Parse(r io.Reader) (Config, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return Config{}, speech.WrapError(speech.CodeInvalidArgument, err,
			"config: cannot read configuration: %v", err)
	}
	cfg := Default()

	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return Config{}, speech.WrapError(speech.CodeInvalidArgument, err,
			"config: invalid YAML: %v", err)
	}
	root := documentRoot(&doc)
	if root == nil {
		return cfg, cfg.Validate()
	}
	if err := checkUnknownKeys(root, reflect.TypeOf(cfg), ""); err != nil {
		return Config{}, err
	}
	if err := root.Decode(&cfg); err != nil {
		return Config{}, speech.WrapError(speech.CodeInvalidArgument, err,
			"config: invalid configuration value: %v", err)
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Load reads the configuration file at path and applies it on top of Default.
//
// A file that cannot be opened yields a *speech.Error carrying
// speech.CodeInvalidArgument that keeps the operating system error as its
// cause.
func Load(path string) (Config, error) {
	file, err := os.Open(path)
	if err != nil {
		return Config{}, speech.WrapError(speech.CodeInvalidArgument, err,
			"config: cannot open configuration file")
	}
	defer file.Close()
	return Parse(file)
}

// documentRoot returns the root mapping of a parsed document, or nil when the
// document carries no content.
func documentRoot(doc *yaml.Node) *yaml.Node {
	if doc == nil || len(doc.Content) == 0 {
		return nil
	}
	root := doc.Content[0]
	if root == nil || root.Tag == "!!null" {
		return nil
	}
	return root
}

// checkUnknownKeys rejects every key that is not part of the schema.
//
// The error names the offending key with its full dotted path.
func checkUnknownKeys(node *yaml.Node, structType reflect.Type, prefix string) error {
	if node.Kind != yaml.MappingNode {
		return speech.NewError(speech.CodeInvalidArgument,
			"config: %s: expected a mapping", sectionLabel(prefix))
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		keyNode, valueNode := node.Content[i], node.Content[i+1]
		path := keyNode.Value
		if prefix != "" {
			path = prefix + "." + path
		}
		field, ok := fieldByYAMLName(structType, keyNode.Value)
		if !ok {
			return speech.NewError(speech.CodeInvalidArgument,
				"config: %s: unknown configuration key", path)
		}
		if field.Type.Kind() == reflect.Slice && field.Type.Elem() == reflect.TypeOf(ResidentMemoryModel{}) && valueNode.Kind == yaml.SequenceNode {
			for _, item := range valueNode.Content {
				if err := checkUnknownKeys(item, field.Type.Elem(), path); err != nil {
					return err
				}
			}
		}
		if field.Type == durationType || field.Type.Kind() != reflect.Struct {
			continue
		}
		if valueNode.Kind == yaml.MappingNode {
			if err := checkUnknownKeys(valueNode, field.Type, path); err != nil {
				return err
			}
		}
	}
	return nil
}

// fieldByYAMLName returns the exported field of structType whose YAML tag
// carries name.
func fieldByYAMLName(structType reflect.Type, name string) (reflect.StructField, bool) {
	for i := 0; i < structType.NumField(); i++ {
		field := structType.Field(i)
		if field.PkgPath != "" {
			continue
		}
		tag := field.Tag.Get("yaml")
		if tag == "" {
			continue
		}
		key := strings.Split(tag, ",")[0]
		if key == name {
			return field, true
		}
	}
	return reflect.StructField{}, false
}

// sectionLabel renders the name of a configuration section.
func sectionLabel(prefix string) string {
	if prefix == "" {
		return "document root"
	}
	return prefix
}
