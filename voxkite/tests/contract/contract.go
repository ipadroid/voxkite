// Package contract provides a reusable conformance suite for the public
// speech.Runtime contract.
//
// The suite only uses the public contract of the SDK: it never reaches into
// the internals of a runtime, so the same suite checks the embedded runtime,
// the worker runtime and the remote runtime.
//
// A caller supplies a factory that builds the runtime under test:
//
//	func TestMyRuntime(t *testing.T) {
//		contract.Run(t, func(t *testing.T) speech.Runtime {
//			return newMyRuntime(t)
//		})
//	}
//
// The suite checks the behaviour every implementation must share:
//
//   - the lifecycle of the runtime: Start is idempotent, Close is idempotent
//     and a closed runtime is not reused.
//   - the transcription of a complete WAV stream, the modes and the policy of
//     the assessment purpose.
//   - the streaming session: the order of the events, the sequence numbers,
//     the single terminal event and the closing of the event channel.
//   - the admission of the audio: the atomicity of a refused frame and the
//     frames of any length (ADR 0001-P).
//   - the semantics of Finish, Cancel and Close (ADR 0001-N, ADR 0001-P).
//   - the error codes of the invalid inputs.
//   - the behaviour of a slow consumer: the provisional partials may be
//     dropped, the final segments may not.
//   - the absence of a goroutine leak.
//
// The suite is deterministic: it never reaches the network, never downloads a
// model and never needs a native provider.
package contract

