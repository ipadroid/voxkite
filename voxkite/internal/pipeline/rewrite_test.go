package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/llmruntime"
	"github.com/ipadroid/voxkite/internal/resource"
	"github.com/ipadroid/voxkite/internal/scheduler"
	"github.com/ipadroid/voxkite/internal/session"
	"github.com/ipadroid/voxkite/internal/transcript"
	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/rewrite"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/mock"
)

// rewriteRecorder records the events of the scheduler.
type rewriteRecorder struct {
	mu     sync.Mutex
	events []scheduler.Event
}

// record stores one event of the scheduler.
func (r *rewriteRecorder) record(ev scheduler.Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, ev)
}

// started returns the events of the tasks that started.
func (r *rewriteRecorder) started() []scheduler.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []scheduler.Event
	for _, ev := range r.events {
		if ev.Type == scheduler.EventStarted {
			out = append(out, ev)
		}
	}
	return out
}

// rewriteTasks returns the events of the tasks of the post-processing.
func (r *rewriteRecorder) rewriteTasks() []scheduler.Event {
	var out []scheduler.Event
	for _, ev := range r.started() {
		if strings.Contains(ev.TaskID, "#rewrite-") {
			out = append(out, ev)
		}
	}
	return out
}

// rewriteNormalizer returns the normalizer of the tests.
func rewriteNormalizer(t *testing.T) *transcript.Normalizer {
	t.Helper()
	normalizer, err := transcript.NewNormalizer(transcript.NormalizeOptions{CollapseWhitespace: true})
	if err != nil {
		t.Fatalf("new normalizer: %v", err)
	}
	return normalizer
}

// shortQueueWait shortens the wait of a post-processing for the heavy slot
// and restores the default when the test ends.
func shortQueueWait(t *testing.T, d time.Duration) {
	t.Helper()
	previous := rewriteQueueWait
	rewriteQueueWait = d
	t.Cleanup(func() { rewriteQueueWait = previous })
}

// rewriteWaitFor polls a condition with a bound.
func rewriteWaitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("timeout while waiting for %s", what)
}

// blockingASR is a recognition model that waits for the test before it
// answers. It holds the heavy lane while the test prepares the next task
// of the lane.
type blockingASR struct {
	// release lets the decoder answer.
	release chan struct{}
	// entered is closed when the decoder is asked to decode.
	entered chan struct{}
	// once guards the closing of entered.
	once sync.Once
	// releaseOnce guards the closing of release.
	releaseOnce sync.Once
	// text is the transcript of the decoder.
	text string
}

// newBlockingASR builds a decoder that waits for the test.
func newBlockingASR(text string) *blockingASR {
	return &blockingASR{
		release: make(chan struct{}),
		entered: make(chan struct{}),
		text:    text,
	}
}

// enter waits until the decoder is asked to decode.
func (b *blockingASR) enter(t *testing.T) {
	t.Helper()
	select {
	case <-b.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the decoder was never called")
	}
}

// releaseDecode lets the decoder answer.
func (b *blockingASR) releaseDecode() {
	b.releaseOnce.Do(func() { close(b.release) })
}

// Decode waits for the test and answers with the scripted text.
func (b *blockingASR) Decode(ctx context.Context, buf speech.AudioBuffer, _ asr.DecodeOptions) (asr.SegmentResult, error) {
	b.once.Do(func() { close(b.entered) })
	select {
	case <-b.release:
	case <-ctx.Done():
		return asr.SegmentResult{}, ctx.Err()
	}
	return asr.SegmentResult{Text: b.text, StartSample: buf.StartSample, EndSample: buf.StartSample + int64(len(buf.Samples))}, nil
}

// NewStream refuses to open a decoder.
func (b *blockingASR) NewStream(context.Context, asr.DecodeOptions) (asr.ASRStream, error) {
	return nil, speech.NewError(speech.CodeUnsupported, "the blocking model opens no stream")
}

// Close releases the model.
func (b *blockingASR) Close() error { return nil }

// heavyBlocker occupies the heavy lane until the test releases it.
type heavyBlocker struct {
	// running is closed when the task of the blocker runs.
	running chan struct{}
	// release lets the task of the blocker return.
	release chan struct{}
	// once guards the closing of running.
	once sync.Once
	// releaseOnce guards the closing of release.
	releaseOnce sync.Once
}

// newHeavyBlocker builds a task that occupies the heavy lane.
func newHeavyBlocker() *heavyBlocker {
	return &heavyBlocker{running: make(chan struct{}), release: make(chan struct{})}
}

// run occupies the heavy lane until the test releases it.
func (b *heavyBlocker) run(ctx context.Context) error {
	b.once.Do(func() { close(b.running) })
	select {
	case <-b.release:
	case <-ctx.Done():
		return ctx.Err()
	}
	return nil
}

// started reports whether the task of the blocker runs.
func (b *heavyBlocker) started() bool {
	select {
	case <-b.running:
		return true
	default:
		return false
	}
}

// releaseTask lets the task of the blocker return.
func (b *heavyBlocker) releaseTask() {
	b.releaseOnce.Do(func() { close(b.release) })
}

// submitBlocker queues a task that occupies the heavy lane.
//
// The identifier and the session of the task are given by the caller: a
// task of another session takes the heavy lane before the tasks of the
// session of the test.
func submitBlocker(t *testing.T, sched *scheduler.Scheduler, id string, blocker *heavyBlocker) {
	t.Helper()
	if _, err := sched.Submit(context.Background(), scheduler.Task{
		ID:        id,
		Lane:      scheduler.LaneHeavy,
		Priority:  0,
		SessionID: id,
		Run:       blocker.run,
	}); err != nil {
		t.Fatalf("submit the blocker: %v", err)
	}
}

