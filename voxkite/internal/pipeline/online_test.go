package pipeline

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/internal/resource"
	"github.com/ipadroid/voxkite/internal/scheduler"
	"github.com/ipadroid/voxkite/internal/session"
	"github.com/ipadroid/voxkite/internal/transcript"
	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// onlineFakeModel is an asr.ASRModel that hands out a scripted decoder.
type onlineFakeModel struct {
	mu           sync.Mutex
	stream       asr.ASRStream
	newStreamErr error
	closed       bool
}

func (m *onlineFakeModel) Decode(context.Context, speech.AudioBuffer, asr.DecodeOptions) (asr.SegmentResult, error) {
	return asr.SegmentResult{}, speech.NewError(speech.CodeUnsupported, "online: the fake model does not decode")
}

func (m *onlineFakeModel) NewStream(context.Context, asr.DecodeOptions) (asr.ASRStream, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.newStreamErr != nil {
		return nil, m.newStreamErr
	}
	return m.stream, nil
}

func (m *onlineFakeModel) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	return nil
}

// onlineFakeStream is an asr.ASRStream with a scripted answer.
//
// The answers are indexed by the number of feeds: the first feed answers
// with the first entry of finals and of partials.
type onlineFakeStream struct {
	mu sync.Mutex
	// feeds counts the calls of Feed.
	feeds int
	// finals holds the results of DecodeAvailable, one entry per feed.
	finals [][]asr.SegmentResult
	// partials holds the provisional texts, one entry per feed.
	partials []asr.SegmentResult
	// finish is the result of Finish.
	finish asr.SegmentResult
	// feedErr, decodeErr and finishErr are the errors of the calls.
	feedErr   error
	decodeErr error
	finishErr error
	// closeErr is the error of Close.
	closeErr error
	// closes counts the calls of Close.
	closes int
	// gate blocks DecodeAvailable until it is closed. It is nil when the
	// decoder must not block.
	gate chan struct{}
	// decoding counts the calls of DecodeAvailable that are in flight.
	decoding atomic.Int32
	// closedDuringDecode counts the calls of Close that ran while a call of
	// DecodeAvailable was still in flight.
	closedDuringDecode atomic.Int32
}

func (s *onlineFakeStream) Feed(ctx context.Context, _ speech.AudioBuffer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.feedErr != nil {
		return s.feedErr
	}
	s.feeds++
	return nil
}

func (s *onlineFakeStream) DecodeAvailable(ctx context.Context) ([]asr.SegmentResult, error) {
	s.decoding.Add(1)
	defer s.decoding.Add(-1)
	s.mu.Lock()
	gate := s.gate
	s.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
		}
		// The call stays in flight for a moment: a Close that does not wait
		// for its tasks closes the decoder while the call still runs.
		time.Sleep(50 * time.Millisecond)
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.decodeErr != nil {
		return nil, s.decodeErr
	}
	index := s.feeds - 1
	if index < 0 || index >= len(s.finals) {
		return nil, nil
	}
	return s.finals[index], nil
}

func (s *onlineFakeStream) Finish(ctx context.Context) (asr.SegmentResult, error) {
	if err := ctx.Err(); err != nil {
		return asr.SegmentResult{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.finishErr != nil {
		return asr.SegmentResult{}, s.finishErr
	}
	return s.finish, nil
}

func (s *onlineFakeStream) Close() error {
	if s.decoding.Load() > 0 {
		s.closedDuringDecode.Add(1)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closes++
	return s.closeErr
}

// feedCount returns the number of calls of Feed.
func (s *onlineFakeStream) feedCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.feeds
}

// closeCount returns the number of calls of Close.
func (s *onlineFakeStream) closeCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closes
}

// onlineFakePartialStream is a decoder that also reports provisional text.
type onlineFakePartialStream struct {
	onlineFakeStream
}

func (s *onlineFakePartialStream) Partial(ctx context.Context) (asr.SegmentResult, error) {
	if err := ctx.Err(); err != nil {
		return asr.SegmentResult{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.decodeErr != nil {
		return asr.SegmentResult{}, s.decodeErr
	}
	index := s.feeds - 1
	if index < 0 || index >= len(s.partials) {
		return asr.SegmentResult{}, nil
	}
	return s.partials[index], nil
}

// onlineSink records the results of an online engine.
type onlineSink struct {
	mu sync.Mutex
	// id is the identifier of the session.
	id string
	// rate is the sample rate of the session.
	rate int
	// budget is the budget of the session.
	budget *resource.SessionBudget
	// segments holds the finals.
	segments []speech.Segment
	// partials holds the provisional texts.
	partials []speech.Segment
	// completes holds the transcripts.
	completes []speech.Transcript
	// corrections holds the corrected texts.
	corrections []speech.TranscriptCorrectedPayload
	// fails holds the fatal errors.
	fails []error
	// order holds the kind of every event, in the order of the reports.
	order []string
	// done is closed when the session ended.
	done chan struct{}
	// once guards the closing of done.
	once sync.Once
}

func newOnlineSink(budget *resource.SessionBudget) *onlineSink {
	return &onlineSink{id: "s1", rate: 16000, budget: budget, done: make(chan struct{})}
}

func (s *onlineSink) SessionID() string { return s.id }

func (s *onlineSink) SampleRate() int { return s.rate }

func (s *onlineSink) Budget() *resource.SessionBudget { return s.budget }

func (s *onlineSink) Segment(seg speech.Segment) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.segments = append(s.segments, seg)
	s.order = append(s.order, "segment")
	return nil
}

func (s *onlineSink) Partial(seg speech.Segment) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.partials = append(s.partials, seg)
	s.order = append(s.order, "partial")
	return nil
}

func (s *onlineSink) Speech(bool, int64) {}

func (s *onlineSink) Corrected(payload speech.TranscriptCorrectedPayload) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.corrections = append(s.corrections, payload)
	s.order = append(s.order, "corrected")
}

func (s *onlineSink) Complete(transcript speech.Transcript) {
	s.mu.Lock()
	s.completes = append(s.completes, transcript)
	s.order = append(s.order, "complete")
	s.mu.Unlock()
	s.once.Do(func() { close(s.done) })
}

func (s *onlineSink) Fail(err error) {
	s.mu.Lock()
	s.fails = append(s.fails, err)
	s.order = append(s.order, "fail")
	s.mu.Unlock()
	s.once.Do(func() { close(s.done) })
}

// finalSegments returns the finals of the sink.
func (s *onlineSink) finalSegments() []speech.Segment {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]speech.Segment, len(s.segments))
	copy(out, s.segments)
	return out
}

// partialSegments returns the provisional texts of the sink.
func (s *onlineSink) partialSegments() []speech.Segment {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]speech.Segment, len(s.partials))
	copy(out, s.partials)
	return out
}

// correctedTexts returns the corrected texts of the sink.
func (s *onlineSink) correctedTexts() []speech.TranscriptCorrectedPayload {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]speech.TranscriptCorrectedPayload, len(s.corrections))
	copy(out, s.corrections)
	return out
}

// transcripts returns the transcripts of the sink.
func (s *onlineSink) transcripts() []speech.Transcript {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]speech.Transcript, len(s.completes))
	copy(out, s.completes)
	return out
}

// failures returns the fatal errors of the sink.
func (s *onlineSink) failures() []error {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]error, len(s.fails))
	copy(out, s.fails)
	return out
}

