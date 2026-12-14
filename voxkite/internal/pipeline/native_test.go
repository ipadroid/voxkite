package pipeline

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/pkg/vad"
)

type scriptedNative struct {
	feed, tail, queue         []speech.VADSegment
	feeds, flushes, processes int
}

func (s *scriptedNative) NewSession(context.Context, vad.VADConfig) (vad.VADSession, error) {
	return s, nil
}
func (s *scriptedNative) Capabilities() speech.VADCapabilities {
	return speech.VADCapabilities{NativeSegmentation: true, SampleRate: 16000}
}
func (s *scriptedNative) Process(context.Context, []float32) ([]speech.VADFrame, error) {
	s.processes++
	return nil, nil
}
func (s *scriptedNative) Feed(context.Context, []float32) error {
	s.feeds++
	s.queue = append(s.queue, s.feed...)
	s.feed = nil
	return nil
}
func (s *scriptedNative) Flush(context.Context) error {
	s.flushes++
	s.queue = append(s.queue, s.tail...)
	s.tail = nil
	return nil
}
func (s *scriptedNative) NextSegment(context.Context) (speech.VADSegment, error) {
	if len(s.queue) == 0 {
		return speech.VADSegment{}, vad.ErrNoSegment
	}
	x := s.queue[0]
	s.queue = s.queue[1:]
	return x, nil
}
func (s *scriptedNative) Reset() error { return nil }
func (s *scriptedNative) Close() error { return nil }

