package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/audio"
	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/protocol/ipc"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// newTestRuntime returns a runtime that talks to a fake worker.
func newTestRuntime(t *testing.T, handler func(w *fakeWorker, env protocol.Envelope)) (*Runtime, *fakeWorker) {
	t.Helper()
	w, side := newFakeWorker(t, handler)
	rt, err := NewRuntime(RuntimeOptions{
		Connector: ConnectorFunc(func(ctx context.Context) (io.ReadWriter, error) {
			return side, nil
		}),
	})
	if err != nil {
		t.Fatalf("cannot create the runtime: %v", err)
	}
	t.Cleanup(func() { _ = rt.Close() })
	return rt, w
}

// startTestRuntime returns a started runtime that talks to a fake worker.
func startTestRuntime(t *testing.T, handler func(w *fakeWorker, env protocol.Envelope)) (*Runtime, *fakeWorker) {
	t.Helper()
	rt, w := newTestRuntime(t, handler)
	if err := rt.Start(context.Background()); err != nil {
		t.Fatalf("the runtime did not start: %v", err)
	}
	return rt, w
}

// TestTheRuntimeStartsOnceAndRefusesToWorkAfterItIsClosed asserts that the
// start of the runtime is idempotent and that a closed runtime is not reused.
func TestTheRuntimeStartsOnceAndRefusesToWorkAfterItIsClosed(t *testing.T) {
	rt, _ := newTestRuntime(t, nil)

	if err := rt.Start(context.Background()); err != nil {
		t.Fatalf("the runtime did not start: %v", err)
	}
	// The start is idempotent.
	if err := rt.Start(context.Background()); err != nil {
		t.Fatalf("the second start failed: %v", err)
	}

	if err := rt.Close(); err != nil {
		t.Fatalf("the close failed: %v", err)
	}
	// The close is idempotent.
	if err := rt.Close(); err != nil {
		t.Fatalf("the second close failed: %v", err)
	}

	if err := rt.Start(context.Background()); speech.CodeOf(err) != speech.CodeUnavailable {
		t.Errorf("the start of a closed runtime failed with %q, want %q",
			speech.CodeOf(err), speech.CodeUnavailable)
	}
	if _, err := rt.NewSession(context.Background(), speech.SessionConfig{}); speech.CodeOf(err) != speech.CodeUnavailable {
		t.Errorf("the session of a closed runtime failed with %q, want %q",
			speech.CodeOf(err), speech.CodeUnavailable)
	}
	if _, err := rt.Capabilities(context.Background()); speech.CodeOf(err) != speech.CodeUnavailable {
		t.Errorf("the capabilities of a closed runtime failed with %q, want %q",
			speech.CodeOf(err), speech.CodeUnavailable)
	}
}

// TestTheRuntimeFeedsAudioOfAnyLength asserts that the frames of a session
// carry a continuous sequence number and a continuous offset and that a
// length that is not a multiple of the window of the detection model is
// admitted.
func TestTheRuntimeFeedsAudioOfAnyLength(t *testing.T) {
	rt, w := startTestRuntime(t, nil)

	sess, err := rt.NewSession(context.Background(), speech.SessionConfig{
		Model:  "sensevoice-int8",
		Format: speech.FormatPCM16Mono16k,
	})
	if err != nil {
		t.Fatalf("the session was not created: %v", err)
	}

	// The lengths are not multiples of the window of the detection model:
	// a session admits frames of any length (ADR 0001-P).
	lengths := []int{100, 1543, 1600, 37}
	for _, n := range lengths {
		pcm := make([]byte, n*2)
		for i := range pcm {
			pcm[i] = byte(i)
		}
		if err := sess.Feed(context.Background(), speech.AudioFrame{
			Format: speech.FormatPCM16Mono16k,
			Data:   pcm,
		}); err != nil {
			t.Fatalf("the feed of %d samples was refused: %v", n, err)
		}
	}

	frames := w.waitAudio(t, len(lengths))
	var start uint64
	for i, frame := range frames[:len(lengths)] {
		if frame.Seq != uint64(i+1) {
			t.Errorf("the frame %d carries the sequence number %d, want %d", i, frame.Seq, i+1)
		}
		if frame.StartSample != start {
			t.Errorf("the frame %d starts at %d, want %d", i, frame.StartSample, start)
		}
		if got, want := len(frame.PCM), lengths[i]*2; got != want {
			t.Errorf("the frame %d carries %d bytes, want %d", i, got, want)
		}
		start += uint64(lengths[i])
	}
}