// eventOrder returns the kind of every event, in the order of the reports.
func (s *onlineSink) eventOrder() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.order))
	copy(out, s.order)
	return out
}

// onlineRig is an online engine with the resources it needs.
type onlineRig struct {
	engine        session.Engine
	sink          *onlineSink
	sessionBudget *resource.SessionBudget
	stream        *onlineFakeStream
	scheduler     *scheduler.Scheduler
}

// onlineRigOptions configures the rig of the online tests.
type onlineRigOptions struct {
	// stream is the decoder of the session.
	stream asr.ASRStream
	// preview enables the provisional texts.
	preview bool
	// totalBytes is the global budget of the audio.
	totalBytes int64
	// sessionBytes is the budget of the session.
	sessionBytes int64
	// mode is the text mode of the session.
	mode speech.Mode
	// purpose is the purpose of the session.
	purpose speech.Purpose
	// processor is the text processor of the session.
	processor *transcript.Processor
	// language is the language hint of the session.
	language string
	// onEvent observes the events of the scheduler.
	onEvent func(scheduler.Event)
	// schedulerOptions replaces the options of the scheduler of the rig.
	schedulerOptions *scheduler.Options
	decodeTimeout    config.AudioTimeout
}

// newOnlineRig builds an online engine with a fake decoder.
func newOnlineRig(t *testing.T, o onlineRigOptions) *onlineRig {
	t.Helper()
	schedOpts := scheduler.Options{
		HeavySlots:    1,
		LightSlots:    1,
		MaxHeavyQueue: 16,
		MaxLightQueue: 16,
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

	total := o.totalBytes
	if total == 0 {
		total = 1 << 22
	}
	sessionBytes := o.sessionBytes
	if sessionBytes == 0 {
		sessionBytes = 1 << 20
	}
	budget, err := resource.NewBudget(resource.Options{
		TotalBytes:         total,
		MaxSessionBytes:    sessionBytes,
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

	sink := newOnlineSink(sessionBudget)
	model := &onlineFakeModel{stream: o.stream}
	cfg := speech.SessionConfig{
		Format:  speech.FormatPCM16Mono16k,
		Preview: o.preview,
		Mode:    o.mode,
		Purpose: o.purpose,
	}
	factory, err := NewOnline(OnlineOptions{
		Scheduler:     sched,
		ASR:           model,
		Processor:     o.processor,
		Language:      o.language,
		DecodeTimeout: o.decodeTimeout,
	}, cfg)
	if err != nil {
		t.Fatalf("new online pipeline: %v", err)
	}
	engine, err := factory(context.Background(), sink)
	if err != nil {
		t.Fatalf("new online engine: %v", err)
	}
	t.Cleanup(func() { _ = engine.Close() })

	rig := &onlineRig{engine: engine, sink: sink, sessionBudget: sessionBudget, scheduler: sched}
	if stream, ok := o.stream.(*onlineFakeStream); ok {
		rig.stream = stream
	}
	if partial, ok := o.stream.(*onlineFakePartialStream); ok {
		rig.stream = &partial.onlineFakeStream
	}
	return rig
}

// onlineChunk builds a chunk of mono PCM16 audio of n samples.
func onlineChunk(n int) session.AudioChunk {
	data := make([]byte, 2*n)
	return session.AudioChunk{
		Format:      speech.FormatPCM16Mono16k,
		Data:        data,
		SampleCount: int64(n),
	}
}

// onlineWait waits for a channel with a bound.
func onlineWait(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatalf("timeout while waiting for %s", what)
	}
}

// onlineWaitFor polls a condition with a bound.
func onlineWaitFor(t *testing.T, what string, cond func() bool) {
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

// onlineResult builds the result of a segment.
func onlineResult(text string, start int64) asr.SegmentResult {
	return asr.SegmentResult{Text: text, StartSample: start, EndSample: start + 1600}
}

func TestNewOnlineValidatesTheFactory(t *testing.T) {
	sched, err := scheduler.New(scheduler.Options{
		HeavySlots:    1,
		LightSlots:    1,
		MaxHeavyQueue: 4,
		MaxLightQueue: 4,
		AgingInterval: time.Second,
	})
	if err != nil {
		t.Fatalf("new scheduler: %v", err)
	}
	t.Cleanup(func() { _ = sched.Close(context.Background()) })

	var nilModel *onlineFakeModel
	tests := []struct {
		name string
		opts OnlineOptions
		cfg  speech.SessionConfig
		code speech.Code
	}{
		{
			name: "nil scheduler",
			opts: OnlineOptions{ASR: &onlineFakeModel{}},
			cfg:  speech.SessionConfig{Format: speech.FormatPCM16Mono16k},
			code: speech.CodeInvalidArgument,
		},
		{
			name: "nil asr",
			opts: OnlineOptions{Scheduler: sched},
			cfg:  speech.SessionConfig{Format: speech.FormatPCM16Mono16k},
			code: speech.CodeInvalidArgument,
		},
		{
			name: "asr that holds a nil pointer",
			opts: OnlineOptions{Scheduler: sched, ASR: nilModel},
			cfg:  speech.SessionConfig{Format: speech.FormatPCM16Mono16k},
			code: speech.CodeModelNotReady,
		},
		{
			name: "invalid format",
			opts: OnlineOptions{Scheduler: sched, ASR: &onlineFakeModel{}},
			cfg:  speech.SessionConfig{Format: speech.AudioFormat{SampleRate: 16000, Channels: 1}},
			code: speech.CodeInvalidArgument,
		},
		{
			name: "an unknown mode",
			opts: OnlineOptions{Scheduler: sched, ASR: &onlineFakeModel{}},
			cfg: speech.SessionConfig{
				Mode:   speech.Mode("telepathy"),
				Format: speech.FormatPCM16Mono16k,
			},
			code: speech.CodeInvalidArgument,
		},
		{
			name: "an assessment with a non raw mode",
			opts: OnlineOptions{Scheduler: sched, ASR: &onlineFakeModel{}},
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
			factory, err := NewOnline(tc.opts, tc.cfg)
			if err == nil {
				t.Fatal("expected an error")
			}
			if factory != nil {
				t.Fatal("the factory must be nil when the options are refused")
			}
			if got := speech.CodeOf(err); got != tc.code {
				t.Fatalf("code = %s, want %s (err=%v)", got, tc.code, err)
			}
		})
	}
}

func TestNewOnlineReturnsALiteralNilEngineWhenTheStreamFails(t *testing.T) {
	sched, err := scheduler.New(scheduler.Options{
		HeavySlots:    1,
		LightSlots:    1,
		MaxHeavyQueue: 4,
		MaxLightQueue: 4,
		AgingInterval: time.Second,
	})
	if err != nil {
		t.Fatalf("new scheduler: %v", err)
	}
	t.Cleanup(func() { _ = sched.Close(context.Background()) })

	want := errors.New("no decoder")
	model := &onlineFakeModel{newStreamErr: want}
	factory, err := NewOnline(OnlineOptions{Scheduler: sched, ASR: model},
		speech.SessionConfig{Format: speech.FormatPCM16Mono16k})
	if err != nil {
		t.Fatalf("new online pipeline: %v", err)
	}
	engine, err := factory(context.Background(), newOnlineSink(nil))
	if err == nil {
		t.Fatal("expected an error")
	}
	if engine != nil {
		t.Fatalf("the engine must be a nil interface, got %#v", engine)
	}
	if !errors.Is(err, want) {
		t.Fatalf("err = %v, want %v", err, want)
	}
}

func TestOnlineEngineDeclaresTheNativeSegmentationAndTheTrueStreaming(t *testing.T) {
	rig := newOnlineRig(t, onlineRigOptions{stream: &onlineFakeStream{}})
	if got := rig.engine.Segmentation(); got != speech.SegmentationNative {
		t.Fatalf("segmentation = %s, want %s", got, speech.SegmentationNative)
	}
	if got := rig.engine.Streaming(); got != speech.StreamingTrue {
		t.Fatalf("streaming = %s, want %s", got, speech.StreamingTrue)
	}
}

func TestOnlineReportsTheFinalsInAscendingOrder(t *testing.T) {
	stream := &onlineFakeStream{
		finals: [][]asr.SegmentResult{
			{onlineResult("alpha", 0)},
			// The provider answers out of order: the engine reports the
			// finals with strictly increasing identifiers anyway.
			{onlineResult("gamma", 3200), onlineResult("beta", 1600)},
			{onlineResult("delta", 4800)},
		},
	}
	rig := newOnlineRig(t, onlineRigOptions{stream: stream})
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if err := rig.engine.Audio(ctx, onlineChunk(1600)); err != nil {
			t.Fatalf("audio: %v", err)
		}
	}
	if err := rig.engine.Flush(ctx); err != nil {
		t.Fatalf("flush: %v", err)
	}
	onlineWait(t, rig.sink.done, "the transcript")

	finals := rig.sink.finalSegments()
	if len(finals) != 4 {
		t.Fatalf("finals = %d, want 4: %+v", len(finals), finals)
	}
	for i, seg := range finals {
		if seg.SegmentID != i+1 {
			t.Fatalf("final %d has the identifier %d, want %d", i, seg.SegmentID, i+1)
		}
	}
	want := []string{"alpha", "gamma", "beta", "delta"}
	for i, seg := range finals {
		if seg.Text != want[i] {
			t.Fatalf("final %d is %q, want %q", i, seg.Text, want[i])
		}
		if seg.Revision != 1 {
			t.Fatalf("final %d has the revision %d, want 1", i, seg.Revision)
		}
	}
}

func TestOnlineDropsAFinalWithoutATranscript(t *testing.T) {
	stream := &onlineFakeStream{
		finals: [][]asr.SegmentResult{
			{onlineResult("hello", 0)},
			{{Text: "   ", StartSample: 1600}},
		},
	}
	stream.finish = onlineResult("world", 3200)
	rig := newOnlineRig(t, onlineRigOptions{stream: stream})
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		if err := rig.engine.Audio(ctx, onlineChunk(1600)); err != nil {
			t.Fatalf("audio: %v", err)
		}
	}
	if err := rig.engine.Flush(ctx); err != nil {
		t.Fatalf("flush: %v", err)
	}
	onlineWait(t, rig.sink.done, "the transcript")

	finals := rig.sink.finalSegments()
	if len(finals) != 2 {
		t.Fatalf("finals = %+v, want 2", finals)
	}
	if finals[0].SegmentID != 1 || finals[0].Text != "hello" {
		t.Fatalf("the first final is %+v, want the identifier 1 and %q", finals[0], "hello")
	}
	// The empty final consumed its identifier: the identifiers stay
	// strictly increasing.
	if finals[1].SegmentID != 3 || finals[1].Text != "world" {
		t.Fatalf("the second final is %+v, want the identifier 3 and %q", finals[1], "world")
	}
	transcripts := rig.sink.transcripts()
	if len(transcripts) != 1 {
		t.Fatalf("transcripts = %d, want 1", len(transcripts))
	}
	if got := transcripts[0].RawText; got != "hello world" {
		t.Fatalf("the raw text is %q, want %q", got, "hello world")
	}
}

