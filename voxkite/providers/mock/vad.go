package mock

import (
	"context"
	"io"
	"math"
	"sync/atomic"

	"github.com/ipadroid/voxkite/internal/clock"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/pkg/vad"
)

// VADMode selects the capability shape of the mock VAD provider.
type VADMode int

const (
	// VADFrameProbability exposes a per-frame speech probability.
	VADFrameProbability VADMode = iota
	// VADSpeechDetection exposes a per-frame speech flag only.
	VADSpeechDetection
	// VADNative only supports Feed, Flush and NextSegment: the provider
	// itself produces closed segments.
	VADNative
)

// Default values of the mock VAD provider.
const (
	defaultWindowSamples  = 512
	defaultSampleRate     = 16000
	defaultEnterThreshold = 0.5
	defaultExitThreshold  = 0.35
	// maxFeedSeconds bounds the audio a native session buffers.
	maxFeedSeconds = 30
)

// VADOptions configures the mock VAD provider.
type VADOptions struct {
	// Mode selects the capability shape of the provider.
	Mode VADMode
	// ConfigurableExitThreshold is reported as
	// VADCapabilities.ConfigurableExitThreshold.
	ConfigurableExitThreshold bool
	// WindowSamples is the number of samples per model window. It defaults
	// to 512.
	WindowSamples int
	// SampleRate is the rate the samples are given in. It defaults to
	// 16000.
	SampleRate int
	// EnterThreshold is the probability that starts a speech run. A value of
	// zero means unset. A non-zero vad.VADConfig.EnterThreshold passed to
	// NewSession overrides this option; the package default is 0.5.
	EnterThreshold float32
	// ExitThreshold is the probability that keeps a speech run alive. A
	// value of zero means unset. A non-zero vad.VADConfig.ExitThreshold
	// passed to NewSession overrides this option; the package default is
	// 0.35.
	ExitThreshold float32
	// SpeechFunc evaluates one window. It returns the speech flag and the
	// speech probability. A nil SpeechFunc uses the energy based default.
	SpeechFunc func(window []float32) (speech bool, prob float32)
	// Script overrides SpeechFunc: the i-th window takes
	// Script[min(i, len(Script)-1)].
	Script []bool
	// SegmentsScript replaces the derived segments of a native session: the
	// segments are returned by NextSegment in order.
	SegmentsScript []speech.VADSegment
	// ProcessError is returned by every Process call when it is not nil.
	ProcessError error
	// FeedError is returned by every Feed call when it is not nil.
	FeedError error
	// NextSegmentError is returned by every NextSegment call when it is not
	// nil.
	NextSegmentError error
	// CloseError is returned by Close when it is not nil. The object is
	// closed nevertheless.
	CloseError error
}

// VADProvider is a deterministic mock VAD provider.
type VADProvider struct {
	opts      VADOptions
	clk       clock.Clock
	loadCalls atomic.Int64
}

// VADModel is a loaded mock VAD model.
type VADModel struct {
	provider        *VADProvider
	newSessionCalls atomic.Int64
	closed          atomic.Bool
}

// VADSession is one mock detection session. Every session owns its state.
type VADSession struct {
	model *VADModel
	mode  VADMode

	window int
	rate   int
	enter  float32
	exit   float32
	// silenceSamples is cfg.SilenceEnd expressed in samples.
	silenceSamples int64

	closed bool

	// tail holds the samples of an incomplete window (custom segmentation).
	tail []float32
	// fed holds the samples of a native session and fedUsed the number of
	// samples already turned into windows.
	fed     []float32
	fedUsed int

	// processed is the number of samples turned into windows, windowIndex
	// the number of windows seen and inSpeech the hysteresis state.
	processed   int64
	windowIndex int
	inSpeech    bool

	// ready holds the derived segments waiting to be returned and
	// readySamples the number of samples those segments cover.
	ready        []speech.VADSegment
	readySamples int64
	// segment derivation state.
	runActive       bool
	runSpeech       bool
	runEnd          int64
	pendingSpeech   *speech.VADSegment
	silenceRunStart int64
	silenceSegOpen  bool

	// script and scriptIndex serve the scripted segments of a native
	// session.
	script      []speech.VADSegment
	scriptIndex int

	flushed bool
}

// NewVADProvider returns a mock VAD provider backed by the production clock.
func NewVADProvider(opts VADOptions) *VADProvider {
	return NewVADProviderWithClock(opts, clock.New())
}

// NewVADProviderWithClock returns a mock VAD provider that uses clk as its
// time source.
func NewVADProviderWithClock(opts VADOptions, clk clock.Clock) *VADProvider {
	return &VADProvider{opts: opts, clk: clk}
}

