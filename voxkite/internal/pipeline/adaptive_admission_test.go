package pipeline

import (
	"context"
	"encoding/binary"
	"fmt"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/resource"
	"github.com/ipadroid/voxkite/internal/scheduler"
	"github.com/ipadroid/voxkite/internal/session"
	"github.com/ipadroid/voxkite/pkg/audio"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/mock"
)

func TestAdaptiveAdmissionRetryBothAuthorities(t *testing.T) {
	for _, native := range []bool{false, true} {
		t.Run(map[bool]string{false: "custom", true: "native"}[native], func(t *testing.T) {
			c := mock.NewFakeClock(time.Unix(0, 0))
			s := observationScheduler(t, c)
			e := rtfEngine(t, s, c, &rtfASR{fn: func(context.Context) error { return nil }}, 1<<20)
			thresholds := observationAdaptive(c).Thresholds()
			thresholds.MinDwell = time.Minute
			a := scheduler.NewAdaptive(thresholds, c)
			e.opts.Adaptive = a
			e.opts.MaxPendingSegments = defaultMaxPendingSegments
			calls := 0
			v := &scriptedNative{tail: []speech.VADSegment{{StartSample: 0, EndSample: 8192, Speech: true}}}
			if native {
				originalVAD := e.vad
				t.Cleanup(func() {
					if err := originalVAD.Close(); err != nil {
						t.Errorf("close unused VAD session: %v", err)
					}
				})
				e.native = true
				e.vad = v
			} else {
				e.vad = &observingVAD{VADSession: e.vad, check: func() { calls++ }}
			}
			lease, err := e.sink.Budget().Reserve(900000, resource.CategoryPending)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(lease.Release)
			f := pcm(8192, 20000)
			for i := 0; i < len(f.Data)/2; i++ {
				binary.LittleEndian.PutUint16(f.Data[2*i:], uint16(18000+i))
			}
			chunk := session.AudioChunk{Format: f.Format, Data: f.Data, StartSample: 1234}
			for i := 0; i < 2; i++ {
				if i == 1 {
					lease.Release()
				}
				err = e.Audio(context.Background(), chunk)
				if speech.CodeOf(err) != speech.CodeBackpressure || !speech.Retryable(err) {
					t.Fatalf("rejection = %v", err)
				}
			}
			c.Advance(2 * time.Minute)
			if calls != 0 || v.feeds != 0 || e.baseSet {
				t.Fatalf("input consumed: calls=%d feeds=%d base=%v", calls, v.feeds, e.baseSet)
			}
			for i := 0; i < 2; i++ {
				if _, err = e.decodeAudio(context.Background(), &segment{samples: make([]float32, 16000)}); err != nil {
					t.Fatal(err)
				}
			}
			if a.State() != scheduler.StateDegraded {
				t.Fatalf("recovery = %v", a.State())
			}
			if err = e.Audio(context.Background(), chunk); err != nil {
				t.Fatal(err)
			}
			if e.baseOffset() != 1234 || (native && v.feeds != 1) || (!native && calls != 1) {
				t.Fatalf("retry offset/calls: %d %d %d", e.baseOffset(), calls, v.feeds)
			}
			segments, err := e.flushSegments(context.Background())
			if err != nil || len(segments) != 1 || segments[0].start != 1234 || segments[0].end != 1234+8192 || len(segments[0].samples) != 8192 {
				t.Fatalf("retry segments = %+v, error = %v", segments, err)
			}
			want, err := audio.DecodeFrame(f)
			if err != nil {
				t.Fatal(err)
			}
			for i, sample := range segments[0].samples {
				if sample != want.Samples[i] {
					t.Fatalf("retry PCM sample %d = %g, want %g", i, sample, want.Samples[i])
				}
			}
		})
	}
}

