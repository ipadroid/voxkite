package benchmarks

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	clockpkg "github.com/ipadroid/voxkite/internal/clock"
	"github.com/ipadroid/voxkite/pkg/speech"
)

type sessionRuntime struct {
	speech.Runtime
	s           *scriptSession
	cfg         speech.SessionConfig
	err         error
	afterCreate func()
}

func (r *sessionRuntime) NewSession(_ context.Context, cfg speech.SessionConfig) (speech.Session, error) {
	r.cfg = cfg
	if r.afterCreate != nil {
		r.afterCreate()
	}
	return r.s, r.err
}

type scriptSession struct {
	speech.Session
	events                       chan speech.Event
	calls                        []string
	feedErr, finishErr, closeErr error
	finish                       func()
	feedHook                     func()
	closed                       bool
}

func (s *scriptSession) Events() <-chan speech.Event { return s.events }
func (s *scriptSession) Feed(_ context.Context, _ speech.AudioFrame) error {
	s.calls = append(s.calls, "feed")
	if s.feedHook != nil {
		s.feedHook()
	}
	return s.feedErr
}
func (s *scriptSession) Finish(context.Context) (speech.Transcript, error) {
	s.calls = append(s.calls, "finish")
	if s.finish != nil {
		s.finish()
	}
	return speech.Transcript{}, s.finishErr
}
func (s *scriptSession) Close() error { s.closed = true; return s.closeErr }

func TestSessionMeasuresEventBeforeFinishReturns(t *testing.T) {
	s := &scriptSession{events: make(chan speech.Event)}
	r := &sessionRuntime{s: s}
	observed := make(chan struct{})
	start := time.Unix(100, 0)
	calls := 0
	now := func() time.Time {
		calls++
		if calls == 1 {
			return start
		}
		close(observed)
		return start.Add(7 * time.Millisecond)
	}
	s.finish = func() { s.events <- speech.Event{Type: speech.EventSessionCompleted}; <-observed; close(s.events) }
	cfg := speech.SessionConfig{Model: "fixture"}
	d, err := measureSessionFinish(context.Background(), r, cfg, []speech.AudioFrame{{}, {}}, now)
	if err != nil || d != 7*time.Millisecond || r.cfg != cfg || !reflect.DeepEqual(s.calls, []string{"feed", "feed", "finish"}) || !s.closed {
		t.Fatalf("duration=%v err=%v cfg=%+v calls=%v closed=%v", d, err, r.cfg, s.calls, s.closed)
	}
}

func TestSessionFailures(t *testing.T) {
	sentinel := errors.New("sentinel")
	cases := []struct {
		name                         string
		events                       []speech.Event
		feedErr, finishErr, closeErr error
		cancel                       bool
		want                         error
	}{
		{name: "missing"}, {name: "canceled event", events: []speech.Event{{Type: speech.EventSessionCanceled}}},
		{name: "terminal error", events: []speech.Event{{Type: speech.EventError, Payload: speech.ErrorPayload{Terminal: true, Error: speech.ErrorBody{Code: speech.CodeUnavailable}}}}, want: speech.ErrUnavailable},
		{name: "duplicate", events: []speech.Event{{Type: speech.EventSessionCompleted}, {Type: speech.EventSessionCompleted}}},
		{name: "feed", feedErr: sentinel, want: sentinel}, {name: "finish", finishErr: sentinel, want: sentinel},
		{name: "close", events: []speech.Event{{Type: speech.EventSessionCompleted}}, closeErr: sentinel, want: sentinel},
		{name: "cancel", cancel: true, want: context.Canceled},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := &scriptSession{events: make(chan speech.Event, len(tc.events)), feedErr: tc.feedErr, finishErr: tc.finishErr, closeErr: tc.closeErr}
			for _, e := range tc.events {
				s.events <- e
			}
			close(s.events)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tc.cancel {
				cancel()
			}
			d, err := measureSessionFinish(ctx, &sessionRuntime{s: s}, speech.SessionConfig{}, []speech.AudioFrame{{}}, time.Now)
			if err == nil || d != 0 || (tc.want != nil && !errors.Is(err, tc.want)) {
				t.Fatalf("duration=%v err=%v", d, err)
			}
			if !tc.cancel && !s.closed {
				t.Fatal("session not closed")
			}
		})
	}
}

func TestSessionCancelWhileWaiting(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	s := &scriptSession{events: make(chan speech.Event)}
	s.finish = cancel
	d, err := measureSessionFinish(ctx, &sessionRuntime{s: s}, speech.SessionConfig{}, nil, time.Now)
	if d != 0 || !errors.Is(err, context.Canceled) || !s.closed {
		t.Fatalf("duration=%v err=%v closed=%v", d, err, s.closed)
	}
}