func TestOnlinePartialsNeverReplaceAFinal(t *testing.T) {
	stream := &onlineFakePartialStream{}
	stream.finals = [][]asr.SegmentResult{
		nil,
		nil,
		{onlineResult("hello world", 0)},
	}
	stream.partials = []asr.SegmentResult{
		{Text: "hel", StartSample: 0},
		{Text: "hello wor", StartSample: 0},
		{},
	}
	stream.finish = onlineResult("second sentence", 4800)
	rig := newOnlineRig(t, onlineRigOptions{stream: stream, preview: true})
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if err := rig.engine.Audio(ctx, onlineChunk(1600)); err != nil {
			t.Fatalf("audio: %v", err)
		}
	}
	if err := rig.engine.Flush(ctx); err != nil {
		t.Fatalf("flush: %v", err)
	}
	onlineWait(t, rig.sink.done, "the transcript")

	partials := rig.sink.partialSegments()
	if len(partials) != 2 {
		t.Fatalf("partials = %d, want 2: %+v", len(partials), partials)
	}
	if partials[0].SegmentID != 1 || partials[0].Revision != 1 || partials[0].Text != "hel" {
		t.Fatalf("the first partial is %+v, want the identifier 1, the revision 1 and %q", partials[0], "hel")
	}
	if partials[1].SegmentID != 1 || partials[1].Revision != 2 || partials[1].Text != "hello wor" {
		t.Fatalf("the second partial is %+v, want the identifier 1, the revision 2 and %q", partials[1], "hello wor")
	}
	finals := rig.sink.finalSegments()
	if len(finals) != 2 {
		t.Fatalf("finals = %d, want 2: %+v", len(finals), finals)
	}
	if finals[0].SegmentID != 1 || finals[0].Text != "hello world" {
		t.Fatalf("the first final is %+v, want the identifier 1 and %q", finals[0], "hello world")
	}
	if finals[0].Revision <= partials[1].Revision {
		t.Fatalf("the final %d must follow the last provisional text %d", finals[0].Revision, partials[1].Revision)
	}
	if finals[1].SegmentID != 2 || finals[1].Text != "second sentence" {
		t.Fatalf("the second final is %+v, want the identifier 2 and %q", finals[1], "second sentence")
	}
	// The provisional texts of a segment are reported before its final.
	order := rig.sink.eventOrder()
	want := []string{"partial", "partial", "segment", "segment", "complete"}
	if len(order) != len(want) {
		t.Fatalf("the events are %v, want %v", order, want)
	}
	for i, kind := range want {
		if order[i] != kind {
			t.Fatalf("the event %d is %q, want %q (%v)", i, order[i], kind, order)
		}
	}
}

func TestOnlineWithoutPreviewReportsNoPartial(t *testing.T) {
	stream := &onlineFakePartialStream{}
	stream.finals = [][]asr.SegmentResult{{onlineResult("hello world", 0)}}
	stream.partials = []asr.SegmentResult{{Text: "hel", StartSample: 0}}
	rig := newOnlineRig(t, onlineRigOptions{stream: stream, preview: false})
	ctx := context.Background()
	if err := rig.engine.Audio(ctx, onlineChunk(1600)); err != nil {
		t.Fatalf("audio: %v", err)
	}
	if err := rig.engine.Flush(ctx); err != nil {
		t.Fatalf("flush: %v", err)
	}
	onlineWait(t, rig.sink.done, "the transcript")
	if partials := rig.sink.partialSegments(); len(partials) != 0 {
		t.Fatalf("partials = %+v, want none", partials)
	}
	if finals := rig.sink.finalSegments(); len(finals) != 1 {
		t.Fatalf("finals = %d, want 1", len(finals))
	}
}

