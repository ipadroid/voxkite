//go:build native

package sherpa

import (
	"context"
	"io"
	"math"
	"sync"

	"github.com/ipadroid/voxkite/pkg/audio"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/pkg/tts"
	native "github.com/k2-fsa/sherpa-onnx-go/v2/sherpa_onnx"
)

// Local operational limits, not model limits.
const (
	maxTextBytes = 2048
	maxTokens    = 256
	maxSamples   = KokoroSampleRate * 60
	frameSamples = KokoroSampleRate / 10
)

var kokoroFormat = speech.AudioFormat{Encoding: speech.EncodingPCM16, SampleRate: KokoroSampleRate, Channels: 1}

// TTSProvider loads the native Kokoro model.
type TTSProvider struct{ opts TTSOptions }

var _ tts.TTSProvider = (*TTSProvider)(nil)

// NewTTSProvider creates a native provider.
func NewTTSProvider(opts TTSOptions) *TTSProvider { return &TTSProvider{opts: opts} }

// Name returns the provider identifier.
func (*TTSProvider) Name() string { return ProviderName }

// Capabilities reports Kokoro capabilities.
func (*TTSProvider) Capabilities() speech.ModelCapabilities { return kokoroCapabilities() }

// Load validates artifacts and lexicons before opening native resources.
func (p *TTSProvider) Load(ctx context.Context, spec speech.ModelSpec) (tts.TTSModel, error) {
	paths, err := checkKokoroFiles(ctx, spec)
	if err != nil {
		return nil, err
	}
	lex, err := loadKokoroLexicon(ctx, spec.Path)
	if err != nil {
		return nil, err
	}
	h, err := openKokoro(ctx, paths, p.opts)
	if err != nil {
		return nil, err
	}
	return &kokoroModel{h: h, lex: lex}, nil
}

type kokoroModel struct {
	h   *kokoroHandle
	lex *kokoroLexicon
}

func ttsError(code speech.Code) error { return speech.NewError(code, "sherpa: synthesis failed") }

func (m *kokoroModel) Synthesize(ctx context.Context, req speech.SynthesizeRequest) (speech.AudioStream, error) {
	if ctx.Err() != nil {
		return nil, ttsError(speech.CodeCanceled)
	}
	sid := -1
	for i, v := range kokoroVoiceNames {
		if req.Voice == v {
			sid = i
			break
		}
	}
	if sid < 0 || req.Format != kokoroFormat {
		return nil, ttsError(speech.CodeUnsupported)
	}
	speed := req.Speed
	if speed == 0 {
		speed = 1
	}
	if math.IsNaN(speed) || math.IsInf(speed, 0) || speed < 0.5 || speed > 2 {
		return nil, ttsError(speech.CodeInvalidArgument)
	}
	if len(req.Text) > maxTextBytes {
		return nil, ttsError(speech.CodeResourceExhausted)
	}
	if m.lex == nil || m.h == nil {
		return nil, ttsError(speech.CodeModelNotReady)
	}
	tokens, err := m.lex.phonemeTokens(ctx, req.Text)
	if err != nil {
		return nil, err
	}
	if len(tokens) > maxTokens {
		return nil, ttsError(speech.CodeResourceExhausted)
	}
	m.h.mu.Lock()
	if ctx.Err() != nil {
		m.h.mu.Unlock()
		return nil, ttsError(speech.CodeCanceled)
	}
	if m.h.tts == nil {
		m.h.mu.Unlock()
		return nil, ttsError(speech.CodeModelNotReady)
	}
	count := 0
	exceeded := false
	// Native generation runs synchronously and observes cancellation between sentences.
	result := m.h.tts.GenerateWithConfig("", &native.GenerationConfig{Tokens: [][]string{tokens}, Sid: sid, Speed: float32(speed)}, func(samples []float32, _ float32) bool {
		count += len(samples)
		if count > maxSamples {
			exceeded = true
		}
		return !exceeded && ctx.Err() == nil
	})
	m.h.mu.Unlock()
	if ctx.Err() != nil {
		return nil, ttsError(speech.CodeCanceled)
	}
	if exceeded {
		return nil, ttsError(speech.CodeResourceExhausted)
	}
	if result == nil || len(result.Samples) == 0 || result.SampleRate != KokoroSampleRate {
		return nil, ttsError(speech.CodeInternal)
	}
	if len(result.Samples) > maxSamples {
		return nil, ttsError(speech.CodeResourceExhausted)
	}
	pcm, err := audio.Float32ToPCM16(result.Samples, nil)
	if err != nil {
		return nil, ttsError(speech.CodeInternal)
	}
	if ctx.Err() != nil {
		return nil, ttsError(speech.CodeCanceled)
	}
	return &kokoroStream{pcm: pcm}, nil
}

func (m *kokoroModel) Close() error {
	if m.h != nil {
		m.h.Close()
	}
	return nil
}

type kokoroStream struct {
	mu     sync.Mutex
	pcm    []byte
	offset int
	closed bool
}

func (s *kokoroStream) Format() speech.AudioFormat { return kokoroFormat }

func (s *kokoroStream) ReadFrame(ctx context.Context) (speech.AudioFrame, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx.Err() != nil {
		return speech.AudioFrame{}, ttsError(speech.CodeCanceled)
	}
	if s.closed || s.offset >= len(s.pcm) {
		return speech.AudioFrame{}, io.EOF
	}
	end := s.offset + frameSamples*2
	if end > len(s.pcm) {
		end = len(s.pcm)
	}
	start := s.offset
	data := append([]byte(nil), s.pcm[start:end]...)
	s.offset = end
	return speech.AudioFrame{Format: kokoroFormat, Data: data, StartSample: int64(start / 2)}, nil
}

func (s *kokoroStream) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	s.pcm = nil
	return nil
}
