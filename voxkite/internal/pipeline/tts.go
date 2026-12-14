package pipeline

import (
	"context"
	"errors"
	"io"
	"reflect"
	"sync"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// maxTokenSplitRetries bounds how often one segment may be re-split to satisfy
// the per-chunk token limit.
const maxTokenSplitRetries = 8

// SynthesisLimits describes the provider limits the pipeline must respect.
//
// MaxInputBytes is the largest request text accepted in one call.
// MaxChunkBytes is the largest text sent to the provider in one synthesis
// request. MaxChunkTokens is the largest token count of one provider request;
// 0 disables the token check.
type SynthesisLimits struct {
	MaxInputBytes  int
	MaxChunkBytes  int
	MaxChunkTokens int // 0 means no token check
}

// TokenCounter counts the tokens of a text for one provider request.
type TokenCounter interface {
	CountTokens(ctx context.Context, text string) (int, error)
}

// ChunkSynthesizer is the provider side of the pipeline. It is a loaded
// model: the pipeline never loads or closes it, it only starts one synthesis
// stream per chunk.
type ChunkSynthesizer interface {
	Synthesize(ctx context.Context, req speech.SynthesizeRequest) (speech.AudioStream, error)
}

// SynthesisOptions configures the chunked synthesis.
type SynthesisOptions struct {
	Limits       SynthesisLimits
	TokenCounter TokenCounter
	// GapSamples is the number of silent samples inserted between two
	// adjacent chunks. No silence is inserted before the first chunk or after
	// the last one.
	GapSamples int
	// FrameSamples is the number of samples per silence frame. The last
	// silence frame of a gap may be shorter.
	FrameSamples int
	// Gap optionally resolves the number of silent samples from the output
	// format of the first chunk. It is called once, when the first chunk ends
	// and a gap is due, so a caller that only knows the gap in milliseconds
	// can express it. When it is set, GapSamples must be zero; a negative
	// result fails the stream with INVALID_ARGUMENT.
	Gap func(format speech.AudioFormat) int
}

// SynthesizeChunked synthesizes a long text as a sequence of provider
// requests and returns a single audio stream.
//
// The text is split with SplitSynthesisText and, when a token limit is
// configured, re-split until every chunk fits the limit. Chunks are
// synthesized strictly in order: the request for chunk i+1 is only issued
// after the stream of chunk i reached io.EOF, and at most one provider stream
// is open at a time. No goroutine is started and the audio of a chunk is
// never buffered in full.
func SynthesizeChunked(ctx context.Context, model ChunkSynthesizer, req speech.SynthesizeRequest, opts SynthesisOptions) (speech.AudioStream, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if nilChunkSynthesizer(model) {
		return nil, speech.NewError(speech.CodeInvalidArgument, "a synthesizer is required")
	}
	limits := opts.Limits
	switch {
	case limits.MaxInputBytes <= 0:
		return nil, speech.NewError(speech.CodeInvalidArgument, "MaxInputBytes must be positive")
	case limits.MaxChunkBytes <= 0:
		return nil, speech.NewError(speech.CodeInvalidArgument, "MaxChunkBytes must be positive")
	case limits.MaxChunkBytes > limits.MaxInputBytes:
		return nil, speech.NewError(speech.CodeInvalidArgument, "MaxChunkBytes must not exceed MaxInputBytes")
	case limits.MaxChunkTokens < 0:
		return nil, speech.NewError(speech.CodeInvalidArgument, "MaxChunkTokens must not be negative")
	case opts.GapSamples < 0:
		return nil, speech.NewError(speech.CodeInvalidArgument, "GapSamples must not be negative")
	case opts.GapSamples > 0 && opts.FrameSamples <= 0:
		return nil, speech.NewError(speech.CodeInvalidArgument, "FrameSamples must be positive when GapSamples is used")
	case opts.Gap != nil && opts.FrameSamples <= 0:
		return nil, speech.NewError(speech.CodeInvalidArgument, "FrameSamples must be positive when Gap is used")
	case opts.Gap != nil && opts.GapSamples != 0:
		return nil, speech.NewError(speech.CodeInvalidArgument, "GapSamples must be zero when Gap is used")
	case limits.MaxChunkTokens > 0 && opts.TokenCounter == nil:
		return nil, speech.NewError(speech.CodeInvalidArgument, "a token counter is required when MaxChunkTokens is set")
	}
	chunks, err := SplitSynthesisText(req.Text, limits.MaxInputBytes, limits.MaxChunkBytes)
	if err != nil {
		return nil, err
	}
	if limits.MaxChunkTokens > 0 {
		chunks, err = enforceChunkTokens(ctx, opts.TokenCounter, chunks, limits.MaxChunkTokens)
		if err != nil {
			return nil, err
		}
	}
	if wantsGap(opts) && req.Format.Encoding != "" && !isPCM16Mono(req.Format) {
		return nil, speech.NewError(speech.CodeUnsupported, "gap silence requires a PCM16 mono output format")
	}
	return &chunkedStream{
		baseCtx: ctx,
		model:   model,
		req:     req,
		opts:    opts,
		chunks:  chunks,
	}, nil
}

// nilChunkSynthesizer reports whether model is nil or a nil pointer held in
// the interface.
func nilChunkSynthesizer(model ChunkSynthesizer) bool {
	if model == nil {
		return true
	}
	v := reflect.ValueOf(model)
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan, reflect.UnsafePointer:
		return v.IsNil()
	default:
		return false
	}
}