// Name returns the provider id.
func (p *VADProvider) Name() string { return "mock" }

// Capabilities reports the capabilities of the mock sessions.
func (p *VADProvider) Capabilities() speech.VADCapabilities {
	return speech.VADCapabilities{
		FrameProbability:          p.opts.Mode == VADFrameProbability,
		SpeechDetection:           p.opts.Mode != VADNative,
		NativeSegmentation:        p.opts.Mode == VADNative,
		ConfigurableExitThreshold: p.opts.ConfigurableExitThreshold,
		WindowSamples:             p.windowSamples(),
		SampleRate:                p.sampleRate(),
	}
}

// LoadCalls returns the number of Load calls.
func (p *VADProvider) LoadCalls() int64 { return p.loadCalls.Load() }

// windowSamples returns the configured window size.
func (p *VADProvider) windowSamples() int {
	if p.opts.WindowSamples > 0 {
		return p.opts.WindowSamples
	}
	return defaultWindowSamples
}

// sampleRate returns the configured sample rate.
func (p *VADProvider) sampleRate() int {
	if p.opts.SampleRate > 0 {
		return p.opts.SampleRate
	}
	return defaultSampleRate
}

// Load returns a mock model. It fails with MODEL_NOT_FOUND when the spec
// holds no path.
func (p *VADProvider) Load(ctx context.Context, spec speech.ModelSpec) (vad.VADModel, error) {
	p.loadCalls.Add(1)
	if spec.Path == "" {
		return nil, speech.NewError(speech.CodeModelNotFound, "mock vad model %q has no path", spec.ID)
	}
	return &VADModel{provider: p}, nil
}

// NewSession creates an independent detection session.
func (m *VADModel) NewSession(ctx context.Context, cfg vad.VADConfig) (vad.VADSession, error) {
	m.newSessionCalls.Add(1)
	if m.closed.Load() {
		return nil, speech.NewError(speech.CodeModelNotReady, "mock vad model is closed")
	}
	p := m.provider
	s := &VADSession{
		model:  m,
		mode:   p.opts.Mode,
		window: p.windowSamples(),
		rate:   p.sampleRate(),
		enter:  defaultEnterThreshold,
		exit:   defaultExitThreshold,
	}
	// Precedence: the per-session config wins over the provider option, which
	// wins over the package default.
	if p.opts.EnterThreshold > 0 {
		s.enter = p.opts.EnterThreshold
	}
	if p.opts.ExitThreshold > 0 {
		s.exit = p.opts.ExitThreshold
	}
	if cfg.EnterThreshold > 0 {
		s.enter = cfg.EnterThreshold
	}
	if cfg.ExitThreshold > 0 {
		s.exit = cfg.ExitThreshold
	}
	if cfg.WindowSamples > 0 {
		s.window = cfg.WindowSamples
	}
	s.silenceSamples = int64(math.Round(cfg.SilenceEnd.Seconds() * float64(s.rate)))
	if p.opts.Mode == VADNative {
		s.script = p.opts.SegmentsScript
	}
	return s, nil
}

// NewSessionCalls returns the number of NewSession calls.
func (m *VADModel) NewSessionCalls() int64 { return m.newSessionCalls.Load() }

// Close releases the model. It is idempotent.
func (m *VADModel) Close() error {
	m.closed.Store(true)
	if m.provider.opts.CloseError != nil {
		return m.provider.opts.CloseError
	}
	return nil
}

// Capabilities reports the capabilities of the session.
func (s *VADSession) Capabilities() speech.VADCapabilities {
	caps := s.model.provider.Capabilities()
	caps.WindowSamples = s.window
	return caps
}

// Process consumes samples and returns one frame per complete model window.
// It is only supported when the provider does not segment natively.
func (s *VADSession) Process(ctx context.Context, samples []float32) ([]speech.VADFrame, error) {
	if s.closed {
		return nil, s.notReady("Process")
	}
	if s.mode == VADNative {
		return nil, speech.ErrUnsupported
	}
	if s.model.provider.opts.ProcessError != nil {
		return nil, s.model.provider.opts.ProcessError
	}
	s.tail = append(s.tail, samples...)
	var frames []speech.VADFrame
	for len(s.tail) >= s.window {
		window := s.tail[:s.window]
		start := s.processed
		speechFlag, prob := s.evaluate(window, s.windowIndex)
		s.windowIndex++
		speechFlag = s.applyHysteresis(speechFlag, prob)
		s.processed += int64(s.window)
		frame := speech.VADFrame{
			StartSample: start,
			NumSamples:  s.window,
			Speech:      speechFlag,
		}
		if s.mode == VADFrameProbability {
			p := prob
			frame.Probability = &p
		}
		frames = append(frames, frame)
		remaining := copy(s.tail, s.tail[s.window:])
		s.tail = s.tail[:remaining]
	}
	return frames, nil
}

