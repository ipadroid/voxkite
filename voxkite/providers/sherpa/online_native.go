//go:build native

package sherpa

import (
	"context"
	"os"
	"sync"

	"github.com/ipadroid/voxkite/pkg/speech"
	native "github.com/k2-fsa/sherpa-onnx-go/v2/sherpa_onnx"
)

type onlinePaths struct{ encoder, decoder, joiner, tokens string }
type onlineNativeStream interface {
	accept([]float32)
	finish()
	close()
}
type onlineNativeRecognizer interface {
	newStream() onlineNativeStream
	close()
	ready(onlineNativeStream) bool
	decode(onlineNativeStream)
	text(onlineNativeStream) (string, error)
	endpoint(onlineNativeStream) bool
	reset(onlineNativeStream)
}
type onlineRecognizer struct {
	mu      sync.Mutex
	native  onlineNativeRecognizer
	streams map[*onlineStream]struct{}
	closed  bool
}
type onlineStream struct {
	owner            *onlineRecognizer
	native           onlineNativeStream
	closed, finished bool
}

func newOnlineRecognizer(ctx context.Context, paths onlinePaths, threads int) (*onlineRecognizer, error) {
	return newOnlineRecognizerWith(ctx, paths, threads, newOnlineBinding)
}
func newOnlineRecognizerWith(ctx context.Context, paths onlinePaths, threads int, factory func(onlinePaths, int) onlineNativeRecognizer) (*onlineRecognizer, error) {
	if ctx.Err() != nil {
		return nil, speech.NewError(speech.CodeCanceled, "sherpa: online model load canceled")
	}
	if threads < 1 {
		return nil, speech.NewError(speech.CodeInvalidArgument, "sherpa: invalid thread count")
	}
	for _, path := range []string{paths.encoder, paths.decoder, paths.joiner, paths.tokens} {
		if path == "" {
			return nil, speech.NewError(speech.CodeInvalidArgument, "sherpa: online model path required")
		}
		info, err := os.Stat(path)
		if err != nil {
			return nil, speech.NewError(speech.CodeModelNotFound, "sherpa: online model file unavailable")
		}
		if !info.Mode().IsRegular() || info.Size() == 0 {
			return nil, speech.NewError(speech.CodeModelNotReady, "sherpa: online model file must be nonempty and regular")
		}
	}
	if ctx.Err() != nil {
		return nil, speech.NewError(speech.CodeCanceled, "sherpa: online model load canceled")
	}
	n := factory(paths, threads)
	if n == nil {
		return nil, speech.NewError(speech.CodeModelNotReady, "sherpa: online model could not be loaded")
	}
	if ctx.Err() != nil {
		n.close()
		return nil, speech.NewError(speech.CodeCanceled, "sherpa: online model load canceled")
	}
	return &onlineRecognizer{native: n, streams: make(map[*onlineStream]struct{})}, nil
}
func (r *onlineRecognizer) newStream() (*onlineStream, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, onlineClosed()
	}
	n := r.native.newStream()
	if n == nil {
		return nil, speech.NewError(speech.CodeInternal, "sherpa: online stream could not be created")
	}
	s := &onlineStream{owner: r, native: n}
	r.streams[s] = struct{}{}
	return s, nil
}
func (r *onlineRecognizer) close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.closed {
		for s := range r.streams {
			s.closeLocked()
		}
		r.native.close()
		r.closed = true
	}
	return nil
}
func onlineClosed() error {
	return speech.NewError(speech.CodeModelNotReady, "sherpa: online stream or recognizer is closed")
}
func (s *onlineStream) closeLocked() {
	if !s.closed {
		s.native.close()
		s.closed = true
		delete(s.owner.streams, s)
	}
}
func (s *onlineStream) close() error {
	s.owner.mu.Lock()
	defer s.owner.mu.Unlock()
	s.closeLocked()
	return nil
}
func (s *onlineStream) accept(samples []float32) error {
	s.owner.mu.Lock()
	defer s.owner.mu.Unlock()
	if s.closed || s.native == nil {
		return onlineClosed()
	}
	if s.finished {
		return speech.NewError(speech.CodeInvalidArgument, "sherpa: online input is finished")
	}
	if len(samples) > 0 {
		s.native.accept(samples)
	}
	return nil
}
func (s *onlineStream) finish() error {
	s.owner.mu.Lock()
	defer s.owner.mu.Unlock()
	if s.closed || s.native == nil {
		return onlineClosed()
	}
	if !s.finished {
		s.native.finish()
		s.finished = true
	}
	return nil
}
func (s *onlineStream) ready() (bool, error) {
	s.owner.mu.Lock()
	defer s.owner.mu.Unlock()
	if s.closed {
		return false, onlineClosed()
	}
	return s.owner.native.ready(s.native), nil
}
func (s *onlineStream) decode() error {
	s.owner.mu.Lock()
	defer s.owner.mu.Unlock()
	if s.closed {
		return onlineClosed()
	}
	if !s.owner.native.ready(s.native) {
		return speech.NewError(speech.CodeModelNotReady, "sherpa: online stream is not ready")
	}
	s.owner.native.decode(s.native)
	return nil
}
func (s *onlineStream) text() (string, error) {
	s.owner.mu.Lock()
	defer s.owner.mu.Unlock()
	if s.closed {
		return "", onlineClosed()
	}
	return s.owner.native.text(s.native)
}
func (s *onlineStream) endpoint() (bool, error) {
	s.owner.mu.Lock()
	defer s.owner.mu.Unlock()
	if s.closed {
		return false, onlineClosed()
	}
	return s.owner.native.endpoint(s.native), nil
}
func (s *onlineStream) reset() error {
	s.owner.mu.Lock()
	defer s.owner.mu.Unlock()
	if s.closed {
		return onlineClosed()
	}
	if s.finished {
		return speech.NewError(speech.CodeInvalidArgument, "sherpa: online input is finished")
	}
	s.owner.native.reset(s.native)
	return nil
}