func TestOnlineStreamWithoutPartialSupportIsNotAnError(t *testing.T) {
	stream := &onlineFakeStream{
		finals: [][]asr.SegmentResult{{onlineResult("hello world", 0)}},
	}
	rig := newOnlineRig(t, onlineRigOptions{stream: stream, preview: true})
	ctx := context.Background()
	if err := rig.engine.Audio(ctx, onlineChunk(1600)); err != nil {
		t.Fatalf("audio: %v", err)
	}
	if err := rig.engine.Flush(ctx); err != nil {
		t.Fatalf("flush: %v", err)
	}
	onlineWait(t, rig.sink.done, "the transcript")
	if partials := rig.sink.partialSegments(); len(partials) != 0 {
		t.Fatalf("partials = %+v, want none", partials)
	}
	if failures := rig.sink.failures(); len(failures) != 0 {
		t.Fatalf("failures = %v, want none", failures)
	}
	if finals := rig.sink.finalSegments(); len(finals) != 1 {
		t.Fatalf("finals = %d, want 1", len(finals))
	}
}

func TestOnlineFinishReportsTheTranscriptExactlyOnce(t *testing.T) {
	stream := &onlineFakeStream{
		finals: [][]asr.SegmentResult{
			{onlineResult("hello", 0)},
			{onlineResult("world", 1600)},
		},
	}
	stream.finish = onlineResult("again", 3200)
	rig := newOnlineRig(t, onlineRigOptions{stream: stream})
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		if err := rig.engine.Audio(ctx, onlineChunk(1600)); err != nil {
			t.Fatalf("audio: %v", err)
		}
	}
	if err := rig.engine.Flush(ctx); err != nil {
		t.Fatalf("flush: %v", err)
	}
	onlineWait(t, rig.sink.done, "the transcript")
	// The transcript is reported once: a second one would arrive later.
	time.Sleep(50 * time.Millisecond)

	transcripts := rig.sink.transcripts()
	if len(transcripts) != 1 {
		t.Fatalf("transcripts = %d, want 1", len(transcripts))
	}
	got := transcripts[0]
	if got.RawText != "hello world again" {
		t.Fatalf("the raw text is %q, want %q", got.RawText, "hello world again")
	}
	if got.SelectedText != got.RawText {
		t.Fatalf("the selected text is %q, want %q", got.SelectedText, got.RawText)
	}
	if got.Mode != speech.ModeRaw {
		t.Fatalf("the mode is %q, want %q", got.Mode, speech.ModeRaw)
	}
	if got.Purpose != speech.PurposeGeneral {
		t.Fatalf("the purpose is %q, want %q", got.Purpose, speech.PurposeGeneral)
	}
	if len(got.Warnings) != 0 {
		t.Fatalf("the warnings are %v, want none", got.Warnings)
	}
	if len(got.Segments) != 3 {
		t.Fatalf("the segments are %+v, want 3", got.Segments)
	}
	if got.NormalizedText != "" || got.RewrittenText != "" {
		t.Fatalf("the raw mode must not post-process the text: %+v", got)
	}
	for _, kind := range rig.sink.eventOrder() {
		if kind == "corrected" {
			t.Fatal("the raw mode must not report a corrected text")
		}
	}
}

func TestOnlineCancelDiscardsThePendingWork(t *testing.T) {
	gate := make(chan struct{})
	stream := &onlineFakeStream{
		finals: [][]asr.SegmentResult{{onlineResult("hello", 0)}},
		gate:   gate,
	}
	rig := newOnlineRig(t, onlineRigOptions{stream: stream})
	ctx := context.Background()
	if err := rig.engine.Audio(ctx, onlineChunk(1600)); err != nil {
		t.Fatalf("audio: %v", err)
	}
	onlineWaitFor(t, "the decoder to be fed", func() bool { return stream.feedCount() == 1 })

	rig.engine.Cancel()
	close(gate)
	onlineWaitFor(t, "the budget to be released", func() bool { return rig.sessionBudget.Used() == 0 })

	if finals := rig.sink.finalSegments(); len(finals) != 0 {
		t.Fatalf("finals = %+v, want none", finals)
	}
	if partials := rig.sink.partialSegments(); len(partials) != 0 {
		t.Fatalf("partials = %+v, want none", partials)
	}
	if transcripts := rig.sink.transcripts(); len(transcripts) != 0 {
		t.Fatalf("transcripts = %+v, want none", transcripts)
	}
	if failures := rig.sink.failures(); len(failures) != 0 {
		t.Fatalf("failures = %v, want none", failures)
	}
	if used := rig.sessionBudget.Used(); used != 0 {
		t.Fatalf("the budget holds %d bytes, want none", used)
	}
	// The session does not accept audio any more.
	err := rig.engine.Audio(ctx, onlineChunk(1600))
	if err == nil {
		t.Fatal("expected an error")
	}
	if got := speech.CodeOf(err); got != speech.CodeCanceled {
		t.Fatalf("code = %s, want %s", got, speech.CodeCanceled)
	}
	if err := rig.engine.Flush(ctx); err == nil {
		t.Fatal("expected an error")
	} else if got := speech.CodeOf(err); got != speech.CodeCanceled {
		t.Fatalf("code = %s, want %s", got, speech.CodeCanceled)
	}
}

func TestOnlineReleasesTheBudgetAfterTheDrain(t *testing.T) {
	stream := &onlineFakeStream{
		finals: [][]asr.SegmentResult{{onlineResult("hello", 0)}},
	}
	rig := newOnlineRig(t, onlineRigOptions{stream: stream})
	ctx := context.Background()
	if err := rig.engine.Audio(ctx, onlineChunk(1600)); err != nil {
		t.Fatalf("audio: %v", err)
	}
	if err := rig.engine.Flush(ctx); err != nil {
		t.Fatalf("flush: %v", err)
	}
	onlineWait(t, rig.sink.done, "the transcript")
	onlineWaitFor(t, "the budget to be released", func() bool { return rig.sessionBudget.Used() == 0 })
	if used := rig.sessionBudget.Used(); used != 0 {
		t.Fatalf("the budget holds %d bytes, want none", used)
	}
}

func TestOnlineRefusesAChunkThatDoesNotFitInTheBudget(t *testing.T) {
	stream := &onlineFakeStream{
		finals: [][]asr.SegmentResult{{onlineResult("hello", 0)}},
	}
	// The session may hold 1600 bytes: a chunk of 401 samples is 1604
	// bytes, a chunk of 100 samples is 400 bytes. The refused chunk is
	// larger than the whole budget of the session, so it never fits:
	// the refusal does not depend on the moment the first chunk
	// releases its bytes.
	rig := newOnlineRig(t, onlineRigOptions{stream: stream, sessionBytes: 1600})
	ctx := context.Background()
	if err := rig.engine.Audio(ctx, onlineChunk(100)); err != nil {
		t.Fatalf("audio: %v", err)
	}
	err := rig.engine.Audio(ctx, onlineChunk(401))
	if err == nil {
		t.Fatal("expected an error")
	}
	if got := speech.CodeOf(err); got != speech.CodeBackpressure {
		t.Fatalf("code = %s, want %s", got, speech.CodeBackpressure)
	}
	onlineWaitFor(t, "the decoder to be fed", func() bool { return stream.feedCount() == 1 })
	// The refused chunk was not consumed: the decoder never saw it.
	if got := stream.feedCount(); got != 1 {
		t.Fatalf("the decoder was fed %d times, want 1", got)
	}

	if err := rig.engine.Flush(ctx); err != nil {
		t.Fatalf("flush: %v", err)
	}
	onlineWait(t, rig.sink.done, "the transcript")
	onlineWaitFor(t, "the budget to be released", func() bool { return rig.sessionBudget.Used() == 0 })

	// The chunk can be sent again: the budget holds the room of its bytes.
	lease, err := rig.sessionBudget.Reserve(1600, resource.CategoryPending)
	if err != nil {
		t.Fatalf("reserve: %v", err)
	}
	lease.Release()
}