// TestTheRuntimeFinishesASession asserts that the finish of a session returns
// the transcript of the worker.
func TestTheRuntimeFinishesASession(t *testing.T) {
	rt, _ := startTestRuntime(t, nil)

	sess, err := rt.NewSession(context.Background(), speech.SessionConfig{
		Model:  "sensevoice-int8",
		Format: speech.FormatPCM16Mono16k,
	})
	if err != nil {
		t.Fatalf("the session was not created: %v", err)
	}
	if err := sess.Feed(context.Background(), speech.AudioFrame{
		Format: speech.FormatPCM16Mono16k,
		Data:   make([]byte, 320),
	}); err != nil {
		t.Fatalf("the feed was refused: %v", err)
	}

	transcript, err := sess.Finish(context.Background())
	if err != nil {
		t.Fatalf("the finish failed: %v", err)
	}
	if transcript.RawText != "hello world" {
		t.Errorf("the transcript carries the text %q, want %q", transcript.RawText, "hello world")
	}
	if len(transcript.Segments) != 1 {
		t.Errorf("the transcript carries %d segments, want 1", len(transcript.Segments))
	}

	// A second finish returns the same result.
	again, err := sess.Finish(context.Background())
	if err != nil {
		t.Fatalf("the second finish failed: %v", err)
	}
	if again.RawText != transcript.RawText {
		t.Errorf("the second finish carries the text %q, want %q", again.RawText, transcript.RawText)
	}
}

// TestTheRuntimeDeliversTheEventsOfTheSession asserts that the consumer of a
// session receives the events of the worker and that the channel closes after
// the terminal event.
func TestTheRuntimeDeliversTheEventsOfTheSession(t *testing.T) {
	rt, _ := startTestRuntime(t, nil)

	sess, err := rt.NewSession(context.Background(), speech.SessionConfig{
		Model:  "sensevoice-int8",
		Format: speech.FormatPCM16Mono16k,
	})
	if err != nil {
		t.Fatalf("the session was not created: %v", err)
	}

	events := sess.Events()
	first, ok := <-events
	if !ok {
		t.Fatal("the channel of the session closed before its first event")
	}
	if first.Type != speech.EventSessionCreated {
		t.Errorf("the first event has the type %q, want %q", first.Type, speech.EventSessionCreated)
	}
	created, ok := first.Payload.(speech.SessionCreatedPayload)
	if !ok {
		t.Fatalf("the first event carries the payload %T, want speech.SessionCreatedPayload", first.Payload)
	}
	if created.SampleRate != workerSampleRate {
		t.Errorf("the session runs at %d Hz, want %d", created.SampleRate, workerSampleRate)
	}

	if _, err := sess.Finish(context.Background()); err != nil {
		t.Fatalf("the finish failed: %v", err)
	}

	terminal, ok := <-events
	if !ok {
		t.Fatal("the channel of the session closed before its terminal event")
	}
	if terminal.Type != speech.EventSessionCompleted {
		t.Errorf("the terminal event has the type %q, want %q", terminal.Type, speech.EventSessionCompleted)
	}
	// The channel closes after the terminal event.
	select {
	case _, open := <-events:
		if open {
			t.Error("the channel of the session is still open after its terminal event")
		}
	case <-time.After(2 * time.Second):
		t.Error("the channel of the session did not close after its terminal event")
	}
}

