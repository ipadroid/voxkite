package main

import (
	"context"
	"errors"
	"io"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

type pumpCapture struct {
	chunks           [][]byte
	stopped          chan struct{}
	stopErr, readErr error
	stops            int
}

func (c *pumpCapture) Read(ctx context.Context, b []byte) (int, error) {
	if len(c.chunks) > 0 {
		p := c.chunks[0]
		c.chunks = c.chunks[1:]
		return copy(b, p), nil
	}
	if c.readErr != nil {
		return 0, c.readErr
	}
	select {
	case <-c.stopped:
		return 0, io.EOF
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}
func (c *pumpCapture) Stop() error { c.stops++; close(c.stopped); return c.stopErr }

type pumpSession struct {
	eventClose                sync.Once
	events                    chan speech.Event
	frames                    []speech.AudioFrame
	feedErr, finishErr        error
	finishes, cancels, closes int
}

func (s *pumpSession) Feed(_ context.Context, f speech.AudioFrame) error {
	if s.feedErr != nil {
		return s.feedErr
	}
	f.Data = append([]byte(nil), f.Data...)
	s.frames = append(s.frames, f)
	return nil
}
func (s *pumpSession) Events() <-chan speech.Event { return s.events }
func (s *pumpSession) Finish(context.Context) (speech.Transcript, error) {
	s.finishes++
	s.events <- speech.Event{Type: speech.EventTranscriptFinal, Payload: speech.Segment{Text: "end"}}
	s.eventClose.Do(func() { close(s.events) })
	return speech.Transcript{RawText: "end"}, s.finishErr
}
func (s *pumpSession) Cancel() error {
	s.cancels++
	s.eventClose.Do(func() { close(s.events) })
	return nil
}
func (s *pumpSession) Close() error { s.closes++; return nil }
func TestListenSessionDrainsAndOffsets(t *testing.T) {
	c := &pumpCapture{chunks: [][]byte{make([]byte, 640), {1, 2, 3, 4}}, stopped: make(chan struct{})}
	s := &pumpSession{events: make(chan speech.Event)}
	finish := make(chan struct{})
	close(finish)
	var got []string
	tr, err := runListenSession(context.Background(), s, c, finish, func(seg speech.Segment) error { got = append(got, seg.Text); return nil })
	if err != nil || tr.RawText != "end" {
		t.Fatalf("%+v %v", tr, err)
	}
	if len(s.frames) != 2 || s.frames[0].StartSample != 0 || s.frames[1].StartSample != 320 || len(s.frames[1].Data) != 4 || s.frames[0].Format != speech.FormatPCM16Mono16k {
		t.Fatalf("frames: %+v", s.frames)
	}
	if !reflect.DeepEqual(got, []string{"end"}) || c.stops != 1 || s.finishes != 1 || s.cancels != 0 || s.closes != 1 {
		t.Fatalf("cleanup/event: %v %d %d %d %d", got, c.stops, s.finishes, s.cancels, s.closes)
	}
}
func TestListenSessionErrors(t *testing.T) {
	failure := errors.New("failure")
	for _, kind := range []string{"read", "overflow", "lost", "feed", "stop", "finish", "callback", "cancel"} {
		t.Run(kind, func(t *testing.T) {
			c := &pumpCapture{stopped: make(chan struct{})}
			s := &pumpSession{events: make(chan speech.Event)}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			finish := make(chan struct{})
			var cb func(speech.Segment) error
			switch kind {
			case "read":
				c.readErr = failure
			case "overflow":
				failure = speech.ErrResourceExhausted
				c.readErr = failure
			case "lost":
				failure = speech.ErrUnavailable
				c.readErr = failure
			case "feed":
				c.chunks = [][]byte{{1, 2}}
				s.feedErr = failure
			case "stop":
				c.stopErr = failure
				close(finish)
			case "finish":
				s.finishErr = failure
				close(finish)
			case "callback":
				close(finish)
				cb = func(speech.Segment) error { return failure }
			case "cancel":
				cancel()
			}
			tr, err := runListenSession(ctx, s, c, finish, cb)
			want := failure
			if kind == "cancel" {
				want = context.Canceled
			}
			if !errors.Is(err, want) || tr.RawText != "" || c.stops != 1 || s.closes != 1 {
				t.Fatalf("result %+v %v stops %d closes %d", tr, err, c.stops, s.closes)
			}
			if kind == "stop" && s.finishes != 0 {
				t.Fatal("finished after stop failure")
			}
			if kind != "callback" && s.cancels != 1 {
				t.Fatalf("cancels %d", s.cancels)
			}
		})
	}
}

type tailCapture struct {
	stopped chan struct{}
	reads   int
	stops   int
}

func (c *tailCapture) Read(ctx context.Context, b []byte) (int, error) {
	c.reads++
	if c.reads == 1 {
		select {
		case <-c.stopped:
			copy(b, []byte{9, 8})
			return 2, nil
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	return 0, io.EOF
}
func (c *tailCapture) Stop() error { c.stops++; close(c.stopped); return nil }
func TestListenSessionStopBeforeTailAndFinish(t *testing.T) {
	c := &tailCapture{stopped: make(chan struct{})}
	s := &pumpSession{events: make(chan speech.Event)}
	finish := make(chan struct{})
	close(finish)
	_, err := runListenSession(context.Background(), s, c, finish, nil)
	if err != nil || len(s.frames) != 1 || !reflect.DeepEqual(s.frames[0].Data, []byte{9, 8}) || c.stops != 1 || s.finishes != 1 {
		t.Fatalf("err %v frames %v stops %d finishes %d", err, s.frames, c.stops, s.finishes)
	}
}

type invalidCapture struct{ n int }

func (c *invalidCapture) Read(context.Context, []byte) (int, error) { return c.n, nil }
func (c *invalidCapture) Stop() error                               { return nil }
func TestListenSessionInvalidRead(t *testing.T) {
	for _, n := range []int{-1, 0, 1, 641, 642} {
		s := &pumpSession{events: make(chan speech.Event)}
		_, err := runListenSession(context.Background(), s, &invalidCapture{n: n}, nil, nil)
		if !errors.Is(err, speech.ErrInternal) || len(s.frames) != 0 || s.cancels != 1 {
			t.Fatalf("length %d: %v", n, err)
		}
	}
}

func TestListenSessionCallbackInterruptsRead(t *testing.T) {
	failure := errors.New("callback")
	c := &pumpCapture{stopped: make(chan struct{})}
	s := &pumpSession{events: make(chan speech.Event, 2)}
	s.events <- speech.Event{Type: speech.EventTranscriptFinal, Payload: speech.Segment{Text: "one"}}
	s.events <- speech.Event{Type: speech.EventTranscriptFinal, Payload: speech.Segment{Text: "two"}}
	calls := 0
	_, err := runListenSession(context.Background(), s, c, nil, func(speech.Segment) error { calls++; return failure })
	if !errors.Is(err, failure) || speech.CodeOf(err) != speech.CodeInternal || calls != 1 || c.stops != 1 || s.cancels != 1 || s.closes != 1 {
		t.Fatalf("err %v calls %d stops %d cancels %d closes %d", err, calls, c.stops, s.cancels, s.closes)
	}
}

func TestListenSessionTerminalErrorInterruptsCapture(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	c := &pumpCapture{stopped: make(chan struct{})}
	s := &pumpSession{events: make(chan speech.Event, 2)}
	s.events <- speech.Event{Type: speech.EventError, Payload: speech.ErrorPayload{
		Error: speech.ErrorBody{Code: speech.CodeBackpressure},
	}}
	s.events <- speech.Event{Type: speech.EventError, Payload: speech.ErrorPayload{
		Error:    speech.ErrorBody{Code: speech.CodeUnavailable, Message: "decoder stopped"},
		Terminal: true,
	}}
	tr, err := runListenSession(ctx, s, c, nil, nil)
	if ctx.Err() != nil || speech.CodeOf(err) != speech.CodeUnavailable || tr.RawText != "" {
		t.Fatalf("result %+v, error %v, context %v", tr, err, ctx.Err())
	}
	if c.stops != 1 || s.finishes != 0 || s.cancels != 1 || s.closes != 1 {
		t.Fatalf("stop=%d finish=%d cancel=%d close=%d", c.stops, s.finishes, s.cancels, s.closes)
	}
}