func TestOnlineFlushWithoutAudioCompletesWithAnEmptyTranscript(t *testing.T) {
	stream := &onlineFakeStream{}
	rig := newOnlineRig(t, onlineRigOptions{stream: stream})
	ctx := context.Background()
	if err := rig.engine.Flush(ctx); err != nil {
		t.Fatalf("flush: %v", err)
	}
	onlineWait(t, rig.sink.done, "the transcript")
	transcripts := rig.sink.transcripts()
	if len(transcripts) != 1 {
		t.Fatalf("transcripts = %d, want 1", len(transcripts))
	}
	if got := transcripts[0].RawText; got != "" {
		t.Fatalf("the raw text is %q, want an empty text", got)
	}
	if len(transcripts[0].Segments) != 0 {
		t.Fatalf("the segments are %+v, want none", transcripts[0].Segments)
	}
	if failures := rig.sink.failures(); len(failures) != 0 {
		t.Fatalf("failures = %v, want none", failures)
	}
	if used := rig.sessionBudget.Used(); used != 0 {
		t.Fatalf("the budget holds %d bytes, want none", used)
	}
}

func TestOnlineRefusesAChunkWithoutAudio(t *testing.T) {
	stream := &onlineFakeStream{}
	rig := newOnlineRig(t, onlineRigOptions{stream: stream})
	err := rig.engine.Audio(context.Background(), onlineChunk(0))
	if err == nil {
		t.Fatal("expected an error")
	}
	if got := speech.CodeOf(err); got != speech.CodeInvalidArgument {
		t.Fatalf("code = %s, want %s", got, speech.CodeInvalidArgument)
	}
	if got := stream.feedCount(); got != 0 {
		t.Fatalf("the decoder was fed %d times, want none", got)
	}
}

func TestOnlineCloseIsIdempotent(t *testing.T) {
	want := errors.New("close failed")
	stream := &onlineFakeStream{closeErr: want}
	rig := newOnlineRig(t, onlineRigOptions{stream: stream})
	ctx := context.Background()
	if err := rig.engine.Audio(ctx, onlineChunk(1600)); err != nil {
		t.Fatalf("audio: %v", err)
	}
	err := rig.engine.Close()
	if !errors.Is(err, want) {
		t.Fatalf("err = %v, want %v", err, want)
	}
	if err := rig.engine.Close(); !errors.Is(err, want) {
		t.Fatalf("the second close returned %v, want %v", err, want)
	}
	if got := stream.closeCount(); got != 1 {
		t.Fatalf("the decoder was closed %d times, want 1", got)
	}
	onlineWaitFor(t, "the budget to be released", func() bool { return rig.sessionBudget.Used() == 0 })
}

func TestOnlineProviderErrorFailsTheSession(t *testing.T) {
	want := errors.New("the provider failed")
	stream := &onlineFakeStream{feedErr: want}
	rig := newOnlineRig(t, onlineRigOptions{stream: stream})
	ctx := context.Background()
	if err := rig.engine.Audio(ctx, onlineChunk(1600)); err != nil {
		t.Fatalf("audio: %v", err)
	}
	onlineWait(t, rig.sink.done, "the failure")
	failures := rig.sink.failures()
	if len(failures) != 1 {
		t.Fatalf("failures = %v, want one", failures)
	}
	if !strings.Contains(failures[0].Error(), want.Error()) {
		t.Fatalf("the failure is %v, want %v", failures[0], want)
	}
	if transcripts := rig.sink.transcripts(); len(transcripts) != 0 {
		t.Fatalf("transcripts = %+v, want none", transcripts)
	}
	onlineWaitFor(t, "the budget to be released", func() bool { return rig.sessionBudget.Used() == 0 })
}

// TestOnlineCloseWaitsForTheRunningTask proves that Close never closes the
// decoder while a task of the heavy lane still calls it.
func TestOnlineCloseWaitsForTheRunningTask(t *testing.T) {
	gate := make(chan struct{})
	stream := &onlineFakeStream{
		gate:   gate,
		finals: [][]asr.SegmentResult{{onlineResult("hello", 0)}},
	}
	rig := newOnlineRig(t, onlineRigOptions{stream: stream})
	if err := rig.engine.Audio(context.Background(), onlineChunk(1600)); err != nil {
		t.Fatalf("audio: %v", err)
	}
	onlineWaitFor(t, "the decoder to run", func() bool {
		return stream.feedCount() == 1 && stream.decoding.Load() > 0
	})

	closed := make(chan error, 1)
	go func() { closed <- rig.engine.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatalf("close: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timeout while waiting for the close of the engine")
	}
	close(gate)
	if got := stream.closedDuringDecode.Load(); got != 0 {
		t.Fatalf("the decoder was closed during %d calls of the decoder", got)
	}
	if got := stream.closeCount(); got != 1 {
		t.Fatalf("the decoder was closed %d times, want 1", got)
	}
}

// onlineNormalizer builds the normalizer of the text tests.
func onlineNormalizer(t *testing.T) *transcript.Normalizer {
	t.Helper()
	normalizer, err := transcript.NewNormalizer(transcript.NormalizeOptions{CollapseWhitespace: true})
	if err != nil {
		t.Fatalf("new normalizer: %v", err)
	}
	return normalizer
}

// onlineStreamWithText builds a decoder that reports one final.
func onlineStreamWithText(text string) *onlineFakeStream {
	return &onlineFakeStream{finals: [][]asr.SegmentResult{{onlineResult(text, 0)}}}
}

