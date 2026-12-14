package pipeline

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/resource"
	"github.com/ipadroid/voxkite/internal/scheduler"
	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/mock"
)

type rtfASR struct {
	asr.ASRModel
	fn    func(context.Context) error
	calls int
}

func (a *rtfASR) Decode(ctx context.Context, _ speech.AudioBuffer, _ asr.DecodeOptions) (asr.SegmentResult, error) {
	a.calls++
	err := a.fn(ctx)
	return asr.SegmentResult{Text: "hello"}, err
}

type rtfSink struct {
	recordingSink
	budget *resource.SessionBudget
	clock  *mock.FakeClock
}

func (s *rtfSink) Budget() *resource.SessionBudget { s.clock.Advance(7 * time.Second); return s.budget }
func (s *rtfSink) Segment(seg speech.Segment) error {
	s.clock.Advance(11 * time.Second)
	return s.recordingSink.Segment(seg)
}

func rtfEngine(t *testing.T, sched *scheduler.Scheduler, c *mock.FakeClock, model *rtfASR, limit int64) *engine {
	t.Helper()
	budget, err := resource.NewBudget(resource.Options{TotalBytes: limit, MaxSessionBytes: limit, ProviderCopyFactor: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := budget.Close(); err != nil {
			t.Errorf("close budget: %v", err)
		}
	})
	sb, err := budget.Session("rtf")
	if err != nil {
		t.Fatal(err)
	}
	vad, err := mock.NewVADProvider(mock.VADOptions{}).Load(context.Background(), speech.ModelSpec{ID: "vad", Path: "/mock"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := vad.Close(); err != nil {
			t.Errorf("close VAD model: %v", err)
		}
	})
	sink := &rtfSink{budget: sb, clock: c}
	raw, err := newEngine(context.Background(), Options{Scheduler: sched, ASR: model, VAD: vad, VADConfig: testVADConfig()}, speech.SessionConfig{Format: speech.FormatPCM16Mono16k}, sink)
	if err != nil {
		t.Fatal(err)
	}
	e := raw.(*engine)
	e.decodeClock = c
	t.Cleanup(func() {
		if err := e.Close(); err != nil {
			t.Errorf("close pipeline engine: %v", err)
		}
	})
	return e
}
func assertRTF(t *testing.T, s *scheduler.Scheduler, want float64) {
	t.Helper()
	got, ok := s.DecodeRTF()
	if !ok || got != want {
		t.Fatalf("RTF = %v, %v; want %v, true", got, ok, want)
	}
}
func TestDecodeRTFBoundariesAndSharedEWMA(t *testing.T) {
	c := mock.NewFakeClock(time.Unix(0, 0))
	s := &scheduler.Scheduler{}
	a := &rtfASR{fn: func(context.Context) error { c.Advance(time.Second); return nil }}
	e := rtfEngine(t, s, c, a, 1<<20)
	seg := &segment{id: 1, samples: make([]float32, 32000), end: 32000}
	e.outstanding = 1
	if err := e.decode(context.Background(), seg); err != nil {
		t.Fatal(err)
	}
	assertRTF(t, s, 0.5)
	if len(e.committed) != 1 || e.committed[0].Text != "hello" {
		t.Fatalf("committed: %+v", e.committed)
	}
	c.Advance(13 * time.Second)
	b := &rtfASR{fn: func(context.Context) error { c.Advance(3 * time.Second); return nil }}
	e2 := rtfEngine(t, s, c, b, 1<<20)
	if _, err := e2.decodeAudio(context.Background(), &segment{samples: make([]float32, 16000)}); err != nil {
		t.Fatal(err)
	}
	assertRTF(t, s, 1.75)
}
func TestDecodeRTFRejectedSamples(t *testing.T) {
	for _, tc := range []string{"error", "engine canceled", "call canceled", "timeout", "budget"} {
		t.Run(tc, func(t *testing.T) {
			c := mock.NewFakeClock(time.Unix(0, 0))
			s := &scheduler.Scheduler{}
			s.RecordDecodeRTF(time.Second, 1)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tc == "timeout" {
				var deadlineCancel context.CancelFunc
				ctx, deadlineCancel = context.WithDeadline(ctx, time.Unix(0, 0))
				defer deadlineCancel()
			}
			var e *engine
			a := &rtfASR{fn: func(context.Context) error {
				c.Advance(2 * time.Second)
				switch tc {
				case "error":
					return errors.New("decode failed")
				case "engine canceled":
					e.cancel()
				case "call canceled":
					cancel()
				}
				return nil
			}}
			limit := int64(1 << 20)
			if tc == "budget" {
				limit = 4
			}
			e = rtfEngine(t, s, c, a, limit)
			res, err := e.decodeAudio(ctx, &segment{samples: make([]float32, 16000)})
			if tc == "error" || tc == "budget" {
				if err == nil {
					t.Fatal("expected error")
				}
			} else if err != nil || res.Text != "hello" {
				t.Fatalf("result = %+v, %v", res, err)
			}
			if tc == "budget" && a.calls != 0 {
				t.Fatalf("provider called %d times", a.calls)
			}
			assertRTF(t, s, 1)
		})
	}
}