func TestTheRewriteRunsOnTheHeavyLane(t *testing.T) {
	recorder := &rewriteRecorder{}
	rewriter := &spyRewriter{text: "hello, world!"}
	processor := transcript.NewProcessor(rewriteNormalizer(t), rewriter)
	r := newRig(t, rigOptions{
		vad:       mock.VADOptions{Mode: mock.VADFrameProbability, Script: speechScript(10, 20)},
		asr:       mock.ASROptions{TextFunc: func(buf speech.AudioBuffer, call int) string { return "hello  world" }},
		cfg:       speech.SessionConfig{Mode: speech.ModeRewrite},
		processor: processor,
		onEvent:   recorder.record,
		tweak:     func(o *Options) { o.DecodePriority = 5 },
	})

	if err := r.session.Feed(context.Background(), pcm(30*windowSamples, 1000)); err != nil {
		t.Fatalf("feed: %v", err)
	}
	got, err := r.session.Finish(context.Background())
	if err != nil {
		t.Fatalf("finish: %v", err)
	}
	r.waitDone(t)

	if rewriter.callCount() != 1 {
		t.Fatalf("the rewriter was called %d times, want 1", rewriter.callCount())
	}
	if got.RawText != "hello  world" {
		t.Fatalf("raw text = %q, want %q", got.RawText, "hello  world")
	}
	if got.SelectedText != "hello, world!" {
		t.Fatalf("selected text = %q, want %q", got.SelectedText, "hello, world!")
	}
	corrections := r.corrections()
	if len(corrections) != 1 {
		t.Fatalf("corrected events = %d, want 1", len(corrections))
	}
	if corrections[0].Text != "hello, world!" {
		t.Fatalf("corrected text = %q, want %q", corrections[0].Text, "hello, world!")
	}

	tasks := recorder.rewriteTasks()
	if len(tasks) != 1 {
		t.Fatalf("the heavy lane ran %d post-processing tasks, want 1", len(tasks))
	}
	if tasks[0].Lane != scheduler.LaneHeavy {
		t.Fatalf("the lane of the post-processing is %q, want %q", tasks[0].Lane, scheduler.LaneHeavy)
	}
	if tasks[0].Priority != 4 {
		t.Fatalf("the priority of the post-processing is %d, want 4", tasks[0].Priority)
	}
	rewriteWaitFor(t, "the heavy slot to be free", func() bool {
		return r.scheduler.Stats().HeavyRunning == 0
	})
}

func TestTheRawAndTheFastModeNeverSubmitATask(t *testing.T) {
	tests := []struct {
		name    string
		mode    speech.Mode
		purpose speech.Purpose
	}{
		{name: "raw", mode: speech.ModeRaw},
		{name: "fast", mode: speech.ModeFast},
		{name: "assessment", mode: speech.ModeRaw, purpose: speech.PurposeAssessment},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			recorder := &rewriteRecorder{}
			rewriter := &spyRewriter{text: "rewritten"}
			processor := transcript.NewProcessor(rewriteNormalizer(t), rewriter)
			r := newRig(t, rigOptions{
				vad:       mock.VADOptions{Mode: mock.VADFrameProbability, Script: speechScript(10, 20)},
				asr:       mock.ASROptions{TextFunc: func(buf speech.AudioBuffer, call int) string { return "hello  world" }},
				cfg:       speech.SessionConfig{Mode: tc.mode, Purpose: tc.purpose},
				processor: processor,
				onEvent:   recorder.record,
			})

			if err := r.session.Feed(context.Background(), pcm(30*windowSamples, 1000)); err != nil {
				t.Fatalf("feed: %v", err)
			}
			got, err := r.session.Finish(context.Background())
			if err != nil {
				t.Fatalf("finish: %v", err)
			}
			r.waitDone(t)

			if tasks := recorder.rewriteTasks(); len(tasks) != 0 {
				t.Fatalf("the heavy lane ran %d post-processing tasks, want 0", len(tasks))
			}
			if rewriter.callCount() != 0 {
				t.Fatalf("the rewriter was called %d times, want 0", rewriter.callCount())
			}
			if stats := r.scheduler.Stats(); stats.Submitted != 1 {
				t.Fatalf("the scheduler accepted %d tasks, want 1", stats.Submitted)
			}
			if got.SelectedText != got.RawText && tc.mode == speech.ModeRaw {
				t.Fatalf("selected text = %q, want the raw text %q", got.SelectedText, got.RawText)
			}
			if tc.purpose == speech.PurposeAssessment && len(r.corrections()) != 0 {
				t.Fatalf("corrected events = %d, want 0", len(r.corrections()))
			}
		})
	}
}

func TestTheRewriteFallsBackToRawWhenTheHeavySlotIsBusy(t *testing.T) {
	shortQueueWait(t, 150*time.Millisecond)
	decoder := newBlockingASR("hello  world")
	rewriter := &spyRewriter{text: "hello, world!"}
	processor := transcript.NewProcessor(rewriteNormalizer(t), rewriter)
	r := newRig(t, rigOptions{
		vad:       mock.VADOptions{Mode: mock.VADFrameProbability, Script: speechScript(10, 20)},
		cfg:       speech.SessionConfig{Mode: speech.ModeRewrite},
		processor: processor,
		tweak:     func(o *Options) { o.ASR = decoder },
	})
	blocker := newHeavyBlocker()
	defer blocker.releaseTask()

	if err := r.session.Feed(context.Background(), pcm(30*windowSamples, 1000)); err != nil {
		t.Fatalf("feed: %v", err)
	}
	decoder.enter(t)
	submitBlocker(t, r.scheduler, "blocker", blocker)
	decoder.releaseDecode()

	rewriteWaitFor(t, "the blocker to run", blocker.started)
	got, err := r.session.Finish(context.Background())
	if err != nil {
		t.Fatalf("finish: %v", err)
	}
	r.waitDone(t)

	if got.SelectedText != got.RawText {
		t.Fatalf("selected text = %q, want the raw text %q", got.SelectedText, got.RawText)
	}
	if got.RewrittenText != "" {
		t.Fatalf("rewritten text = %q, want an empty text", got.RewrittenText)
	}
	if !strings.Contains(strings.Join(got.Warnings, ";"), "rewrite skipped") {
		t.Fatalf("the warnings are %v, want a warning about the skipped post-processing", got.Warnings)
	}
	if rewriter.callCount() != 0 {
		t.Fatalf("the rewriter was called %d times, want 0", rewriter.callCount())
	}
	if failures := r.session.State(); failures != speech.StateCompleted {
		t.Fatalf("the state of the session is %q, want %q", failures, speech.StateCompleted)
	}
}