type onlineBinding struct{ r *native.OnlineRecognizer }
type onlineStreamBinding struct{ s *native.OnlineStream }

func newOnlineBinding(p onlinePaths, threads int) onlineNativeRecognizer {
	c := &native.OnlineRecognizerConfig{}
	c.FeatConfig.SampleRate = 16000
	c.FeatConfig.FeatureDim = 80
	c.ModelConfig.Transducer.Encoder = p.encoder
	c.ModelConfig.Transducer.Decoder = p.decoder
	c.ModelConfig.Transducer.Joiner = p.joiner
	c.ModelConfig.Tokens = p.tokens
	c.ModelConfig.NumThreads = threads
	c.ModelConfig.Provider = "cpu"
	c.DecodingMethod = "greedy_search"
	c.EnableEndpoint = 1
	r := native.NewOnlineRecognizer(c)
	if r == nil {
		return nil
	}
	return &onlineBinding{r}
}
func (b *onlineBinding) newStream() onlineNativeStream {
	s := native.NewOnlineStream(b.r)
	if s == nil {
		return nil
	}
	return &onlineStreamBinding{s}
}
func (b *onlineBinding) close() { native.DeleteOnlineRecognizer(b.r) }
func (b *onlineBinding) ready(s onlineNativeStream) bool {
	return b.r.IsReady(s.(*onlineStreamBinding).s)
}
func (b *onlineBinding) decode(s onlineNativeStream) { b.r.Decode(s.(*onlineStreamBinding).s) }
func (b *onlineBinding) text(s onlineNativeStream) (string, error) {
	result := b.r.GetResult(s.(*onlineStreamBinding).s)
	if result == nil {
		return "", speech.NewError(speech.CodeInternal, "sherpa: online result unavailable")
	}
	return result.Text, nil
}
func (b *onlineBinding) endpoint(s onlineNativeStream) bool {
	return b.r.IsEndpoint(s.(*onlineStreamBinding).s)
}
func (b *onlineBinding) reset(s onlineNativeStream) { b.r.Reset(s.(*onlineStreamBinding).s) }
func (s *onlineStreamBinding) accept(v []float32)   { s.s.AcceptWaveform(16000, v) }
func (s *onlineStreamBinding) finish()              { s.s.InputFinished() }
func (s *onlineStreamBinding) close()               { native.DeleteOnlineStream(s.s) }
