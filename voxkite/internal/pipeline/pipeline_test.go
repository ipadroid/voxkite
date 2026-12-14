package pipeline

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/clock"
	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/internal/resource"
	"github.com/ipadroid/voxkite/internal/scheduler"
	"github.com/ipadroid/voxkite/internal/session"
	"github.com/ipadroid/voxkite/internal/transcript"
	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/rewrite"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/mock"
)

// windowSamples is the size of the window of the mock detection provider.
const windowSamples = 512

// spyRewriter counts the calls of the rewriter.
type spyRewriter struct {
	mu    sync.Mutex
	calls int
	text  string
}

func (s *spyRewriter) Rewrite(ctx context.Context, req rewrite.RewriteRequest) (rewrite.RewriteResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	text := s.text
	if text == "" {
		text = req.Text
	}
	return rewrite.RewriteResult{Text: text, Provider: "spy"}, nil
}

// callCount returns the number of calls of the rewriter.
func (s *spyRewriter) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

// recordingSink records the calls of an engine.
type recordingSink struct {
	mu        sync.Mutex
	segments  []speech.Segment
	corrected []speech.TranscriptCorrectedPayload
	complete  []speech.Transcript
	speechs   []bool
}

func (r *recordingSink) SessionID() string { return "recording" }

func (r *recordingSink) SampleRate() int { return 16000 }

func (r *recordingSink) Budget() *resource.SessionBudget { return nil }

func (r *recordingSink) Segment(seg speech.Segment) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.segments = append(r.segments, seg)
	return nil
}

func (r *recordingSink) Partial(seg speech.Segment) error { return nil }

func (r *recordingSink) Speech(started bool, sample int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.speechs = append(r.speechs, started)
}

func (r *recordingSink) Corrected(payload speech.TranscriptCorrectedPayload) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.corrected = append(r.corrected, payload)
}

func (r *recordingSink) Complete(transcript speech.Transcript) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.complete = append(r.complete, transcript)
}

func (r *recordingSink) Fail(err error) {}

func (r *recordingSink) segmentIDs() []int {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]int, 0, len(r.segments))
	for _, seg := range r.segments {
		out = append(out, seg.SegmentID)
	}
	return out
}

// rigOptions configures the test rig.
type rigOptions struct {
	// vad configures the mock detection provider.
	vad mock.VADOptions
	// asr configures the mock recognition provider.
	asr mock.ASROptions
	// cfg is the configuration of the session.
	cfg speech.SessionConfig
	// processor is the text processor of the pipeline.
	processor *transcript.Processor
	// onEvent observes the events of the scheduler.
	onEvent func(scheduler.Event)
	// schedulerOptions replaces the options of the scheduler of the rig.
	schedulerOptions *scheduler.Options
	// tweak adjusts the options of the pipeline.
	tweak func(*Options)
	// maxPendingResultBytes sets the session result budget for the rig.
	maxPendingResultBytes int
}

// rig is a session with a pipeline behind it.
type rig struct {
	session   *session.Session
	scheduler *scheduler.Scheduler
	budget    *resource.Budget
	events    []speech.Event
	mu        sync.Mutex
	// done is closed when the event channel of the session is closed.
	done chan struct{}
}

// testVADConfig returns the detection configuration of the tests.
func testVADConfig() config.VADConfig {
	return config.VADConfig{
		EnterThreshold: 0.5,
		ExitThreshold:  0.35,
		MinSpeech:      config.Duration(250 * time.Millisecond),
		SilenceEnd:     config.Duration(600 * time.Millisecond),
		PreRoll:        config.Duration(400 * time.Millisecond),
		MaxSegment:     config.Duration(30 * time.Second),
	}
}

// newRig builds a session with a pipeline.
func newRig(t *testing.T, o rigOptions) *rig {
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
	s, err := session.New(context.Background(), session.Options{
		ID:                    "s1",
		Config:                cfg,
		Budget:                sessionBudget,
		Engine:                factory,
		MaxPendingResultBytes: o.maxPendingResultBytes,
	})
	if err != nil {
		t.Fatalf("new session: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })

	r := &rig{session: s, scheduler: sched, budget: budget, done: make(chan struct{})}
	go r.collect()
	return r
}

// collect reads the events of the session.
func (r *rig) collect() {
	defer close(r.done)
	for ev := range r.session.Events() {
		r.mu.Lock()
		r.events = append(r.events, ev)
		r.mu.Unlock()
	}
}

// waitDone waits until the event channel of the session is closed and every
// event was collected.
func (r *rig) waitDone(t *testing.T) {
	t.Helper()
	select {
	case <-r.done:
	case <-time.After(5 * time.Second):
		t.Fatal("the event channel was not closed")
	}
}

// collected returns the events collected so far.
func (r *rig) collected() []speech.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]speech.Event, len(r.events))
	copy(out, r.events)
	return out
}