func TestOnlineFastModeNormalizesAndReportsTheCorrection(t *testing.T) {
	rewriter := &spyRewriter{}
	processor := transcript.NewProcessor(onlineNormalizer(t), rewriter)
	rig := newOnlineRig(t, onlineRigOptions{
		stream:    onlineStreamWithText("hello  world"),
		mode:      speech.ModeFast,
		processor: processor,
	})
	ctx := context.Background()
	if err := rig.engine.Audio(ctx, onlineChunk(1600)); err != nil {
		t.Fatalf("audio: %v", err)
	}
	if err := rig.engine.Flush(ctx); err != nil {
		t.Fatalf("flush: %v", err)
	}
	onlineWait(t, rig.sink.done, "the transcript")

	transcripts := rig.sink.transcripts()
	if len(transcripts) != 1 {
		t.Fatalf("transcripts = %d, want 1", len(transcripts))
	}
	got := transcripts[0]
	if got.Mode != speech.ModeFast {
		t.Fatalf("mode = %q, want %q", got.Mode, speech.ModeFast)
	}
	if got.RawText != "hello  world" {
		t.Fatalf("raw text = %q, want %q", got.RawText, "hello  world")
	}
	if got.NormalizedText != "hello world" {
		t.Fatalf("normalized text = %q, want %q", got.NormalizedText, "hello world")
	}
	if got.SelectedText != "hello world" {
		t.Fatalf("selected text = %q, want %q", got.SelectedText, "hello world")
	}
	if got.RewrittenText != "" {
		t.Fatalf("rewritten text = %q, want an empty text", got.RewrittenText)
	}
	corrections := rig.sink.correctedTexts()
	if len(corrections) != 1 {
		t.Fatalf("corrected events = %d, want 1", len(corrections))
	}
	if corrections[0].Text != "hello world" {
		t.Fatalf("corrected text = %q, want %q", corrections[0].Text, "hello world")
	}
	if corrections[0].Mode != speech.ModeFast {
		t.Fatalf("corrected mode = %q, want %q", corrections[0].Mode, speech.ModeFast)
	}
	if rewriter.callCount() != 0 {
		t.Fatalf("the rewriter was called %d times, want 0", rewriter.callCount())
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
}

func TestOnlineRewriteModeUsesTheRewriter(t *testing.T) {
	rewriter := &spyRewriter{text: "hello, world!"}
	processor := transcript.NewProcessor(onlineNormalizer(t), rewriter)
	rig := newOnlineRig(t, onlineRigOptions{
		stream:    onlineStreamWithText("hello  world"),
		mode:      speech.ModeRewrite,
		processor: processor,
	})
	ctx := context.Background()
	if err := rig.engine.Audio(ctx, onlineChunk(1600)); err != nil {
		t.Fatalf("audio: %v", err)
	}
	if err := rig.engine.Flush(ctx); err != nil {
		t.Fatalf("flush: %v", err)
	}
	onlineWait(t, rig.sink.done, "the transcript")

	transcripts := rig.sink.transcripts()
	if len(transcripts) != 1 {
		t.Fatalf("transcripts = %d, want 1", len(transcripts))
	}
	got := transcripts[0]
	if got.RewrittenText != "hello, world!" {
		t.Fatalf("rewritten text = %q, want %q", got.RewrittenText, "hello, world!")
	}
	if got.SelectedText != "hello, world!" {
		t.Fatalf("selected text = %q, want %q", got.SelectedText, "hello, world!")
	}
	if rewriter.callCount() != 1 {
		t.Fatalf("the rewriter was called %d times, want 1", rewriter.callCount())
	}
	corrections := rig.sink.correctedTexts()
	if len(corrections) != 1 {
		t.Fatalf("corrected events = %d, want 1", len(corrections))
	}
	if corrections[0].Text != "hello, world!" {
		t.Fatalf("corrected text = %q, want %q", corrections[0].Text, "hello, world!")
	}
}

func TestOnlineWithoutAProcessorKeepsTheRawTextAndWarns(t *testing.T) {
	rig := newOnlineRig(t, onlineRigOptions{
		stream: onlineStreamWithText("hello world"),
		mode:   speech.ModeFast,
	})
	ctx := context.Background()
	if err := rig.engine.Audio(ctx, onlineChunk(1600)); err != nil {
		t.Fatalf("audio: %v", err)
	}
	if err := rig.engine.Flush(ctx); err != nil {
		t.Fatalf("flush: %v", err)
	}
	onlineWait(t, rig.sink.done, "the transcript")

	transcripts := rig.sink.transcripts()
	if len(transcripts) != 1 {
		t.Fatalf("transcripts = %d, want 1", len(transcripts))
	}
	got := transcripts[0]
	if got.SelectedText != got.RawText {
		t.Fatalf("selected text = %q, want %q", got.SelectedText, got.RawText)
	}
	if got.NormalizedText != "" || got.RewrittenText != "" {
		t.Fatalf("normalized = %q, rewritten = %q, want both empty", got.NormalizedText, got.RewrittenText)
	}
	if len(got.Warnings) == 0 {
		t.Fatal("the transcript carries no warning")
	}
	if !strings.Contains(strings.Join(got.Warnings, ";"), "processor") {
		t.Fatalf("the warnings are %v, want a warning about the processor", got.Warnings)
	}
	if corrections := rig.sink.correctedTexts(); len(corrections) != 0 {
		t.Fatalf("corrected events = %d, want 0", len(corrections))
	}
}

func TestOnlineReportsAFailedPostProcessingAsAWarning(t *testing.T) {
	// A processor without a normalizer refuses every mode that needs one.
	processor := transcript.NewProcessor(nil, nil)
	rig := newOnlineRig(t, onlineRigOptions{
		stream:    onlineStreamWithText("hello world"),
		mode:      speech.ModeFast,
		processor: processor,
	})
	ctx := context.Background()
	if err := rig.engine.Audio(ctx, onlineChunk(1600)); err != nil {
		t.Fatalf("audio: %v", err)
	}
	if err := rig.engine.Flush(ctx); err != nil {
		t.Fatalf("flush: %v", err)
	}
	onlineWait(t, rig.sink.done, "the transcript")

	transcripts := rig.sink.transcripts()
	if len(transcripts) != 1 {
		t.Fatalf("transcripts = %d, want 1", len(transcripts))
	}
	got := transcripts[0]
	if got.SelectedText != got.RawText {
		t.Fatalf("selected text = %q, want %q", got.SelectedText, got.RawText)
	}
	if len(got.Warnings) != 1 {
		t.Fatalf("warnings = %v, want one", got.Warnings)
	}
	if !strings.Contains(got.Warnings[0], "post-processing failed") {
		t.Fatalf("the warning is %q, want a post-processing failure", got.Warnings[0])
	}
	if failures := rig.sink.failures(); len(failures) != 0 {
		t.Fatalf("failures = %v, want none", failures)
	}
}

func TestOnlineAssessmentKeepsTheRawText(t *testing.T) {
	rewriter := &spyRewriter{text: "rewritten"}
	processor := transcript.NewProcessor(onlineNormalizer(t), rewriter)
	rig := newOnlineRig(t, onlineRigOptions{
		stream:    onlineStreamWithText("hello  world"),
		mode:      speech.ModeRaw,
		purpose:   speech.PurposeAssessment,
		processor: processor,
	})
	ctx := context.Background()
	if err := rig.engine.Audio(ctx, onlineChunk(1600)); err != nil {
		t.Fatalf("audio: %v", err)
	}
	if err := rig.engine.Flush(ctx); err != nil {
		t.Fatalf("flush: %v", err)
	}
	onlineWait(t, rig.sink.done, "the transcript")

	transcripts := rig.sink.transcripts()
	if len(transcripts) != 1 {
		t.Fatalf("transcripts = %d, want 1", len(transcripts))
	}
	got := transcripts[0]
	if got.RawText != "hello  world" {
		t.Fatalf("raw text = %q, want %q", got.RawText, "hello  world")
	}
	if got.SelectedText != got.RawText {
		t.Fatalf("selected text = %q, want %q", got.SelectedText, got.RawText)
	}
	if got.NormalizedText != "" || got.RewrittenText != "" {
		t.Fatalf("normalized = %q, rewritten = %q, want both empty", got.NormalizedText, got.RewrittenText)
	}
	if rewriter.callCount() != 0 {
		t.Fatalf("the rewriter was called %d times, want 0", rewriter.callCount())
	}
	if corrections := rig.sink.correctedTexts(); len(corrections) != 0 {
		t.Fatalf("corrected events = %d, want 0", len(corrections))
	}
}

func TestNewOnlineRefusesAnAssessmentWithANonRawMode(t *testing.T) {
	sched, err := scheduler.New(scheduler.Options{
		HeavySlots:    1,
		LightSlots:    1,
		MaxHeavyQueue: 4,
		MaxLightQueue: 4,
		AgingInterval: time.Second,
	})
	if err != nil {
		t.Fatalf("new scheduler: %v", err)
	}
	t.Cleanup(func() { _ = sched.Close(context.Background()) })

	factory, err := NewOnline(OnlineOptions{Scheduler: sched, ASR: &onlineFakeModel{}},
		speech.SessionConfig{
			Mode:    speech.ModeFast,
			Purpose: speech.PurposeAssessment,
			Format:  speech.FormatPCM16Mono16k,
		})
	if err == nil {
		t.Fatal("expected an error")
	}
	if factory != nil {
		t.Fatal("the factory must be nil when the options are refused")
	}
	if got := speech.CodeOf(err); got != speech.CodeAssessmentPolicy {
		t.Fatalf("code = %s, want %s (err=%v)", got, speech.CodeAssessmentPolicy, err)
	}
}

func TestOnlineSubmitRefusalRollsBackSequenceAndSamples(t *testing.T) {
	rig := newOnlineRig(t, onlineRigOptions{stream: &onlineFakeStream{}})
	if err := rig.scheduler.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	err := rig.engine.Audio(context.Background(), onlineChunk(100))
	if err == nil {
		t.Fatal("closed scheduler accepted audio")
	}
	e := rig.engine.(*onlineEngine)
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.nextSeq != 0 || e.audioSamples != 0 || len(e.units) != 0 {
		t.Fatalf("refusal advanced state: sequence=%d samples=%d units=%d", e.nextSeq, e.audioSamples, len(e.units))
	}
}

type reservingOnlineSink struct {
	*onlineSink
	batches chan func(session.Sink)
}

func (s *reservingOnlineSink) ReserveResult() (session.ResultSlot, error) {
	return &fixtureResultSlot{queue: s.batches}, nil
}

func TestOnlineResultRetainsAudioUntilConsumed(t *testing.T) {
	stream := &onlineFakeStream{finals: [][]asr.SegmentResult{{{Text: "a"}, {Text: "b"}}}}
	rig := newOnlineRig(t, onlineRigOptions{stream: &onlineFakeStream{}})
	sink := &reservingOnlineSink{onlineSink: newOnlineSink(rig.sessionBudget), batches: make(chan func(session.Sink), 2)}
	eng, err := newOnlineEngine(OnlineOptions{Scheduler: rig.scheduler}, speech.SessionConfig{Format: speech.FormatPCM16Mono16k}, sink, stream)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = eng.Close() }()
	if err := eng.Audio(context.Background(), onlineChunk(100)); err != nil {
		t.Fatal(err)
	}
	var batch func(session.Sink)
	select {
	case batch = <-sink.batches:
	case <-time.After(2 * time.Second):
		t.Fatal("no result batch")
	}
	done := make(chan struct{})
	_, err = rig.scheduler.Submit(context.Background(), scheduler.Task{ID: "after-online", Lane: scheduler.LaneHeavy, Run: func(context.Context) error { close(done); return nil }})
	if err != nil {
		t.Fatal(err)
	}
	onlineWait(t, done, "heavy lane to become free")
	if got := rig.sessionBudget.Used(); got != 400 {
		t.Fatalf("lease before actor consumption = %d, want 400", got)
	}
	batch(sink)
	if got := rig.sessionBudget.Used(); got != 0 {
		t.Fatalf("lease after actor consumption = %d", got)
	}
	finals := sink.finalSegments()
	if len(finals) != 2 || finals[0].Text != "a" || finals[1].Text != "b" {
		t.Fatalf("finals = %+v", finals)
	}
}