import (
	"bytes"
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// The bounds of the suite.
const (
	// closeTimeout bounds the wait for the resources of a session or of a
	// runtime that reports RESOURCE_EXHAUSTED.
	closeTimeout = 10 * time.Second
	// closeRetryDelay is the pause between two attempts to release the
	// resources.
	closeRetryDelay = 20 * time.Millisecond
	// sessionResourceTimeout bounds the wait for the resources of a session
	// that reports RESOURCE_EXHAUSTED (ADR 0001-O).
	sessionResourceTimeout = 500 * time.Millisecond
	// leakWindow is the time the suite waits for the goroutines to converge
	// after the runtimes are closed.
	leakWindow = 10 * time.Second
	// opTimeout bounds a single operation of the suite.
	opTimeout = 30 * time.Second
	// slowConsumerDelay is the pause of the slow consumer before it reads
	// the events.
	slowConsumerDelay = 250 * time.Millisecond
)

// Factory builds the runtime under test.
//
// The factory may return a runtime that is not started yet: the suite calls
// Start itself. A factory that returns an already started runtime is fine as
// well, Start is a no-op then.
type Factory func(t *testing.T) speech.Runtime

// Options configures the suite.
type Options struct {
	// Factory builds the runtime under test. It must not be nil.
	Factory Factory
	// Model is the model identifier the suite asks for. An empty value lets
	// the runtime pick its default model.
	Model string
	// Language is the language hint of the requests. An empty value lets the
	// runtime decide.
	Language string
	// Format is the format of the session frames. The zero value selects
	// speech.FormatPCM16Mono16k.
	Format speech.AudioFormat
}

// suite holds the configuration of a run of the suite.
type suite struct {
	opts Options
	// baseline is the number of goroutines that ran before the suite.
	baseline int
}

// Run runs the whole conformance suite against the runtime the factory
// builds.
func Run(t *testing.T, f Factory) {
	RunWith(t, Options{Factory: f})
}

// RunWith runs the whole conformance suite with the given options.
func RunWith(t *testing.T, opts Options) {
	t.Helper()
	if opts.Factory == nil {
		t.Fatal("contract: the factory must not be nil")
	}
	if opts.Format == (speech.AudioFormat{}) {
		opts.Format = speech.FormatPCM16Mono16k
	}
	s := &suite{opts: opts, baseline: goroutineCount()}

	t.Run("Lifecycle", s.testLifecycle)
	t.Run("Transcribe", s.testTranscribe)
	t.Run("Session", s.testSession)
	t.Run("ChunkLengths", s.testChunkLengths)
	t.Run("FeedAtomicity", s.testFeedAtomicity)
	t.Run("Finish", s.testFinish)
	t.Run("IdempotentCancelClose", s.testIdempotentCancelClose)
	t.Run("ErrorCodes", s.testErrorCodes)
	t.Run("SlowConsumer", s.testSlowConsumer)

	// The leak check runs in the goroutine of the test itself: the baseline
	// and the count are then taken in the same goroutine and the goroutine of
	// a subtest is not counted as a leak.
	s.testNoGoroutineLeak(t)
}

// newRuntime builds a runtime and starts it.
//
// The runtime is closed when the test ends.
func (s *suite) newRuntime(t *testing.T) speech.Runtime {
	t.Helper()
	rt := s.opts.Factory(t)
	if rt == nil {
		t.Fatal("contract: the factory returned no runtime")
	}
	if err := rt.Start(context.Background()); err != nil {
		t.Fatalf("contract: Start: %v", err)
	}
	t.Cleanup(func() {
		if err := closeRuntime(rt, closeTimeout); err != nil {
			t.Errorf("contract: Close: %v", err)
		}
	})
	return rt
}

// newSession opens a session and registers its cleanup.
//
// The session is closed when the test ends.
func (s *suite) newSession(t *testing.T, rt speech.Runtime, cfg speech.SessionConfig) speech.Session {
	t.Helper()
	if cfg.Format == (speech.AudioFormat{}) {
		cfg.Format = s.opts.Format
	}
	if cfg.Model == "" {
		cfg.Model = s.opts.Model
	}
	if cfg.Language == "" {
		cfg.Language = s.opts.Language
	}
	sess, err := rt.NewSession(context.Background(), cfg)
	if err != nil {
		t.Fatalf("contract: NewSession: %v", err)
	}
	t.Cleanup(func() {
		err := closeSession(sess, sessionResourceTimeout)
		switch {
		case err == nil:
		case speech.CodeOf(err) == speech.CodeResourceExhausted:
			// The session is closed, only the resources of its session are
			// not back yet (ADR 0001-O). The close of the runtime waits for
			// them.
			t.Logf("contract: the resources of the session are not back yet: %v", err)
		default:
			t.Errorf("contract: the Close of the session: %v", err)
		}
	})
	return sess
}

// testLifecycle checks the lifecycle of the runtime.
func (s *suite) testLifecycle(t *testing.T) {
	rt := s.newRuntime(t)
	ctx := context.Background()

	// Start is idempotent: the second call is a no-op.
	for i := 0; i < 2; i++ {
		if err := rt.Start(ctx); err != nil {
			t.Errorf("contract: the Start %d of a started runtime failed: %v", i+2, err)
		}
	}

	// Close is idempotent.
	if err := closeRuntime(rt, closeTimeout); err != nil {
		t.Errorf("contract: Close: %v", err)
	}
	if err := closeRuntime(rt, closeTimeout); err != nil {
		t.Errorf("contract: the second Close: %v", err)
	}

	// A closed runtime must not be reused.
	wav := speechWAV(t, s.opts.Format.SampleRate)
	_, err := rt.Transcribe(ctx, speech.TranscribeRequest{Audio: bytes.NewReader(wav)})
	if code := speech.CodeOf(err); code != speech.CodeUnavailable {
		t.Errorf("contract: Transcribe on a closed runtime = %v, want UNAVAILABLE", err)
	}
	_, err = rt.NewSession(ctx, speech.SessionConfig{Format: s.opts.Format})
	if code := speech.CodeOf(err); code != speech.CodeUnavailable {
		t.Errorf("contract: NewSession on a closed runtime = %v, want UNAVAILABLE", err)
	}
	_, err = rt.Capabilities(ctx)
	if code := speech.CodeOf(err); code != speech.CodeUnavailable {
		t.Errorf("contract: Capabilities on a closed runtime = %v, want UNAVAILABLE", err)
	}
	err = rt.Start(ctx)
	if code := speech.CodeOf(err); code != speech.CodeUnavailable {
		t.Errorf("contract: Start on a closed runtime = %v, want UNAVAILABLE", err)
	}
}

// testTranscribe checks the transcription of a complete WAV stream and the
// policy of the modes.
func (s *suite) testTranscribe(t *testing.T) {
	rt := s.newRuntime(t)
	ctx := context.Background()
	wav := speechWAV(t, s.opts.Format.SampleRate)

	// A complete WAV stream yields a transcript.
	tr, err := rt.Transcribe(ctx, speech.TranscribeRequest{
		Model:    s.opts.Model,
		Language: s.opts.Language,
		Mode:     speech.ModeRaw,
		Audio:    bytes.NewReader(wav),
	})
	if err != nil {
		t.Fatalf("contract: Transcribe: %v", err)
	}
	if tr.RawText == "" {
		t.Error("contract: the transcript holds no raw text")
	}
	if tr.SelectedText != tr.RawText {
		t.Errorf("contract: SelectedText = %q, want the raw text %q", tr.SelectedText, tr.RawText)
	}
	if tr.NormalizedText != "" || tr.RewrittenText != "" {
		t.Errorf("contract: the raw mode produced a processed text: %+v", tr)
	}
	if tr.Mode != speech.ModeRaw {
		t.Errorf("contract: Mode = %q, want raw", tr.Mode)
	}
	if tr.Purpose != speech.PurposeGeneral {
		t.Errorf("contract: Purpose = %q, want general", tr.Purpose)
	}
	if len(tr.Segments) == 0 {
		t.Fatal("contract: the transcript holds no segment")
	}
	for _, seg := range tr.Segments {
		if seg.Text == "" {
			t.Errorf("contract: the segment %d holds no text", seg.SegmentID)
		}
		if seg.EndSample <= seg.StartSample {
			t.Errorf("contract: the segment %d has an empty range: %+v", seg.SegmentID, seg)
		}
	}

	// A request without an audio stream is invalid.
	_, err = rt.Transcribe(ctx, speech.TranscribeRequest{Mode: speech.ModeRaw})
	if code := speech.CodeOf(err); code != speech.CodeInvalidArgument {
		t.Errorf("contract: Transcribe without an audio stream = %v, want INVALID_ARGUMENT", err)
	}

	// A stream that is not a WAV file is invalid.
	_, err = rt.Transcribe(ctx, speech.TranscribeRequest{Audio: bytes.NewReader([]byte("not a wav file at all"))})
	if code := speech.CodeOf(err); code != speech.CodeInvalidArgument {
		t.Errorf("contract: Transcribe of a broken WAV = %v, want INVALID_ARGUMENT", err)
	}

	// The assessment purpose keeps the raw text and never runs a text
	// processing step.
	tr, err = rt.Transcribe(ctx, speech.TranscribeRequest{
		Model:    s.opts.Model,
		Language: s.opts.Language,
		Mode:     speech.ModeRaw,
		Purpose:  speech.PurposeAssessment,
		Audio:    bytes.NewReader(wav),
	})
	if err != nil {
		t.Fatalf("contract: Transcribe of an assessment: %v", err)
	}
	if tr.Purpose != speech.PurposeAssessment {
		t.Errorf("contract: Purpose = %q, want assessment", tr.Purpose)
	}
	if tr.Mode != speech.ModeRaw {
		t.Errorf("contract: Mode = %q, want raw", tr.Mode)
	}
	if tr.NormalizedText != "" || tr.RewrittenText != "" {
		t.Errorf("contract: the assessment produced a processed text: %+v", tr)
	}
	if tr.SelectedText != tr.RawText {
		t.Errorf("contract: SelectedText = %q, want the raw text %q", tr.SelectedText, tr.RawText)
	}
	if tr.RawText == "" {
		t.Error("contract: the assessment transcript holds no raw text")
	}

	// The assessment purpose refuses every mode but raw.
	_, err = rt.Transcribe(ctx, speech.TranscribeRequest{
		Mode:    speech.ModeFast,
		Purpose: speech.PurposeAssessment,
		Audio:   bytes.NewReader(wav),
	})
	if code := speech.CodeOf(err); code != speech.CodeAssessmentPolicy {
		t.Errorf("contract: Transcribe of an assessment in the fast mode = %v, want ASSESSMENT_POLICY", err)
	}

	// A general request in the fast mode keeps the raw text and selects a
	// text.
	tr, err = rt.Transcribe(ctx, speech.TranscribeRequest{
		Model:    s.opts.Model,
		Language: s.opts.Language,
		Mode:     speech.ModeFast,
		Audio:    bytes.NewReader(wav),
	})
	if err != nil {
		t.Fatalf("contract: Transcribe in the fast mode: %v", err)
	}
	if tr.Mode != speech.ModeFast {
		t.Errorf("contract: Mode = %q, want fast", tr.Mode)
	}
	if tr.RawText == "" {
		t.Error("contract: the fast mode lost the raw text")
	}
	if tr.SelectedText == "" {
		t.Error("contract: the fast mode selected no text")
	}
}

// testSession checks the streaming session: the events, their order and the
// single terminal event.
func (s *suite) testSession(t *testing.T) {
	rt := s.newRuntime(t)
	sess := s.newSession(t, rt, speech.SessionConfig{})
	rec := newRecorder(sess.Events())

	samples := speechSamples(s.opts.Format.SampleRate)
	pcm := pcm16(t, samples)
	const chunk = 8192
	for offset := 0; offset < len(pcm); offset += chunk {
		end := offset + chunk
		if end > len(pcm) {
			end = len(pcm)
		}
		err := sess.Feed(context.Background(), speech.AudioFrame{
			Format:      s.opts.Format,
			Data:        pcm[offset:end],
			StartSample: int64(offset / s.opts.Format.BytesPerFrame()),
		})
		if err != nil {
			t.Fatalf("contract: Feed: %v", err)
		}
	}

	tr, err := sess.Finish(context.Background())
	if err != nil {
		t.Fatalf("contract: Finish: %v", err)
	}
	if tr.RawText == "" {
		t.Error("contract: the transcript of the session holds no raw text")
	}

	events := rec.wait(t, opTimeout)
	terminal := checkEventOrder(t, events)
	if terminal.Type != speech.EventSessionCompleted {
		t.Errorf("contract: the terminal event is %q, want session.completed", terminal.Type)
	}
	created, ok := events[0].Payload.(speech.SessionCreatedPayload)
	if !ok {
		t.Fatalf("contract: the payload of session.created is %T, want speech.SessionCreatedPayload", events[0].Payload)
	}
	if created.SampleRate != s.opts.Format.SampleRate {
		t.Errorf("contract: the sample rate of the session is %d, want %d", created.SampleRate, s.opts.Format.SampleRate)
	}
	if !created.Streaming.Valid() {
		t.Errorf("contract: the streaming behaviour of the session is %q, want a defined value", created.Streaming)
	}
	if !created.Segmentation.Valid() {
		t.Errorf("contract: the segmentation of the session is %q, want a defined value", created.Segmentation)
	}

	// Every segment of the transcript was announced by a final event.
	finals := finalsOf(events)
	if len(finals) != len(tr.Segments) {
		t.Errorf("contract: the session announced %d final segments, the transcript holds %d", len(finals), len(tr.Segments))
	}
	for i, seg := range tr.Segments {
		if i >= len(finals) {
			break
		}
		if finals[i].SegmentID != seg.SegmentID {
			t.Errorf("contract: the final event %d carries the segment %d, want %d", i, finals[i].SegmentID, seg.SegmentID)
		}
		if finals[i].Text != seg.Text {
			t.Errorf("contract: the final event %d carries the text %q, want %q", i, finals[i].Text, seg.Text)
		}
	}

	// The terminal event carries the transcript of the session.
	if payload, ok := terminal.Payload.(speech.Transcript); ok {
		if payload.RawText != tr.RawText {
			t.Errorf("contract: the terminal event carries the raw text %q, want %q", payload.RawText, tr.RawText)
		}
	}
}

// testChunkLengths checks that a session accepts frames of any length.
//
// The length of a frame is not a multiple of the window of the detection
// (ADR 0001-P).
func (s *suite) testChunkLengths(t *testing.T) {
	rt := s.newRuntime(t)
	sizes := []int{1600, 100, 512*3 + 7, 4096}
	for _, size := range sizes {
		t.Run(fmt.Sprintf("%dSamples", size), func(t *testing.T) {
			sess := s.newSession(t, rt, speech.SessionConfig{})
			rec := newRecorder(sess.Events())

			frame := pcm16(t, tone(s.opts.Format.SampleRate, size))
			for i := 0; i < 8; i++ {
				err := sess.Feed(context.Background(), speech.AudioFrame{
					Format:      s.opts.Format,
					Data:        frame,
					StartSample: int64(i * size),
				})
				if err != nil {
					t.Fatalf("contract: the Feed of a frame of %d samples failed: %v", size, err)
				}
			}
			if _, err := sess.Finish(context.Background()); err != nil {
				t.Fatalf("contract: the Finish of a session fed with %d sample frames failed: %v", size, err)
			}
			events := rec.wait(t, opTimeout)
			checkEventOrder(t, events)
		})
	}
}

// testFeedAtomicity checks that a refused frame consumes no audio.
func (s *suite) testFeedAtomicity(t *testing.T) {
	rt := s.newRuntime(t)
	sess := s.newSession(t, rt, speech.SessionConfig{})
	rec := newRecorder(sess.Events())
	ctx := context.Background()

	// A frame whose format does not match the format of the session is
	// refused.
	foreign := s.opts.Format
	foreign.Channels = 3
	err := sess.Feed(ctx, speech.AudioFrame{Format: foreign, Data: make([]byte, 3200*2)})
	if err == nil {
		t.Error("contract: the Feed of a frame with a foreign format was accepted")
	} else if code := speech.CodeOf(err); code != speech.CodeInvalidArgument {
		t.Errorf("contract: the Feed of a frame with a foreign format = %v, want INVALID_ARGUMENT", err)
	}

	// A frame that does not hold a whole number of samples is refused.
	err = sess.Feed(ctx, speech.AudioFrame{Format: s.opts.Format, Data: make([]byte, 3)})
	if err == nil {
		t.Error("contract: the Feed of a frame with a partial sample was accepted")
	} else if code := speech.CodeOf(err); code != speech.CodeInvalidArgument {
		t.Errorf("contract: the Feed of a frame with a partial sample = %v, want INVALID_ARGUMENT", err)
	}

	// The only admitted frame holds 100 samples.
	if err := sess.Feed(ctx, speech.AudioFrame{Format: s.opts.Format, Data: pcm16(t, tone(s.opts.Format.SampleRate, 100))}); err != nil {
		t.Fatalf("contract: Feed: %v", err)
	}

	tr, err := sess.Finish(ctx)
	if err != nil {
		t.Fatalf("contract: Finish: %v", err)
	}
	events := rec.wait(t, opTimeout)
	checkEventOrder(t, events)

	// The admitted counter counts the audio of the admitted frames only: the
	// refused frames must not be part of it.
	accepted := acceptedSamples(events)
	if len(accepted) == 0 {
		t.Fatal("contract: the session announced no admitted audio")
	}
	if accepted[len(accepted)-1] != 100 {
		t.Errorf("contract: the session admitted %d samples, want 100: a refused frame was counted",
			accepted[len(accepted)-1])
	}

	// A session that is finished admits no audio any more.
	err = sess.Feed(ctx, speech.AudioFrame{Format: s.opts.Format, Data: pcm16(t, tone(s.opts.Format.SampleRate, 100))})
	if err == nil {
		t.Error("contract: the Feed of a frame after the Finish was accepted")
	}

	// The refused frames did not reach the transcript either.
	for _, seg := range tr.Segments {
		if seg.EndSample > 100 {
			t.Errorf("contract: the segment %d ends at the sample %d, want at most 100", seg.SegmentID, seg.EndSample)
		}
	}
}

// testFinish checks the semantics of Finish: the result is stable and an
// expired context stops the wait without canceling the session.
func (s *suite) testFinish(t *testing.T) {
	rt := s.newRuntime(t)
	sess := s.newSession(t, rt, speech.SessionConfig{})
	rec := newRecorder(sess.Events())
	ctx := context.Background()

	pcm := pcm16(t, speechSamples(s.opts.Format.SampleRate))
	const chunk = 8192
	for offset := 0; offset < len(pcm); offset += chunk {
		end := offset + chunk
		if end > len(pcm) {
			end = len(pcm)
		}
		if err := sess.Feed(ctx, speech.AudioFrame{Format: s.opts.Format, Data: pcm[offset:end]}); err != nil {
			t.Fatalf("contract: Feed: %v", err)
		}
	}

	// A context that expired stops the wait, it does not cancel the session.
	expired, cancel := context.WithDeadline(ctx, time.Now().Add(-time.Second))
	defer cancel()
	if _, err := sess.Finish(expired); err == nil {
		t.Error("contract: the Finish with an expired context succeeded")
	} else if code := speech.CodeOf(err); code != speech.CodeDeadlineExceeded {
		t.Errorf("contract: the Finish with an expired context = %v, want DEADLINE_EXCEEDED", err)
	}

	// The session was not canceled: the Finish succeeds.
	tr, err := sess.Finish(ctx)
	if err != nil {
		t.Fatalf("contract: Finish after an expired context: %v", err)
	}
	if tr.RawText == "" {
		t.Error("contract: the transcript of the session holds no raw text")
	}

	// A second Finish returns the same result.
	again, err := sess.Finish(ctx)
	if err != nil {
		t.Fatalf("contract: the second Finish: %v", err)
	}
	if !sameTranscript(tr, again) {
		t.Errorf("contract: the second Finish returned another transcript:\nfirst:  %+v\nsecond: %+v", tr, again)
	}

	events := rec.wait(t, opTimeout)
	terminal := checkEventOrder(t, events)
	if terminal.Type != speech.EventSessionCompleted {
		t.Errorf("contract: the terminal event is %q, want session.completed: the expired context canceled the session", terminal.Type)
	}
}

// testIdempotentCancelClose checks that Cancel and Close are idempotent on a
// terminal session and that they still release the resources (ADR 0001-N,
// ADR 0001-P).
func (s *suite) testIdempotentCancelClose(t *testing.T) {
	rt := s.newRuntime(t)
	ctx := context.Background()

	// A finished session: Cancel and Close report no error.
	sess := s.newSession(t, rt, speech.SessionConfig{})
	rec := newRecorder(sess.Events())
	pcm := pcm16(t, speechSamples(s.opts.Format.SampleRate))
	const chunk = 8192
	for offset := 0; offset < len(pcm); offset += chunk {
		end := offset + chunk
		if end > len(pcm) {
			end = len(pcm)
		}
		if err := sess.Feed(ctx, speech.AudioFrame{Format: s.opts.Format, Data: pcm[offset:end]}); err != nil {
			t.Fatalf("contract: Feed: %v", err)
		}
	}
	if _, err := sess.Finish(ctx); err != nil {
		t.Fatalf("contract: Finish: %v", err)
	}
	events := rec.wait(t, opTimeout)
	terminal := checkEventOrder(t, events)
	if terminal.Type != speech.EventSessionCompleted {
		t.Errorf("contract: the terminal event of the finished session is %q, want session.completed", terminal.Type)
	}
	if err := sess.Cancel(); err != nil {
		t.Errorf("contract: the Cancel of a finished session = %v, want no error", err)
	}
	if err := closeSession(sess, closeTimeout); err != nil {
		t.Errorf("contract: the Close of a finished session = %v, want no error", err)
	}
	if err := closeSession(sess, closeTimeout); err != nil {
		t.Errorf("contract: the second Close of a finished session = %v, want no error", err)
	}

	// A canceled session: Cancel and Close are idempotent.
	canceled := s.newSession(t, rt, speech.SessionConfig{})
	canceledRec := newRecorder(canceled.Events())
	if err := canceled.Cancel(); err != nil {
		t.Errorf("contract: the Cancel of an active session = %v, want no error", err)
	}
	if err := canceled.Cancel(); err != nil {
		t.Errorf("contract: the second Cancel of a canceled session = %v, want no error", err)
	}
	if err := closeSession(canceled, closeTimeout); err != nil {
		t.Errorf("contract: the Close of a canceled session = %v, want no error", err)
	}
	if err := closeSession(canceled, closeTimeout); err != nil {
		t.Errorf("contract: the second Close of a canceled session = %v, want no error", err)
	}
	canceledEvents := canceledRec.wait(t, opTimeout)
	canceledTerminal := checkEventOrder(t, canceledEvents)
	if canceledTerminal.Type != speech.EventSessionCanceled {
		t.Errorf("contract: the terminal event of the canceled session is %q, want session.canceled", canceledTerminal.Type)
	}
}

// testErrorCodes checks the error codes of the invalid inputs.
func (s *suite) testErrorCodes(t *testing.T) {
	rt := s.newRuntime(t)
	ctx := context.Background()
	wav := speechWAV(t, s.opts.Format.SampleRate)

	// An unknown model is not found.
	_, err := rt.Transcribe(ctx, speech.TranscribeRequest{
		Model: "voxkite-contract-model-that-does-not-exist",
		Audio: bytes.NewReader(wav),
	})
	if code := speech.CodeOf(err); code != speech.CodeModelNotFound {
		t.Errorf("contract: Transcribe with an unknown model = %v, want MODEL_NOT_FOUND", err)
	}
	_, err = rt.NewSession(ctx, speech.SessionConfig{
		Model:  "voxkite-contract-model-that-does-not-exist",
		Format: s.opts.Format,
	})
	if code := speech.CodeOf(err); code != speech.CodeModelNotFound {
		t.Errorf("contract: NewSession with an unknown model = %v, want MODEL_NOT_FOUND", err)
	}

	// An unknown purpose is an invalid argument.
	_, err = rt.NewSession(ctx, speech.SessionConfig{Purpose: "voxkite-contract-purpose", Format: s.opts.Format})
	if code := speech.CodeOf(err); code != speech.CodeInvalidArgument {
		t.Errorf("contract: NewSession with an unknown purpose = %v, want INVALID_ARGUMENT", err)
	}

	// An unknown mode is an invalid argument.
	_, err = rt.NewSession(ctx, speech.SessionConfig{Mode: "voxkite-contract-mode", Format: s.opts.Format})
	if code := speech.CodeOf(err); code != speech.CodeInvalidArgument {
		t.Errorf("contract: NewSession with an unknown mode = %v, want INVALID_ARGUMENT", err)
	}

	// The assessment policy refuses every mode but raw.
	for _, mode := range []speech.Mode{speech.ModeFast, speech.ModeSmart, speech.ModeRewrite} {
		_, err = rt.NewSession(ctx, speech.SessionConfig{
			Mode:    mode,
			Purpose: speech.PurposeAssessment,
			Format:  s.opts.Format,
		})
		if code := speech.CodeOf(err); code != speech.CodeAssessmentPolicy {
			t.Errorf("contract: NewSession of an assessment in the mode %q = %v, want ASSESSMENT_POLICY", mode, err)
		}
	}

	// An unusable format is an invalid argument.
	_, err = rt.NewSession(ctx, speech.SessionConfig{
		Format: speech.AudioFormat{Encoding: speech.EncodingPCM16, SampleRate: 12345, Channels: 1},
	})
	if code := speech.CodeOf(err); code != speech.CodeInvalidArgument {
		t.Errorf("contract: NewSession with an unusable format = %v, want INVALID_ARGUMENT", err)
	}
}

// testSlowConsumer checks that a slow consumer loses no final segment.
//
// The consumer may drop the provisional partials and the optional statistics,
// the final segments may not be lost.
func (s *suite) testSlowConsumer(t *testing.T) {
	rt := s.newRuntime(t)
	sess := s.newSession(t, rt, speech.SessionConfig{})
	ctx := context.Background()

	// The consumer does not read the events while the audio is fed.
	pcm := pcm16(t, speechSamples(s.opts.Format.SampleRate))
	const chunk = 8192
	for offset := 0; offset < len(pcm); offset += chunk {
		end := offset + chunk
		if end > len(pcm) {
			end = len(pcm)
		}
		if err := sess.Feed(ctx, speech.AudioFrame{Format: s.opts.Format, Data: pcm[offset:end]}); err != nil {
			t.Fatalf("contract: Feed: %v", err)
		}
	}

	// The consumer starts to read only now.
	time.Sleep(slowConsumerDelay)

	tr, err := sess.Finish(ctx)
	if err != nil {
		t.Fatalf("contract: Finish: %v", err)
	}

	var events []speech.Event
	for ev := range sess.Events() {
		events = append(events, ev)
	}
	terminal := checkEventOrder(t, events)
	if terminal.Type != speech.EventSessionCompleted {
		t.Errorf("contract: the terminal event is %q, want session.completed", terminal.Type)
	}

	finals := finalsOf(events)
	if len(finals) != len(tr.Segments) {
		t.Errorf("contract: a slow consumer lost a final segment: %d final events, %d segments in the transcript",
			len(finals), len(tr.Segments))
	}
	for i, seg := range tr.Segments {
		if i >= len(finals) {
			break
		}
		if finals[i].SegmentID != seg.SegmentID {
			t.Errorf("contract: the final event %d carries the segment %d, want %d", i, finals[i].SegmentID, seg.SegmentID)
		}
		if finals[i].Text != seg.Text {
			t.Errorf("contract: the final event %d carries the text %q, want %q", i, finals[i].Text, seg.Text)
		}
	}
}

// testNoGoroutineLeak checks that the suite leaves no goroutine behind.
//
// The runtimes of the other tests are closed by their cleanups, which ran
// already.
func (s *suite) testNoGoroutineLeak(t *testing.T) {
	deadline := time.Now().Add(leakWindow)
	for {
		n := goroutineCount()
		if n <= s.baseline {
			return
		}
		if time.Now().After(deadline) {
			t.Errorf("contract: %d goroutines did not converge within %s", n-s.baseline, leakWindow)
			t.Log(goroutineDump())
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}