// Feed appends samples to the detector. It is only supported when the
// provider segments natively.
func (s *VADSession) Feed(ctx context.Context, samples []float32) error {
	if s.closed {
		return s.notReady("Feed")
	}
	if s.mode != VADNative {
		return speech.ErrUnsupported
	}
	if s.model.provider.opts.FeedError != nil {
		return s.model.provider.opts.FeedError
	}
	// The bound is on the audio the session still holds: the samples of an
	// incomplete window plus the samples covered by segments the caller has
	// not read yet. Audio that has been read back as segments is gone.
	limit := int64(maxFeedSeconds * s.rate)
	held := int64(len(s.fed)-s.fedUsed) + s.readySamples + int64(len(samples))
	if held > limit {
		return speech.NewError(speech.CodeBackpressure, "mock vad session buffered more than %d samples", limit)
	}
	s.fed = append(s.fed, samples...)
	for len(s.fed)-s.fedUsed >= s.window {
		window := s.fed[s.fedUsed : s.fedUsed+s.window]
		start := s.processed
		speechFlag, prob := s.evaluate(window, s.windowIndex)
		s.windowIndex++
		speechFlag = s.applyHysteresis(speechFlag, prob)
		s.processed += int64(s.window)
		s.applyWindow(start, s.window, speechFlag)
		s.fedUsed += s.window
	}
	if s.fedUsed > 0 {
		n := copy(s.fed, s.fed[s.fedUsed:])
		s.fed = s.fed[:n]
		s.fedUsed = 0
	}
	return nil
}

// NextSegment returns the next closed segment. It never blocks: it returns
// vad.ErrNoSegment while no segment is closed yet and io.EOF once the input
// ended and no segment remains.
func (s *VADSession) NextSegment(ctx context.Context) (speech.VADSegment, error) {
	if s.closed {
		return speech.VADSegment{}, s.notReady("NextSegment")
	}
	if s.mode != VADNative {
		return speech.VADSegment{}, speech.ErrUnsupported
	}
	if s.model.provider.opts.NextSegmentError != nil {
		return speech.VADSegment{}, s.model.provider.opts.NextSegmentError
	}
	if s.script != nil {
		if s.scriptIndex < len(s.script) {
			seg := s.script[s.scriptIndex]
			s.scriptIndex++
			return seg, nil
		}
		if s.flushed {
			return speech.VADSegment{}, io.EOF
		}
		return speech.VADSegment{}, vad.ErrNoSegment
	}
	if len(s.ready) > 0 {
		seg := s.ready[0]
		s.ready = s.ready[1:]
		s.readySamples -= seg.EndSample - seg.StartSample
		return seg, nil
	}
	if s.flushed {
		return speech.VADSegment{}, io.EOF
	}
	return speech.VADSegment{}, vad.ErrNoSegment
}

// Flush signals that no more audio will be fed. It is idempotent.
func (s *VADSession) Flush(ctx context.Context) error {
	if s.closed {
		return s.notReady("Flush")
	}
	if s.mode != VADNative {
		return speech.ErrUnsupported
	}
	if s.flushed {
		return nil
	}
	s.flushed = true
	if !s.runActive {
		return nil
	}
	if s.runSpeech {
		s.closePendingSpeech()
		return nil
	}
	// A trailing silence run closes the speech segment when it is long
	// enough and is reported as a silence span otherwise.
	s.checkSilence(s.runEnd)
	if s.silenceSegOpen {
		s.pushReady(speech.VADSegment{
			StartSample: s.silenceRunStart,
			EndSample:   s.runEnd,
			Speech:      false,
		})
		s.silenceSegOpen = false
		return nil
	}
	s.closePendingSpeech()
	return nil
}

// Reset clears the detection state and the sample counter.
func (s *VADSession) Reset() error {
	if s.closed {
		return s.notReady("Reset")
	}
	s.tail = nil
	s.fed = nil
	s.fedUsed = 0
	s.processed = 0
	s.windowIndex = 0
	s.inSpeech = false
	s.ready = nil
	s.readySamples = 0
	s.runActive = false
	s.runSpeech = false
	s.runEnd = 0
	s.pendingSpeech = nil
	s.silenceRunStart = 0
	s.silenceSegOpen = false
	s.scriptIndex = 0
	s.flushed = false
	return nil
}

