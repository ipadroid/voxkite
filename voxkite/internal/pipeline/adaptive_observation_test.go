package pipeline

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/resource"
	"github.com/ipadroid/voxkite/internal/scheduler"
	"github.com/ipadroid/voxkite/internal/session"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/pkg/vad"
	"github.com/ipadroid/voxkite/providers/mock"
)

func observationScheduler(t *testing.T, c *mock.FakeClock) *scheduler.Scheduler {
	t.Helper()
	s, err := scheduler.New(scheduler.Options{HeavySlots: 1, MaxHeavyQueue: 8, MaxLightQueue: 8, AgingInterval: time.Second, Clock: c})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	return s
}

func observationAdaptive(c *mock.FakeClock) *scheduler.Adaptive {
	return scheduler.NewAdaptive(scheduler.AdaptiveThresholds{
		Enabled:                     true,
		RTFDegraded:                 1,
		RTFOverloaded:               2,
		RTFRecover:                  .5,
		PendingAudioDegraded:        5 * time.Second,
		PendingAudioOverloaded:      10 * time.Second,
		PendingAudioRecoverNormal:   time.Second,
		PendingAudioRecoverDegraded: 2 * time.Second,
		QueueAgeDegraded:            5 * time.Second,
		QueueAgeOverloaded:          10 * time.Second,
		QueueAgeRecoverNormal:       time.Second,
		QueueAgeRecoverDegraded:     2 * time.Second,
		BufferUtilDegraded:          .6,
		BufferUtilOverloaded:        .8,
		BufferUtilRecoverNormal:     .2,
		BufferUtilRecoverDegraded:   .4,
		RecoverConsecutive:          2,
		MinDwell:                    time.Second,
	}, c)
}

type observingVAD struct {
	vad.VADSession
	check func()
}

func (v *observingVAD) Process(ctx context.Context, samples []float32) ([]speech.VADFrame, error) {
	v.check()
	return v.VADSession.Process(ctx, samples)
}

func audioObservation(t *testing.T, e *engine, start int64) {
	t.Helper()
	e.opts.MaxPendingSegments = defaultMaxPendingSegments
	f := pcm(512, 0)
	if err := e.Audio(context.Background(), session.AudioChunk{Format: f.Format, Data: f.Data, StartSample: start}); err != nil {
		t.Fatal(err)
	}
}

func TestAdaptiveAudioGlobalPressureBeforeVAD(t *testing.T) {
	c := mock.NewFakeClock(time.Unix(0, 0))
	s := observationScheduler(t, c)
	e := rtfEngine(t, s, c, &rtfASR{fn: func(context.Context) error { return nil }}, 1<<20)
	b, err := resource.NewBudget(resource.Options{TotalBytes: 1 << 20, MaxSessionBytes: 1 << 20, ProviderCopyFactor: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := b.Close(); err != nil {
			t.Error(err)
		}
	})
	own, err := b.Session("own")
	if err != nil {
		t.Fatal(err)
	}
	other, err := b.Session("other")
	if err != nil {
		t.Fatal(err)
	}
	lease, err := other.Reserve(700000, resource.CategoryPending)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(lease.Release)
	e.sink.(*rtfSink).budget = own
	a := observationAdaptive(c)
	e.opts.Adaptive = a
	called := false
	e.vad = &observingVAD{VADSession: e.vad, check: func() {
		called = true
		if a.State() != scheduler.StateDegraded {
			t.Errorf("VAD state = %v", a.State())
		}
	}}
	audioObservation(t, e, 0)
	if !called {
		t.Fatal("VAD not called")
	}
	lease.Release()
	c.Advance(time.Minute)
	for i := 0; i < 4; i++ {
		audioObservation(t, e, int64(i+1)*512)
	}
	if a.State() != scheduler.StateDegraded {
		t.Fatalf("pressure-only recovery: %v", a.State())
	}
}
func TestAdaptiveAudioQueuedPressure(t *testing.T) {
	c := mock.NewFakeClock(time.Unix(0, 0))
	s := observationScheduler(t, c)
	e := rtfEngine(t, s, c, &rtfASR{fn: func(context.Context) error { return nil }}, 1<<20)
	a := observationAdaptive(c)
	e.opts.Adaptive = a
	started := make(chan struct{})
	release := make(chan struct{})
	h, err := s.Submit(context.Background(), scheduler.Task{ID: "running", Lane: scheduler.LaneHeavy, AudioSeconds: 1, Run: func(context.Context) error { close(started); <-release; return nil }})
	if err != nil {
		t.Fatal(err)
	}
	<-started
	q, err := s.Submit(context.Background(), scheduler.Task{ID: "queued", Lane: scheduler.LaneHeavy, AudioSeconds: 6, Run: func(context.Context) error { return nil }})
	if err != nil {
		close(release)
		<-h.Done()
		t.Fatal(err)
	}
	t.Cleanup(func() { q.Cancel(); close(release); <-h.Done(); <-q.Done() })
	audioObservation(t, e, 0)
	if a.State() != scheduler.StateDegraded {
		t.Fatalf("queued state = %v", a.State())
	}
}
func TestAdaptiveDecodeCompletedOnly(t *testing.T) {
	c := mock.NewFakeClock(time.Unix(0, 0))
	s := observationScheduler(t, c)
	var fail bool
	var cancelCall context.CancelFunc
	model := &rtfASR{fn: func(context.Context) error {
		c.Advance(3 * time.Second)
		if fail {
			return errors.New("failed")
		}
		if cancelCall != nil {
			cancelCall()
		}
		return nil
	}}
	e := rtfEngine(t, s, c, model, 1<<20)
	a := observationAdaptive(c)
	e.opts.Adaptive = a
	seg := &segment{samples: make([]float32, 16000)}
	if _, err := e.decodeAudio(context.Background(), seg); err != nil {
		t.Fatal(err)
	}
	if a.State() != scheduler.StateNormal {
		t.Fatalf("first state = %v", a.State())
	}
	for i := 0; i < 3; i++ {
		audioObservation(t, e, int64(i+1)*512)
	}
	fail = true
	if _, err := e.decodeAudio(context.Background(), seg); err == nil {
		t.Fatal("expected failure")
	}
	fail = false
	ctx, cancel := context.WithCancel(context.Background())
	cancelCall = cancel
	if _, err := e.decodeAudio(ctx, seg); err != nil {
		t.Fatal(err)
	}
	cancelCall = nil
	if a.State() != scheduler.StateNormal {
		t.Fatalf("failed/canceled state = %v", a.State())
	}
	if _, err := e.decodeAudio(context.Background(), seg); err != nil {
		t.Fatal(err)
	}
	if a.State() != scheduler.StateOverloaded {
		t.Fatalf("second successful state = %v", a.State())
	}
	assertRTF(t, s, 3)
}

func TestAdaptiveDecodeObservesInFlightLease(t *testing.T) {
	c := mock.NewFakeClock(time.Unix(0, 0))
	s := observationScheduler(t, c)
	e := rtfEngine(t, s, c, &rtfASR{fn: func(context.Context) error { c.Advance(time.Millisecond); return nil }}, 200000)
	a := observationAdaptive(c)
	e.opts.Adaptive = a
	if _, err := e.decodeAudio(context.Background(), &segment{samples: make([]float32, 16000)}); err != nil {
		t.Fatal(err)
	}
	if a.State() != scheduler.StateDegraded {
		t.Fatalf("in-flight pressure state = %v", a.State())
	}
	if got := e.sink.Budget().GlobalUtilization(); got != 0 {
		t.Fatalf("lease not released: %v", got)
	}
}
