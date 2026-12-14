package microphone

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func stream(t *testing.T, capacity int) *captureStream {
	t.Helper()
	s, err := newCaptureStream(capacity)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

type readResult struct {
	n    int
	err  error
	data []byte
}

type readWaitContext struct {
	context.Context
	waiting chan struct{}
}

func (c readWaitContext) Done() <-chan struct{} {
	select {
	case c.waiting <- struct{}{}:
	default:
	}
	return c.Context.Done()
}

func pendingRead(s *captureStream, ctx context.Context) <-chan readResult {
	ch := make(chan readResult, 1)
	go func() {
		b := make([]byte, 8)
		n, err := s.read(ctx, b)
		ch <- readResult{n, err, b[:n]}
	}()
	return ch
}
func result(t *testing.T, ch <-chan readResult) readResult {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(5 * time.Second):
		t.Fatal("read did not wake")
		return readResult{}
	}
}
func TestStreamWake(t *testing.T) {
	for _, tc := range []struct {
		name string
		act  func(*captureStream, context.CancelFunc)
		want error
		n    int
	}{
		{"data", func(s *captureStream, _ context.CancelFunc) { s.push([]byte{1, 2}) }, nil, 2},
		{"finish", func(s *captureStream, _ context.CancelFunc) { s.finish() }, io.EOF, 0},
		{"lost", func(s *captureStream, _ context.CancelFunc) { s.deviceLost() }, speech.ErrUnavailable, 0},
		{"overflow", func(s *captureStream, _ context.CancelFunc) { s.push(make([]byte, 10)) }, speech.ErrResourceExhausted, 0},
		{"cancel", func(_ *captureStream, c context.CancelFunc) { c() }, context.Canceled, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := stream(t, 4)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			waiting := make(chan struct{}, 1)
			ch := pendingRead(s, readWaitContext{Context: ctx, waiting: waiting})
			select {
			case <-waiting:
			case <-time.After(5 * time.Second):
				t.Fatal("reader did not reach its wait")
			}
			tc.act(s, cancel)
			r := result(t, ch)
			if r.n != tc.n || !errors.Is(r.err, tc.want) {
				t.Fatalf("got %d %v", r.n, r.err)
			}
			if tc.name == "data" && (r.data[0] != 1 || r.data[1] != 2) {
				t.Fatalf("got PCM %v", r.data)
			}
		})
	}
}
func TestStreamDrainAndTerminal(t *testing.T) {
	s := stream(t, 4)
	if !s.push([]byte{1, 2, 3, 4, 5, 6}) {
		t.Fatal("push")
	}
	s.finish()
	s.deviceLost()
	s.finish()
	b := make([]byte, 3)
	for _, want := range [][]byte{{1, 2}, {3, 4}, {5, 6}} {
		n, err := s.read(context.Background(), b)
		if n != 2 || err != nil || b[0] != want[0] || b[1] != want[1] {
			t.Fatalf("read %d %v %v", n, err, b)
		}
	}
	for i := 0; i < 2; i++ {
		if n, err := s.read(context.Background(), b); n != 0 || !errors.Is(err, io.EOF) {
			t.Fatalf("EOF %d %v", n, err)
		}
	}
	if s.push([]byte{7, 8}) {
		t.Fatal("terminal push")
	}
	s = stream(t, 2)
	s.push([]byte{1, 2})
	s.deviceLost()
	s.finish()
	s.deviceLost()
	if s.push([]byte{3, 4}) {
		t.Fatal("lost push")
	}
	if n, err := s.read(context.Background(), b); n != 0 || !errors.Is(err, speech.ErrUnavailable) {
		t.Fatalf("lost %d %v", n, err)
	}
}
func TestStreamErrorsAndCancellation(t *testing.T) {
	if _, err := newCaptureStream(0); !errors.Is(err, speech.ErrInvalidArgument) {
		t.Fatal(err)
	}
	s := stream(t, 2)
	b := make([]byte, 4)
	if _, err := s.read(nil, b); !errors.Is(err, speech.ErrInvalidArgument) {
		t.Fatal(err)
	}
	if _, err := s.read(context.Background(), b[:1]); !errors.Is(err, speech.ErrInvalidArgument) {
		t.Fatal(err)
	}
	s.push([]byte{1, 2})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if n, err := s.read(ctx, b); n != 0 || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel %d %v", n, err)
	}
	if n, err := s.read(context.Background(), b); n != 2 || err != nil || b[0] != 1 || b[1] != 2 {
		t.Fatalf("preserve %d %v %v", n, err, b)
	}
	for _, tc := range []struct {
		input []byte
		want  error
	}{{[]byte{1}, speech.ErrInvalidArgument}, {make([]byte, 6), speech.ErrResourceExhausted}} {
		s = stream(t, 2)
		s.push([]byte{1, 2})
		if s.push(tc.input) {
			t.Fatal("bad push accepted")
		}
		s.finish()
		if n, err := s.read(context.Background(), b); n != 0 || !errors.Is(err, tc.want) {
			t.Fatalf("error %d %v", n, err)
		}
	}
	ctx, cancel = context.WithTimeout(context.Background(), time.Millisecond)
	defer cancel()
	s = stream(t, 2)
	if _, err := s.read(ctx, b); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}
func TestStreamPushAllocations(t *testing.T) {
	s := stream(t, 1)
	input := []byte{1, 2}
	dst := make([]byte, 2)
	allocs := testing.AllocsPerRun(1000, func() {
		if !s.push(input) {
			t.Fatal("push")
		}
		if n := s.buffer.pop(dst); n != 2 {
			t.Fatal(n)
		}
	})
	if allocs != 0 {
		t.Fatalf("allocations %v", allocs)
	}
}
