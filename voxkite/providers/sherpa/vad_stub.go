//go:build !native

package sherpa

// This file holds the stub of the sherpa detection provider for builds
// without native support. It exposes the same exported surface as the native
// adapter in vad_native.go, so that a program that uses the provider compiles
// with and without the "native" build tag. The two files must be kept in
// sync: same exported names, same semantics.
//
// The stub never loads a model: every detection capability is rejected with
// speech.ErrUnsupported. It touches neither the file system nor the network.
// The capabilities it reports are the frozen Silero VAD capabilities of
// docs/native-contract.md §3; they describe the model family, not the
// availability of the native runtime.

import (
	"context"
	"sync"

	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/pkg/vad"
)

// Frozen constants of the Silero VAD model family. The values come from
// docs/native-contract.md §3 and must not be changed without new native
// evidence.
const (
	// VADProviderName is the id of the detection provider. It is the name
	// the runtime configuration selects the detection with ("silero" is the
	// default of internal/config).
	VADProviderName = "silero"
	// SileroVADModelID is the catalog id of the only model family this
	// provider loads.
	SileroVADModelID = "silero-vad"
	// VADWindowSamples is the number of samples per model window.
	VADWindowSamples = 512
	// VADSampleRate is the sample rate the Silero VAD model consumes.
	VADSampleRate = 16000
	// DefaultVADMaxSegmentSeconds is the longest segment a session accepts
	// when its vad.VADConfig does not set one.
	DefaultVADMaxSegmentSeconds = 30
	// DefaultVADEnterThreshold is the speech probability threshold a
	// session uses when its vad.VADConfig does not set one.
	DefaultVADEnterThreshold = 0.5
)

// VADOptions configures the sherpa detection provider.
//
// The option names mirror the keys of internal/config.VADConfig, so a caller
// that builds the provider from the configuration file does not have to
// translate them.
type VADOptions struct {
	// NumThreads is the number of ONNX Runtime worker threads. Values below
	// one are replaced by one.
	NumThreads int
	// Device selects the compute device. Only "cpu" is supported in v1.
	Device string
	// MaxSegmentSeconds is the longest segment a session accepts when its
	// vad.VADConfig does not set one. Values below one are replaced by
	// DefaultVADMaxSegmentSeconds.
	MaxSegmentSeconds int
}

// VADProvider is the sherpa-onnx detection provider.
//
// In a build without native support it cannot load any model.
type VADProvider struct {
	opts VADOptions
}

// The provider, the model and the session implement the public VAD SPI.
var (
	_ vad.VADProvider = (*VADProvider)(nil)
	_ vad.VADModel    = (*VADModel)(nil)
	_ vad.VADSession  = (*VADSession)(nil)
)

// NewVADProvider creates a provider. The options are normalised: the device
// becomes "cpu", the thread count becomes one and the segment limit becomes
// DefaultVADMaxSegmentSeconds.
func NewVADProvider(opts VADOptions) *VADProvider {
	if opts.NumThreads <= 0 {
		opts.NumThreads = 1
	}
	if opts.Device == "" {
		opts.Device = "cpu"
	}
	if opts.MaxSegmentSeconds <= 0 {
		opts.MaxSegmentSeconds = DefaultVADMaxSegmentSeconds
	}
	return &VADProvider{opts: opts}
}

// Name returns the provider id.
func (p *VADProvider) Name() string { return VADProviderName }

// Capabilities reports the frozen capabilities of the Silero VAD model family.
//
// The values were measured by G00A and frozen in docs/native-contract.md §3.
// They describe the model family; whether the provider can actually run it is
// reported by Load, which fails with speech.ErrUnsupported in this build.
func (p *VADProvider) Capabilities() speech.VADCapabilities {
	return speech.VADCapabilities{
		FrameProbability:          false,
		SpeechDetection:           true,
		NativeSegmentation:        true,
		ConfigurableExitThreshold: false,
		WindowSamples:             VADWindowSamples,
		SampleRate:                VADSampleRate,
	}
}

// Load is not supported: this build has no native runtime.
//
// It always returns speech.ErrUnsupported, whatever the model spec is. It
// reads neither the file system nor the network, so a missing model is not
// reported as a missing file: the build itself is the reason.
func (p *VADProvider) Load(ctx context.Context, spec speech.ModelSpec) (vad.VADModel, error) {
	return nil, speech.NewError(speech.CodeUnsupported,
		"sherpa: this build has no native support, rebuild with the native build tag")
}

// VADModel is a loaded Silero VAD model.
//
// The stub never loads one: Load always fails. The type exists so that the
// exported surface of the package is the same with and without the "native"
// build tag.
type VADModel struct {
	provider *VADProvider

	mu     sync.Mutex
	closed bool
}

// NewSession is not supported: this build has no native runtime.
func (m *VADModel) NewSession(ctx context.Context, cfg vad.VADConfig) (vad.VADSession, error) {
	return nil, speech.NewError(speech.CodeUnsupported,
		"sherpa: this build has no native support, rebuild with the native build tag")
}

// Close releases the model. It is idempotent.
func (m *VADModel) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	return nil
}

// VADSession is one detection session.
//
// The stub never creates one: Load always fails. The type exists so that the
// exported surface of the package is the same with and without the "native"
// build tag.
type VADSession struct {
	model *VADModel

	mu sync.Mutex
	// closed reports whether the session was released.
	closed bool
}

// Capabilities reports the capabilities of the session.
func (s *VADSession) Capabilities() speech.VADCapabilities {
	return s.model.provider.Capabilities()
}

// Process is not supported: this build has no native runtime.
func (s *VADSession) Process(ctx context.Context, samples []float32) ([]speech.VADFrame, error) {
	return nil, s.unsupported("Process")
}

// Feed is not supported: this build has no native runtime.
func (s *VADSession) Feed(ctx context.Context, samples []float32) error {
	return s.unsupported("Feed")
}

// NextSegment is not supported: this build has no native runtime.
func (s *VADSession) NextSegment(ctx context.Context) (speech.VADSegment, error) {
	return speech.VADSegment{}, s.unsupported("NextSegment")
}

// Flush is not supported: this build has no native runtime.
func (s *VADSession) Flush(ctx context.Context) error {
	return s.unsupported("Flush")
}

// Reset is not supported: this build has no native runtime.
func (s *VADSession) Reset() error {
	return s.unsupported("Reset")
}

// Close releases the session. It is idempotent.
func (s *VADSession) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	return nil
}

// unsupported returns the error reported by the stub for every detection
// operation.
func (s *VADSession) unsupported(op string) error {
	return speech.NewError(speech.CodeUnsupported,
		"sherpa: this build has no native support, rebuild with the native build tag: %s", op)
}