type trackedResultSlot struct {
	released chan struct{}
	once     sync.Once
}

func (s *trackedResultSlot) Publish(func(session.Sink)) error { return nil }
func (s *trackedResultSlot) Release()                         { s.once.Do(func() { close(s.released) }) }

type trackingOnlineSink struct {
	*onlineSink
	slot *trackedResultSlot
}

func (s *trackingOnlineSink) ReserveResult() (session.ResultSlot, error) { return s.slot, nil }

func TestOnlineQueuedTaskCancellationReturnsReservation(t *testing.T) {
	rig := newOnlineRig(t, onlineRigOptions{stream: &onlineFakeStream{}})
	entered, unblock := make(chan struct{}), make(chan struct{})
	_, err := rig.scheduler.Submit(context.Background(), scheduler.Task{ID: "occupy", Lane: scheduler.LaneHeavy, Run: func(context.Context) error { close(entered); <-unblock; return nil }})
	if err != nil {
		t.Fatal(err)
	}
	<-entered
	defer close(unblock)
	slot := &trackedResultSlot{released: make(chan struct{})}
	sink := &trackingOnlineSink{onlineSink: newOnlineSink(rig.sessionBudget), slot: slot}
	eng, err := newOnlineEngine(OnlineOptions{Scheduler: rig.scheduler}, speech.SessionConfig{Format: speech.FormatPCM16Mono16k}, sink, &onlineFakeStream{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = eng.Close() }()
	if err := eng.Audio(context.Background(), onlineChunk(100)); err != nil {
		t.Fatal(err)
	}
	e := eng.(*onlineEngine)
	e.mu.Lock()
	handle := e.handles[0]
	e.mu.Unlock()
	handle.Cancel()
	onlineWait(t, slot.released, "queued result reservation release")
	onlineWait(t, sink.done, "queued task failure")
	if got := rig.sessionBudget.Used(); got != 0 {
		t.Fatalf("queued audio retained %d bytes", got)
	}
	if len(sink.failures()) != 1 {
		t.Fatalf("failures = %v", sink.failures())
	}
}

type stubbornOnlineStream struct {
	onlineFakeStream
	entered chan struct{}
	release chan struct{}
	finish  bool
}

func (s *stubbornOnlineStream) DecodeAvailable(context.Context) ([]asr.SegmentResult, error) {
	close(s.entered)
	<-s.release
	return nil, nil
}
func (s *stubbornOnlineStream) Finish(context.Context) (asr.SegmentResult, error) {
	if s.finish {
		close(s.entered)
		<-s.release
	}
	return asr.SegmentResult{}, nil
}

func TestOnlineCloseDefersStreamUntilNativeWorkExits(t *testing.T) {
	for _, tc := range []struct {
		name           string
		cancel, finish bool
	}{
		{"cancel", true, false}, {"close", false, false}, {"empty-finish", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stream := &stubbornOnlineStream{entered: make(chan struct{}), release: make(chan struct{}), finish: tc.finish}
			var once sync.Once
			release := func() { once.Do(func() { close(stream.release) }) }
			defer release()
			rig := newOnlineRig(t, onlineRigOptions{stream: stream})
			var err error
			if tc.finish {
				err = rig.engine.Flush(context.Background())
			} else {
				err = rig.engine.Audio(context.Background(), onlineChunk(1600))
			}
			if err != nil {
				t.Fatal(err)
			}
			onlineWait(t, stream.entered, "native work")
			if tc.cancel {
				rig.engine.Cancel()
			}
			done := make(chan error, 1)
			go func() { done <- rig.engine.Close() }()
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Fatal("Close exceeded bounded wait")
			}
			if n := stream.closeCount(); n != 0 {
				t.Fatalf("closed %d times while native work running", n)
			}
			release()
			onlineWaitFor(t, "stream cleanup", func() bool { return stream.closeCount() == 1 })
			if err := rig.engine.Close(); err != nil {
				t.Fatal(err)
			}
			if n := stream.closeCount(); n != 1 {
				t.Fatalf("closed %d times", n)
			}
		})
	}
}