// finals returns the final segments of the collected events.
func (r *rig) finals() []speech.Segment {
	var out []speech.Segment
	for _, ev := range r.collected() {
		if ev.Type == speech.EventTranscriptFinal {
			if seg, ok := ev.Payload.(speech.Segment); ok {
				out = append(out, seg)
			}
		}
	}
	return out
}

// corrections returns the corrected events of the session.
func (r *rig) corrections() []speech.TranscriptCorrectedPayload {
	var out []speech.TranscriptCorrectedPayload
	for _, ev := range r.collected() {
		if ev.Type == speech.EventTranscriptCorrected {
			if payload, ok := ev.Payload.(speech.TranscriptCorrectedPayload); ok {
				out = append(out, payload)
			}
		}
	}
	return out
}

// pcm builds a PCM16 mono frame of n samples filled with value.
func pcm(n int, value int16) speech.AudioFrame {
	data := make([]byte, 2*n)
	for i := 0; i < n; i++ {
		data[2*i] = byte(value)
		data[2*i+1] = byte(value >> 8)
	}
	return speech.AudioFrame{Format: speech.FormatPCM16Mono16k, Data: data}
}

// speechScript returns the window script of a speech run followed by a
// silence.
func speechScript(speechWindows, silenceWindows int) []bool {
	script := make([]bool, 0, speechWindows+silenceWindows)
	for i := 0; i < speechWindows; i++ {
		script = append(script, true)
	}
	for i := 0; i < silenceWindows; i++ {
		script = append(script, false)
	}
	return script
}

func TestNewRejectsInvalidOptions(t *testing.T) {
	tests := []struct {
		name string
		opts Options
		cfg  speech.SessionConfig
		code speech.Code
	}{
		{
			name: "nil scheduler",
			opts: Options{},
			cfg:  speech.SessionConfig{Format: speech.FormatPCM16Mono16k},
			code: speech.CodeInvalidArgument,
		},
		{
			name: "nil asr",
			opts: Options{Scheduler: &scheduler.Scheduler{}},
			cfg:  speech.SessionConfig{Format: speech.FormatPCM16Mono16k},
			code: speech.CodeInvalidArgument,
		},
		{
			name: "assessment with a non raw mode",
			opts: Options{Scheduler: &scheduler.Scheduler{}, ASR: nil, VAD: nil},
			cfg: speech.SessionConfig{
				Mode:    speech.ModeFast,
				Purpose: speech.PurposeAssessment,
				Format:  speech.FormatPCM16Mono16k,
			},
			code: speech.CodeAssessmentPolicy,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := New(tc.opts, tc.cfg)
			if err == nil {
				t.Fatal("expected an error")
			}
			if got := speech.CodeOf(err); got != tc.code {
				t.Fatalf("code = %s, want %s (err=%v)", got, tc.code, err)
			}
		})
	}
}