func TestTheRewriteFallsBackToRawWhenTheHeavyQueueIsFull(t *testing.T) {
	schedOpts := scheduler.Options{
		HeavySlots:    1,
		LightSlots:    1,
		MaxHeavyQueue: 1,
		MaxLightQueue: 8,
		AgingInterval: time.Second,
	}
	decoder := newBlockingASR("hello  world")
	rewriter := &spyRewriter{text: "hello, world!"}
	processor := transcript.NewProcessor(rewriteNormalizer(t), rewriter)
	rig := newRewriteRig(t, rigOptions{
		vad:              mock.VADOptions{Mode: mock.VADFrameProbability, Script: speechScript(10, 20)},
		cfg:              speech.SessionConfig{Mode: speech.ModeRewrite},
		processor:        processor,
		schedulerOptions: &schedOpts,
		tweak:            func(o *Options) { o.ASR = decoder },
	})
	blocker := newHeavyBlocker()
	defer blocker.releaseTask()

	ctx := context.Background()
	if err := rig.engine.Audio(ctx, rewriteChunk(30*windowSamples)); err != nil {
		t.Fatalf("audio: %v", err)
	}
	if err := rig.engine.Flush(ctx); err != nil {
		t.Fatalf("flush: %v", err)
	}
	// The decoding of the segment holds the heavy lane.
	decoder.enter(t)
	// The queue of the heavy lane holds one task: the post-processing is
	// refused while the decoding still holds the slot. The flush already
	// marked the session as draining, so the post-processing is submitted
	// by the decoding task itself.
	submitBlocker(t, rig.scheduler, "blocker", blocker)
	decoder.releaseDecode()

	rewriteWaitFor(t, "the transcript of the session", func() bool {
		return len(rig.sink.transcripts()) == 1
	})
	got := rig.sink.transcripts()[0]

	if got.SelectedText != got.RawText {
		t.Fatalf("selected text = %q, want the raw text %q", got.SelectedText, got.RawText)
	}
	if got.RewrittenText != "" {
		t.Fatalf("rewritten text = %q, want an empty text", got.RewrittenText)
	}
	if !strings.Contains(strings.Join(got.Warnings, ";"), "rewrite skipped") {
		t.Fatalf("the warnings are %v, want a warning about the skipped post-processing", got.Warnings)
	}
	if rewriter.callCount() != 0 {
		t.Fatalf("the rewriter was called %d times, want 0", rewriter.callCount())
	}
	if stats := rig.scheduler.Stats(); stats.Rejected != 1 {
		t.Fatalf("the scheduler refused %d tasks, want 1", stats.Rejected)
	}
	if failures := rig.sink.failures(); len(failures) != 0 {
		t.Fatalf("failures = %v, want none", failures)
	}
}

// TestTheRunnerIsRefusedWhenTheHeavyQueueIsFull asserts that the
// post-processing is refused when the queue of the heavy lane is full.
//
// The test drives the runner directly: the refusal of the scheduler is the
// outcome under test, not the timing of the dispatch.
func TestTheRunnerIsRefusedWhenTheHeavyQueueIsFull(t *testing.T) {
	sched, err := scheduler.New(scheduler.Options{
		HeavySlots:    1,
		LightSlots:    1,
		MaxHeavyQueue: 1,
		MaxLightQueue: 8,
		AgingInterval: time.Second,
	})
	if err != nil {
		t.Fatalf("new scheduler: %v", err)
	}
	t.Cleanup(func() { _ = sched.Close(context.Background()) })

	// A task of another session occupies the heavy slot.
	blocker := newHeavyBlocker()
	defer blocker.releaseTask()
	submitBlocker(t, sched, "blocker", blocker)
	rewriteWaitFor(t, "the blocker to run", blocker.started)
	// A second task fills the queue of the heavy lane. The queue holds
	// the task as long as the blocker occupies the slot.
	filler := newHeavyBlocker()
	defer filler.releaseTask()
	submitBlocker(t, sched, "filler", filler)

	rewriter := &spyRewriter{text: "hello, world!"}
	processor := transcript.NewProcessor(rewriteNormalizer(t), rewriter)
	runner := newRewriteRunner(sched, "s1", 0)
	job, err := runner.submit(context.Background(), processor, transcript.Input{
		Text:    "hello  world",
		Mode:    speech.ModeRewrite,
		Purpose: speech.PurposeGeneral,
	})
	if err == nil {
		t.Fatal("the post-processing was not refused")
	}
	if job != nil {
		t.Fatal("the refused post-processing returned a job")
	}
	if got := speech.CodeOf(err); got != speech.CodeBackpressure {
		t.Fatalf("code = %s, want %s (err=%v)", got, speech.CodeBackpressure, err)
	}
	if got := rewriteSubmitWarning(err); got != rewriteUnavailableWarning {
		t.Fatalf("warning = %q, want %q", got, rewriteUnavailableWarning)
	}
	if rewriter.callCount() != 0 {
		t.Fatalf("the rewriter was called %d times, want 0", rewriter.callCount())
	}
	if stats := sched.Stats(); stats.Rejected != 1 {
		t.Fatalf("the scheduler refused %d tasks, want 1", stats.Rejected)
	}
}