// TestTheRuntimeCancelsASession asserts that the cancel of a session reaches
// the worker and that it ends the requests of the session.
func TestTheRuntimeCancelsASession(t *testing.T) {
	rt, w := startTestRuntime(t, func(w *fakeWorker, env protocol.Envelope) {
		if env.Type == protocol.CmdSessionFinish {
			// The worker keeps the request in flight.
			return
		}
		fakeHandler(w, env)
	})

	sess, err := rt.NewSession(context.Background(), speech.SessionConfig{
		Model:  "sensevoice-int8",
		Format: speech.FormatPCM16Mono16k,
	})
	if err != nil {
		t.Fatalf("the session was not created: %v", err)
	}

	finished := make(chan error, 1)
	go func() {
		_, err := sess.Finish(context.Background())
		finished <- err
	}()
	waitFor(t, "the finish to be in flight", func() bool {
		return rt.currentClient().PendingCount() == 1
	})

	if err := sess.Cancel(); err != nil {
		t.Fatalf("the cancel failed: %v", err)
	}

	select {
	case err := <-finished:
		if err == nil {
			t.Fatal("the finish of the cancelled session was answered")
		}
		if got := speech.CodeOf(err); got != speech.CodeCanceled {
			t.Errorf("the finish of the cancelled session failed with %q, want %q",
				got, speech.CodeCanceled)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the finish of the cancelled session was not ended")
	}

	if got := len(w.envelopesOfType(protocol.CmdSessionCancel)); got != 1 {
		t.Errorf("the worker received %d cancel commands, want 1", got)
	}
}

// TestTheRuntimeReportsTheCapabilities asserts that the runtime reports the
// capabilities of the worker in the mode of a worker.
func TestTheRuntimeReportsTheCapabilities(t *testing.T) {
	rt, _ := startTestRuntime(t, nil)

	caps, err := rt.Capabilities(context.Background())
	if err != nil {
		t.Fatalf("the capabilities failed: %v", err)
	}
	if caps.Mode != "worker" {
		t.Errorf("the runtime reports the mode %q, want %q", caps.Mode, "worker")
	}
	if len(caps.Models) != 1 {
		t.Fatalf("the runtime reports %d models, want 1", len(caps.Models))
	}
	if caps.Models[0].ID != "sensevoice-int8" {
		t.Errorf("the runtime reports the model %q, want %q", caps.Models[0].ID, "sensevoice-int8")
	}
	if caps.VAD.SampleRate != workerSampleRate {
		t.Errorf("the runtime reports the detection rate %d, want %d",
			caps.VAD.SampleRate, workerSampleRate)
	}
}

// TestTheRuntimeRefusesTheSynthesis asserts that a worker without a synthesis
// provider answers UNSUPPORTED.
func TestTheRuntimeRefusesTheSynthesis(t *testing.T) {
	rt, _ := startTestRuntime(t, nil)

	_, err := rt.Synthesize(context.Background(), speech.SynthesizeRequest{
		Model: "kokoro",
		Text:  "hello",
	})
	if err == nil {
		t.Fatal("the runtime synthesized speech although it has no provider")
	}
	if got := speech.CodeOf(err); got != speech.CodeUnsupported {
		t.Errorf("the synthesis failed with %q, want %q", got, speech.CodeUnsupported)
	}
	if !errorsIs(err, speech.ErrUnsupported) {
		t.Error("the synthesis does not match speech.ErrUnsupported")
	}
}

// TestTheRuntimeUnloadModelAnswersUnsupported asserts that the unload of a
// model goes through the control channel of the worker and that the answer of
// the worker is reported as it is.
func TestTheRuntimeUnloadModelAnswersUnsupported(t *testing.T) {
	rt, w := startTestRuntime(t, nil)

	err := rt.UnloadModel(context.Background(), "sensevoice-int8")
	if err == nil {
		t.Fatal("the unload of the model succeeded although the worker does not support it")
	}
	if got := speech.CodeOf(err); got != speech.CodeUnsupported {
		t.Errorf("the unload failed with %q, want %q", got, speech.CodeUnsupported)
	}
	if got := len(w.envelopesOfType(protocol.CmdModelUnload)); got != 1 {
		t.Errorf("the worker received %d unload commands, want 1", got)
	}
}

// TestTheRuntimeMapsTheErrorOfTheWorker asserts that the error of a reply
// keeps the code of the worker.
func TestTheRuntimeMapsTheErrorOfTheWorker(t *testing.T) {
	rt, _ := startTestRuntime(t, func(w *fakeWorker, env protocol.Envelope) {
		if env.Type == protocol.CmdSessionCreate {
			w.answerError(env, speech.CodeModelNotFound, "workerhost: the model does not exist")
			return
		}
		fakeHandler(w, env)
	})

	_, err := rt.NewSession(context.Background(), speech.SessionConfig{
		Model:  "sensevoice-int8",
		Format: speech.FormatPCM16Mono16k,
	})
	if err == nil {
		t.Fatal("the session was created although the worker refused it")
	}
	if got := speech.CodeOf(err); got != speech.CodeModelNotFound {
		t.Errorf("the session failed with %q, want %q", got, speech.CodeModelNotFound)
	}
}

// TestTheRuntimeRefusesASessionWithoutAModel asserts that a session whose
// model is missing is refused with a nil session. The runtime must not hand a
// session that holds a nil pointer to the caller: the caller would dereference
// it and panic.
func TestTheRuntimeRefusesASessionWithoutAModel(t *testing.T) {
	rt, _ := startTestRuntime(t, func(w *fakeWorker, env protocol.Envelope) {
		if env.Type == protocol.CmdSessionCreate {
			w.answerError(env, speech.CodeModelNotFound,
				"workerhost: the model does not exist")
			return
		}
		fakeHandler(w, env)
	})

	sess, err := rt.NewSession(context.Background(), speech.SessionConfig{
		Model:  "sensevoice-int8",
		Format: speech.FormatPCM16Mono16k,
	})
	if err == nil {
		t.Fatal("the session was created although the model is missing")
	}
	if sess != nil {
		t.Errorf("the session is %T, want a nil interface", sess)
	}
	if got := speech.CodeOf(err); got != speech.CodeModelNotFound {
		t.Errorf("the session failed with %q, want %q", got, speech.CodeModelNotFound)
	}
}

// TestTheRuntimeRefusesATranscriptionWithoutAModel asserts that a
// transcription whose model is missing fails with an error and an empty
// transcript.
func TestTheRuntimeRefusesATranscriptionWithoutAModel(t *testing.T) {
	rt, _ := startTestRuntime(t, func(w *fakeWorker, env protocol.Envelope) {
		if env.Type == protocol.CmdTranscribeBegin {
			w.answerError(env, speech.CodeModelNotFound,
				"workerhost: the model does not exist")
			return
		}
		fakeHandler(w, env)
	})

	var buf bytes.Buffer
	writer, err := audio.NewWAVWriter(&buf, workerSampleRate, 1)
	if err != nil {
		t.Fatalf("cannot build the stream: %v", err)
	}
	if err := writer.WritePCM16(make([]byte, 3200)); err != nil {
		t.Fatalf("cannot write the stream: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("cannot close the stream: %v", err)
	}

	transcript, err := rt.Transcribe(context.Background(), speech.TranscribeRequest{
		Model: "sensevoice-int8",
		Audio: bytes.NewReader(buf.Bytes()),
	})
	if err == nil {
		t.Fatal("the transcription succeeded although the model is missing")
	}
	if got := speech.CodeOf(err); got != speech.CodeModelNotFound {
		t.Errorf("the transcription failed with %q, want %q", got, speech.CodeModelNotFound)
	}
	if transcript.RawText != "" {
		t.Errorf("the transcription carries the text %q, want no text", transcript.RawText)
	}
}

// TestTheRuntimeRefusesAFormatThatTheWorkerCannotAccept asserts that a format
// that the worker does not accept is refused before the session is created.
func TestTheRuntimeRefusesAFormatThatTheWorkerCannotAccept(t *testing.T) {
	rt, w := startTestRuntime(t, nil)

	_, err := rt.NewSession(context.Background(), speech.SessionConfig{
		Format: speech.AudioFormat{
			Encoding:   speech.EncodingPCM16,
			SampleRate: 48000,
			Channels:   1,
		},
	})
	if err == nil {
		t.Fatal("the session was created although the worker does not accept the format")
	}
	if got := speech.CodeOf(err); got != speech.CodeInvalidArgument {
		t.Errorf("the session failed with %q, want %q", got, speech.CodeInvalidArgument)
	}
	if got := len(w.envelopesOfType(protocol.CmdSessionCreate)); got != 0 {
		t.Errorf("the worker received %d session commands, want 0", got)
	}
}

// TestTheRuntimeReportsTheLossOfTheWorker asserts that the loss of the worker
// ends the requests of the caller with WORKER_LOST.
func TestTheRuntimeReportsTheLossOfTheWorker(t *testing.T) {
	rt, w := startTestRuntime(t, func(w *fakeWorker, env protocol.Envelope) {
		if env.Type == protocol.CmdSessionFinish {
			// The worker keeps the request in flight.
			return
		}
		fakeHandler(w, env)
	})

	sess, err := rt.NewSession(context.Background(), speech.SessionConfig{
		Model:  "sensevoice-int8",
		Format: speech.FormatPCM16Mono16k,
	})
	if err != nil {
		t.Fatalf("the session was not created: %v", err)
	}

	finished := make(chan error, 1)
	go func() {
		_, err := sess.Finish(context.Background())
		finished <- err
	}()
	waitFor(t, "the finish to be in flight", func() bool {
		return rt.currentClient().PendingCount() == 1
	})

	// The worker disappears.
	w.close()

	select {
	case err := <-finished:
		if err == nil {
			t.Fatal("the finish was answered although the worker was lost")
		}
		if got := speech.CodeOf(err); got != speech.CodeWorkerLost {
			t.Errorf("the finish failed with %q, want %q", got, speech.CodeWorkerLost)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the finish was not ended")
	}
}

// TestTheRuntimeTranscribesAWavStream asserts that a transcription hands the
// audio of the stream to a session of the worker and returns its transcript.
func TestTheRuntimeTranscribesAWavStream(t *testing.T) {
	rt, w := startTestRuntime(t, nil)

	var buf bytes.Buffer
	writer, err := audio.NewWAVWriter(&buf, workerSampleRate, 1)
	if err != nil {
		t.Fatalf("cannot build the stream: %v", err)
	}
	if err := writer.WritePCM16(make([]byte, 32000)); err != nil {
		t.Fatalf("cannot write the stream: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("cannot close the stream: %v", err)
	}

	transcript, err := rt.Transcribe(context.Background(), speech.TranscribeRequest{
		Model: "sensevoice-int8",
		Audio: bytes.NewReader(buf.Bytes()),
	})
	if err != nil {
		t.Fatalf("the transcription failed: %v", err)
	}
	if transcript.RawText != "hello world" {
		t.Errorf("the transcript carries the text %q, want %q", transcript.RawText, "hello world")
	}
	if got := len(w.envelopesOfType(protocol.CmdTranscribeBegin)); got != 1 {
		t.Errorf("the worker received %d transcribe commands, want 1", got)
	}
	// The stream is handed to the session frame by frame: the frames carry
	// the whole audio and their offsets are continuous.
	frames := w.waitAudio(t, 1)
	var total int
	var start uint64
	for i, frame := range frames {
		if frame.Seq != uint64(i+1) {
			t.Errorf("the frame %d carries the sequence number %d, want %d", i, frame.Seq, i+1)
		}
		if frame.StartSample != start {
			t.Errorf("the frame %d starts at %d, want %d", i, frame.StartSample, start)
		}
		total += len(frame.PCM)
		start += uint64(len(frame.PCM) / 2)
	}
	if total != 32000 {
		t.Errorf("the worker received %d bytes of audio, want 32000", total)
	}
}

// TestTheRuntimeRefusesATranscriptionWithoutAudio asserts that a
// transcription without a stream is refused.
func TestTheRuntimeRefusesATranscriptionWithoutAudio(t *testing.T) {
	rt, _ := startTestRuntime(t, nil)

	_, err := rt.Transcribe(context.Background(), speech.TranscribeRequest{
		Model: "sensevoice-int8",
	})
	if err == nil {
		t.Fatal("the transcription of an empty request succeeded")
	}
	if got := speech.CodeOf(err); got != speech.CodeInvalidArgument {
		t.Errorf("the transcription failed with %q, want %q", got, speech.CodeInvalidArgument)
	}
}

// errorsIs reports whether err matches target.
func errorsIs(err, target error) bool {
	return speech.CodeOf(err) == speech.CodeOf(target)
}

func TestAudioAdmissionSettlesFeedBeforeFinish(t *testing.T) {
	rt, w := startTestRuntime(t, nil)
	rt.client.mu.Lock()
	rt.client.admission = true
	rt.client.mu.Unlock()
	session, err := rt.NewSession(context.Background(), speech.SessionConfig{Model: "fake"})
	if err != nil {
		t.Fatal(err)
	}
	frame := speech.AudioFrame{Format: speech.FormatPCM16Mono16k, Data: []byte{1, 2}}
	feed := make(chan error, 1)
	go func() { feed <- session.Feed(context.Background(), frame) }()
	sent := w.waitAudio(t, 1)[0]
	finished := make(chan error, 1)
	go func() { _, err := session.Finish(context.Background()); finished <- err }()
	select {
	case <-feed:
		t.Fatal("Feed returned before admission")
	case <-time.After(20 * time.Millisecond):
	}
	if len(w.envelopesOfType(protocol.CmdSessionFinish)) != 0 {
		t.Fatal("Finish sent before Feed settled")
	}
	ack, err := protocol.NewEnvelope(protocol.AudioAdmission, protocol.AudioAdmissionPayload{FrameSeq: sent.Seq, StartSample: sent.StartSample, AcceptedSamples: 1})
	if err != nil {
		t.Fatal(err)
	}
	ack.SessionID = session.(*workerSession).id
	ack.Generation = rt.currentGeneration()
	w.send(ack)
	if err := <-feed; err != nil {
		t.Fatal(err)
	}
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
}

func TestAudioAdmissionRejectAndLostConfirmation(t *testing.T) {
	for _, lost := range []bool{false, true} {
		t.Run(fmt.Sprint(lost), func(t *testing.T) {
			rt, w := startTestRuntime(t, nil)
			rt.client.mu.Lock()
			rt.client.admission = true
			rt.client.mu.Unlock()
			session, err := rt.NewSession(context.Background(), speech.SessionConfig{Model: "fake"})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			feed := make(chan error, 1)
			go func() {
				feed <- session.Feed(ctx, speech.AudioFrame{Format: speech.FormatPCM16Mono16k, Data: []byte{1, 2}})
			}()
			sent := w.waitAudio(t, 1)[0]
			if lost {
				cancel()
			} else {
				ack, e := protocol.NewEnvelope(protocol.AudioAdmission, protocol.AudioAdmissionPayload{FrameSeq: sent.Seq, StartSample: sent.StartSample, AcceptedSamples: 0, Error: &speech.ErrorBody{Code: speech.CodeBackpressure, Message: "full", Retryable: true}})
				if e != nil {
					t.Fatal(e)
				}
				ack.SessionID = session.(*workerSession).id
				ack.Generation = rt.currentGeneration()
				w.send(ack)
			}
			err = <-feed
			if lost {
				if !errors.Is(err, speech.ErrAudioAdmissionUnknown) || speech.CodeOf(err) != speech.CodeWorkerLost {
					t.Fatalf("lost: %v", err)
				}
				var e *speech.Error
				if !errors.As(err, &e) || e.Retryable {
					t.Fatalf("retryable: %v", err)
				}
			} else {
				if speech.CodeOf(err) != speech.CodeBackpressure {
					t.Fatalf("reject: %v", err)
				}
				s := session.(*workerSession)
				s.mu.Lock()
				seq, offset := s.seq, s.startSample
				s.mu.Unlock()
				if seq != 1 || offset != 0 {
					t.Fatalf("advanced: %d %d", seq, offset)
				}
			}
		})
	}
}

func TestAudioAdmissionIgnoresMismatchesAndCancelWakesFeed(t *testing.T) {
	rt, w := startTestRuntime(t, nil)
	rt.client.mu.Lock()
	rt.client.admission = true
	rt.client.mu.Unlock()
	session, err := rt.NewSession(context.Background(), speech.SessionConfig{Model: "fake"})
	if err != nil {
		t.Fatal(err)
	}
	feed := make(chan error, 1)
	go func() {
		feed <- session.Feed(context.Background(), speech.AudioFrame{Format: speech.FormatPCM16Mono16k, Data: []byte{1, 2}})
	}()
	sent := w.waitAudio(t, 1)[0]
	for _, tc := range []struct{ generation, seq, start, accepted uint64 }{{rt.currentGeneration() + 1, sent.Seq, 0, 1}, {rt.currentGeneration(), sent.Seq + 1, 0, 1}, {rt.currentGeneration(), sent.Seq, 1, 2}, {rt.currentGeneration(), sent.Seq, 0, 2}} {
		ack, e := protocol.NewEnvelope(protocol.AudioAdmission, protocol.AudioAdmissionPayload{FrameSeq: tc.seq, StartSample: tc.start, AcceptedSamples: tc.accepted})
		if e != nil {
			t.Fatal(e)
		}
		ack.SessionID = session.(*workerSession).id
		ack.Generation = tc.generation
		w.send(ack)
	}
	select {
	case err := <-feed:
		t.Fatalf("mismatched confirmation settled Feed: %v", err)
	case <-time.After(30 * time.Millisecond):
	}
	if err := session.Cancel(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-feed:
		if !errors.Is(err, speech.ErrAudioAdmissionUnknown) {
			t.Fatalf("Feed after cancel: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Cancel did not wake Feed")
	}
	_, err = session.Finish(context.Background())
	if speech.CodeOf(err) != speech.CodeCanceled {
		t.Fatalf("terminal outcome replaced: %v", err)
	}
}

func TestAudioAdmissionSerializesFeeds(t *testing.T) {
	rt, w := startTestRuntime(t, nil)
	rt.client.mu.Lock()
	rt.client.admission = true
	rt.client.mu.Unlock()
	session, err := rt.NewSession(context.Background(), speech.SessionConfig{Model: "fake"})
	if err != nil {
		t.Fatal(err)
	}
	frame := speech.AudioFrame{Format: speech.FormatPCM16Mono16k, Data: []byte{1, 2}}
	first, second := make(chan error, 1), make(chan error, 1)
	go func() { first <- session.Feed(context.Background(), frame) }()
	f1 := w.waitAudio(t, 1)[0]
	go func() { second <- session.Feed(context.Background(), frame) }()
	time.Sleep(20 * time.Millisecond)
	w.mu.Lock()
	count := len(w.audio)
	w.mu.Unlock()
	if count != 1 {
		t.Fatalf("%d frames before first confirmation", count)
	}
	for i, f := range []ipc.AudioFrame{f1, {}} {
		if i == 1 {
			f = w.waitAudio(t, 2)[1]
			if f.Seq != 2 || f.StartSample != 1 {
				t.Fatalf("second frame: %+v", f)
			}
		}
		ack, e := protocol.NewEnvelope(protocol.AudioAdmission, protocol.AudioAdmissionPayload{FrameSeq: f.Seq, StartSample: f.StartSample, AcceptedSamples: f.StartSample + 1})
		if e != nil {
			t.Fatal(e)
		}
		ack.SessionID = session.(*workerSession).id
		ack.Generation = rt.currentGeneration()
		w.send(ack)
		if i == 0 {
			if e := <-first; e != nil {
				t.Fatal(e)
			}
		} else if e := <-second; e != nil {
			t.Fatal(e)
		}
	}
}

func TestAudioAdmissionPreservesEarlierTerminal(t *testing.T) {
	rt, w := startTestRuntime(t, nil)
	rt.client.mu.Lock()
	rt.client.admission = true
	rt.client.mu.Unlock()
	session, err := rt.NewSession(context.Background(), speech.SessionConfig{Model: "fake"})
	if err != nil {
		t.Fatal(err)
	}
	feed := make(chan error, 1)
	go func() {
		feed <- session.Feed(context.Background(), speech.AudioFrame{Format: speech.FormatPCM16Mono16k, Data: []byte{1, 2}})
	}()
	w.waitAudio(t, 1)
	terminal, e := protocol.NewEnvelope(string(speech.EventError), speech.ErrorPayload{Error: speech.ErrorBody{Code: speech.CodeInternal, Message: "failed"}, Terminal: true})
	if e != nil {
		t.Fatal(e)
	}
	terminal.SessionID = session.(*workerSession).id
	terminal.Generation = rt.currentGeneration()
	terminal.Seq = 2
	w.send(terminal)
	if e := <-feed; !errors.Is(e, speech.ErrAudioAdmissionUnknown) {
		t.Fatalf("Feed: %v", e)
	}
	_, err = session.Finish(context.Background())
	if speech.CodeOf(err) != speech.CodeInternal {
		t.Fatalf("terminal outcome: %v", err)
	}
}

func TestAudioAdmissionLostConfirmationReleasesSession(t *testing.T) {
	canceled := make(chan struct{}, 1)
	rt, w := startTestRuntime(t, func(w *fakeWorker, env protocol.Envelope) {
		if env.Type == protocol.CmdSessionCancel {
			canceled <- struct{}{}
		}
		fakeHandler(w, env)
	})
	rt.client.mu.Lock()
	rt.client.admission = true
	rt.client.mu.Unlock()
	session, err := rt.NewSession(context.Background(), speech.SessionConfig{Model: "fake"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	feed := make(chan error, 1)
	go func() {
		feed <- session.Feed(ctx, speech.AudioFrame{Format: speech.FormatPCM16Mono16k, Data: []byte{1, 2}})
	}()
	w.waitAudio(t, 1)
	cancel()
	select {
	case err := <-feed:
		if !errors.Is(err, speech.ErrAudioAdmissionUnknown) {
			t.Fatalf("Feed: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Feed did not return promptly")
	}
	select {
	case <-canceled:
	case <-time.After(time.Second):
		t.Fatal("worker did not receive cancellation")
	}
	deadline := time.After(2 * time.Second)
	for {
		select {
		case _, ok := <-session.Events():
			if !ok {
				goto closed
			}
		case <-deadline:
			t.Fatal("Events did not close")
		}
	}
closed:
	for i := 0; i < 2; i++ {
		_, err = session.Finish(context.Background())
		if !errors.Is(err, speech.ErrAudioAdmissionUnknown) {
			t.Fatalf("Finish: %v", err)
		}
	}
}

func TestLoadModelRequiresWorkerReadinessReply(t *testing.T) {
	for _, state := range []string{"READY", "ABSENT"} {
		t.Run(state, func(t *testing.T) {
			rt, w := startTestRuntime(t, func(w *fakeWorker, env protocol.Envelope) {
				if env.Type != protocol.CmdModelLoad {
					fakeHandler(w, env)
					return
				}
				wire, err := json.Marshal(protocol.ModelStatusPayload{Model: "sensevoice-int8", State: state})
				if err != nil {
					t.Error(err)
					return
				}
				reply, err := protocol.NewEnvelope(protocol.TypeResponse, protocol.ResponsePayload{Result: wire})
				if err != nil {
					t.Error(err)
					return
				}
				reply.RequestID, reply.Generation = env.RequestID, env.Generation
				w.send(reply)
			})
			err := rt.LoadModel(context.Background(), "sensevoice-int8")
			if state == "READY" && err != nil || state != "READY" && speech.CodeOf(err) != speech.CodeModelNotReady {
				t.Fatalf("load with %s: %v", state, err)
			}
			requests := w.envelopesOfType(protocol.CmdModelLoad)
			var ref protocol.ModelRef
			if len(requests) != 1 || requests[0].DecodePayload(&ref) != nil || ref.Model != "sensevoice-int8" {
				t.Fatalf("worker received %d load commands for %q", len(requests), ref.Model)
			}
		})
	}
}
