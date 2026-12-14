//go:build native

package sherpa

// This file holds the native Silero VAD adapter of the sherpa provider. It
// is compiled only with the "native" build tag. The stub in vad_stub.go
// exposes the same exported surface for builds without native support, so the
// two files must be kept in sync: same exported names, same semantics.
//
// The native dependency is github.com/k2-fsa/sherpa-onnx-go/v2 v2.0.3, frozen
// in docs/upstream-lock.md §1 and docs/native-contract.md §1. The mapping of
// the Voxkite VAD SPI onto the native detector is the one frozen in
// docs/native-contract.md §3; it was measured by G00A on macOS amd64
// (evidence/G00A-3.md) and must not be widened without new evidence.

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	sherpaonnx "github.com/k2-fsa/sherpa-onnx-go/v2/sherpa_onnx"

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
	// VADWindowSamples is the number of samples per model window. The
	// ONNX Runtime rejects any other value and aborts the process, so the
	// adapter refuses it before it reaches the native library.
	VADWindowSamples = 512
	// VADSampleRate is the sample rate the Silero VAD model consumes. The
	// model only keeps its 16 kHz branch.
	VADSampleRate = 16000
	// DefaultVADMaxSegmentSeconds is the longest segment a session accepts
	// when its vad.VADConfig does not set one. It also sizes the native
	// ring buffer.
	DefaultVADMaxSegmentSeconds = 30
	// DefaultVADEnterThreshold is the speech probability threshold a
	// session uses when its vad.VADConfig does not set one.
	DefaultVADEnterThreshold = 0.5
	// sileroVADModelFileName is the file name of the Silero VAD ONNX model
	// inside the model directory.
	sileroVADModelFileName = "silero_vad.onnx"
	// vadBufferSlackSeconds is the slack the native ring buffer gets on
	// top of twice the longest segment.
	vadBufferSlackSeconds = 5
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

// VADProvider is the sherpa-onnx detection provider. It loads Silero VAD
// models.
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
// The binding exposes a per-frame speech flag but no per-frame probability,
// and the model has a single threshold, so there is no enter/exit hysteresis.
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

// Load loads a Silero VAD model.
//
// spec.Path is the model directory; it must hold silero_vad.onnx. A path to
// the model file itself is accepted as well. The model is rejected with
// speech.ErrModelNotFound when the files are missing and with
// speech.ErrModelNotReady when the model file is empty or cannot be loaded.
func (p *VADProvider) Load(ctx context.Context, spec speech.ModelSpec) (vad.VADModel, error) {
	if err := ctx.Err(); err != nil {
		return nil, speech.NewError(speech.CodeCanceled, "sherpa: the detection model load was canceled")
	}
	if spec.ID != "" && !strings.HasPrefix(spec.ID, "silero") {
		return nil, speech.NewError(speech.CodeModelNotFound, "sherpa: this provider does not provide the model %q", spec.ID)
	}
	modelPath, err := resolveSileroVADFile(spec.Path)
	if err != nil {
		return nil, err
	}
	// The model is loaded once here so that a broken model is reported by
	// Load and not by the first session that opens it.
	if err := p.checkModel(modelPath); err != nil {
		return nil, err
	}
	return &VADModel{provider: p, modelPath: modelPath}, nil
}

// checkModel loads the model in the native library and releases it again. It
// reports speech.ErrModelNotReady when the model cannot be loaded.
func (p *VADProvider) checkModel(modelPath string) error {
	config, err := nativeVADConfig(modelPath, vad.VADConfig{}, p.opts)
	if err != nil {
		return err
	}
	detector := sherpaonnx.NewVoiceActivityDetector(config, vadBufferSeconds(effectiveMaxSegment(vad.VADConfig{}, p.opts)))
	if detector == nil {
		return speech.NewError(speech.CodeModelNotReady, "sherpa: the Silero VAD model could not be loaded")
	}
	sherpaonnx.DeleteVoiceActivityDetector(detector)
	return nil
}

// VADModel is a loaded Silero VAD model. Every session owns its own detector
// and its own state.
type VADModel struct {
	provider  *VADProvider
	modelPath string

	mu     sync.Mutex
	closed bool
}

// NewSession creates an independent detection session.
//
// The session owns a native detector, so the model is loaded once per
// session. The window size of the session must be VADWindowSamples: the
// ONNX Runtime aborts the process on any other value, so the adapter refuses
// it with speech.ErrInvalidArgument.
func (m *VADModel) NewSession(ctx context.Context, cfg vad.VADConfig) (vad.VADSession, error) {
	if err := ctx.Err(); err != nil {
		return nil, speech.NewError(speech.CodeCanceled, "sherpa: the detection session was canceled")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, speech.NewError(speech.CodeModelNotReady, "sherpa: the detection model is closed")
	}
	config, err := nativeVADConfig(m.modelPath, cfg, m.provider.opts)
	if err != nil {
		return nil, err
	}
	detector := sherpaonnx.NewVoiceActivityDetector(config, vadBufferSeconds(effectiveMaxSegment(cfg, m.provider.opts)))
	if detector == nil {
		return nil, speech.NewError(speech.CodeModelNotReady, "sherpa: the Silero VAD model could not be loaded")
	}
	return &VADSession{
		model:    m,
		detector: detector,
		window:   config.SileroVad.WindowSize,
	}, nil
}