// Close releases the session. It is idempotent.
func (s *VADSession) Close() error {
	s.closed = true
	if s.model.provider.opts.CloseError != nil {
		return s.model.provider.opts.CloseError
	}
	return nil
}

// notReady returns the error reported by a closed model.
func (s *VADSession) notReady(op string) error {
	return speech.NewError(speech.CodeModelNotReady, "mock vad session is closed: %s", op)
}

// evaluate returns the speech flag and probability of one window.
func (s *VADSession) evaluate(window []float32, index int) (bool, float32) {
	opts := s.model.provider.opts
	if len(opts.Script) > 0 {
		i := index
		if i >= len(opts.Script) {
			i = len(opts.Script) - 1
		}
		if opts.Script[i] {
			return true, 1.0
		}
		return false, 0.0
	}
	if opts.SpeechFunc != nil {
		return opts.SpeechFunc(window)
	}
	return defaultSpeechFunc(window)
}

// applyHysteresis turns the window probability into a speech flag. A speech
// run starts above the enter threshold and continues while the probability
// stays above the exit threshold. In speech detection mode the flag of the
// window is authoritative.
func (s *VADSession) applyHysteresis(speechFlag bool, prob float32) bool {
	if s.mode == VADSpeechDetection {
		s.inSpeech = speechFlag
		return speechFlag
	}
	var out bool
	if s.inSpeech {
		out = prob >= s.exit
	} else {
		out = prob >= s.enter
	}
	s.inSpeech = out
	return out
}

// applyWindow folds one window into the segment derivation of a native
// session. Consecutive speech windows are merged into one segment and a
// silence run that reaches SilenceEnd closes the current speech segment.
func (s *VADSession) applyWindow(start int64, n int, speechFlag bool) {
	end := start + int64(n)
	if !s.runActive {
		s.runActive = true
		s.runSpeech = speechFlag
		s.runEnd = end
		if speechFlag {
			s.pendingSpeech = &speech.VADSegment{StartSample: start, EndSample: end, Speech: true}
		} else {
			s.silenceRunStart = start
			s.checkSilence(end)
		}
		return
	}
	if speechFlag == s.runSpeech {
		s.runEnd = end
		if speechFlag {
			s.pendingSpeech.EndSample = end
		} else {
			s.checkSilence(end)
		}
		return
	}
	if s.runSpeech {
		// The speech run ended, a silence run starts.
		s.silenceRunStart = start
		s.runSpeech = false
		s.runEnd = end
		s.checkSilence(end)
		return
	}
	// The silence run ended, a speech run starts.
	if s.silenceSegOpen {
		s.pushReady(speech.VADSegment{
			StartSample: s.silenceRunStart,
			EndSample:   s.runEnd,
			Speech:      false,
		})
		s.silenceSegOpen = false
	}
	s.runSpeech = true
	s.runEnd = end
	if s.pendingSpeech != nil {
		s.pendingSpeech.EndSample = end
	} else {
		s.pendingSpeech = &speech.VADSegment{StartSample: start, EndSample: end, Speech: true}
	}
}

// checkSilence closes the pending speech segment when the running silence
// reached SilenceEnd.
func (s *VADSession) checkSilence(end int64) {
	if s.silenceSegOpen {
		return
	}
	if end-s.silenceRunStart < s.silenceSamples {
		return
	}
	s.closePendingSpeech()
	s.silenceSegOpen = true
}

// closePendingSpeech reports the open speech segment.
func (s *VADSession) closePendingSpeech() {
	if s.pendingSpeech == nil {
		return
	}
	s.pushReady(*s.pendingSpeech)
	s.pendingSpeech = nil
}

// pushReady queues a closed segment for NextSegment.
func (s *VADSession) pushReady(seg speech.VADSegment) {
	s.ready = append(s.ready, seg)
	s.readySamples += seg.EndSample - seg.StartSample
}

// defaultSpeechFunc is the energy based window evaluation: the root mean
// square above 0.02 counts as speech and the probability is the root mean
// square scaled by ten and capped at one.
func defaultSpeechFunc(window []float32) (bool, float32) {
	if len(window) == 0 {
		return false, 0
	}
	var sum float64
	for _, v := range window {
		sum += float64(v) * float64(v)
	}
	rms := math.Sqrt(sum / float64(len(window)))
	prob := rms * 10
	if prob > 1 {
		prob = 1
	}
	return rms > 0.02, float32(prob)
}