func TestNativeSessionSplitFeedAndFlush(t *testing.T) {
	v := &scriptedNative{feed: []speech.VADSegment{{StartSample: 0, EndSample: 20001, Speech: true}}, tail: []speech.VADSegment{{StartSample: 20001, EndSample: 40003, Speech: true}}}
	r := newRig(t, rigOptions{tweak: func(o *Options) {
		o.VAD = v
		o.VADConfig.MaxSegment = config.Duration(time.Second)
		o.MaxPendingSegments = 8
	}})
	if err := r.session.Feed(context.Background(), pcm(40003, 1000)); err != nil {
		t.Fatal(err)
	}
	tr, err := r.session.Finish(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	r.waitDone(t)
	if len(tr.Segments) != 4 {
		t.Fatalf("segments = %+v, want four", tr.Segments)
	}
	for i, s := range tr.Segments {
		if s.SegmentID != i+1 || s.EndSample-s.StartSample > 16000 || (i > 0 && s.StartSample != tr.Segments[i-1].EndSample) {
			t.Fatalf("bad segment %+v", s)
		}
	}
	if tr.Segments[3].EndSample != 40003 || v.feeds != 1 || v.flushes != 1 || v.processes != 0 {
		t.Fatalf("end or calls: %+v %+v", tr.Segments, v)
	}
}

func nativeUnit(v *scriptedNative) *engine {
	return &engine{vad: v, native: true, rate: 16000, ring: newSampleRing(480000), opts: Options{VADConfig: config.VADConfig{MaxSegment: config.Duration(time.Second)}}}
}
func TestNativeSplitSamplesAndQuietWindow(t *testing.T) {
	v := &scriptedNative{feed: []speech.VADSegment{{StartSample: 3, EndSample: 20005, Speech: true}}}
	e := nativeUnit(v)
	e.setBase(100)
	samples := make([]float32, 20005)
	for i := range samples {
		samples[i] = 0.5
	}
	for i := 12000; i < 12320; i++ {
		samples[i] = 0
	}
	out, err := e.segmentNative(context.Background(), speech.AudioBuffer{StartSample: 100, Samples: samples})
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 2 || out[0].end < 12100 || out[0].end > 12420 {
		t.Fatalf("quiet boundary: %+v", out)
	}
	at := int64(103)
	for i, s := range out {
		if s.id != i+1 || s.start != at || len(s.samples) != int(s.end-s.start) {
			t.Fatalf("segment %+v", s)
		}
		for j, x := range s.samples {
			if x != samples[int(s.start-100)+j] {
				t.Fatal("lost PCM")
			}
		}
		at = s.end
	}
	if at != 20105 {
		t.Fatalf("tail end %d", at)
	}
}
func TestNativeRejectInvalidRanges(t *testing.T) {
	for _, tc := range []struct {
		name          string
		first, second speech.VADSegment
	}{
		{"overlap", speech.VADSegment{StartSample: 0, EndSample: 10, Speech: true}, speech.VADSegment{StartSample: 9, EndSample: 12, Speech: true}},
		{"empty", speech.VADSegment{}, speech.VADSegment{StartSample: 10, EndSample: 10, Speech: true}},
		{"negative", speech.VADSegment{}, speech.VADSegment{StartSample: -1, EndSample: 10, Speech: true}},
		{"out of ring", speech.VADSegment{}, speech.VADSegment{StartSample: 0, EndSample: 101, Speech: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := &scriptedNative{}
			if tc.first.Speech {
				v.feed = []speech.VADSegment{tc.first}
			}
			v.tail = []speech.VADSegment{tc.second}
			e := nativeUnit(v)
			e.setBase(0)
			if _, err := e.segmentNative(context.Background(), speech.AudioBuffer{Samples: make([]float32, 100)}); err != nil {
				t.Fatal(err)
			}
			_, err := e.flushSegments(context.Background())
			if err == nil || speech.CodeOf(err) != speech.CodeInternal {
				t.Fatalf("error = %v", err)
			}
		})
	}
}

func TestNativeFailedFeedPreservesFailure(t *testing.T) {
	v := &scriptedNative{feed: []speech.VADSegment{
		{StartSample: 0, EndSample: 10, Speech: true},
		{StartSample: 9, EndSample: 12, Speech: true},
	}}
	r := newRig(t, rigOptions{tweak: func(o *Options) { o.VAD = v }})
	ctx := context.Background()
	if err := r.session.Feed(ctx, pcm(100, 1000)); err != nil {
		t.Fatalf("advanced Feed: %v", err)
	}
	_, finishErr := r.session.Finish(ctx)
	if speech.CodeOf(finishErr) != speech.CodeInternal {
		t.Fatalf("Finish error = %v, want INTERNAL", finishErr)
	}
	r.waitDone(t)
	if got := r.session.State(); got != speech.StateFailed {
		t.Fatalf("state = %s, want %s", got, speech.StateFailed)
	}
	var typed *speech.Error
	if !errors.As(finishErr, &typed) || !strings.Contains(typed.Message, "overlapping native segment") {
		t.Fatalf("Finish error lost malformed range detail: %v", finishErr)
	}
	var accepted int64
	var failures int
	for _, ev := range r.collected() {
		if p, ok := ev.Payload.(speech.AudioAcceptedPayload); ok {
			accepted = p.AcceptedSamples
		}
		if p, ok := ev.Payload.(speech.ErrorPayload); ok && p.Terminal {
			failures++
			if p.Error.Code != typed.Code || p.Error.Message != typed.Message {
				t.Fatalf("terminal = %+v, Finish = %v", p, finishErr)
			}
		}
	}
	if accepted != 100 || failures != 1 {
		t.Fatalf("accepted = %d, terminal failures = %d", accepted, failures)
	}
}

func TestNativeRangeOverflowEvictionAndTinyLimit(t *testing.T) {
	ctx := context.Background()
	t.Run("overflow", func(t *testing.T) {
		v := &scriptedNative{feed: []speech.VADSegment{{StartSample: 1, EndSample: 2, Speech: true}}}
		e := nativeUnit(v)
		e.setBase(math.MaxInt64 - 1)
		_, err := e.segmentNative(ctx, speech.AudioBuffer{StartSample: math.MaxInt64 - 1, Samples: []float32{1}})
		if err == nil || speech.CodeOf(err) != speech.CodeInternal {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("evicted", func(t *testing.T) {
		v := &scriptedNative{feed: []speech.VADSegment{{StartSample: 0, EndSample: 1, Speech: true}}}
		e := nativeUnit(v)
		e.ring = newSampleRing(2)
		e.setBase(0)
		_, err := e.segmentNative(ctx, speech.AudioBuffer{Samples: []float32{1, 2, 3}})
		if err == nil || speech.CodeOf(err) != speech.CodeInternal {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("tiny limit and ignored silence", func(t *testing.T) {
		v := &scriptedNative{feed: []speech.VADSegment{{StartSample: -1, EndSample: -1}, {StartSample: 0, EndSample: 3, Speech: true}}}
		e := nativeUnit(v)
		e.opts.VADConfig.MaxSegment = config.Duration(time.Nanosecond)
		e.setBase(0)
		segments, err := e.segmentNative(ctx, speech.AudioBuffer{Samples: []float32{1, 2, 3}})
		if err != nil || len(segments) != 3 {
			t.Fatalf("segments = %v, error = %v", segments, err)
		}
	})
}