// TestTheRunnerGivesUpWhenTheHeavySlotStaysBusy asserts that the
// post-processing gives up when the heavy slot stays busy.
//
// The test drives the time source of the runner: the wait for the heavy
// slot expires at a moment the test chooses, so the case does not depend on
// the wall clock.
func TestTheRunnerGivesUpWhenTheHeavySlotStaysBusy(t *testing.T) {
	sched, err := scheduler.New(scheduler.Options{
		HeavySlots:    1,
		LightSlots:    1,
		MaxHeavyQueue: 8,
		MaxLightQueue: 8,
		AgingInterval: time.Second,
	})
	if err != nil {
		t.Fatalf("new scheduler: %v", err)
	}
	t.Cleanup(func() { _ = sched.Close(context.Background()) })

	blocker := newHeavyBlocker()
	defer blocker.releaseTask()
	submitBlocker(t, sched, "blocker", blocker)
	rewriteWaitFor(t, "the blocker to run", blocker.started)

	rewriter := &spyRewriter{text: "hello, world!"}
	processor := transcript.NewProcessor(rewriteNormalizer(t), rewriter)
	clk := mock.NewFakeClock(time.Now())
	runner := newRewriteRunner(sched, "s1", 0)
	runner.clk = clk
	runner.queueWait = 2 * time.Second
	job, err := runner.submit(context.Background(), processor, transcript.Input{
		Text:    "hello  world",
		Mode:    speech.ModeRewrite,
		Purpose: speech.PurposeGeneral,
	})
	if err != nil {
		t.Fatalf("submit the post-processing: %v", err)
	}
	outcomes := make(chan rewriteOutcome, 1)
	go func() { outcomes <- runner.wait(context.Background(), job) }()
	// The task waits for the heavy slot.
	rewriteWaitFor(t, "the post-processing to wait", func() bool {
		return sched.Stats().HeavyQueued == 1
	})
	rewriteWaitFor(t, "the wait of the post-processing", func() bool {
		return clk.PendingTimers() > 0
	})
	// The queue wait expires.
	clk.Advance(2 * time.Second)

	var outcome rewriteOutcome
	select {
	case outcome = <-outcomes:
	case <-time.After(5 * time.Second):
		t.Fatal("the post-processing never gave up")
	}
	if !outcome.skipped {
		t.Fatal("the post-processing was not skipped")
	}
	if outcome.warning != rewriteTimeoutWarning {
		t.Fatalf("warning = %q, want %q", outcome.warning, rewriteTimeoutWarning)
	}
	if rewriter.callCount() != 0 {
		t.Fatalf("the rewriter was called %d times, want 0", rewriter.callCount())
	}
	rewriteWaitFor(t, "the task to be canceled", func() bool {
		return sched.Stats().Canceled == 1
	})
}

func TestTheRewriteFallsBackToRawWhenTheSessionIsCanceled(t *testing.T) {
	shortQueueWait(t, 10*time.Second)
	decoder := newBlockingASR("hello  world")
	rewriter := &spyRewriter{text: "hello, world!"}
	processor := transcript.NewProcessor(rewriteNormalizer(t), rewriter)
	rig := newRewriteRig(t, rigOptions{
		vad:       mock.VADOptions{Mode: mock.VADFrameProbability, Script: speechScript(10, 20)},
		cfg:       speech.SessionConfig{Mode: speech.ModeRewrite},
		processor: processor,
		tweak:     func(o *Options) { o.ASR = decoder },
	})
	blocker := newHeavyBlocker()
	defer blocker.releaseTask()

	ctx := context.Background()
	if err := rig.engine.Audio(ctx, rewriteChunk(30*windowSamples)); err != nil {
		t.Fatalf("audio: %v", err)
	}
	if err := rig.engine.Flush(ctx); err != nil {
		t.Fatalf("flush: %v", err)
	}
	// The decoding of the segment holds the heavy lane.
	decoder.enter(t)
	// A task of another session takes the lane as soon as the decoding
	// ends: the post-processing has to wait for it.
	submitBlocker(t, rig.scheduler, "blocker", blocker)
	decoder.releaseDecode()

	rewriteWaitFor(t, "the blocker to run", blocker.started)
	rewriteWaitFor(t, "the post-processing to wait", func() bool {
		return rig.scheduler.Stats().HeavyQueued == 1
	})
	rig.engine.Cancel()

	rewriteWaitFor(t, "the transcript of the canceled session", func() bool {
		return len(rig.sink.transcripts()) == 1
	})
	got := rig.sink.transcripts()[0]
	if got.SelectedText != got.RawText {
		t.Fatalf("selected text = %q, want the raw text %q", got.SelectedText, got.RawText)
	}
	if !strings.Contains(strings.Join(got.Warnings, ";"), "rewrite skipped") {
		t.Fatalf("the warnings are %v, want a warning about the skipped post-processing", got.Warnings)
	}
	if rewriter.callCount() != 0 {
		t.Fatalf("the rewriter was called %d times, want 0", rewriter.callCount())
	}
	if failures := rig.sink.failures(); len(failures) != 0 {
		t.Fatalf("failures = %v, want none", failures)
	}
}