func TestSessionCancelAfterCreatingEmptySession(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := &scriptSession{events: make(chan speech.Event)}
	r := &sessionRuntime{s: s, afterCreate: cancel}
	d, err := measureSessionFinish(ctx, r, speech.SessionConfig{}, nil, time.Now)
	if d != 0 || !errors.Is(err, context.Canceled) || !s.closed || len(s.calls) != 0 {
		t.Fatalf("duration=%v err=%v closed=%v calls=%v", d, err, s.closed, s.calls)
	}
}

func TestSessionCloseFailureAfterCompletion(t *testing.T) {
	sentinel := errors.New("close failed")
	s := &scriptSession{events: make(chan speech.Event), closeErr: sentinel}
	s.finish = func() { s.events <- speech.Event{Type: speech.EventSessionCompleted}; close(s.events) }
	d, err := measureSessionFinish(context.Background(), &sessionRuntime{s: s}, speech.SessionConfig{}, nil, time.Now)
	if d != 0 || !errors.Is(err, sentinel) || !s.closed {
		t.Fatalf("duration=%v err=%v closed=%v", d, err, s.closed)
	}
}

type pacedClock struct {
	clockpkg.Clock
	mu     sync.Mutex
	t      time.Time
	sleeps []time.Duration
	cancel context.CancelFunc
}

func (c *pacedClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *pacedClock) advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func (c *pacedClock) Sleep(ctx context.Context, d time.Duration) error {
	c.mu.Lock()
	c.sleeps = append(c.sleeps, d)
	c.mu.Unlock()
	if c.cancel != nil {
		c.cancel()
		return ctx.Err()
	}
	c.advance(d)
	return nil
}

func pacedFrames() []speech.AudioFrame {
	f := speech.FormatPCM16Mono16k
	return []speech.AudioFrame{
		{Format: f, Data: make([]byte, 320), StartSample: 0},
		{Format: f, Data: make([]byte, 320), StartSample: 160},
		{Format: f, Data: make([]byte, 160), StartSample: 320},
	}
}

func TestPacedDeadlinesAndFinish(t *testing.T) {
	c := &pacedClock{t: time.Unix(100, 0)}
	s := &scriptSession{events: make(chan speech.Event)}
	n := 0
	s.feedHook = func() {
		n++
		if n == 1 {
			c.advance(12 * time.Millisecond)
		}
	}
	s.finish = func() {
		c.advance(7 * time.Millisecond)
		s.events <- speech.Event{Type: speech.EventSessionCompleted}
		close(s.events)
	}
	d, err := measurePacedSessionFinish(context.Background(), &sessionRuntime{s: s, afterCreate: func() { c.advance(time.Second) }}, speech.SessionConfig{}, pacedFrames(), c)
	if err != nil || d != 7*time.Millisecond || !reflect.DeepEqual(c.sleeps, []time.Duration{10 * time.Millisecond, 3 * time.Millisecond}) || !reflect.DeepEqual(s.calls, []string{"feed", "feed", "feed", "finish"}) || !s.closed {
		t.Fatalf("d=%v err=%v sleeps=%v calls=%v closed=%v", d, err, c.sleeps, s.calls, s.closed)
	}
}

func TestPacedFailures(t *testing.T) {
	sentinel := errors.New("feed error")
	for _, tc := range []struct {
		name    string
		mutate  func([]speech.AudioFrame)
		cancel  bool
		feedErr error
		want    error
		feeds   int
	}{
		{name: "format", mutate: func(f []speech.AudioFrame) { f[1].Format.Channels = 2 }, feeds: 1},
		{name: "invalid format", mutate: func(f []speech.AudioFrame) { f[0].Format.SampleRate = 0 }},
		{name: "offset", mutate: func(f []speech.AudioFrame) { f[1].StartSample++ }, feeds: 1},
		{name: "partial", mutate: func(f []speech.AudioFrame) { f[0].Data = f[0].Data[:1] }},
		{name: "cancel", cancel: true, want: context.Canceled},
		{name: "feed", feedErr: sentinel, want: sentinel, feeds: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			c := &pacedClock{t: time.Unix(100, 0)}
			if tc.cancel {
				c.cancel = cancel
			}
			s := &scriptSession{events: make(chan speech.Event), feedErr: tc.feedErr}
			f := pacedFrames()
			if tc.mutate != nil {
				tc.mutate(f)
			}
			d, err := measurePacedSessionFinish(ctx, &sessionRuntime{s: s}, speech.SessionConfig{}, f, c)
			if d != 0 || err == nil || (tc.want != nil && !errors.Is(err, tc.want)) || len(s.calls) != tc.feeds || !s.closed {
				t.Fatalf("d=%v err=%v calls=%v closed=%v", d, err, s.calls, s.closed)
			}
		})
	}
}