func TestOnlineCloseWaitsForConcurrentSubmission(t *testing.T) {
	entered, unblock := make(chan struct{}), make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(unblock) }) }
	defer release()
	opts := scheduler.Options{HeavySlots: 1, LightSlots: 1, MaxHeavyQueue: 16, MaxLightQueue: 16, AgingInterval: time.Second, QueueWaitTimeout: func(float64) time.Duration { close(entered); <-unblock; return time.Minute }}
	stream := &onlineFakeStream{}
	rig := newOnlineRig(t, onlineRigOptions{stream: stream, schedulerOptions: &opts})
	submitted := make(chan error, 1)
	go func() { submitted <- rig.engine.Audio(context.Background(), onlineChunk(1600)) }()
	onlineWait(t, entered, "submit in progress")
	closed := make(chan error, 1)
	go func() { closed <- rig.engine.Close() }()
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("close did not return")
	}
	if n := stream.closeCount(); n != 0 {
		t.Fatalf("stream closed during submit: %d", n)
	}
	release()
	select {
	case <-submitted:
	case <-time.After(3 * time.Second):
		t.Fatal("submit did not finish")
	}
	onlineWaitFor(t, "stream cleanup", func() bool { return stream.closeCount() == 1 })
}

func TestOnlineDeferredClosePreservesError(t *testing.T) {
	sentinel := errors.New("stream close failed")
	stream := &stubbornOnlineStream{onlineFakeStream: onlineFakeStream{closeErr: sentinel}, entered: make(chan struct{}), release: make(chan struct{})}
	var once sync.Once
	release := func() { once.Do(func() { close(stream.release) }) }
	defer release()
	rig := newOnlineRig(t, onlineRigOptions{stream: stream})
	if err := rig.engine.Audio(context.Background(), onlineChunk(1600)); err != nil {
		t.Fatal(err)
	}
	onlineWait(t, stream.entered, "native work")
	if err := rig.engine.Close(); err != nil {
		t.Fatalf("close while pending: %v", err)
	}
	release()
	onlineWait(t, rig.engine.(interface{ CloseDone() <-chan struct{} }).CloseDone(), "stream cleanup")
	if err := rig.engine.Close(); !errors.Is(err, sentinel) {
		t.Fatalf("lost close error: %v", err)
	}
}

func TestOnlineProviderResultLimit(t *testing.T) {
	cases := []struct {
		name     string
		finals   []asr.SegmentResult
		partial  asr.SegmentResult
		wantFail bool
	}{
		{"byte boundary", []asr.SegmentResult{{Text: strings.Repeat("界", 21845)}}, asr.SegmentResult{Language: "x"}, false},
		{"cumulative partial", []asr.SegmentResult{{Text: strings.Repeat("界", 21845)}}, asr.SegmentResult{Text: "xy"}, true},
		{"count boundary", make([]asr.SegmentResult, 255), asr.SegmentResult{}, false},
		{"count over", make([]asr.SegmentResult, 256), asr.SegmentResult{}, true},
		{"batch over", make([]asr.SegmentResult, 257), asr.SegmentResult{}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stream := &onlineFakePartialStream{onlineFakeStream: onlineFakeStream{finals: [][]asr.SegmentResult{tc.finals}, partials: []asr.SegmentResult{tc.partial}}}
			rig := newOnlineRig(t, onlineRigOptions{stream: stream, preview: true})
			if err := rig.engine.Audio(context.Background(), onlineChunk(100)); err != nil {
				t.Fatal(err)
			}
			if !tc.wantFail {
				if err := rig.engine.Flush(context.Background()); err != nil {
					t.Fatal(err)
				}
			}
			onlineWait(t, rig.sink.done, "result")
			failures := rig.sink.failures()
			if tc.wantFail {
				if len(failures) != 1 || speech.CodeOf(failures[0]) != speech.CodeResourceExhausted || strings.Contains(failures[0].Error(), "界") {
					t.Fatalf("failures = %v", failures)
				}
				if len(rig.sink.finalSegments()) != 0 || len(rig.sink.partialSegments()) != 0 {
					t.Fatal("unit partially published")
				}
			} else if len(failures) != 0 {
				t.Fatalf("failures = %v", failures)
			}
			rig.engine.Cancel()
			onlineWaitFor(t, "audio lease release", func() bool { return rig.sessionBudget.Used() == 0 })
		})
	}
}

type countedPartialStream struct {
	onlineFakePartialStream
	calls atomic.Int32
}

func (s *countedPartialStream) Partial(ctx context.Context) (asr.SegmentResult, error) {
	s.calls.Add(1)
	return s.onlineFakePartialStream.Partial(ctx)
}

func TestOnlineOversizedBatchStopsProviderAndReleasesSlot(t *testing.T) {
	rig := newOnlineRig(t, onlineRigOptions{stream: &onlineFakeStream{}})
	stream := &countedPartialStream{onlineFakePartialStream: onlineFakePartialStream{onlineFakeStream: onlineFakeStream{finals: [][]asr.SegmentResult{{{Text: strings.Repeat("secret", 12000)}}}}}}
	slot := &trackedResultSlot{released: make(chan struct{})}
	sink := &trackingOnlineSink{onlineSink: newOnlineSink(rig.sessionBudget), slot: slot}
	eng, err := newOnlineEngine(OnlineOptions{Scheduler: rig.scheduler}, speech.SessionConfig{Format: speech.FormatPCM16Mono16k, Preview: true}, sink, stream)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = eng.Close() }()
	if err := eng.Audio(context.Background(), onlineChunk(100)); err != nil {
		t.Fatal(err)
	}
	onlineWait(t, sink.done, "failure")
	if stream.calls.Load() != 0 {
		t.Fatal("partial called after oversized batch")
	}
	if len(sink.failures()) != 1 || speech.CodeOf(sink.failures()[0]) != speech.CodeResourceExhausted || strings.Contains(sink.failures()[0].Error(), "secret") {
		t.Fatalf("failures = %v", sink.failures())
	}
	eng.Cancel()
	onlineWait(t, slot.released, "result slot release")
	onlineWaitFor(t, "lease release", func() bool { return rig.sessionBudget.Used() == 0 })
}

func TestOnlineOversizedFinish(t *testing.T) {
	stream := &onlineFakeStream{finish: asr.SegmentResult{Language: strings.Repeat("z", 65537)}}
	rig := newOnlineRig(t, onlineRigOptions{stream: stream})
	if err := rig.engine.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	onlineWait(t, rig.sink.done, "finish failure")
	if f := rig.sink.failures(); len(f) != 1 || speech.CodeOf(f[0]) != speech.CodeResourceExhausted {
		t.Fatalf("failures = %v", f)
	}
	if len(rig.sink.finalSegments()) != 0 || len(rig.sink.transcripts()) != 0 {
		t.Fatal("oversized finish published")
	}
}