func TestTheOnlineRewriteRunsOnTheHeavyLane(t *testing.T) {
	recorder := &rewriteRecorder{}
	rewriter := &spyRewriter{text: "hello, world!"}
	processor := transcript.NewProcessor(rewriteNormalizer(t), rewriter)
	rig := newOnlineRig(t, onlineRigOptions{
		stream:    onlineStreamWithText("hello  world"),
		mode:      speech.ModeRewrite,
		processor: processor,
		onEvent:   recorder.record,
	})
	ctx := context.Background()
	if err := rig.engine.Audio(ctx, onlineChunk(1600)); err != nil {
		t.Fatalf("audio: %v", err)
	}
	if err := rig.engine.Flush(ctx); err != nil {
		t.Fatalf("flush: %v", err)
	}
	onlineWait(t, rig.sink.done, "the transcript")

	tasks := recorder.rewriteTasks()
	if len(tasks) != 1 {
		t.Fatalf("the heavy lane ran %d post-processing tasks, want 1", len(tasks))
	}
	if tasks[0].Lane != scheduler.LaneHeavy {
		t.Fatalf("the lane of the post-processing is %q, want %q", tasks[0].Lane, scheduler.LaneHeavy)
	}
	if tasks[0].Priority >= 0 {
		t.Fatalf("the priority of the post-processing is %d, want a priority below the decodes", tasks[0].Priority)
	}
	transcripts := rig.sink.transcripts()
	if len(transcripts) != 1 {
		t.Fatalf("transcripts = %d, want 1", len(transcripts))
	}
	if transcripts[0].SelectedText != "hello, world!" {
		t.Fatalf("selected text = %q, want %q", transcripts[0].SelectedText, "hello, world!")
	}
	if transcripts[0].RawText != "hello  world" {
		t.Fatalf("raw text = %q, want %q", transcripts[0].RawText, "hello  world")
	}
	order := rig.sink.eventOrder()
	want := []string{"segment", "corrected", "complete"}
	if len(order) != len(want) {
		t.Fatalf("the events are %v, want %v", order, want)
	}
	for i, kind := range want {
		if order[i] != kind {
			t.Fatalf("the event %d is %q, want %q (%v)", i, order[i], kind, order)
		}
	}
	rewriteWaitFor(t, "the heavy slot to be free", func() bool {
		return rig.scheduler.Stats().HeavyRunning == 0
	})
}

// fakeStarter starts a fake process for the supervisor.
type fakeStarter struct {
	mu        sync.Mutex
	processes []*fakeProcess
}

// Start returns a fake process.
func (s *fakeStarter) Start(context.Context, llmruntime.ProcessSpec) (llmruntime.Process, error) {
	proc := &fakeProcess{baseURL: "http://127.0.0.1:65535"}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.processes = append(s.processes, proc)
	return proc, nil
}

// fakeProcess is a process the supervisor started itself.
type fakeProcess struct {
	baseURL string
	mu      sync.Mutex
	stopped bool
}

// BaseURL returns the address of the fake server.
func (p *fakeProcess) BaseURL() string { return p.baseURL }

// Stop records the termination of the process.
func (p *fakeProcess) Stop() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stopped = true
	return nil
}

// wasStopped reports whether the process was stopped.
func (p *fakeProcess) wasStopped() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stopped
}

// supervisorRewriter is a rewriter that uses the managed runtime of the
// supervisor. It stands for the llama.cpp rewriter of the runtime.
type supervisorRewriter struct {
	sup   *llmruntime.Supervisor
	mu    sync.Mutex
	calls int
}

// Rewrite acquires the runtime, releases it and answers with the text of
// the request.
func (r *supervisorRewriter) Rewrite(ctx context.Context, req rewrite.RewriteRequest) (rewrite.RewriteResult, error) {
	r.mu.Lock()
	r.calls++
	r.mu.Unlock()
	if _, err := r.sup.Acquire(ctx); err != nil {
		return rewrite.RewriteResult{Text: req.Text}, err
	}
	defer func() { _ = r.sup.Release() }()
	return rewrite.RewriteResult{Text: req.Text, Provider: "supervisor"}, nil
}

// callCount returns the number of calls of the rewriter.
func (r *supervisorRewriter) callCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

func TestTheRuntimeIsUnloadedAfterTheIdlePeriod(t *testing.T) {
	dir := t.TempDir()
	install := filepath.Join(dir, "runtime")
	if err := os.MkdirAll(install, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(install, llmruntime.ServerEntrypoint), []byte("binary"), 0o600); err != nil {
		t.Fatalf("write the binary: %v", err)
	}
	model := filepath.Join(dir, "model.gguf")
	if err := os.WriteFile(model, []byte("model"), 0o600); err != nil {
		t.Fatalf("write the model: %v", err)
	}
	clk := mock.NewFakeClock(time.Now())
	starter := &fakeStarter{}
	sup, err := llmruntime.NewSupervisor(llmruntime.SupervisorOptions{
		InstallDir:     install,
		ModelPath:      model,
		IdleUnload:     30 * time.Second,
		Starter:        starter,
		Clock:          clk,
		Host:           "127.0.0.1",
		StartupTimeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("new supervisor: %v", err)
	}
	t.Cleanup(func() { _ = sup.Close() })

	rewriter := &supervisorRewriter{sup: sup}
	processor := transcript.NewProcessor(rewriteNormalizer(t), rewriter)
	r := newRig(t, rigOptions{
		vad:       mock.VADOptions{Mode: mock.VADFrameProbability, Script: speechScript(10, 20)},
		asr:       mock.ASROptions{TextFunc: func(buf speech.AudioBuffer, call int) string { return "hello  world" }},
		cfg:       speech.SessionConfig{Mode: speech.ModeSmart},
		processor: processor,
	})

	if err := r.session.Feed(context.Background(), pcm(30*windowSamples, 1000)); err != nil {
		t.Fatalf("feed: %v", err)
	}
	if _, err := r.session.Finish(context.Background()); err != nil {
		t.Fatalf("finish: %v", err)
	}
	r.waitDone(t)

	if rewriter.callCount() != 1 {
		t.Fatalf("the rewriter was called %d times, want 1", rewriter.callCount())
	}
	if !sup.Running() {
		t.Fatal("the runtime does not run after the post-processing")
	}
	// The idle period unloads the runtime again.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if !sup.Running() {
			break
		}
		clk.Advance(time.Minute)
		time.Sleep(time.Millisecond)
	}
	if sup.Running() {
		t.Fatal("the runtime still runs after the idle period")
	}
	starter.mu.Lock()
	processes := append([]*fakeProcess(nil), starter.processes...)
	starter.mu.Unlock()
	if len(processes) != 1 {
		t.Fatalf("the supervisor started %d processes, want 1", len(processes))
	}
	if !processes[0].wasStopped() {
		t.Fatal("the supervisor did not stop the process it started")
	}
	// The heavy slot is free again: the post-processing never holds it.
	rewriteWaitFor(t, "the heavy slot to be free", func() bool {
		return r.scheduler.Stats().HeavyRunning == 0
	})
}

