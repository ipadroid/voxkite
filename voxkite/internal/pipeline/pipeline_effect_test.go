package pipeline

import (
	"context"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/internal/resource"
	"github.com/ipadroid/voxkite/internal/scheduler"
	"github.com/ipadroid/voxkite/internal/session"
	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestSessionRejectsDecodeResultReservation(t *testing.T) {
	vad := &scriptedNative{feed: []speech.VADSegment{{StartSample: 0, EndSample: 16000, Speech: true}}}
	r := newRig(t, rigOptions{
		maxPendingResultBytes: maxASRResultBytes - 1,
		tweak:                 func(o *Options) { o.VAD = vad },
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := r.session.Feed(ctx, pcm(16000, 1000)); err != nil {
		t.Fatalf("Feed after VAD progress = %v; want acceptance", err)
	}
	if _, err := r.session.Finish(ctx); speech.CodeOf(err) != speech.CodeResourceExhausted {
		t.Fatalf("Finish = %v; want RESOURCE_EXHAUSTED", err)
	}
	r.waitDone(t)
	for _, ev := range r.collected() {
		if ev.Type == speech.EventTranscriptFinal {
			t.Fatal("a decode with no result reservation produced a final segment")
		}
	}
}

func TestFeedAfterSecondSegmentBudgetFailureIsAccepted(t *testing.T) {
	v := &scriptedNative{feed: []speech.VADSegment{{StartSample: 0, EndSample: 32000, Speech: true}}}
	r := newRig(t, rigOptions{tweak: func(o *Options) {
		o.VAD = v
		o.VADConfig.MaxSegment = config.Duration(time.Second)
		o.MaxPendingSegments = 8
	}})
	entered, release := make(chan struct{}), make(chan struct{})
	_, err := r.scheduler.Submit(context.Background(), scheduler.Task{ID: "block", Lane: scheduler.LaneHeavy, Run: func(context.Context) error { close(entered); <-release; return nil }})
	if err != nil {
		t.Fatal(err)
	}
	<-entered
	defer close(release)
	sb, err := r.budget.Session("s1")
	if err != nil {
		t.Fatal(err)
	}
	lease, err := sb.Reserve(900000, resource.CategoryPending)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()
	if err := r.session.Feed(context.Background(), pcm(32000, 1000)); err != nil {
		t.Fatalf("advanced feed must be accepted: %v", err)
	}
	r.waitDone(t)
	var accepted int64
	terminals := 0
	for _, ev := range r.collected() {
		if p, ok := ev.Payload.(speech.AudioAcceptedPayload); ok {
			accepted = p.AcceptedSamples
		}
		if ev.Type == speech.EventError {
			terminals++
		}
	}
	if accepted != 32000 || terminals != 1 {
		t.Fatalf("accepted = %d, errors = %d", accepted, terminals)
	}
}

func TestFeedAfterSecondSegmentSubmitFailureIsAccepted(t *testing.T) {
	v := &scriptedNative{feed: []speech.VADSegment{{StartSample: 0, EndSample: 32000, Speech: true}}}
	opts := scheduler.Options{HeavySlots: 1, LightSlots: 1, MaxHeavyQueue: 1, MaxLightQueue: 1, AgingInterval: time.Second}
	r := newRig(t, rigOptions{schedulerOptions: &opts, tweak: func(o *Options) {
		o.VAD = v
		o.VADConfig.MaxSegment = config.Duration(time.Second)
		o.MaxPendingSegments = 8
	}})
	entered, release := make(chan struct{}), make(chan struct{})
	_, err := r.scheduler.Submit(context.Background(), scheduler.Task{ID: "block", Lane: scheduler.LaneHeavy, Run: func(context.Context) error { close(entered); <-release; return nil }})
	if err != nil {
		t.Fatal(err)
	}
	<-entered
	defer close(release)
	if err := r.session.Feed(context.Background(), pcm(32000, 1000)); err != nil {
		t.Fatalf("advanced feed must be accepted: %v", err)
	}
	r.waitDone(t)
	var accepted int64
	terminals := 0
	for _, ev := range r.collected() {
		if p, ok := ev.Payload.(speech.AudioAcceptedPayload); ok {
			accepted = p.AcceptedSamples
		}
		if p, ok := ev.Payload.(speech.ErrorPayload); ok && p.Terminal {
			terminals++
		}
	}
	if accepted != 32000 || terminals != 1 {
		t.Fatalf("accepted = %d, terminal errors = %d", accepted, terminals)
	}
}

type fixtureResultSlot struct{ queue chan func(session.Sink) }

func (s *fixtureResultSlot) Publish(fn func(session.Sink)) error { s.queue <- fn; return nil }
func (s *fixtureResultSlot) Release()                            {}

func TestFinalizeWaitsUntilFinalHandled(t *testing.T) {
	sink := &recordingSink{}
	queue := make(chan func(session.Sink), 1)
	seg := &segment{id: 1, start: 0, end: 1, result: &fixtureResultSlot{queue: queue}}
	e := &engine{sink: sink, ctx: context.Background(), inflight: map[int]*segment{1: seg}, pending: make(map[int]*decoded), nextCommit: 1, outstanding: 1, flushing: true}
	e.commit(seg, asr.SegmentResult{Text: "final"})
	e.maybeFinalize(sink)
	if len(sink.complete) != 0 {
		t.Fatal("completion preceded final delivery")
	}
	(<-queue)(sink)
	if len(sink.complete) != 1 {
		t.Fatalf("completions = %d, want 1", len(sink.complete))
	}
}

func TestConcurrentFinalsStayOrderedWhileActorBusy(t *testing.T) {
	sink := &recordingSink{}
	queue := make(chan func(session.Sink), 2)
	a := &segment{id: 1, result: &fixtureResultSlot{queue: queue}}
	b := &segment{id: 2, result: &fixtureResultSlot{queue: queue}}
	e := &engine{sink: sink, ctx: context.Background(), inflight: map[int]*segment{1: a, 2: b}, pending: make(map[int]*decoded), nextCommit: 1, outstanding: 2, flushing: true}
	e.commit(b, asr.SegmentResult{Text: "second"})
	e.commit(a, asr.SegmentResult{Text: "first"})
	(<-queue)(sink)
	(<-queue)(sink)
	ids := sink.segmentIDs()
	if len(ids) != 2 || ids[0] != 1 || ids[1] != 2 {
		t.Fatalf("final order = %v", ids)
	}
}

type blockingDecodeModel struct{ entered, release, returned chan struct{} }

func (m *blockingDecodeModel) Decode(context.Context, speech.AudioBuffer, asr.DecodeOptions) (asr.SegmentResult, error) {
	close(m.entered)
	<-m.release
	close(m.returned)
	return asr.SegmentResult{Text: "ok"}, nil
}
func (m *blockingDecodeModel) NewStream(context.Context, asr.DecodeOptions) (asr.ASRStream, error) {
	return nil, speech.NewError(speech.CodeUnsupported, "offline")
}
func (m *blockingDecodeModel) Close() error { return nil }

func TestCancelKeepsRunningDecodeAudioLease(t *testing.T) {
	model := &blockingDecodeModel{entered: make(chan struct{}), release: make(chan struct{}), returned: make(chan struct{})}
	var once sync.Once
	unblock := func() { once.Do(func() { close(model.release) }) }
	defer unblock()
	v := &scriptedNative{feed: []speech.VADSegment{{StartSample: 0, EndSample: 100, Speech: true}}}
	r := newRig(t, rigOptions{tweak: func(o *Options) { o.VAD = v; o.ASR = model }})
	if err := r.session.Feed(context.Background(), pcm(100, 1000)); err != nil {
		t.Fatal(err)
	}
	<-model.entered
	sb, err := r.budget.Session("s1")
	if err != nil {
		t.Fatal(err)
	}
	if err := r.session.Cancel(); err != nil {
		t.Fatal(err)
	}
	if got := sb.Used(); got < 400 {
		t.Fatalf("running decode lost its pending lease: used=%d", got)
	}
	unblock()
	<-model.returned
	deadline := time.After(2 * time.Second)
	for sb.Used() != 0 {
		select {
		case <-deadline:
			t.Fatalf("audio lease retained after decode: %d", sb.Used())
		default:
			runtime.Gosched()
		}
	}
}

func TestDecodeDeadlineKeepsResourcesUntilProviderReturns(t *testing.T) {
	model := &blockingDecodeModel{entered: make(chan struct{}), release: make(chan struct{}), returned: make(chan struct{})}
	var once sync.Once
	unblock := func() { once.Do(func() { close(model.release) }) }
	defer unblock()
	v := &scriptedNative{feed: []speech.VADSegment{{StartSample: 0, EndSample: 100, Speech: true}}}
	r := newRig(t, rigOptions{tweak: func(o *Options) {
		o.VAD = v
		o.ASR = model
		o.DecodeTimeout = config.AudioTimeout{Base: config.Duration(40 * time.Millisecond), Max: config.Duration(40 * time.Millisecond)}
	}})
	if err := r.session.Feed(context.Background(), pcm(100, 1000)); err != nil {
		t.Fatal(err)
	}
	<-model.entered
	finished := make(chan struct{})
	go func() { _, _ = r.session.Finish(context.Background()); close(finished) }()
	select {
	case <-r.done:
	case <-time.After(time.Second):
		t.Fatal("deadline did not terminate blocked session")
	}
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("Finish did not return")
	}
	terminals := 0
	for _, ev := range r.collected() {
		if p, ok := ev.Payload.(speech.ErrorPayload); ok && p.Terminal {
			terminals++
			if p.Error.Code != speech.CodeDeadlineExceeded {
				t.Fatalf("terminal code = %v", p.Error.Code)
			}
		}
	}
	if terminals != 1 || len(r.finals()) != 0 {
		t.Fatalf("terminals=%d finals=%v", terminals, r.finals())
	}
	sb, err := r.budget.Session("s1")
	if err != nil {
		t.Fatal(err)
	}
	if sb.Used() < 400 {
		t.Fatalf("running decode lost audio lease: %d", sb.Used())
	}
	next := make(chan struct{})
	_, err = r.scheduler.Submit(context.Background(), scheduler.Task{ID: "next", Lane: scheduler.LaneHeavy, Run: func(context.Context) error { close(next); return nil }})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-next:
		t.Fatal("heavy lane released while provider running")
	case <-time.After(30 * time.Millisecond):
	}
	unblock()
	select {
	case <-next:
	case <-time.After(time.Second):
		t.Fatal("heavy lane not released")
	}
	deadline := time.After(time.Second)
	for sb.Used() != 0 {
		select {
		case <-deadline:
			t.Fatalf("audio lease retained: %d", sb.Used())
		default:
			runtime.Gosched()
		}
	}
	if len(r.finals()) != 0 {
		t.Fatalf("late result committed: %v", r.finals())
	}
}

func TestDecodeDeadlineCompetesWithCancelAndDrain(t *testing.T) {
	for _, mode := range []string{"cancel", "drain"} {
		t.Run(mode, func(t *testing.T) {
			model := &blockingDecodeModel{entered: make(chan struct{}), release: make(chan struct{}), returned: make(chan struct{})}
			var once sync.Once
			unblock := func() { once.Do(func() { close(model.release) }) }
			defer unblock()
			v := &scriptedNative{feed: []speech.VADSegment{{StartSample: 0, EndSample: 100, Speech: true}}}
			r := newRig(t, rigOptions{tweak: func(o *Options) {
				o.VAD = v
				o.ASR = model
				o.DecodeTimeout = config.AudioTimeout{Base: config.Duration(100 * time.Millisecond), Max: config.Duration(100 * time.Millisecond)}
				o.FinishDrainTimeout = config.AudioTimeout{Base: config.Duration(30 * time.Millisecond), Max: config.Duration(30 * time.Millisecond)}
			}})
			if err := r.session.Feed(context.Background(), pcm(100, 1000)); err != nil {
				t.Fatal(err)
			}
			<-model.entered
			if mode == "cancel" {
				if err := r.session.Cancel(); err != nil {
					t.Fatal(err)
				}
			} else {
				go func() { _, _ = r.session.Finish(context.Background()) }()
			}
			r.waitDone(t)
			sb, err := r.budget.Session("s1")
			if err != nil {
				t.Fatal(err)
			}
			if sb.Used() < 400 {
				t.Fatalf("lease released before Decode returned: %d", sb.Used())
			}
			time.Sleep(120 * time.Millisecond)
			unblock()
			<-model.returned
			deadline := time.After(time.Second)
			for sb.Used() != 0 {
				select {
				case <-deadline:
					t.Fatalf("lease retained: %d", sb.Used())
				default:
					runtime.Gosched()
				}
			}
			terminals := 0
			for _, ev := range r.collected() {
				if p, ok := ev.Payload.(speech.ErrorPayload); ok && p.Terminal {
					terminals++
					if mode == "drain" && p.Error.Code != speech.CodeDeadlineExceeded {
						t.Fatalf("drain code = %v", p.Error.Code)
					}
				}
			}
			if (mode == "drain" && terminals != 1) || (mode == "cancel" && terminals > 1) || len(r.finals()) != 0 {
				t.Fatalf("terminal errors=%d finals=%v", terminals, r.finals())
			}
		})
	}
}
