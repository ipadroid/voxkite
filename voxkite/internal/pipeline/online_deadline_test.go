package pipeline

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/internal/scheduler"
	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/speech"
)

type deadlineOnlineStream struct {
	onlineFakeStream
	stage            string
	entered, release chan struct{}
	muCalls          sync.Mutex
	calls            []string
}

func (s *deadlineOnlineStream) call(stage string) {
	s.muCalls.Lock()
	s.calls = append(s.calls, stage)
	s.muCalls.Unlock()
	if stage == s.stage {
		close(s.entered)
		<-s.release
	}
}
func (s *deadlineOnlineStream) Feed(context.Context, speech.AudioBuffer) error {
	s.call("feed")
	return nil
}
func (s *deadlineOnlineStream) DecodeAvailable(context.Context) ([]asr.SegmentResult, error) {
	s.call("decode")
	return []asr.SegmentResult{{Text: "late final"}}, nil
}
func (s *deadlineOnlineStream) Partial(context.Context) (asr.SegmentResult, error) {
	s.call("partial")
	return asr.SegmentResult{Text: "late partial"}, nil
}
func (s *deadlineOnlineStream) Finish(context.Context) (asr.SegmentResult, error) {
	s.call("finish")
	return asr.SegmentResult{Text: "late finish"}, nil
}
func (s *deadlineOnlineStream) snapshot() []string {
	s.muCalls.Lock()
	defer s.muCalls.Unlock()
	return append([]string(nil), s.calls...)
}

func TestOnlineDecodeDeadlineRetainsResources(t *testing.T) {
	for _, stage := range []string{"feed", "decode", "partial", "finish"} {
		t.Run(stage, func(t *testing.T) {
			stream := &deadlineOnlineStream{stage: stage, entered: make(chan struct{}), release: make(chan struct{})}
			var once sync.Once
			release := func() { once.Do(func() { close(stream.release) }) }
			defer release()
			timeout := config.AudioTimeout{Base: config.Duration(60 * time.Millisecond), Max: config.Duration(60 * time.Millisecond)}
			rig := newOnlineRig(t, onlineRigOptions{stream: stream, preview: true, decodeTimeout: timeout})
			var err error
			if stage == "finish" {
				err = rig.engine.Flush(context.Background())
			} else {
				err = rig.engine.Audio(context.Background(), onlineChunk(1600))
			}
			if err != nil {
				t.Fatal(err)
			}
			onlineWait(t, stream.entered, "provider")
			select {
			case <-rig.sink.done:
			case <-time.After(time.Second):
				t.Fatal("deadline did not fail while provider blocked")
			}
			errs := rig.sink.failures()
			if len(errs) != 1 || speech.CodeOf(errs[0]) != speech.CodeDeadlineExceeded {
				t.Fatalf("failures: %v", errs)
			}
			if stage != "finish" && rig.sessionBudget.Used() < 6400 {
				t.Fatalf("lost audio lease: %d", rig.sessionBudget.Used())
			}
			next := make(chan struct{})
			_, err = rig.scheduler.Submit(context.Background(), scheduler.Task{ID: "next", Lane: scheduler.LaneHeavy, Run: func(context.Context) error { close(next); return nil }})
			if err != nil {
				t.Fatal(err)
			}
			select {
			case <-next:
				t.Fatal("heavy slot released early")
			case <-time.After(30 * time.Millisecond):
			}
			closeReturned := make(chan struct{})
			go func() { _ = rig.engine.Close(); close(closeReturned) }()
			select {
			case <-rig.engine.(interface{ CloseDone() <-chan struct{} }).CloseDone():
				t.Fatal("closed while provider blocked")
			case <-time.After(30 * time.Millisecond):
			}
			release()
			onlineWait(t, closeReturned, "Close")
			onlineWait(t, rig.engine.(interface{ CloseDone() <-chan struct{} }).CloseDone(), "stream close")
			onlineWait(t, next, "heavy slot release")
			if rig.sessionBudget.Used() != 0 {
				t.Fatalf("audio still held: %d", rig.sessionBudget.Used())
			}
			expected := map[string]int{"feed": 1, "decode": 2, "partial": 3, "finish": 1}[stage]
			if calls := stream.snapshot(); len(calls) != expected {
				t.Fatalf("calls after deadline: %v", calls)
			}
			if len(rig.sink.failures()) != 1 || len(rig.sink.finalSegments()) != 0 || len(rig.sink.partialSegments()) != 0 || len(rig.sink.transcripts()) != 0 {
				t.Fatalf("late events: %v", rig.sink.eventOrder())
			}
		})
	}
}

func TestOnlineDeadlineCancellationDoesNotFail(t *testing.T) {
	stream := &deadlineOnlineStream{stage: "feed", entered: make(chan struct{}), release: make(chan struct{})}
	var once sync.Once
	release := func() { once.Do(func() { close(stream.release) }) }
	defer release()
	timeout := config.AudioTimeout{Base: config.Duration(60 * time.Millisecond), Max: config.Duration(60 * time.Millisecond)}
	rig := newOnlineRig(t, onlineRigOptions{stream: stream, decodeTimeout: timeout})
	if err := rig.engine.Audio(context.Background(), onlineChunk(100)); err != nil {
		t.Fatal(err)
	}
	onlineWait(t, stream.entered, "provider")
	rig.engine.Cancel()
	time.Sleep(100 * time.Millisecond)
	release()
	if err := rig.engine.Close(); err != nil {
		t.Fatal(err)
	}
	if got := rig.sink.failures(); len(got) != 0 {
		t.Fatalf("cancellation reported as failure: %v", got)
	}
	if calls := stream.snapshot(); len(calls) != 1 {
		t.Fatalf("calls after cancellation: %v", calls)
	}
}

type sharedBudgetOnlineStream struct {
	onlineFakeStream
	deadlines chan time.Time
}

func (s *sharedBudgetOnlineStream) record(ctx context.Context) {
	deadline, _ := ctx.Deadline()
	s.deadlines <- deadline
}
func (s *sharedBudgetOnlineStream) Feed(ctx context.Context, _ speech.AudioBuffer) error {
	s.record(ctx)
	return nil
}
func (s *sharedBudgetOnlineStream) DecodeAvailable(ctx context.Context) ([]asr.SegmentResult, error) {
	s.record(ctx)
	return nil, nil
}
func (s *sharedBudgetOnlineStream) Partial(ctx context.Context) (asr.SegmentResult, error) {
	s.record(ctx)
	return asr.SegmentResult{}, nil
}

func TestOnlineDecodeStagesShareDeadline(t *testing.T) {
	stream := &sharedBudgetOnlineStream{deadlines: make(chan time.Time, 3)}
	timeout := config.AudioTimeout{Base: config.Duration(time.Second), Max: config.Duration(time.Second)}
	rig := newOnlineRig(t, onlineRigOptions{stream: stream, preview: true, decodeTimeout: timeout})
	if err := rig.engine.Audio(context.Background(), onlineChunk(100)); err != nil {
		t.Fatal(err)
	}
	var deadlines [3]time.Time
	for i := range deadlines {
		select {
		case deadlines[i] = <-stream.deadlines:
		case <-time.After(time.Second):
			t.Fatal("stage did not run")
		}
	}
	if deadlines[0].IsZero() || !deadlines[0].Equal(deadlines[1]) || !deadlines[0].Equal(deadlines[2]) {
		t.Fatalf("stages have different deadlines: %v", deadlines)
	}
}