// rewriteSink records the reports of an engine.
//
// The sink does not belong to a session: the tests that drive an engine
// directly observe the transcript of the session even when the session was
// canceled.
type rewriteSink struct {
	mu          sync.Mutex
	id          string
	budget      *resource.SessionBudget
	segments    []speech.Segment
	corrections []speech.TranscriptCorrectedPayload
	completes   []speech.Transcript
	failed      []error
}

// SessionID returns the id of the session.
func (s *rewriteSink) SessionID() string { return s.id }

// SampleRate returns the rate of the session.
func (s *rewriteSink) SampleRate() int { return 16000 }

// Budget returns the budget of the session.
func (s *rewriteSink) Budget() *resource.SessionBudget { return s.budget }

// Segment records a final segment.
func (s *rewriteSink) Segment(seg speech.Segment) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.segments = append(s.segments, seg)
	return nil
}

// Partial drops the provisional texts.
func (s *rewriteSink) Partial(speech.Segment) error { return nil }

// Speech drops the transitions.
func (s *rewriteSink) Speech(bool, int64) {}

// Corrected records a corrected text.
func (s *rewriteSink) Corrected(payload speech.TranscriptCorrectedPayload) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.corrections = append(s.corrections, payload)
}

// Complete records the transcript of the session.
func (s *rewriteSink) Complete(transcript speech.Transcript) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.completes = append(s.completes, transcript)
}

// Fail records a fatal error.
func (s *rewriteSink) Fail(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failed = append(s.failed, err)
}

// transcripts returns the transcripts of the session.
func (s *rewriteSink) transcripts() []speech.Transcript {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]speech.Transcript, len(s.completes))
	copy(out, s.completes)
	return out
}

// failures returns the fatal errors of the session.
func (s *rewriteSink) failures() []error {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]error, len(s.failed))
	copy(out, s.failed)
	return out
}

// rewriteRig is an offline engine with the resources it needs.
type rewriteRig struct {
	engine    session.Engine
	scheduler *scheduler.Scheduler
	sink      *rewriteSink
}

// rewriteChunk builds a chunk of mono PCM16 audio of n samples.
func rewriteChunk(n int) session.AudioChunk {
	data := make([]byte, 2*n)
	return session.AudioChunk{
		Format:      speech.FormatPCM16Mono16k,
		Data:        data,
		SampleCount: int64(n),
	}
}

// newRewriteRig builds an offline engine that reports to its own sink.
//
// The engine is not bound to a session: the tests that drive it observe
// every report of the engine, even the transcript of a canceled session.
func newRewriteRig(t *testing.T, o rigOptions) *rewriteRig {
	t.Helper()
	schedOpts := scheduler.Options{
		HeavySlots:    1,
		LightSlots:    1,
		MaxHeavyQueue: 8,
		MaxLightQueue: 8,
		AgingInterval: time.Second,
	}
	if o.schedulerOptions != nil {
		schedOpts = *o.schedulerOptions
	}
	if o.onEvent != nil {
		schedOpts.OnEvent = o.onEvent
	}
	sched, err := scheduler.New(schedOpts)
	if err != nil {
		t.Fatalf("new scheduler: %v", err)
	}
	t.Cleanup(func() { _ = sched.Close(context.Background()) })

	vadProvider := mock.NewVADProvider(o.vad)
	vadModel, err := vadProvider.Load(context.Background(), speech.ModelSpec{ID: "mock-vad", Path: "/mock/vad"})
	if err != nil {
		t.Fatalf("load vad: %v", err)
	}
	asrProvider := mock.NewASRProvider(o.asr)
	asrModel, err := asrProvider.Load(context.Background(), speech.ModelSpec{ID: "mock-asr", Path: "/mock/asr"})
	if err != nil {
		t.Fatalf("load asr: %v", err)
	}

	budget, err := resource.NewBudget(resource.Options{
		TotalBytes:         1 << 22,
		MaxSessionBytes:    1 << 20,
		ProviderCopyFactor: 1.0,
	})
	if err != nil {
		t.Fatalf("new budget: %v", err)
	}
	t.Cleanup(func() { _ = budget.Close() })
	sessionBudget, err := budget.Session("s1")
	if err != nil {
		t.Fatalf("session budget: %v", err)
	}

	sink := &rewriteSink{id: "s1", budget: sessionBudget}
	cfg := o.cfg
	if cfg.Format == (speech.AudioFormat{}) {
		cfg.Format = speech.FormatPCM16Mono16k
	}
	opts := Options{
		Scheduler: sched,
		ASR:       asrModel,
		VAD:       vadModel,
		VADConfig: testVADConfig(),
		Processor: o.processor,
	}
	if o.tweak != nil {
		o.tweak(&opts)
	}
	factory, err := New(opts, cfg)
	if err != nil {
		t.Fatalf("new pipeline: %v", err)
	}
	engine, err := factory(context.Background(), sink)
	if err != nil {
		t.Fatalf("new engine: %v", err)
	}
	t.Cleanup(func() { _ = engine.Close() })
	return &rewriteRig{engine: engine, scheduler: sched, sink: sink}
}

// observingSink records the reports of an engine before the session of the
// rig sees them.
//
// The rig uses it to observe a report that the session discards: a report
// that arrives after the terminal event of the session.
type observingSink struct {
	session.Sink
	mu        sync.Mutex
	completes []speech.Transcript
	corrected []speech.TranscriptCorrectedPayload
	// signal is notified whenever the engine reports something.
	signal chan struct{}
}

// Complete records the transcript of the engine and forwards it.
func (s *observingSink) Complete(transcript speech.Transcript) {
	s.mu.Lock()
	s.completes = append(s.completes, transcript)
	s.mu.Unlock()
	select {
	case s.signal <- struct{}{}:
	default:
	}
	s.Sink.Complete(transcript)
}

// Corrected records the corrected text of the engine and forwards it.
func (s *observingSink) Corrected(payload speech.TranscriptCorrectedPayload) {
	s.mu.Lock()
	s.corrected = append(s.corrected, payload)
	s.mu.Unlock()
	select {
	case s.signal <- struct{}{}:
	default:
	}
	s.Sink.Corrected(payload)
}