// isPCM16Mono reports whether f can carry a silence frame.
func isPCM16Mono(f speech.AudioFormat) bool {
	return f.Encoding == speech.EncodingPCM16 && f.Channels == 1
}

// wantsGap reports whether the options ask for silence between chunks.
func wantsGap(opts SynthesisOptions) bool {
	return opts.GapSamples > 0 || opts.Gap != nil
}

// enforceChunkTokens re-splits the chunks until every chunk fits the token
// limit.
func enforceChunkTokens(ctx context.Context, counter TokenCounter, chunks []string, limit int) ([]string, error) {
	out := make([]string, 0, len(chunks))
	for _, chunk := range chunks {
		retries := 0
		parts, err := splitChunkByTokens(ctx, counter, chunk, limit, &retries)
		if err != nil {
			return nil, err
		}
		out = append(out, parts...)
	}
	return out, nil
}

// splitChunkByTokens returns the parts of text that fit the token limit. A
// part that exceeds the limit is re-split with a halved byte budget. The
// error never carries the text.
func splitChunkByTokens(ctx context.Context, counter TokenCounter, text string, limit int, retries *int) ([]string, error) {
	tokens, err := counter.CountTokens(ctx, text)
	if err != nil {
		return nil, err
	}
	if tokens <= limit {
		return []string{text}, nil
	}
	if *retries >= maxTokenSplitRetries {
		return nil, speech.NewError(speech.CodeResourceExhausted, "chunk token limit cannot be satisfied")
	}
	*retries++
	budget := len(text) / 2
	if budget < 1 {
		return nil, speech.NewError(speech.CodeResourceExhausted, "chunk token limit cannot be satisfied")
	}
	parts, err := SplitSynthesisText(text, len(text), budget)
	if err != nil || len(parts) <= 1 {
		return nil, speech.NewError(speech.CodeResourceExhausted, "chunk token limit cannot be satisfied")
	}
	var out []string
	for _, part := range parts {
		sub, err := splitChunkByTokens(ctx, counter, part, limit, retries)
		if err != nil {
			return nil, err
		}
		out = append(out, sub...)
	}
	return out, nil
}

