//go:build !native

package sherpa

// This file holds the stub of the sherpa provider for builds without native
// support. It exposes the same exported surface as the native adapter in
// asr_native.go, so that a program that uses the provider compiles with and
// without the "native" build tag. The two files must be kept in sync: same
// exported names, same semantics.
//
// The stub never loads a model: every ASR capability is rejected with
// speech.ErrUnsupported. The capabilities it reports are the frozen
// SenseVoice capabilities of docs/native-contract.md §2; they describe the
// model family, not the availability of the native runtime.

import (
	"context"

	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// Frozen constants of the SenseVoice model family. The values come from
// docs/native-contract.md §2 and must not be changed without new native
// evidence.
const (
	// ProviderName is the stable id of this provider.
	ProviderName = "sherpa"
	// SenseVoiceModelID is the catalog id of the only model family this
	// provider loads.
	SenseVoiceModelID = "sensevoice-int8"
	// ModelSampleRate is the sample rate the SenseVoice model consumes.
	ModelSampleRate = 16000
	// ModelFeatureDim is the feature dimension of the SenseVoice model.
	ModelFeatureDim = 80
	// DefaultMaxSegmentSeconds is the longest segment Decode accepts when
	// Options.MaxSegmentSeconds is not set.
	DefaultMaxSegmentSeconds = 30
)

// SenseVoiceLanguages lists the language tags the frozen SenseVoice model
// reports. "auto" lets the model decide.
var SenseVoiceLanguages = []string{"auto", "zh", "en", "ja", "ko", "yue"}

// CopyFactorEvent reports the byte accounting of one native decode.
//
// The stub never decodes, so it never delivers an event. The type exists so
// that the exported surface of the package is the same with and without the
// "native" build tag.
type CopyFactorEvent struct {
	// InputBytes is the number of audio bytes handed to the native library.
	InputBytes int64
	// InputSamples is the number of audio samples handed to the native
	// library.
	InputSamples int
	// SampleBytes is the size in bytes of one audio sample.
	SampleBytes int64
	// RetainedBytes is the number of audio bytes the provider still holds
	// when the event is delivered.
	RetainedBytes int64
}

// CopyFactorObserver observes the native decode window of every segment.
//
// The stub never decodes, so it never calls the observer. The type exists so
// that the exported surface of the package is the same with and without the
// "native" build tag.
type CopyFactorObserver interface {
	// BeforeDecode opens the measurement window.
	BeforeDecode() any
	// AfterDecode closes the measurement window and reports the byte
	// accounting of the decode.
	AfterDecode(state any, event CopyFactorEvent)
}

// Options configures the sherpa provider.
//
// The option names mirror the keys of internal/config.ASRConfig, so a caller
// that builds the provider from the configuration file does not have to
// translate them.
type Options struct {
	// NumThreads is the number of ONNX Runtime worker threads. Values below
	// one are replaced by one.
	NumThreads int
	// Language is the recognition language. It must be one of
	// SenseVoiceLanguages; an empty value means "auto".
	Language string
	// ITN enables inverse text normalisation.
	ITN bool
	// Device selects the compute device. Only "cpu" is supported in v1.
	Device string
	// Warmup runs a short silent decode right after the model is loaded.
	Warmup bool
	// MaxSegmentSeconds is the longest segment Decode accepts. Values below
	// one are replaced by DefaultMaxSegmentSeconds.
	MaxSegmentSeconds int
	// CopyFactorObserver observes the native decode window. A nil observer
	// disables the notification.
	CopyFactorObserver CopyFactorObserver
}

// Provider is the sherpa-onnx ASR provider.
//
// In a build without native support it cannot load any model.
type Provider struct {
	opts Options
}

// The provider implements the public ASR SPI.
var _ asr.ASRProvider = (*Provider)(nil)

// NewProvider creates a provider. The options are normalised: an empty
// language becomes "auto", the device becomes "cpu", the thread count becomes
// one and the segment limit becomes DefaultMaxSegmentSeconds.
func NewProvider(opts Options) *Provider {
	if opts.NumThreads <= 0 {
		opts.NumThreads = 1
	}
	if opts.Language == "" {
		opts.Language = "auto"
	}
	if opts.Device == "" {
		opts.Device = "cpu"
	}
	if opts.MaxSegmentSeconds <= 0 {
		opts.MaxSegmentSeconds = DefaultMaxSegmentSeconds
	}
	return &Provider{opts: opts}
}

// Name returns the provider id.
func (p *Provider) Name() string { return ProviderName }

// Capabilities reports the frozen capabilities of the SenseVoice model family.
//
// The values were measured by G00A and frozen in docs/native-contract.md §2.
// They describe the model family; whether the provider can actually run it is
// reported by Load, which fails with speech.ErrUnsupported in this build.
func (p *Provider) Capabilities() speech.ModelCapabilities {
	return speech.ModelCapabilities{
		ID:            SenseVoiceModelID,
		Task:          "asr",
		Languages:     append([]string(nil), SenseVoiceLanguages...),
		Streaming:     speech.StreamingOffline,
		ITN:           true,
		ContextPrompt: false,
		Timestamps:    speech.TimestampsNone,
		Translation:   false,
		SampleRates:   []int{ModelSampleRate},
		Devices:       []string{"cpu"},
		Unavailable:   true,
	}
}

// Load is not supported: this build has no native runtime.
//
// It always returns speech.ErrUnsupported, whatever the model spec is.
func (p *Provider) Load(ctx context.Context, spec speech.ModelSpec) (asr.ASRModel, error) {
	return nil, speech.NewError(speech.CodeUnsupported,
		"sherpa: this build has no native support, rebuild with the native build tag")
}
