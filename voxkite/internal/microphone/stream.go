package microphone

import (
	"context"
	"io"
	"sync/atomic"

	"github.com/ipadroid/voxkite/pkg/speech"
)

const (
	captureActive uint32 = iota
	captureFinished
	captureLost
)

// captureStream has exactly one callback producer and one read consumer.
// The owner must stop the producer and wait for its last callback before finish.
type captureStream struct {
	buffer   *pcmBuffer
	state    atomic.Uint32
	terminal chan struct{}
}

func newCaptureStream(capacityFrames int) (*captureStream, error) {
	b, err := newPCMBuffer(capacityFrames)
	if err != nil {
		return nil, err
	}
	return &captureStream{buffer: b, terminal: make(chan struct{})}, nil
}

func (s *captureStream) push(src []byte) bool {
	if s.state.Load() != captureActive {
		return false
	}
	return s.buffer.push(src)
}

func (s *captureStream) read(ctx context.Context, dst []byte) (int, error) {
	if ctx == nil || len(dst) < 2 {
		return 0, speech.ErrInvalidArgument
	}
	for {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if s.state.Load() == captureLost {
			return 0, speech.ErrUnavailable
		}
		if err := s.buffer.err(); err != nil {
			return 0, err
		}
		// Loading the terminal state before pop ensures a finished producer's last
		// published write is visible before deciding that the buffer is empty.
		state := s.state.Load()
		if state == captureLost {
			return 0, speech.ErrUnavailable
		}
		if n := s.buffer.pop(dst); n != 0 {
			return n, nil
		}
		if state == captureFinished {
			if err := s.buffer.err(); err != nil {
				return 0, err
			}
			return 0, io.EOF
		}
		select {
		case <-ctx.Done():
		case <-s.buffer.ready():
		case <-s.terminal:
		}
	}
}

func (s *captureStream) finish()     { s.end(captureFinished) }
func (s *captureStream) deviceLost() { s.end(captureLost) }
func (s *captureStream) end(state uint32) {
	if s.state.CompareAndSwap(captureActive, state) {
		close(s.terminal)
	}
}
