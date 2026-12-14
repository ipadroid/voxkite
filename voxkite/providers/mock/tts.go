package mock

import (
	"context"
	"encoding/binary"
	"io"
	"math"
	"reflect"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ipadroid/voxkite/internal/clock"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/pkg/tts"
)

// Default values of the mock TTS provider.
const (
	defaultTTSSampleRate      = 16000
	defaultTTSMaxFrameSamples = 1600
	// samplesPerRune is the number of samples the mock produces per rune of
	// the synthesised text.
	samplesPerRune = 100
)

// TTSOptions configures the mock TTS provider.
type TTSOptions struct {
	// SampleRate is the rate of the synthesised audio. It defaults to
	// 16000.
	SampleRate int
	// MaxFrameSamples is the number of samples per audio frame. It defaults
	// to 1600.
	MaxFrameSamples int
	// Voices lists the accepted voices. When it is empty every non-empty
	// voice is accepted.
	Voices []speech.Voice
	// Capabilities is the capability report of the provider. The zero value
	// is replaced by a minimal "tts" / offline capability set.
	Capabilities speech.ModelCapabilities
	// Delay is waited out on the injected clock before every synthesis.
	Delay time.Duration
	// SynthError is returned by Synthesize when it is not nil.
	SynthError error
}

// TTSProvider is a deterministic mock TTS provider.
type TTSProvider struct {
	opts TTSOptions
	clk  clock.Clock
}

// TTSModel is a loaded mock synthesis model.
type TTSModel struct {
	provider   *TTSProvider
	synthCalls atomic.Int64
	closeCalls atomic.Int64
	closed     atomic.Bool
}

// TTSStream is the audio stream of a mock synthesis.
type TTSStream struct {
	mu       sync.Mutex
	format   speech.AudioFormat
	samples  []float32
	frameLen int
	next     int
	closed   bool
}

// NewTTSProvider returns a mock TTS provider backed by the production clock.
func NewTTSProvider(opts TTSOptions) *TTSProvider {
	return NewTTSProviderWithClock(opts, clock.New())
}

// NewTTSProviderWithClock returns a mock TTS provider that uses clk for its
// delays.
func NewTTSProviderWithClock(opts TTSOptions, clk clock.Clock) *TTSProvider {
	return &TTSProvider{opts: opts, clk: clk}
}

// Name returns the provider id.
func (p *TTSProvider) Name() string { return "mock" }

// Capabilities reports the capabilities of the mock models.
func (p *TTSProvider) Capabilities() speech.ModelCapabilities {
	caps := p.opts.Capabilities
	if reflect.DeepEqual(caps, speech.ModelCapabilities{}) {
		caps = speech.ModelCapabilities{
			Task:        "tts",
			Streaming:   speech.StreamingOffline,
			SampleRates: []int{p.sampleRate()},
			Voices:      p.opts.Voices,
		}
	}
	return caps
}

// sampleRate returns the configured sample rate.
func (p *TTSProvider) sampleRate() int {
	if p.opts.SampleRate > 0 {
		return p.opts.SampleRate
	}
	return defaultTTSSampleRate
}

// maxFrameSamples returns the configured frame size.
func (p *TTSProvider) maxFrameSamples() int {
	if p.opts.MaxFrameSamples > 0 {
		return p.opts.MaxFrameSamples
	}
	return defaultTTSMaxFrameSamples
}

// Load returns a mock model.
func (p *TTSProvider) Load(ctx context.Context, spec speech.ModelSpec) (tts.TTSModel, error) {
	return &TTSModel{provider: p}, nil
}

// Synthesize starts the deterministic synthesis of the requested text.
func (m *TTSModel) Synthesize(ctx context.Context, req speech.SynthesizeRequest) (speech.AudioStream, error) {
	if m.closed.Load() {
		return nil, speech.NewError(speech.CodeModelNotReady, "mock tts model is closed")
	}
	m.synthCalls.Add(1)
	if m.provider.opts.SynthError != nil {
		return nil, m.provider.opts.SynthError
	}
	if m.provider.opts.Delay > 0 {
		if err := m.provider.clk.Sleep(ctx, m.provider.opts.Delay); err != nil {
			return nil, err
		}
	}
	if req.Text == "" {
		return nil, speech.NewError(speech.CodeInvalidArgument, "mock tts needs a non-empty text")
	}
	if err := m.provider.checkVoice(req.Voice); err != nil {
		return nil, err
	}
	if req.Format.Encoding != speech.EncodingPCM16 || req.Format.Channels != 1 {
		return nil, speech.NewError(speech.CodeUnsupported, "mock tts only produces pcm_s16le mono audio")
	}
	return &TTSStream{
		format:   speech.AudioFormat{Encoding: speech.EncodingPCM16, SampleRate: m.provider.sampleRate(), Channels: 1},
		samples:  mockSamples(req.Text),
		frameLen: m.provider.maxFrameSamples(),
	}, nil
}

// checkVoice validates the requested voice against the configured voices.
func (p *TTSProvider) checkVoice(voice string) error {
	if len(p.opts.Voices) == 0 {
		if voice == "" {
			return speech.NewError(speech.CodeUnsupported, "mock tts needs a voice")
		}
		return nil
	}
	for _, v := range p.opts.Voices {
		if v.ID == voice {
			return nil
		}
	}
	return speech.NewError(speech.CodeUnsupported, "mock tts does not know the voice %q", voice)
}

// Close releases the model. It is idempotent.
func (m *TTSModel) Close() error {
	m.closeCalls.Add(1)
	m.closed.Store(true)
	return nil
}

// SynthCalls returns the number of Synthesize calls.
func (m *TTSModel) SynthCalls() int64 { return m.synthCalls.Load() }

// CloseCalls returns the number of Close calls.
func (m *TTSModel) CloseCalls() int64 { return m.closeCalls.Load() }

// ReadFrame returns the next audio frame. It returns io.EOF when the
// synthesis is complete.
func (s *TTSStream) ReadFrame(ctx context.Context) (speech.AudioFrame, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return speech.AudioFrame{}, speech.NewError(speech.CodeCanceled, "mock tts stream is closed")
	}
	start := s.next * s.frameLen
	if start >= len(s.samples) {
		return speech.AudioFrame{}, io.EOF
	}
	end := start + s.frameLen
	if end > len(s.samples) {
		end = len(s.samples)
	}
	data := make([]byte, 2*(end-start))
	for i := start; i < end; i++ {
		binary.LittleEndian.PutUint16(data[2*(i-start):], uint16(pcm16(s.samples[i])))
	}
	s.next++
	return speech.AudioFrame{Format: s.format, Data: data, StartSample: int64(start)}, nil
}

// Format returns the format of every frame.
func (s *TTSStream) Format() speech.AudioFormat { return s.format }

// Close releases the stream. It is idempotent.
func (s *TTSStream) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	return nil
}

// mockSamples returns the deterministic samples of a text: every rune
// contributes 100 samples and the i-th sample is
// float32((i%256)-128) / 128 * 0.1.
func mockSamples(text string) []float32 {
	n := len([]rune(text)) * samplesPerRune
	samples := make([]float32, n)
	for i := 0; i < n; i++ {
		samples[i] = float32((i%256)-128) / 128 * 0.1
	}
	return samples
}

// pcm16 converts a sample to a 16 bit integer.
func pcm16(v float32) int16 {
	f := float64(v)
	if f > 1 {
		f = 1
	}
	if f < -1 {
		f = -1
	}
	return int16(math.Round(f * 32767))
}