// chunkedStream is the single audio stream of a chunked synthesis.
type chunkedStream struct {
	// readMu serializes the readers, so only one provider stream is open.
	readMu sync.Mutex
	// mu protects the state below.
	mu sync.Mutex

	baseCtx context.Context
	model   ChunkSynthesizer
	req     speech.SynthesizeRequest
	opts    SynthesisOptions
	chunks  []string

	idx        int
	cur        speech.AudioStream
	format     speech.AudioFormat
	haveFormat bool
	outSamples int64
	gapLeft    int
	closed     bool
	err        error
}

func (s *chunkedStream) effectiveCtx(ctx context.Context) context.Context {
	if ctx != nil {
		return ctx
	}
	return s.baseCtx
}

// canceledError reports a cancellation of either the call context or the
// context the stream was created with.
func (s *chunkedStream) canceledError(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return speech.NewError(speech.CodeCanceled, "synthesis canceled")
	}
	if s.baseCtx != nil && s.baseCtx.Err() != nil {
		return speech.NewError(speech.CodeCanceled, "synthesis canceled")
	}
	return nil
}

// Format returns the format of the first chunk stream.
func (s *chunkedStream) Format() speech.AudioFormat {
	s.readMu.Lock()
	defer s.readMu.Unlock()
	s.mu.Lock()
	if s.haveFormat || s.closed {
		format := s.format
		s.mu.Unlock()
		return format
	}
	s.mu.Unlock()
	if err := s.canceledError(s.effectiveCtx(nil)); err != nil {
		s.mu.Lock()
		if !s.closed && s.err == nil {
			s.err = err
		}
		s.mu.Unlock()
		return speech.AudioFormat{}
	}
	stream, err := s.model.Synthesize(s.effectiveCtx(nil), s.chunkRequest(0))
	if err != nil {
		s.mu.Lock()
		if !s.closed && s.err == nil {
			s.err = err
		}
		s.mu.Unlock()
		return speech.AudioFormat{}
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		_ = stream.Close()
		return speech.AudioFormat{}
	}
	if err := s.installStreamLocked(stream); err != nil {
		s.err = err
		s.mu.Unlock()
		return speech.AudioFormat{}
	}
	format := s.format
	s.mu.Unlock()
	return format
}

// ReadFrame returns the next frame of the concatenated synthesis.
func (s *chunkedStream) ReadFrame(ctx context.Context) (speech.AudioFrame, error) {
	s.readMu.Lock()
	defer s.readMu.Unlock()
	eff := s.effectiveCtx(ctx)
	for {
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return speech.AudioFrame{}, io.EOF
		}
		if s.err != nil {
			err := s.err
			s.mu.Unlock()
			return speech.AudioFrame{}, err
		}
		if err := s.canceledError(eff); err != nil {
			s.err = err
			s.closeCurLocked()
			s.mu.Unlock()
			return speech.AudioFrame{}, err
		}
		if s.gapLeft > 0 {
			frame, err := s.nextGapFrameLocked()
			if err != nil {
				s.err = err
			}
			s.mu.Unlock()
			return frame, err
		}
		cur := s.cur
		s.mu.Unlock()

		if cur == nil {
			s.mu.Lock()
			idx := s.idx
			s.mu.Unlock()
			if idx >= len(s.chunks) {
				return speech.AudioFrame{}, io.EOF
			}
			stream, err := s.model.Synthesize(eff, s.chunkRequest(idx))
			if err != nil {
				s.mu.Lock()
				if s.closed {
					s.mu.Unlock()
					return speech.AudioFrame{}, io.EOF
				}
				s.err = err
				s.mu.Unlock()
				return speech.AudioFrame{}, err
			}
			s.mu.Lock()
			if s.closed {
				s.mu.Unlock()
				_ = stream.Close()
				return speech.AudioFrame{}, io.EOF
			}
			if err := s.installStreamLocked(stream); err != nil {
				s.err = err
				s.mu.Unlock()
				return speech.AudioFrame{}, err
			}
			cur = s.cur
			s.mu.Unlock()
		}

		frame, err := cur.ReadFrame(eff)
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return speech.AudioFrame{}, io.EOF
		}
		if err != nil {
			if cerr := s.canceledError(eff); cerr != nil {
				s.err = cerr
				s.closeCurLocked()
				s.mu.Unlock()
				return speech.AudioFrame{}, cerr
			}
			if errors.Is(err, io.EOF) {
				s.closeCurLocked()
				if s.idx+1 < len(s.chunks) {
					s.idx++
					gap := s.opts.GapSamples
					if s.opts.Gap != nil {
						gap = s.opts.Gap(s.format)
					}
					if gap < 0 {
						s.err = speech.NewError(speech.CodeInvalidArgument, "the gap must not be negative")
						s.mu.Unlock()
						return speech.AudioFrame{}, s.err
					}
					s.gapLeft = gap
					s.mu.Unlock()
					continue
				}
				s.idx = len(s.chunks)
				s.mu.Unlock()
				return speech.AudioFrame{}, io.EOF
			}
			s.err = err
			s.closeCurLocked()
			s.mu.Unlock()
			return speech.AudioFrame{}, err
		}
		if cerr := s.canceledError(eff); cerr != nil {
			s.err = cerr
			s.closeCurLocked()
			s.mu.Unlock()
			return speech.AudioFrame{}, cerr
		}
		frame.StartSample = s.outSamples
		s.outSamples += s.samplesInFrameLocked(frame)
		s.mu.Unlock()
		return frame, nil
	}
}