// Close releases the model. It is idempotent.
func (m *VADModel) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil
	}
	m.closed = true
	return nil
}

// VADSession is one detection session. It owns a native voice activity
// detector and the samples of the window that is not complete yet.
type VADSession struct {
	model    *VADModel
	detector *sherpaonnx.VoiceActivityDetector
	// window is the number of samples per model window.
	window int

	mu sync.Mutex
	// closed reports whether the session was released.
	closed bool
	// flushed reports whether the end of the input was announced.
	flushed bool
	// tail holds the samples of the window that is not complete yet. They
	// are handed to the detector with the next call.
	tail []float32
	// offset is the offset of the first sample of the next window, counted
	// from the first sample the session received.
	offset int64
}

// Capabilities reports the capabilities of the session.
func (s *VADSession) Capabilities() speech.VADCapabilities {
	return s.model.provider.Capabilities()
}

// Process consumes samples and returns one frame per model window.
//
// The frame reports the speech decision of the window and no probability:
// the binding does not expose the per-frame probability of the model
// (docs/native-contract.md §3). A frame that is not a whole window is kept
// for the next call. A call after the flush is refused, like Feed.
func (s *VADSession) Process(ctx context.Context, samples []float32) ([]speech.VADFrame, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, s.notReady("Process")
	}
	if err := ctx.Err(); err != nil {
		return nil, speech.NewError(speech.CodeCanceled, "sherpa: the detection was canceled")
	}
	if s.flushed {
		return nil, speech.NewError(speech.CodeInvalidArgument,
			"sherpa: the detection session does not accept audio after the flush")
	}
	s.tail = append(s.tail, samples...)
	var frames []speech.VADFrame
	consumed := 0
	for len(s.tail)-consumed >= s.window {
		s.detector.AcceptWaveform(s.tail[consumed : consumed+s.window])
		frames = append(frames, speech.VADFrame{
			StartSample: s.offset,
			NumSamples:  s.window,
			Speech:      s.detector.IsSpeech(),
		})
		s.offset += int64(s.window)
		consumed += s.window
	}
	s.dropConsumed(consumed)
	return frames, nil
}

// Feed appends samples to the detector.
//
// The detector consumes one window per call of the native library, so the
// samples are handed over window by window. The samples of an incomplete
// window are kept for the next call.
func (s *VADSession) Feed(ctx context.Context, samples []float32) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return s.notReady("Feed")
	}
	if err := ctx.Err(); err != nil {
		return speech.NewError(speech.CodeCanceled, "sherpa: the detection was canceled")
	}
	if s.flushed {
		return speech.NewError(speech.CodeInvalidArgument,
			"sherpa: the detection session does not accept audio after the flush")
	}
	s.tail = append(s.tail, samples...)
	consumed := 0
	for len(s.tail)-consumed >= s.window {
		s.detector.AcceptWaveform(s.tail[consumed : consumed+s.window])
		s.offset += int64(s.window)
		consumed += s.window
	}
	s.dropConsumed(consumed)
	return nil
}

// NextSegment returns the next closed segment.
//
// It never blocks: it returns vad.ErrNoSegment while the detector holds no
// closed segment and the input did not end, and io.EOF once the flush was
// announced and no segment remains.
func (s *VADSession) NextSegment(ctx context.Context) (speech.VADSegment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return speech.VADSegment{}, s.notReady("NextSegment")
	}
	if err := ctx.Err(); err != nil {
		return speech.VADSegment{}, speech.NewError(speech.CodeCanceled, "sherpa: the detection was canceled")
	}
	if s.detector.IsEmpty() {
		if s.flushed {
			return speech.VADSegment{}, io.EOF
		}
		return speech.VADSegment{}, vad.ErrNoSegment
	}
	segment := s.detector.Front()
	if segment == nil {
		return speech.VADSegment{}, speech.NewError(speech.CodeInternal,
			"sherpa: the voice activity detector returned no segment")
	}
	s.detector.Pop()
	return speech.VADSegment{
		StartSample: segment.Start,
		EndSample:   segment.Start + int64(len(segment.Samples)),
		Speech:      true,
	}, nil
}

// Flush announces the end of the input so that the detector closes a trailing
// segment. It is idempotent.
func (s *VADSession) Flush(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return s.notReady("Flush")
	}
	if err := ctx.Err(); err != nil {
		return speech.NewError(speech.CodeCanceled, "sherpa: the detection was canceled")
	}
	if s.flushed {
		return nil
	}
	s.flushed = true
	s.detector.Flush()
	return nil
}

// Reset clears the detection state and the sample counter.
func (s *VADSession) Reset() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return s.notReady("Reset")
	}
	s.detector.Reset()
	s.detector.Clear()
	s.tail = nil
	s.offset = 0
	s.flushed = false
	return nil
}