func TestResolveSegmentation(t *testing.T) {
	tests := []struct {
		name      string
		requested speech.Segmentation
		caps      speech.VADCapabilities
		want      speech.Segmentation
		code      speech.Code
	}{
		{
			name: "auto prefers the custom segmentation",
			caps: speech.VADCapabilities{FrameProbability: true, SpeechDetection: true, NativeSegmentation: true},
			want: speech.SegmentationCustom,
		},
		{
			name: "auto falls back to the native segmentation",
			caps: speech.VADCapabilities{NativeSegmentation: true},
			want: speech.SegmentationNative,
		},
		{
			name: "auto uses the custom segmentation for a speech flag",
			caps: speech.VADCapabilities{SpeechDetection: true},
			want: speech.SegmentationCustom,
		},
		{
			name: "auto refuses a provider without decisions",
			caps: speech.VADCapabilities{},
			code: speech.CodeUnsupported,
		},
		{
			name:      "an explicit native segmentation is refused",
			requested: speech.SegmentationNative,
			caps:      speech.VADCapabilities{SpeechDetection: true},
			code:      speech.CodeUnsupported,
		},
		{
			name:      "an explicit custom segmentation is refused",
			requested: speech.SegmentationCustom,
			caps:      speech.VADCapabilities{NativeSegmentation: true},
			code:      speech.CodeUnsupported,
		},
		{
			name:      "an unknown segmentation is refused",
			requested: speech.Segmentation("bogus"),
			caps:      speech.VADCapabilities{SpeechDetection: true},
			code:      speech.CodeInvalidArgument,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := resolveSegmentation(tc.requested, tc.caps)
			if tc.code != "" {
				if err == nil {
					t.Fatal("expected an error")
				}
				if code := speech.CodeOf(err); code != tc.code {
					t.Fatalf("code = %s, want %s (err=%v)", code, tc.code, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("resolve: %v", err)
			}
			if got != tc.want {
				t.Fatalf("segmentation = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestPipelineDecodesAndAssembles(t *testing.T) {
	r := newRig(t, rigOptions{
		vad: mock.VADOptions{Mode: mock.VADFrameProbability, Script: speechScript(10, 20)},
		asr: mock.ASROptions{TextFunc: func(buf speech.AudioBuffer, call int) string { return "hello" }},
	})

	frame := pcm(30*windowSamples, 1000)
	if err := r.session.Feed(context.Background(), frame); err != nil {
		t.Fatalf("feed: %v", err)
	}
	transcript, err := r.session.Finish(context.Background())
	if err != nil {
		t.Fatalf("finish: %v", err)
	}
	r.waitDone(t)
	if transcript.RawText != "hello" {
		t.Fatalf("raw text = %q, want %q", transcript.RawText, "hello")
	}
	if transcript.SelectedText != "hello" {
		t.Fatalf("selected text = %q, want %q", transcript.SelectedText, "hello")
	}
	if len(transcript.Segments) != 1 {
		t.Fatalf("segments = %d, want 1", len(transcript.Segments))
	}
	if transcript.Segments[0].SegmentID != 1 {
		t.Fatalf("segment id = %d, want 1", transcript.Segments[0].SegmentID)
	}
	if transcript.Mode != speech.ModeRaw || transcript.Purpose != speech.PurposeGeneral {
		t.Fatalf("mode/purpose = %s/%s, want raw/general", transcript.Mode, transcript.Purpose)
	}

	finals := r.finals()
	if len(finals) != 1 {
		t.Fatalf("final events = %d, want 1", len(finals))
	}
	if finals[0].Text != "hello" {
		t.Fatalf("final text = %q, want %q", finals[0].Text, "hello")
	}
	if finals[0].StartSample < 0 || finals[0].EndSample <= finals[0].StartSample {
		t.Fatalf("the segment range %d..%d is not usable", finals[0].StartSample, finals[0].EndSample)
	}
}

func TestEmptySilenceProducesAnEmptyTranscript(t *testing.T) {
	r := newRig(t, rigOptions{
		vad: mock.VADOptions{Mode: mock.VADFrameProbability, Script: speechScript(0, 20)},
		asr: mock.ASROptions{TextFunc: func(buf speech.AudioBuffer, call int) string { return "hello" }},
	})

	if err := r.session.Feed(context.Background(), pcm(20*windowSamples, 0)); err != nil {
		t.Fatalf("feed: %v", err)
	}
	transcript, err := r.session.Finish(context.Background())
	if err != nil {
		t.Fatalf("finish: %v", err)
	}
	r.waitDone(t)
	if transcript.RawText != "" {
		t.Fatalf("raw text = %q, want an empty text", transcript.RawText)
	}
	if len(transcript.Segments) != 0 {
		t.Fatalf("segments = %d, want 0", len(transcript.Segments))
	}
	if len(r.finals()) != 0 {
		t.Fatalf("final events = %d, want 0", len(r.finals()))
	}
}

func TestTrailingShortSegmentIsDecoded(t *testing.T) {
	// The speech is shorter than the minimum speech: the flush of the
	// segmenter keeps it (ADR 0001-H).
	r := newRig(t, rigOptions{
		vad: mock.VADOptions{Mode: mock.VADFrameProbability, Script: speechScript(3, 0)},
		asr: mock.ASROptions{TextFunc: func(buf speech.AudioBuffer, call int) string { return "short" }},
	})

	if err := r.session.Feed(context.Background(), pcm(3*windowSamples, 1000)); err != nil {
		t.Fatalf("feed: %v", err)
	}
	transcript, err := r.session.Finish(context.Background())
	if err != nil {
		t.Fatalf("finish: %v", err)
	}
	r.waitDone(t)
	if transcript.RawText != "short" {
		t.Fatalf("raw text = %q, want %q", transcript.RawText, "short")
	}
}

func TestTrailingSegmentWithAnEmptyResultIsDropped(t *testing.T) {
	r := newRig(t, rigOptions{
		vad: mock.VADOptions{Mode: mock.VADFrameProbability, Script: speechScript(3, 0)},
		asr: mock.ASROptions{TextFunc: func(buf speech.AudioBuffer, call int) string { return "" }},
	})

	if err := r.session.Feed(context.Background(), pcm(3*windowSamples, 1000)); err != nil {
		t.Fatalf("feed: %v", err)
	}
	transcript, err := r.session.Finish(context.Background())
	if err != nil {
		t.Fatalf("finish: %v", err)
	}
	r.waitDone(t)
	if transcript.RawText != "" {
		t.Fatalf("raw text = %q, want an empty text", transcript.RawText)
	}
	if len(transcript.Segments) != 0 {
		t.Fatalf("segments = %d, want 0", len(transcript.Segments))
	}
	if len(r.finals()) != 0 {
		t.Fatalf("final events = %d, want 0", len(r.finals()))
	}
}

func TestAssessmentPolicyKeepsTheRawText(t *testing.T) {
	normalizer, err := transcript.NewNormalizer(transcript.NormalizeOptions{CollapseWhitespace: true})
	if err != nil {
		t.Fatalf("new normalizer: %v", err)
	}
	rewriter := &spyRewriter{text: "rewritten"}
	processor := transcript.NewProcessor(normalizer, rewriter)

	r := newRig(t, rigOptions{
		vad: mock.VADOptions{Mode: mock.VADFrameProbability, Script: speechScript(10, 20)},
		asr: mock.ASROptions{TextFunc: func(buf speech.AudioBuffer, call int) string { return "hello  world" }},
		cfg: speech.SessionConfig{
			Mode:    speech.ModeRaw,
			Purpose: speech.PurposeAssessment,
		},
		processor: processor,
	})

	if err := r.session.Feed(context.Background(), pcm(30*windowSamples, 1000)); err != nil {
		t.Fatalf("feed: %v", err)
	}
	transcript, err := r.session.Finish(context.Background())
	if err != nil {
		t.Fatalf("finish: %v", err)
	}
	r.waitDone(t)
	if transcript.RawText != "hello  world" {
		t.Fatalf("raw text = %q, want %q", transcript.RawText, "hello  world")
	}
	if transcript.SelectedText != transcript.RawText {
		t.Fatalf("selected text = %q, want %q", transcript.SelectedText, transcript.RawText)
	}
	if transcript.NormalizedText != "" || transcript.RewrittenText != "" {
		t.Fatalf("normalized = %q, rewritten = %q, want both empty",
			transcript.NormalizedText, transcript.RewrittenText)
	}
	if rewriter.callCount() != 0 {
		t.Fatalf("the rewriter was called %d times, want 0", rewriter.callCount())
	}
	if len(r.corrections()) != 0 {
		t.Fatalf("corrected events = %d, want 0", len(r.corrections()))
	}
}

func TestFastModeNormalizesAndReportsTheCorrection(t *testing.T) {
	normalizer, err := transcript.NewNormalizer(transcript.NormalizeOptions{CollapseWhitespace: true})
	if err != nil {
		t.Fatalf("new normalizer: %v", err)
	}
	rewriter := &spyRewriter{}
	processor := transcript.NewProcessor(normalizer, rewriter)

	r := newRig(t, rigOptions{
		vad: mock.VADOptions{Mode: mock.VADFrameProbability, Script: speechScript(10, 20)},
		asr: mock.ASROptions{TextFunc: func(buf speech.AudioBuffer, call int) string { return "hello  world" }},
		cfg: speech.SessionConfig{
			Mode: speech.ModeFast,
		},
		processor: processor,
	})

	if err := r.session.Feed(context.Background(), pcm(30*windowSamples, 1000)); err != nil {
		t.Fatalf("feed: %v", err)
	}
	transcript, err := r.session.Finish(context.Background())
	if err != nil {
		t.Fatalf("finish: %v", err)
	}
	r.waitDone(t)
	if transcript.RawText != "hello  world" {
		t.Fatalf("raw text = %q, want %q", transcript.RawText, "hello  world")
	}
	if transcript.NormalizedText != "hello world" {
		t.Fatalf("normalized text = %q, want %q", transcript.NormalizedText, "hello world")
	}
	if transcript.SelectedText != "hello world" {
		t.Fatalf("selected text = %q, want %q", transcript.SelectedText, "hello world")
	}
	corrections := r.corrections()
	if len(corrections) != 1 {
		t.Fatalf("corrected events = %d, want 1", len(corrections))
	}
	if corrections[0].Text != "hello world" {
		t.Fatalf("corrected text = %q, want %q", corrections[0].Text, "hello world")
	}
}

func TestBackpressureWhenTooManySegmentsAreInFlight(t *testing.T) {
	r := newRig(t, rigOptions{
		vad: mock.VADOptions{Mode: mock.VADFrameProbability, Script: speechScript(10, 20)},
		asr: mock.ASROptions{
			Delay:    300 * time.Millisecond,
			TextFunc: func(buf speech.AudioBuffer, call int) string { return "hello" },
		},
		tweak: func(o *Options) { o.MaxPendingSegments = 1 },
	})

	// The first chunk closes a segment that stays in flight.
	if err := r.session.Feed(context.Background(), pcm(30*windowSamples, 1000)); err != nil {
		t.Fatalf("feed: %v", err)
	}
	err := r.session.Feed(context.Background(), pcm(30*windowSamples, 1000))
	if err == nil {
		t.Fatal("expected an error")
	}
	if got := speech.CodeOf(err); got != speech.CodeBackpressure {
		t.Fatalf("code = %s, want %s (err=%v)", got, speech.CodeBackpressure, err)
	}
}

func TestNativeSegmentation(t *testing.T) {
	r := newRig(t, rigOptions{
		vad: mock.VADOptions{
			Mode: mock.VADNative,
			SegmentsScript: []speech.VADSegment{
				{StartSample: 0, EndSample: 1600, Speech: true},
			},
		},
		asr: mock.ASROptions{TextFunc: func(buf speech.AudioBuffer, call int) string { return "native" }},
	})

	if err := r.session.Feed(context.Background(), pcm(30*windowSamples, 1000)); err != nil {
		t.Fatalf("feed: %v", err)
	}
	transcript, err := r.session.Finish(context.Background())
	if err != nil {
		t.Fatalf("finish: %v", err)
	}
	r.waitDone(t)
	if transcript.RawText != "native" {
		t.Fatalf("raw text = %q, want %q", transcript.RawText, "native")
	}
	if len(transcript.Segments) != 1 {
		t.Fatalf("segments = %d, want 1", len(transcript.Segments))
	}
	if transcript.Segments[0].StartSample != 0 || transcript.Segments[0].EndSample != 1600 {
		t.Fatalf("the segment range is %d..%d, want 0..1600",
			transcript.Segments[0].StartSample, transcript.Segments[0].EndSample)
	}
}

func TestBudgetIsReleasedAfterTheDrain(t *testing.T) {
	r := newRig(t, rigOptions{
		vad: mock.VADOptions{Mode: mock.VADFrameProbability, Script: speechScript(10, 20)},
		asr: mock.ASROptions{TextFunc: func(buf speech.AudioBuffer, call int) string { return "hello" }},
	})

	if err := r.session.Feed(context.Background(), pcm(30*windowSamples, 1000)); err != nil {
		t.Fatalf("feed: %v", err)
	}
	if _, err := r.session.Finish(context.Background()); err != nil {
		t.Fatalf("finish: %v", err)
	}
	snapshot := r.budget.Snapshot()
	if snapshot.UsedBytes != 0 {
		t.Fatalf("the budget holds %d bytes, want 0", snapshot.UsedBytes)
	}
	if snapshot.ActiveLeases != 0 {
		t.Fatalf("the budget holds %d leases, want 0", snapshot.ActiveLeases)
	}
}

func TestCancelDiscardsThePendingWork(t *testing.T) {
	r := newRig(t, rigOptions{
		vad: mock.VADOptions{Mode: mock.VADFrameProbability, Script: speechScript(10, 20)},
		asr: mock.ASROptions{
			Delay:    300 * time.Millisecond,
			TextFunc: func(buf speech.AudioBuffer, call int) string { return "hello" },
		},
	})

	if err := r.session.Feed(context.Background(), pcm(30*windowSamples, 1000)); err != nil {
		t.Fatalf("feed: %v", err)
	}
	if err := r.session.Cancel(); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if r.session.State() != speech.StateCanceled {
		t.Fatalf("state = %s, want %s", r.session.State(), speech.StateCanceled)
	}
	// The leases of the discarded work are released.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if r.budget.Snapshot().UsedBytes == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("the budget still holds %d bytes", r.budget.Snapshot().UsedBytes)
}

func TestFinalsAreCommittedInOrder(t *testing.T) {
	// The commit order is checked directly: the heavy lane of the
	// scheduler runs one task at a time, so the runtime never reorders the
	// results on its own.
	budget, err := resource.NewBudget(resource.Options{
		TotalBytes:         1 << 22,
		MaxSessionBytes:    1 << 20,
		ProviderCopyFactor: 1.0,
	})
	if err != nil {
		t.Fatalf("new budget: %v", err)
	}
	defer func() { _ = budget.Close() }()
	if _, err := budget.Session("s1"); err != nil {
		t.Fatalf("session budget: %v", err)
	}

	vadProvider := mock.NewVADProvider(mock.VADOptions{Mode: mock.VADFrameProbability})
	vadModel, err := vadProvider.Load(context.Background(), speech.ModelSpec{ID: "mock-vad", Path: "/mock/vad"})
	if err != nil {
		t.Fatalf("load vad: %v", err)
	}
	asrProvider := mock.NewASRProvider(mock.ASROptions{})
	asrModel, err := asrProvider.Load(context.Background(), speech.ModelSpec{ID: "mock-asr", Path: "/mock/asr"})
	if err != nil {
		t.Fatalf("load asr: %v", err)
	}
	sched, err := scheduler.New(scheduler.Options{
		HeavySlots: 1, LightSlots: 1, MaxHeavyQueue: 8, MaxLightQueue: 8, AgingInterval: time.Second,
	})
	if err != nil {
		t.Fatalf("new scheduler: %v", err)
	}
	defer func() { _ = sched.Close(context.Background()) }()

	sink := &recordingSink{}
	eng, err := newEngine(context.Background(), Options{
		Scheduler: sched,
		ASR:       asrModel,
		VAD:       vadModel,
		VADConfig: testVADConfig(),
	}, speech.SessionConfig{Format: speech.FormatPCM16Mono16k}, sink)
	if err != nil {
		t.Fatalf("new engine: %v", err)
	}
	defer func() { _ = eng.Close() }()

	first := eng.(*engine).newSegment(0, 100, make([]float32, 100))
	second := eng.(*engine).newSegment(100, 200, make([]float32, 100))

	// The second result arrives first.
	eng.(*engine).commit(second, asrSegmentResult("second"))
	eng.(*engine).commit(first, asrSegmentResult("first"))

	ids := sink.segmentIDs()
	if len(ids) != 2 {
		t.Fatalf("committed segments = %d, want 2", len(ids))
	}
	if ids[0] != 1 || ids[1] != 2 {
		t.Fatalf("the segment ids are %v, want [1 2]", ids)
	}
	if sink.segments[0].Text != "first" || sink.segments[1].Text != "second" {
		t.Fatalf("the committed texts are %q and %q, want first and second",
			sink.segments[0].Text, sink.segments[1].Text)
	}
}

// asrSegmentResult builds a decoding result.
func asrSegmentResult(text string) asr.SegmentResult {
	return asr.SegmentResult{Text: text, StartSample: 0, EndSample: 100}
}

func TestTheSessionDeclaresTheResolvedSegmentation(t *testing.T) {
	r := newRig(t, rigOptions{
		vad: mock.VADOptions{Mode: mock.VADNative},
		asr: mock.ASROptions{},
	})
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		for _, ev := range r.collected() {
			if ev.Type != speech.EventSessionCreated {
				continue
			}
			payload, ok := ev.Payload.(speech.SessionCreatedPayload)
			if !ok {
				t.Fatalf("payload = %T, want speech.SessionCreatedPayload", ev.Payload)
			}
			if payload.Segmentation != speech.SegmentationNative {
				t.Fatalf("segmentation = %s, want %s", payload.Segmentation, speech.SegmentationNative)
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the session.created event was not delivered")
}

func TestThePipelineDoesNotFailOnAMissingProcessor(t *testing.T) {
	r := newRig(t, rigOptions{
		vad: mock.VADOptions{Mode: mock.VADFrameProbability, Script: speechScript(10, 20)},
		asr: mock.ASROptions{TextFunc: func(buf speech.AudioBuffer, call int) string { return "hello" }},
		cfg: speech.SessionConfig{Mode: speech.ModeFast},
	})

	if err := r.session.Feed(context.Background(), pcm(30*windowSamples, 1000)); err != nil {
		t.Fatalf("feed: %v", err)
	}
	transcript, err := r.session.Finish(context.Background())
	if err != nil {
		t.Fatalf("finish: %v", err)
	}
	r.waitDone(t)
	if transcript.RawText != "hello" {
		t.Fatalf("raw text = %q, want %q", transcript.RawText, "hello")
	}
	if transcript.SelectedText != "hello" {
		t.Fatalf("selected text = %q, want %q", transcript.SelectedText, "hello")
	}
	if len(transcript.Warnings) == 0 {
		t.Fatal("the transcript carries no warning")
	}
	if !strings.Contains(strings.Join(transcript.Warnings, ";"), "processor") {
		t.Fatalf("the warnings are %v, want a warning about the processor", transcript.Warnings)
	}
}

func TestTheDecodeErrorEndsTheSession(t *testing.T) {
	r := newRig(t, rigOptions{
		vad: mock.VADOptions{Mode: mock.VADFrameProbability, Script: speechScript(10, 20)},
		asr: mock.ASROptions{
			DecodeErrors: []error{speech.NewError(speech.CodeInternal, "boom")},
			TextFunc:     func(buf speech.AudioBuffer, call int) string { return "hello" },
		},
	})

	if err := r.session.Feed(context.Background(), pcm(30*windowSamples, 1000)); err != nil {
		t.Fatalf("feed: %v", err)
	}
	_, err := r.session.Finish(context.Background())
	if err == nil {
		t.Fatal("expected an error")
	}
	if got := speech.CodeOf(err); got != speech.CodeInternal {
		t.Fatalf("code = %s, want %s (err=%v)", got, speech.CodeInternal, err)
	}
}

func TestErrorsAreTyped(t *testing.T) {
	_, err := New(Options{}, speech.SessionConfig{Format: speech.FormatPCM16Mono16k})
	if err == nil {
		t.Fatal("expected an error")
	}
	var typed *speech.Error
	if !errors.As(err, &typed) {
		t.Fatalf("error = %v, want a *speech.Error", err)
	}
}

func TestNoGoroutineLeak(t *testing.T) {
	sched, err := scheduler.New(scheduler.Options{
		HeavySlots: 1, LightSlots: 1, MaxHeavyQueue: 8, MaxLightQueue: 8, AgingInterval: time.Second,
	})
	if err != nil {
		t.Fatalf("new scheduler: %v", err)
	}
	defer func() { _ = sched.Close(context.Background()) }()

	vadProvider := mock.NewVADProvider(mock.VADOptions{
		Mode:   mock.VADFrameProbability,
		Script: speechScript(10, 20),
	})
	vadModel, err := vadProvider.Load(context.Background(), speech.ModelSpec{ID: "mock-vad", Path: "/mock/vad"})
	if err != nil {
		t.Fatalf("load vad: %v", err)
	}
	asrProvider := mock.NewASRProvider(mock.ASROptions{
		TextFunc: func(buf speech.AudioBuffer, call int) string { return "hello" },
	})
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
	defer func() { _ = budget.Close() }()

	factory, err := New(Options{
		Scheduler: sched,
		ASR:       asrModel,
		VAD:       vadModel,
		VADConfig: testVADConfig(),
	}, speech.SessionConfig{Format: speech.FormatPCM16Mono16k})
	if err != nil {
		t.Fatalf("new pipeline: %v", err)
	}

	// The baseline is taken after the first session: the scheduler and the
	// providers keep their goroutines for the whole test.
	run := func(id string) {
		sessionBudget, err := budget.Session(id)
		if err != nil {
			t.Fatalf("session budget: %v", err)
		}
		s, err := session.New(context.Background(), session.Options{
			ID:     id,
			Config: speech.SessionConfig{Format: speech.FormatPCM16Mono16k},
			Budget: sessionBudget,
			Engine: factory,
		})
		if err != nil {
			t.Fatalf("new session: %v", err)
		}
		if err := s.Feed(context.Background(), pcm(30*windowSamples, 1000)); err != nil {
			t.Fatalf("feed: %v", err)
		}
		if _, err := s.Finish(context.Background()); err != nil {
			t.Fatalf("finish: %v", err)
		}
		if err := s.Close(); err != nil {
			t.Fatalf("close: %v", err)
		}
		for range s.Events() {
		}
	}
	run("leak-0")
	before := runtime.NumGoroutine()
	for i := 1; i <= 100; i++ {
		run(fmt.Sprintf("leak-%d", i))
	}
	// The teardown of a session is asynchronous. Under the parallel package
	// load of `go test ./...` it can take well over two seconds, so the
	// settling window is generous: a real leak never settles, which keeps
	// the test meaningful while it stops flaking under load.
	for i := 0; i < 1000; i++ {
		if runtime.NumGoroutine() <= before+2 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	stacks := make([]byte, 1<<20)
	n := runtime.Stack(stacks, true)
	t.Fatalf("the goroutines grew from %d to %d and did not settle in 10s:\n%s",
		before, runtime.NumGoroutine(), stacks[:n])
}

// TestUnalignedChunksAreAccepted checks that a caller may feed chunks whose
// length is not a whole number of detection windows: the detection session
// then reports a frame that starts in an earlier chunk.
func TestUnalignedChunksAreAccepted(t *testing.T) {
	r := newRig(t, rigOptions{
		vad: mock.VADOptions{Mode: mock.VADFrameProbability, Script: speechScript(10, 20)},
		asr: mock.ASROptions{TextFunc: func(buf speech.AudioBuffer, call int) string { return "hello" }},
	})

	// 1600 samples is not a whole number of the 512 sample windows.
	const chunk = 1600
	for i := 0; i < 4; i++ {
		if err := r.session.Feed(context.Background(), pcm(chunk, 1000)); err != nil {
			t.Fatalf("feed %d: %v", i, err)
		}
	}
	transcript, err := r.session.Finish(context.Background())
	if err != nil {
		t.Fatalf("finish: %v", err)
	}
	if transcript.RawText == "" {
		t.Fatal("the transcript is empty")
	}
	r.waitDone(t)
}

// TestCloseAfterFinishReleasesEveryLease checks that a session that finished
// its drain never reports that its budget is still held, and that closing it
// succeeds.
//
// The interleaving that used to break this — a finalize that observes that
// every segment was committed while the leases of those segments are not
// released yet — is a window of a few nanoseconds that this test cannot force
// deterministically. The commit now releases the leases in the critical
// section that decrements the outstanding count, so the window no longer
// exists; the assertion guards the invariant.
func TestCloseAfterFinishReleasesEveryLease(t *testing.T) {
	for i := 0; i < 10; i++ {
		r := newRig(t, rigOptions{
			vad: mock.VADOptions{Mode: mock.VADFrameProbability, Script: speechScript(10, 20)},
			asr: mock.ASROptions{TextFunc: func(buf speech.AudioBuffer, call int) string { return "hello" }},
		})
		for n := 0; n < 4; n++ {
			if err := r.session.Feed(context.Background(), pcm(1600, 1000)); err != nil {
				t.Fatalf("run %d feed %d: %v", i, n, err)
			}
		}
		if _, err := r.session.Finish(context.Background()); err != nil {
			t.Fatalf("run %d finish: %v", i, err)
		}
		if err := r.session.Close(); err != nil {
			t.Fatalf("run %d close: %v", i, err)
		}
	}
}

func TestOfflineProviderResultLimit(t *testing.T) {
	rig := newOnlineRig(t, onlineRigOptions{stream: &onlineFakeStream{}})
	for _, tc := range []struct {
		name      string
		result    asr.SegmentResult
		exhausted bool
	}{
		{"boundary", asr.SegmentResult{Text: strings.Repeat("界", 21845), Language: "x"}, false},
		{"over", asr.SegmentResult{Text: strings.Repeat("界", 21845), Language: "xy"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model := &previewModel{fn: func(context.Context, speech.AudioBuffer, asr.DecodeOptions) (asr.SegmentResult, error) {
				return tc.result, nil
			}}
			e := &engine{opts: Options{ASR: model, Scheduler: rig.scheduler}, sink: rig.sink, ctx: context.Background(), rate: 16000, decodeClock: clock.New()}
			_, err := e.decodeAudio(context.Background(), &segment{samples: make([]float32, 1)})
			if tc.exhausted {
				if speech.CodeOf(err) != speech.CodeResourceExhausted || strings.Contains(err.Error(), "界") {
					t.Fatalf("error = %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestOfflineOversizedResultTerminatesSession(t *testing.T) {
	r := newRig(t, rigOptions{vad: mock.VADOptions{Mode: mock.VADFrameProbability, Script: speechScript(10, 20)}, asr: mock.ASROptions{TextFunc: func(speech.AudioBuffer, int) string { return strings.Repeat("s", 65537) }}})
	if err := r.session.Feed(context.Background(), pcm(30*windowSamples, 1000)); err != nil {
		t.Fatal(err)
	}
	_, err := r.session.Finish(context.Background())
	if speech.CodeOf(err) != speech.CodeResourceExhausted {
		t.Fatalf("finish error = %v", err)
	}
	r.waitDone(t)
	var accepted, terminal, finals int
	for _, event := range r.collected() {
		switch event.Type {
		case speech.EventAudioAccepted:
			accepted++
		case speech.EventTranscriptFinal:
			finals++
		case speech.EventError:
			p := event.Payload.(speech.ErrorPayload)
			if p.Terminal {
				terminal++
				if p.Error.Code != speech.CodeResourceExhausted {
					t.Fatalf("error = %+v", p)
				}
			}
		}
	}
	if accepted != 1 || terminal != 1 || finals != 0 {
		t.Fatalf("accepted=%d terminal=%d finals=%d", accepted, terminal, finals)
	}
	onlineWaitFor(t, "offline lease release", func() bool { return r.budget.Snapshot().UsedBytes == 0 })
}