// reported returns the number of reports of the engine.
func (s *observingSink) reported() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.completes) + len(s.corrected)
}

// rewriteSessionRig is a session with a pipeline behind it.
//
// The rig observes the reports of the engine before the session of the rig
// sees them, so that the tests can wait for a report that the session
// discards.
type rewriteSessionRig struct {
	session   *session.Session
	scheduler *scheduler.Scheduler
	sink      *observingSink
	mu        sync.Mutex
	events    []speech.Event
	// done is closed when the event channel of the session is closed.
	done chan struct{}
}

// newRewriteSessionRig builds a session with a pipeline.
func newRewriteSessionRig(t *testing.T, o rigOptions) *rewriteSessionRig {
	t.Helper()
	schedOpts := scheduler.Options{
		HeavySlots:    1,
		LightSlots:    1,
		MaxHeavyQueue: 8,
		MaxLightQueue: 8,
		AgingInterval: time.Second,
	}
	if o.schedulerOptions != nil {
		schedOpts = *o.schedulerOptions
	}
	if o.onEvent != nil {
		schedOpts.OnEvent = o.onEvent
	}
	sched, err := scheduler.New(schedOpts)
	if err != nil {
		t.Fatalf("new scheduler: %v", err)
	}
	t.Cleanup(func() { _ = sched.Close(context.Background()) })

	vadProvider := mock.NewVADProvider(o.vad)
	vadModel, err := vadProvider.Load(context.Background(), speech.ModelSpec{ID: "mock-vad", Path: "/mock/vad"})
	if err != nil {
		t.Fatalf("load vad: %v", err)
	}
	asrProvider := mock.NewASRProvider(o.asr)
	asrModel, err := asrProvider.Load(context.Background(), speech.ModelSpec{ID: "mock-asr", Path: "/mock/asr"})
	if err != nil {
		t.Fatalf("load asr: %v", err)
	}

	budget, err := resource.NewBudget(resource.Options{
		TotalBytes:         1 << 22,
		MaxSessionBytes:    1 << 20,
		ProviderCopyFactor: 1.0,
	})
	if err != nil {
		t.Fatalf("new budget: %v", err)
	}
	t.Cleanup(func() { _ = budget.Close() })
	sessionBudget, err := budget.Session("s1")
	if err != nil {
		t.Fatalf("session budget: %v", err)
	}

	cfg := o.cfg
	if cfg.Format == (speech.AudioFormat{}) {
		cfg.Format = speech.FormatPCM16Mono16k
	}
	opts := Options{
		Scheduler: sched,
		ASR:       asrModel,
		VAD:       vadModel,
		VADConfig: testVADConfig(),
		Processor: o.processor,
	}
	if o.tweak != nil {
		o.tweak(&opts)
	}
	factory, err := New(opts, cfg)
	if err != nil {
		t.Fatalf("new pipeline: %v", err)
	}
	sink := &observingSink{signal: make(chan struct{}, 8)}
	observed := func(ctx context.Context, s session.Sink) (session.Engine, error) {
		sink.Sink = s
		return factory(ctx, sink)
	}
	s, err := session.New(context.Background(), session.Options{
		ID:     "s1",
		Config: cfg,
		Budget: sessionBudget,
		Engine: observed,
	})
	if err != nil {
		t.Fatalf("new session: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })

	rig := &rewriteSessionRig{session: s, scheduler: sched, sink: sink, done: make(chan struct{})}
	go rig.collect()
	return rig
}

// collect reads the events of the session.
func (r *rewriteSessionRig) collect() {
	defer close(r.done)
	for ev := range r.session.Events() {
		r.mu.Lock()
		r.events = append(r.events, ev)
		r.mu.Unlock()
	}
}

// collected returns the events collected so far.
func (r *rewriteSessionRig) collected() []speech.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]speech.Event, len(r.events))
	copy(out, r.events)
	return out
}

// waitDone waits until the event channel of the session is closed.
func (r *rewriteSessionRig) waitDone(t *testing.T) {
	t.Helper()
	select {
	case <-r.done:
	case <-time.After(5 * time.Second):
		t.Fatal("the event channel was not closed")
	}
}

// TestALateCompleteDoesNotEndTheSessionTwice asserts that a transcript that
// arrives after the terminal event of a session never ends the session a
// second time.
//
// The post-processing waits for the heavy slot, the session is canceled and
// the post-processing reports the raw text afterwards. The session keeps
// its single terminal event: the cancellation.
func TestALateCompleteDoesNotEndTheSessionTwice(t *testing.T) {
	decoder := newBlockingASR("hello  world")
	rewriter := &spyRewriter{text: "hello, world!"}
	processor := transcript.NewProcessor(rewriteNormalizer(t), rewriter)
	rig := newRewriteSessionRig(t, rigOptions{
		vad:       mock.VADOptions{Mode: mock.VADFrameProbability, Script: speechScript(10, 20)},
		cfg:       speech.SessionConfig{Mode: speech.ModeRewrite},
		processor: processor,
		tweak:     func(o *Options) { o.ASR = decoder },
	})
	blocker := newHeavyBlocker()
	defer blocker.releaseTask()

	if err := rig.session.Feed(context.Background(), pcm(30*windowSamples, 1000)); err != nil {
		t.Fatalf("feed: %v", err)
	}
	decoder.enter(t)
	// The session drains while the post-processing waits for the heavy
	// slot that the blocker holds.
	finished := make(chan error, 1)
	go func() {
		_, err := rig.session.Finish(context.Background())
		finished <- err
	}()
	submitBlocker(t, rig.scheduler, "blocker", blocker)
	// The decoding of the segment ends: the post-processing is submitted
	// by the decoding task and waits for the heavy slot that the blocker
	// holds. The counter of the scheduler reports the submission.
	submitted := rig.scheduler.Stats().Submitted
	decoder.releaseDecode()
	rewriteWaitFor(t, "the post-processing to be submitted", func() bool {
		return rig.scheduler.Stats().Submitted > submitted
	})

	// The session is canceled while the post-processing waits.
	if err := rig.session.Cancel(); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	// The post-processing gives up and reports the raw text. The session
	// is already terminal, so the report is discarded.
	select {
	case <-rig.sink.signal:
	case <-time.After(5 * time.Second):
		t.Fatal("the post-processing never reported the transcript")
	}
	rig.waitDone(t)
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("the session never ended")
	}

	terminals := 0
	for _, ev := range rig.collected() {
		switch ev.Type {
		case speech.EventSessionCanceled:
			terminals++
		case speech.EventSessionCompleted:
			t.Fatal("the session completed after the cancellation")
		case speech.EventTranscriptCorrected:
			t.Fatal("the session reported a corrected text after the cancellation")
		}
	}
	if terminals != 1 {
		t.Fatalf("the terminal events are %d, want 1", terminals)
	}
	if state := rig.session.State(); state != speech.StateCanceled {
		t.Fatalf("the state of the session is %q, want %q", state, speech.StateCanceled)
	}
	if rewriter.callCount() != 0 {
		t.Fatalf("the rewriter was called %d times, want 0", rewriter.callCount())
	}
	// The post-processing never ran: its task was canceled in the queue.
	rewriteWaitFor(t, "the task of the post-processing to be canceled", func() bool {
		return rig.scheduler.Stats().Canceled == 1
	})
}