func TestAdaptiveOverloadFinishDrainsAcceptedAudio(t *testing.T) {
	c := mock.NewFakeClock(time.Unix(0, 0))
	a := observationAdaptive(c)
	v := &scriptedNative{tail: []speech.VADSegment{{StartSample: 0, EndSample: 512, Speech: true}}}
	r := newRig(t, rigOptions{tweak: func(o *Options) { o.Adaptive = a; o.VAD = v }})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := r.session.Feed(ctx, pcm(512, 1000)); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ {
		b, err := r.budget.Session(fmt.Sprintf("pressure%d", i))
		if err != nil {
			t.Fatal(err)
		}
		lease, err := b.Reserve(900000, resource.CategoryPending)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(lease.Release)
	}
	err := r.session.Feed(ctx, pcm(512, 2000))
	if speech.CodeOf(err) != speech.CodeBackpressure || !speech.Retryable(err) {
		t.Fatalf("rejection = %v", err)
	}
	if v.feeds != 1 {
		t.Fatalf("feeds = %d", v.feeds)
	}
	tr, err := r.session.Finish(ctx)
	if err != nil {
		t.Fatal(err)
	}
	r.waitDone(t)
	if len(tr.Segments) != 1 || tr.Segments[0].StartSample != 0 || tr.Segments[0].EndSample != 512 || tr.Segments[0].Text == "" {
		t.Fatalf("transcript = %+v", tr)
	}
	finals := r.finals()
	if len(finals) != 1 || finals[0].StartSample != 0 || finals[0].EndSample != 512 || finals[0].Text != tr.Segments[0].Text {
		t.Fatalf("final events = %+v", finals)
	}
}

func TestAdaptiveAdmissionSessionIdleRecovery(t *testing.T) {
	c := mock.NewFakeClock(time.Unix(0, 0))
	a := observationAdaptive(c)
	logs := &logCapture{}
	v := &scriptedNative{tail: []speech.VADSegment{{StartSample: 0, EndSample: 512, Speech: true}}}
	decoded := make(chan []float32, 1)
	r := newRig(t, rigOptions{asr: mock.ASROptions{TextFunc: func(buf speech.AudioBuffer, _ int) string {
		decoded <- append([]float32(nil), buf.Samples...)
		return "accepted"
	}}, tweak: func(o *Options) { o.Adaptive = a; o.AdaptiveLogger = slog.New(logs); o.VAD = v }})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var leases []speech.BufferLease
	for i := 0; i < 4; i++ {
		b, err := r.budget.Session(fmt.Sprintf("idle-pressure%d", i))
		if err != nil {
			t.Fatal(err)
		}
		lease, err := b.Reserve(900000, resource.CategoryPending)
		if err != nil {
			t.Fatal(err)
		}
		leases = append(leases, lease)
		t.Cleanup(lease.Release)
	}
	frame := pcm(512, 2000)
	reject := func() {
		t.Helper()
		err := r.session.Feed(ctx, frame)
		if speech.CodeOf(err) != speech.CodeBackpressure || !speech.Retryable(err) {
			t.Fatalf("rejection = %v", err)
		}
		if v.feeds != 0 {
			t.Fatalf("rejected frame consumed: %d feeds", v.feeds)
		}
	}
	reject()
	for _, lease := range leases {
		lease.Release()
	}
	reject()
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	releaseTask := func() { once.Do(func() { close(release) }) }
	t.Cleanup(releaseTask)
	h, err := r.scheduler.Submit(ctx, scheduler.Task{ID: "zero-heavy", Lane: scheduler.LaneHeavy, AudioSeconds: 0, Run: func(context.Context) error { close(started); <-release; return nil }})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	h.Cancel()
	c.Advance(time.Minute)
	reject()
	releaseTask()
	select {
	case <-h.Done():
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := r.session.Feed(ctx, frame); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if v.feeds != 1 {
		t.Fatalf("accepted feeds = %d", v.feeds)
	}
	tr, err := r.session.Finish(ctx)
	if err != nil {
		t.Fatal(err)
	}
	r.waitDone(t)
	if len(tr.Segments) != 1 || tr.Segments[0].StartSample != 0 || tr.Segments[0].EndSample != 512 {
		t.Fatalf("segments = %+v", tr.Segments)
	}
	want, err := audio.DecodeFrame(frame)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case samples := <-decoded:
		if len(samples) != len(want.Samples) {
			t.Fatalf("decoded sample count = %d", len(samples))
		}
		for i := range samples {
			if samples[i] != want.Samples[i] {
				t.Fatalf("sample %d = %g, want %g", i, samples[i], want.Samples[i])
			}
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	records, _ := logs.snapshot()
	count := 0
	for _, record := range records {
		record.Attrs(func(attr slog.Attr) bool {
			if attr.Key == "reason" && attr.Value.String() == "idle_recovery" {
				count++
			}
			return true
		})
	}
	if count != 1 {
		t.Fatalf("idle_recovery count = %d", count)
	}
}
