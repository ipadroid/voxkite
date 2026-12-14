package pipeline

import (
	"context"
	"encoding/binary"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/mock"
)

type slicingASR struct {
	asr.ASRModel
	mu      sync.Mutex
	buffers []speech.AudioBuffer
}

func (a *slicingASR) Decode(_ context.Context, b speech.AudioBuffer, _ asr.DecodeOptions) (asr.SegmentResult, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	b.Samples = append([]float32(nil), b.Samples...)
	a.buffers = append(a.buffers, b)
	return asr.SegmentResult{Text: "word"}, nil
}

func TestAdaptiveSlicingSession(t *testing.T) {
	for _, degraded := range []bool{false, true} {
		t.Run(map[bool]string{false: "normal", true: "degraded"}[degraded], func(t *testing.T) {
			c := mock.NewFakeClock(time.Unix(0, 0))
			a := observationAdaptive(c)
			if degraded {
				a.ObservePressure(0, 0, .7)
			}
			var model *slicingASR
			r := newRig(t, rigOptions{tweak: func(o *Options) {
				o.Adaptive = a
				o.MaxPendingSegments = 8
				model = &slicingASR{ASRModel: o.ASR}
				o.ASR = model
			}})
			f := pcm(512*60, 0)
			for i := 0; i < 512*60; i++ {
				if i < 512*18 || i >= 512*40 {
					binary.LittleEndian.PutUint16(f.Data[2*i:], uint16(20000))
				}
			}
			if err := r.session.Feed(context.Background(), f); err != nil {
				t.Fatal(err)
			}
			tr, err := r.session.Finish(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			r.waitDone(t)
			want := [][2]int64{{0, 512 * 18}, {512*40 - 6400, 512 * 60}}
			if degraded {
				want = [][2]int64{{0, 512 * 60}}
			}
			if len(tr.Segments) != len(want) || len(r.finals()) != len(want) {
				t.Fatalf("segments: %+v", tr.Segments)
			}
			model.mu.Lock()
			defer model.mu.Unlock()
			if len(model.buffers) != len(want) {
				t.Fatalf("buffers %d", len(model.buffers))
			}
			for i, b := range model.buffers {
				s := tr.Segments[i]
				if got := [2]int64{s.StartSample, s.EndSample}; got != want[i] {
					t.Fatalf("segment %d bounds = %v, want %v", i, got, want[i])
				}
				if s.Text != "word" || b.StartSample != s.StartSample || int64(len(b.Samples)) != s.EndSample-s.StartSample || s.EndSample-s.StartSample > 480000 {
					t.Fatalf("segment %+v buffer %+v", s, b)
				}
				for j, x := range b.Samples {
					expected := float32(int16(binary.LittleEndian.Uint16(f.Data[2*(int(b.StartSample)+j):]))) / 32768
					if x != expected {
						t.Fatalf("sample %d: %v != %v", j, x, expected)
					}
				}
			}
		})
	}
}

func TestAdaptiveSlicingWithMaxSegmentBelowSilenceEnd(t *testing.T) {
	c := mock.NewFakeClock(time.Unix(0, 0))
	r := newRig(t, rigOptions{tweak: func(o *Options) {
		o.Adaptive = observationAdaptive(c)
		o.VADConfig.PreRoll = 0
		o.VADConfig.MaxSegment = config.Duration(500 * time.Millisecond)
		o.MaxPendingSegments = 8
	}})
	ctx := context.Background()
	if err := r.session.Feed(ctx, pcm(512*32, 20000)); err != nil {
		t.Fatal(err)
	}
	tr, err := r.session.Finish(ctx)
	if err != nil {
		t.Fatal(err)
	}
	r.waitDone(t)
	var end int64
	for _, seg := range tr.Segments {
		if seg.StartSample != end || seg.EndSample-seg.StartSample > 8000 {
			t.Fatalf("segment bounds: %d..%d, previous end %d", seg.StartSample, seg.EndSample, end)
		}
		end = seg.EndSample
	}
	if end != 512*32 {
		t.Fatalf("transcript ends at %d", end)
	}
}

func TestAdaptiveStateFixedDuringChunk(t *testing.T) {
	c := mock.NewFakeClock(time.Unix(0, 0))
	a := observationAdaptive(c)
	a.ObservePressure(0, 0, .7)
	calls := 0
	r := newRig(t, rigOptions{vad: mock.VADOptions{SpeechFunc: func(_ []float32) (bool, float32) {
		calls++
		if calls == 1 {
			a.ObservePressure(0, 0, .9)
		}
		return true, 1
	}}, tweak: func(o *Options) {
		o.Adaptive = a
		o.VADConfig.PreRoll = config.Duration(time.Second)
		o.VADConfig.MaxSegment = config.Duration(time.Second)
		o.VADConfig.MinSpeech = config.Duration(100 * time.Millisecond)
		o.MaxPendingSegments = 8
	}})
	f := pcm(512*70, 10000)
	if err := r.session.Feed(context.Background(), f); err != nil {
		t.Fatal(err)
	}
	prior := calls
	err := r.session.Feed(context.Background(), pcm(512, 10000))
	if speech.CodeOf(err) != speech.CodeBackpressure || !speech.Retryable(err) || calls != prior {
		t.Fatalf("next chunk: %v, calls %d -> %d", err, prior, calls)
	}
	tr, err := r.session.Finish(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	r.waitDone(t)
	if len(tr.Segments) < 2 || tr.Segments[len(tr.Segments)-1].EndSample != int64(len(f.Data)/2) {
		t.Fatalf("tail: %+v", tr.Segments)
	}
	for _, s := range tr.Segments {
		if s.EndSample-s.StartSample > 16000 {
			t.Fatalf("max: %+v", s)
		}
	}
}

func TestAdaptiveNativeStillUsesNativeAuthority(t *testing.T) {
	c := mock.NewFakeClock(time.Unix(0, 0))
	a := observationAdaptive(c)
	a.ObservePressure(0, 0, .7)
	v := &scriptedNative{tail: []speech.VADSegment{{StartSample: 0, EndSample: 512, Speech: true}}}
	r := newRig(t, rigOptions{tweak: func(o *Options) { o.Adaptive = a; o.VAD = v }})
	if err := r.session.Feed(context.Background(), pcm(512, 1000)); err != nil {
		t.Fatal(err)
	}
	tr, err := r.session.Finish(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	r.waitDone(t)
	if v.feeds != 1 || v.flushes != 1 || v.processes != 0 || len(tr.Segments) != 1 || tr.Segments[0].EndSample != 512 {
		t.Fatalf("native: %+v %+v", v, tr)
	}
}
