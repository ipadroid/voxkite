package mock

import (
	"context"
	"fmt"
	"math"
	"reflect"
	"sync/atomic"
	"time"

	"github.com/ipadroid/voxkite/internal/clock"
	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// ASROptions configures the mock ASR provider.
type ASROptions struct {
	// Capabilities is the capability report of the provider. The zero value
	// is replaced by a minimal "asr" / offline capability set.
	Capabilities speech.ModelCapabilities
	// TextFunc produces the transcript of a decode. The call counter starts
	// at 1 and counts every Decode of the model. A nil TextFunc uses the
	// default text function.
	TextFunc func(buf speech.AudioBuffer, call int) string
	// Language is reported as the language of every decoded segment.
	Language string
	// Delay is waited out on the injected clock before every decode.
	Delay time.Duration
	// DecodeErrors scripts the decode failures: the i-th decode returns
	// DecodeErrors[i] when it is not nil. Once the script is exhausted every
	// decode succeeds.
	DecodeErrors []error
	// LoadError is returned by Load when it is not nil.
	LoadError error
	// StreamResults scripts the results of a streaming decoder. When it is
	// empty the model does not support streaming.
	StreamResults [][]asr.SegmentResult
}

// ASRProvider is a deterministic mock ASR provider. It never touches the
// network, never loads a model and never reads the wall clock.
type ASRProvider struct {
	opts      ASROptions
	clk       clock.Clock
	loadCalls atomic.Int64
}

// ASRModel is a loaded mock recognition model.
type ASRModel struct {
	provider       *ASRProvider
	decodeCalls    atomic.Int64
	newStreamCalls atomic.Int64
	closeCalls     atomic.Int64
	closed         atomic.Bool
}

// ASRStream is a mock incremental decoder driven by ASROptions.StreamResults.
type ASRStream struct {
	model  *ASRModel
	groups [][]asr.SegmentResult
	next   int
	closed bool
}

// NewASRProvider returns a mock ASR provider backed by the production clock.
func NewASRProvider(opts ASROptions) *ASRProvider {
	return NewASRProviderWithClock(opts, clock.New())
}

// NewASRProviderWithClock returns a mock ASR provider that uses clk for its
// delays. Tests inject a FakeClock to make the delays deterministic.
func NewASRProviderWithClock(opts ASROptions, clk clock.Clock) *ASRProvider {
	return &ASRProvider{opts: opts, clk: clk}
}

// Name returns the provider id.
func (p *ASRProvider) Name() string { return "mock" }

// Capabilities reports the capabilities of the mock models.
func (p *ASRProvider) Capabilities() speech.ModelCapabilities {
	caps := p.opts.Capabilities
	if reflect.DeepEqual(caps, speech.ModelCapabilities{}) {
		caps = speech.ModelCapabilities{Task: "asr", Streaming: speech.StreamingOffline}
	}
	return caps
}

// Load returns a mock model. It fails with LoadError when one is configured.
func (p *ASRProvider) Load(ctx context.Context, spec speech.ModelSpec) (asr.ASRModel, error) {
	p.loadCalls.Add(1)
	if p.opts.LoadError != nil {
		return nil, p.opts.LoadError
	}
	return &ASRModel{provider: p}, nil
}

// LoadCalls returns the number of Load calls.
func (p *ASRProvider) LoadCalls() int64 { return p.loadCalls.Load() }

// Decode recognises one buffer. The buffer is treated as read-only.
func (m *ASRModel) Decode(ctx context.Context, buf speech.AudioBuffer, opts asr.DecodeOptions) (asr.SegmentResult, error) {
	if m.Closed() {
		return asr.SegmentResult{}, speech.NewError(speech.CodeModelNotReady, "mock asr model is closed")
	}
	call := m.decodeCalls.Add(1)
	if m.provider.opts.Delay > 0 {
		if err := m.provider.clk.Sleep(ctx, m.provider.opts.Delay); err != nil {
			return asr.SegmentResult{}, err
		}
	}
	if idx := int(call) - 1; idx < len(m.provider.opts.DecodeErrors) {
		if err := m.provider.opts.DecodeErrors[idx]; err != nil {
			return asr.SegmentResult{}, err
		}
	}
	if len(buf.Samples) == 0 {
		return asr.SegmentResult{
			Text:        "",
			Language:    m.provider.opts.Language,
			StartSample: buf.StartSample,
			EndSample:   buf.StartSample,
		}, nil
	}
	text := m.text(buf, int(call))
	return asr.SegmentResult{
		Text:        text,
		Language:    m.provider.opts.Language,
		StartSample: buf.StartSample,
		EndSample:   buf.StartSample + int64(len(buf.Samples)),
	}, nil
}

// text returns the transcript of a decode.
func (m *ASRModel) text(buf speech.AudioBuffer, call int) string {
	if m.provider.opts.TextFunc != nil {
		return m.provider.opts.TextFunc(buf, call)
	}
	return fmt.Sprintf("seg-%d-%08x", call, Checksum(buf.Samples))
}

// NewStream opens a scripted decoder. It returns speech.ErrUnsupported when
// the provider has no scripted stream results.
func (m *ASRModel) NewStream(ctx context.Context, opts asr.DecodeOptions) (asr.ASRStream, error) {
	m.newStreamCalls.Add(1)
	if len(m.provider.opts.StreamResults) == 0 {
		return nil, speech.ErrUnsupported
	}
	return &ASRStream{model: m, groups: m.provider.opts.StreamResults}, nil
}

// Close releases the model. It is idempotent.
func (m *ASRModel) Close() error {
	m.closeCalls.Add(1)
	m.closed.Store(true)
	return nil
}

// DecodeCalls returns the number of Decode calls.
func (m *ASRModel) DecodeCalls() int64 { return m.decodeCalls.Load() }

// NewStreamCalls returns the number of NewStream calls.
func (m *ASRModel) NewStreamCalls() int64 { return m.newStreamCalls.Load() }

// CloseCalls returns the number of Close calls.
func (m *ASRModel) CloseCalls() int64 { return m.closeCalls.Load() }

// Closed reports whether the model was closed.
func (m *ASRModel) Closed() bool { return m.closed.Load() }

// Feed accepts audio for the stream. The scripted results do not depend on
// the audio, so the buffer is only counted.
func (s *ASRStream) Feed(ctx context.Context, buf speech.AudioBuffer) error {
	if s.closed {
		return speech.NewError(speech.CodeModelNotReady, "mock asr stream is closed")
	}
	return nil
}

// DecodeAvailable returns the next scripted group of results. It returns an
// empty slice once the script is exhausted.
func (s *ASRStream) DecodeAvailable(ctx context.Context) ([]asr.SegmentResult, error) {
	if s.closed {
		return nil, speech.NewError(speech.CodeModelNotReady, "mock asr stream is closed")
	}
	if s.next >= len(s.groups) {
		return []asr.SegmentResult{}, nil
	}
	group := s.groups[s.next]
	s.next++
	return group, nil
}

// Finish returns the last scripted result. It returns the zero result when
// the script holds no result at all.
func (s *ASRStream) Finish(ctx context.Context) (asr.SegmentResult, error) {
	if s.closed {
		return asr.SegmentResult{}, speech.NewError(speech.CodeModelNotReady, "mock asr stream is closed")
	}
	last := s.groups[len(s.groups)-1]
	if len(last) == 0 {
		return asr.SegmentResult{}, nil
	}
	return last[len(last)-1], nil
}

// Close releases the stream. It is idempotent.
func (s *ASRStream) Close() error {
	s.closed = true
	return nil
}

// Checksum returns the FNV-1a 32 bit hash of the samples. Every sample
// contributes its IEEE-754 bit pattern in little-endian byte order.
func Checksum(samples []float32) uint32 {
	const (
		offsetBasis = uint32(2166136261)
		prime       = uint32(16777619)
	)
	h := offsetBasis
	for _, s := range samples {
		bits := math.Float32bits(s)
		h ^= uint32(byte(bits))
		h *= prime
		h ^= uint32(byte(bits >> 8))
		h *= prime
		h ^= uint32(byte(bits >> 16))
		h *= prime
		h ^= uint32(byte(bits >> 24))
		h *= prime
	}
	return h
}