// Close releases the session. It is idempotent.
func (s *VADSession) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	if s.detector != nil {
		sherpaonnx.DeleteVoiceActivityDetector(s.detector)
		s.detector = nil
	}
	return nil
}

// dropConsumed removes the first n samples of the tail, the ones that were
// handed to the detector.
//
// The samples that are left are moved once per call, and not once per window:
// a call that holds many windows stays linear in the number of samples.
func (s *VADSession) dropConsumed(n int) {
	if n == 0 {
		return
	}
	remaining := copy(s.tail, s.tail[n:])
	s.tail = s.tail[:remaining]
}

// notReady returns the error reported by a closed session.
func (s *VADSession) notReady(op string) error {
	return speech.NewError(speech.CodeModelNotReady, "sherpa: the detection session is closed: %s", op)
}

// nativeVADConfig builds the native detector configuration of a session.
//
// The mapping is the one frozen in docs/native-contract.md §3:
// EnterThreshold becomes the single Threshold, MinSpeech becomes
// MinSpeechDuration, SilenceEnd becomes MinSilenceDuration, MaxSegment
// becomes MaxSpeechDuration and WindowSamples becomes WindowSize. The exit
// threshold is ignored: neither the native nor the custom mode has a
// hysteresis.
//
// The function is pure so that the mapping can be asserted without a native
// model.
func nativeVADConfig(modelPath string, cfg vad.VADConfig, opts VADOptions) (*sherpaonnx.VadModelConfig, error) {
	window := cfg.WindowSamples
	if window <= 0 {
		window = VADWindowSamples
	}
	if window != VADWindowSamples {
		// The ONNX Runtime rejects any other window with an uncaught
		// exception, which aborts the process. The adapter refuses the
		// value instead.
		return nil, speech.NewError(speech.CodeInvalidArgument,
			"sherpa: the Silero VAD model only accepts a window of %d samples, got %d",
			VADWindowSamples, window)
	}
	threshold := cfg.EnterThreshold
	if threshold <= 0 {
		threshold = DefaultVADEnterThreshold
	}
	if threshold >= 1 {
		return nil, speech.NewError(speech.CodeInvalidArgument,
			"sherpa: the detection threshold must be below one, got %v", threshold)
	}
	config := &sherpaonnx.VadModelConfig{}
	config.SileroVad.Model = modelPath
	config.SileroVad.Threshold = threshold
	config.SileroVad.MinSpeechDuration = float32(cfg.MinSpeech.Seconds())
	config.SileroVad.MinSilenceDuration = float32(cfg.SilenceEnd.Seconds())
	config.SileroVad.MaxSpeechDuration = float32(effectiveMaxSegment(cfg, opts).Seconds())
	config.SileroVad.WindowSize = window
	config.SampleRate = VADSampleRate
	config.NumThreads = opts.NumThreads
	config.Provider = opts.Device
	return config, nil
}

// effectiveMaxSegment returns the longest segment of a session. The session
// configuration wins over the provider option, which wins over the package
// default.
func effectiveMaxSegment(cfg vad.VADConfig, opts VADOptions) time.Duration {
	if cfg.MaxSegment > 0 {
		return cfg.MaxSegment
	}
	if opts.MaxSegmentSeconds > 0 {
		return time.Duration(opts.MaxSegmentSeconds) * time.Second
	}
	return time.Duration(DefaultVADMaxSegmentSeconds) * time.Second
}

// vadBufferSeconds returns the size of the native ring buffer of a session.
//
// The value is frozen in docs/native-contract.md §3: twice the longest
// segment plus five seconds. A smaller buffer makes the upstream circular
// buffer overflow, which it reports on the process stderr.
func vadBufferSeconds(maxSegment time.Duration) float32 {
	seconds := maxSegment.Seconds()
	if seconds <= 0 {
		seconds = DefaultVADMaxSegmentSeconds
	}
	return float32(2*seconds + vadBufferSlackSeconds)
}

// resolveSileroVADFile returns the path of the Silero VAD ONNX model. The path
// is either the model file or the directory that holds it. The error messages
// never carry a local path.
func resolveSileroVADFile(path string) (string, error) {
	if path == "" {
		return "", speech.NewError(speech.CodeInvalidArgument, "sherpa: the model path is required")
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", speech.WrapError(speech.CodeModelNotFound, err, "sherpa: the model path %q does not exist", filepath.Base(path))
	}
	modelPath := path
	if info.IsDir() {
		modelPath = filepath.Join(path, sileroVADModelFileName)
		modelInfo, err := os.Stat(modelPath)
		if err != nil {
			return "", speech.WrapError(speech.CodeModelNotFound, err, "sherpa: the model file %q is missing", sileroVADModelFileName)
		}
		if modelInfo.Size() == 0 {
			return "", speech.NewError(speech.CodeModelNotReady, "sherpa: the model file %q is empty", sileroVADModelFileName)
		}
	}
	return modelPath, nil
}