func TestProcessedResultBounds(t *testing.T) {
	const limit = 4 << 20
	cases := []struct {
		name   string
		result transcript.Result
		reject bool
	}{
		{"exact bytes", transcript.Result{Normalized: strings.Repeat("a", limit-3), Selected: "界"}, false},
		{"duplicate fields count", transcript.Result{Normalized: strings.Repeat("a", limit/2+1), Selected: strings.Repeat("a", limit/2+1)}, true},
		{"rewritten bytes", transcript.Result{Rewritten: strings.Repeat("界", limit/3+1)}, true},
		{"warnings bytes", transcript.Result{Selected: "ok", Warnings: []string{strings.Repeat("x", limit)}}, true},
		{"warning count exact", transcript.Result{Selected: "ok", Warnings: make([]string, 256)}, false},
		{"warning count exceeded", transcript.Result{Selected: "ok", Warnings: make([]string, 257)}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			task := &rewriteTask{}
			task.finish(tc.result, nil)
			stored, err, ran := task.outcome()
			if !ran {
				t.Fatal("task did not run")
			}
			if tc.reject {
				if speech.CodeOf(err) != speech.CodeResourceExhausted {
					t.Fatalf("error = %v, want resource exhausted", err)
				}
				if stored.Normalized != "" || stored.Rewritten != "" || stored.Selected != "" || len(stored.Warnings) != 0 {
					t.Fatal("oversized result retained")
				}
			} else if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			sink := &rewriteSink{}
			base := speech.Transcript{RawText: "raw", SelectedText: "raw"}
			got := applyProcessed(sink, base, tc.result, "raw", speech.ModeFast)
			if tc.reject {
				if got.SelectedText != "raw" || got.NormalizedText != "" || got.RewrittenText != "" || len(got.Warnings) != 1 || got.Warnings[0] != "post-processing failed: RESOURCE_EXHAUSTED" || len(sink.corrections) != 0 {
					t.Fatalf("bad fallback: selected=%q warnings=%v corrections=%d", got.SelectedText, got.Warnings, len(sink.corrections))
				}
			} else if got.SelectedText != tc.result.Selected {
				t.Fatal("valid result not applied")
			}
		})
	}
}

type excessiveWarningRewriter struct{}

func (excessiveWarningRewriter) Rewrite(context.Context, rewrite.RewriteRequest) (rewrite.RewriteResult, error) {
	return rewrite.RewriteResult{Text: "hello, world!", Warnings: make([]string, 257)}, nil
}

func TestScheduledOversizedResultFallsBack(t *testing.T) {
	processor := transcript.NewProcessor(rewriteNormalizer(t), excessiveWarningRewriter{})
	check := func(t *testing.T, got speech.Transcript, corrections int) {
		t.Helper()
		if got.RawText != "hello  world" || got.SelectedText != got.RawText || got.NormalizedText != "" || got.RewrittenText != "" || len(got.Warnings) != 1 || got.Warnings[0] != "post-processing failed: RESOURCE_EXHAUSTED" || corrections != 0 {
			t.Fatalf("invalid fallback: %+v, corrections=%d", got, corrections)
		}
	}
	t.Run("offline", func(t *testing.T) {
		r := newRig(t, rigOptions{vad: mock.VADOptions{Mode: mock.VADFrameProbability, Script: speechScript(10, 20)}, asr: mock.ASROptions{TextFunc: func(speech.AudioBuffer, int) string { return "hello  world" }}, cfg: speech.SessionConfig{Mode: speech.ModeRewrite}, processor: processor})
		if err := r.session.Feed(context.Background(), pcm(30*windowSamples, 1000)); err != nil {
			t.Fatal(err)
		}
		got, err := r.session.Finish(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		r.waitDone(t)
		check(t, got, len(r.corrections()))
	})
	t.Run("online", func(t *testing.T) {
		r := newOnlineRig(t, onlineRigOptions{stream: onlineStreamWithText("hello  world"), mode: speech.ModeRewrite, processor: processor})
		if err := r.engine.Audio(context.Background(), onlineChunk(1600)); err != nil {
			t.Fatal(err)
		}
		if err := r.engine.Flush(context.Background()); err != nil {
			t.Fatal(err)
		}
		onlineWait(t, r.sink.done, "transcript")
		got := r.sink.transcripts()
		if len(got) != 1 {
			t.Fatalf("transcripts = %d", len(got))
		}
		check(t, got[0], len(r.sink.correctedTexts()))
	})
}