// Close releases the stream and the open provider stream. It is idempotent.
func (s *chunkedStream) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	s.closeCurLocked()
	return nil
}

// chunkRequest builds the provider request of one chunk. Only the text
// differs from the original request.
func (s *chunkedStream) chunkRequest(idx int) speech.SynthesizeRequest {
	req := s.req
	req.Text = s.chunks[idx]
	return req
}

// installStreamLocked validates the format of a provider stream and keeps it
// as the current stream.
func (s *chunkedStream) installStreamLocked(stream speech.AudioStream) error {
	if stream == nil {
		return speech.NewError(speech.CodeInternal, "provider returned no stream")
	}
	format := stream.Format()
	if !s.haveFormat {
		if wantsGap(s.opts) && !isPCM16Mono(format) {
			_ = stream.Close()
			return speech.NewError(speech.CodeUnsupported, "gap silence requires a PCM16 mono output format")
		}
		s.format = format
		s.haveFormat = true
		s.cur = stream
		return nil
	}
	if format != s.format {
		_ = stream.Close()
		return speech.NewError(speech.CodeInternal, "provider stream format changed between chunks")
	}
	s.cur = stream
	return nil
}

// closeCurLocked closes the open provider stream.
func (s *chunkedStream) closeCurLocked() {
	if s.cur != nil {
		_ = s.cur.Close()
		s.cur = nil
	}
}

// samplesInFrameLocked returns the number of samples of a frame.
func (s *chunkedStream) samplesInFrameLocked(frame speech.AudioFrame) int64 {
	perFrame := s.format.BytesPerFrame()
	if perFrame <= 0 {
		return 0
	}
	return int64(len(frame.Data) / perFrame)
}

// nextGapFrameLocked builds the next silence frame of the gap between two
// chunks.
func (s *chunkedStream) nextGapFrameLocked() (speech.AudioFrame, error) {
	if !isPCM16Mono(s.format) {
		return speech.AudioFrame{}, speech.NewError(speech.CodeUnsupported, "gap silence requires a PCM16 mono output format")
	}
	perFrame := s.format.BytesPerFrame()
	if perFrame <= 0 {
		return speech.AudioFrame{}, speech.NewError(speech.CodeInternal, "invalid output format")
	}
	samples := s.opts.FrameSamples
	if samples > s.gapLeft {
		samples = s.gapLeft
	}
	frame := speech.AudioFrame{
		Format:      s.format,
		Data:        make([]byte, samples*perFrame),
		StartSample: s.outSamples,
	}
	s.outSamples += int64(samples)
	s.gapLeft -= samples
	return frame, nil
}
