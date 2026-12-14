package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/protocol/ipc"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// fakeWorker is a worker in the same process.
//
// It speaks the framed protocol over an in-memory pipe, so a test needs no
// worker binary, no model and no network.
type fakeWorker struct {
	// conn frames the reads and the writes of the pipe.
	conn *ipc.Conn
	// handler answers the envelopes of the client. A nil handler uses the
	// default behaviour of the worker.
	handler func(w *fakeWorker, env protocol.Envelope)

	// mu guards the fields below.
	mu sync.Mutex
	// received holds the envelopes the worker received.
	received []protocol.Envelope
	// audio holds the audio frames the worker received.
	audio []ipc.AudioFrame
	// sessions counts the sessions the worker created.
	sessions int
	// closed records that the worker left.
	closed bool
}

// newFakeWorker returns a worker that talks over an in-memory pipe.
//
// The pipe is returned as well: it is the side of the client.
func newFakeWorker(t *testing.T, handler func(w *fakeWorker, env protocol.Envelope)) (*fakeWorker, net.Conn) {
	t.Helper()
	clientSide, workerSide := net.Pipe()
	w := &fakeWorker{conn: ipc.NewConn(workerSide, 64), handler: handler}
	go w.serve()
	t.Cleanup(w.close)
	return w, clientSide
}

// serve reads the frames of the client until the pipe ends.
func (w *fakeWorker) serve() {
	for {
		frame, err := w.conn.ReadFrame()
		if err != nil {
			return
		}
		switch frame.Kind {
		case ipc.KindJSON:
			env, err := ipc.DecodeJSON(frame)
			if err != nil {
				return
			}
			w.mu.Lock()
			w.received = append(w.received, env)
			w.mu.Unlock()
			if w.handler != nil {
				w.handler(w, env)
				continue
			}
			fakeHandler(w, env)
		case ipc.KindAudio:
			w.mu.Lock()
			w.audio = append(w.audio, frame.Audio)
			w.mu.Unlock()
		}
	}
}

// close ends the worker.
func (w *fakeWorker) close() {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	w.closed = true
	w.mu.Unlock()
	_ = w.conn.Close()
}

// send writes one envelope to the client.
func (w *fakeWorker) send(env protocol.Envelope) {
	_ = w.conn.SendJSON(env)
}

// envelopesOfType returns the envelopes the worker received of a type.
func (w *fakeWorker) envelopesOfType(typ string) []protocol.Envelope {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []protocol.Envelope
	for _, env := range w.received {
		if env.Type == typ {
			out = append(out, env)
		}
	}
	return out
}

// waitAudio waits for n audio frames and returns them.
func (w *fakeWorker) waitAudio(t *testing.T, n int) []ipc.AudioFrame {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		w.mu.Lock()
		frames := make([]ipc.AudioFrame, len(w.audio))
		copy(frames, w.audio)
		w.mu.Unlock()
		if len(frames) >= n {
			return frames
		}
		if time.Now().After(deadline) {
			t.Fatalf("the worker received %d audio frames, want %d", len(frames), n)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// fakeHandler is the default behaviour of the fake worker.
func fakeHandler(w *fakeWorker, env protocol.Envelope) {
	switch env.Type {
	case protocol.CmdHello:
		w.answerHello(env)
	case protocol.CmdPing:
		w.answerPong(env)
	case protocol.CmdSessionCreate, protocol.CmdTranscribeBegin:
		w.answerCreated(env)
	case protocol.CmdSessionFinish:
		w.answerCompleted(env)
	case protocol.CmdSessionCancel:
		w.answerCanceled(env)
	case protocol.CmdRuntimeCapabilities:
		w.answerCapabilities(env)
	case protocol.CmdModelUnload, protocol.CmdModelStatus:
		w.answerError(env, speech.CodeUnsupported,
			"workerhost: the runtime does not control the models")
	default:
		w.answerError(env, speech.CodeInvalidArgument,
			"workerhost: the command is not known")
	}
}

// answerHello answers the handshake of the client.
func (w *fakeWorker) answerHello(env protocol.Envelope) {
	ack, err := protocol.NewEnvelope(protocol.CmdHelloAck, protocol.HelloAckPayload{
		ProtocolMajor: protocol.Version,
		ProtocolMinor: 0,
	})
	if err != nil {
		return
	}
	ack.RequestID = env.RequestID
	ack.Generation = env.Generation
	w.send(ack)
}

// answerPong answers the heartbeat of the client.
func (w *fakeWorker) answerPong(env protocol.Envelope) {
	pong, err := protocol.NewEnvelope(protocol.CmdPong, nil)
	if err != nil {
		return
	}
	pong.RequestID = env.RequestID
	pong.Generation = env.Generation
	w.send(pong)
}

// answerCreated creates a session and answers the command of the client.
func (w *fakeWorker) answerCreated(env protocol.Envelope) {
	w.mu.Lock()
	w.sessions++
	id := fakeSessionID(w.sessions)
	w.mu.Unlock()

	created, err := protocol.NewEnvelope(string(speech.EventSessionCreated), speech.SessionCreatedPayload{
		Streaming:    speech.StreamingSimulated,
		Segmentation: speech.SegmentationCustom,
		SampleRate:   workerSampleRate,
	})
	if err != nil {
		return
	}
	created.RequestID = env.RequestID
	created.SessionID = id
	created.Seq = 1
	created.Generation = env.Generation
	w.send(created)
}

// answerCompleted finishes a session.
func (w *fakeWorker) answerCompleted(env protocol.Envelope) {
	completed, err := protocol.NewEnvelope(string(speech.EventSessionCompleted), speech.Transcript{
		RawText:      "hello world",
		SelectedText: "hello world",
		Mode:         speech.ModeRaw,
		Purpose:      speech.PurposeGeneral,
		Segments: []speech.Segment{{
			SegmentID:   1,
			Revision:    1,
			StartSample: 0,
			EndSample:   16000,
			Text:        "hello world",
		}},
		Warnings: []string{},
	})
	if err != nil {
		return
	}
	completed.RequestID = env.RequestID
	completed.SessionID = env.SessionID
	completed.Seq = 2
	completed.Generation = env.Generation
	w.send(completed)
}

// answerCanceled cancels a session.
func (w *fakeWorker) answerCanceled(env protocol.Envelope) {
	canceled, err := protocol.NewEnvelope(string(speech.EventSessionCanceled),
		speech.SessionCanceledPayload{Reason: "canceled by the peer"})
	if err != nil {
		return
	}
	canceled.RequestID = env.RequestID
	canceled.SessionID = env.SessionID
	canceled.Seq = 3
	canceled.Generation = env.Generation
	w.send(canceled)
}

// answerCapabilities answers the capability command of the client.
func (w *fakeWorker) answerCapabilities(env protocol.Envelope) {
	caps := speech.Capabilities{
		Mode: "embedded",
		Models: []speech.ModelCapabilities{{
			ID:        "sensevoice-int8",
			Task:      "asr",
			Streaming: speech.StreamingSimulated,
		}},
		VAD:           speech.VADCapabilities{SampleRate: workerSampleRate, WindowSamples: 512},
		MaxSessions:   4,
		MaxAudioBytes: 1 << 30,
	}
	raw, err := json.Marshal(caps)
	if err != nil {
		return
	}
	reply, err := protocol.NewEnvelope(protocol.TypeResponse, protocol.ResponsePayload{Result: raw})
	if err != nil {
		return
	}
	reply.RequestID = env.RequestID
	reply.Generation = env.Generation
	w.send(reply)
}

// answerError answers the command of the client with an error.
func (w *fakeWorker) answerError(env protocol.Envelope, code speech.Code, message string) {
	failure, err := protocol.NewEnvelope(protocol.TypeError, speech.ErrorPayload{
		Error: speech.ErrorBody{
			Code:      code,
			Message:   message,
			Retryable: code.Retryable(),
			RequestID: env.RequestID,
		},
	})
	if err != nil {
		return
	}
	failure.RequestID = env.RequestID
	failure.Generation = env.Generation
	w.send(failure)
}

// fakeSessionID returns the id of the n-th session of the fake worker.
func fakeSessionID(n int) string {
	return fmt.Sprintf("3f79acbc-1d79-4d5b-9778-3f1e4f566e%02x", n)
}

// newTestClient returns a client that talks to a fake worker.
func newTestClient(t *testing.T, opts ClientOptions, handler func(w *fakeWorker, env protocol.Envelope)) (*Client, *fakeWorker) {
	t.Helper()
	w, side := newFakeWorker(t, handler)
	conn := ipc.NewConn(side, 64)
	c := NewClient(conn, opts)
	t.Cleanup(func() { _ = c.Close() })
	return c, w
}

// TestTheClientPairsACommandWithItsReply asserts that a reply ends the
// request that asked for it.
func TestTheClientPairsACommandWithItsReply(t *testing.T) {
	c, w := newTestClient(t, ClientOptions{}, nil)

	env, err := protocol.NewEnvelope(protocol.CmdRuntimeCapabilities, nil)
	if err != nil {
		t.Fatalf("cannot build the command: %v", err)
	}
	env.RequestID = c.NextRequestID()

	reply, err := c.Call(context.Background(), env)
	if err != nil {
		t.Fatalf("the call failed: %v", err)
	}
	if reply.RequestID != env.RequestID {
		t.Errorf("the reply carries the request id %q, want %q", reply.RequestID, env.RequestID)
	}
	if reply.Type != protocol.TypeResponse {
		t.Errorf("the reply has the type %q, want %q", reply.Type, protocol.TypeResponse)
	}
	if got := len(w.envelopesOfType(protocol.CmdRuntimeCapabilities)); got != 1 {
		t.Errorf("the worker received %d capability commands, want 1", got)
	}
}

// TestTheClientRefusesMoreRequestsThanTheLimit asserts that the pending map
// of the client is bounded and that the request that exceeds the limit fails
// with a retryable code.
func TestTheClientRefusesMoreRequestsThanTheLimit(t *testing.T) {
	c, _ := newTestClient(t, ClientOptions{MaxPending: 2}, func(w *fakeWorker, env protocol.Envelope) {
		if env.Type == protocol.CmdRuntimeCapabilities {
			// The worker keeps the request in flight.
			return
		}
		fakeHandler(w, env)
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for i := 0; i < 2; i++ {
		go func() {
			env, err := protocol.NewEnvelope(protocol.CmdRuntimeCapabilities, nil)
			if err != nil {
				return
			}
			env.RequestID = c.NextRequestID()
			_, _ = c.Call(ctx, env)
		}()
	}
	waitFor(t, "the two requests to be pending", func() bool { return c.PendingCount() == 2 })

	env, err := protocol.NewEnvelope(protocol.CmdRuntimeCapabilities, nil)
	if err != nil {
		t.Fatalf("cannot build the command: %v", err)
	}
	env.RequestID = c.NextRequestID()
	_, err = c.Call(context.Background(), env)
	if err == nil {
		t.Fatal("the call that exceeds the limit was answered")
	}
	if got := speech.CodeOf(err); got != speech.CodeResourceExhausted {
		t.Errorf("the call that exceeds the limit failed with %q, want %q", got, speech.CodeResourceExhausted)
	}
	if !speech.Retryable(err) {
		t.Error("the call that exceeds the limit is not retryable")
	}
	if got := c.PendingCount(); got != 2 {
		t.Errorf("the client holds %d pending requests, want 2", got)
	}
}

// TestTheClientEndsEveryRequestOnceWhenTheWorkerIsLost asserts that the loss
// of the worker ends every request that waits for a reply and that no request
// ends twice.
func TestTheClientEndsEveryRequestOnceWhenTheWorkerIsLost(t *testing.T) {
	c, w := newTestClient(t, ClientOptions{}, func(w *fakeWorker, env protocol.Envelope) {
		if env.Type == protocol.CmdRuntimeCapabilities {
			// The worker keeps the request in flight.
			return
		}
		fakeHandler(w, env)
	})

	const requests = 3
	errs := make([]error, requests)
	var wg sync.WaitGroup
	for i := 0; i < requests; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			env, err := protocol.NewEnvelope(protocol.CmdRuntimeCapabilities, nil)
			if err != nil {
				errs[i] = err
				return
			}
			env.RequestID = c.NextRequestID()
			_, errs[i] = c.Call(context.Background(), env)
		}(i)
	}
	waitFor(t, "the requests to be pending", func() bool { return c.PendingCount() == requests })

	c.mu.Lock()
	pendings := make([]*pendingCall, 0, len(c.pending))
	for _, p := range c.pending {
		pendings = append(pendings, p)
	}
	c.mu.Unlock()
	if len(pendings) != requests {
		t.Fatalf("the client holds %d pending requests, want %d", len(pendings), requests)
	}

	// The worker disappears.
	w.close()
	wg.Wait()

	for i, err := range errs {
		if err == nil {
			t.Fatalf("the request %d was answered although the worker was lost", i)
		}
		if got := speech.CodeOf(err); got != speech.CodeWorkerLost {
			t.Errorf("the request %d failed with %q, want %q", i, got, speech.CodeWorkerLost)
		}
	}
	if got := c.PendingCount(); got != 0 {
		t.Errorf("the client holds %d pending requests after the loss of the worker, want 0", got)
	}
	if err := c.Err(); speech.CodeOf(err) != speech.CodeWorkerLost {
		t.Errorf("the client reports %q, want %q", speech.CodeOf(err), speech.CodeWorkerLost)
	}

	// The request of the waiter was consumed, so the channel of the pending
	// call is empty. A second failure must not end a request twice.
	for _, p := range pendings {
		if got := len(p.reply); got != 0 {
			t.Errorf("the request %q was ended %d times", p.requestID, got+1)
		}
	}
	c.failAll(context.Canceled)
	for _, p := range pendings {
		if got := len(p.reply); got != 0 {
			t.Errorf("the request %q was ended again by a second failure", p.requestID)
		}
	}
}

// TestTheCancelOfASessionEndsItsRequests asserts that the cancel of a session
// ends every request of that session and leaves the other sessions alone.
func TestTheCancelOfASessionEndsItsRequests(t *testing.T) {
	c, _ := newTestClient(t, ClientOptions{}, func(w *fakeWorker, env protocol.Envelope) {
		switch env.Type {
		case protocol.CmdSessionFinish:
			// The worker keeps the request in flight.
			return
		case protocol.CmdSessionCancel:
			// The worker does not answer the cancel either.
			return
		}
		fakeHandler(w, env)
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	first := make(chan error, 1)
	second := make(chan error, 1)
	go func() {
		env, err := protocol.NewEnvelope(protocol.CmdSessionFinish, nil)
		if err != nil {
			first <- err
			return
		}
		env.RequestID = c.NextRequestID()
		env.SessionID = fakeSessionID(1)
		_, err = c.Call(ctx, env)
		first <- err
	}()
	go func() {
		env, err := protocol.NewEnvelope(protocol.CmdSessionFinish, nil)
		if err != nil {
			second <- err
			return
		}
		env.RequestID = c.NextRequestID()
		env.SessionID = fakeSessionID(2)
		_, err = c.Call(ctx, env)
		second <- err
	}()
	waitFor(t, "the two requests to be pending", func() bool { return c.PendingCount() == 2 })

	// The cancel of the first session ends its request and leaves the
	// request of the second session alone.
	cancelCtx, cancelCall := context.WithTimeout(context.Background(), time.Second)
	defer cancelCall()
	_ = c.CancelSession(cancelCtx, fakeSessionID(1))

	select {
	case err := <-first:
		if err == nil {
			t.Fatal("the request of the cancelled session was answered")
		}
		if got := speech.CodeOf(err); got != speech.CodeCanceled {
			t.Errorf("the request of the cancelled session failed with %q, want %q", got, speech.CodeCanceled)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the request of the cancelled session was not ended")
	}

	select {
	case err := <-second:
		t.Fatalf("the request of the other session was ended with %v", err)
	default:
	}
	if got := c.PendingCount(); got != 1 {
		t.Errorf("the client holds %d pending requests, want 1", got)
	}
}

// TestTheClientMapsTheErrorOfTheWorker asserts that the error of a reply
// keeps the code of the worker.
func TestTheClientMapsTheErrorOfTheWorker(t *testing.T) {
	c, _ := newTestClient(t, ClientOptions{}, func(w *fakeWorker, env protocol.Envelope) {
		w.answerError(env, speech.CodeModelNotFound, "workerhost: the model does not exist")
	})

	env, err := protocol.NewEnvelope(protocol.CmdRuntimeCapabilities, nil)
	if err != nil {
		t.Fatalf("cannot build the command: %v", err)
	}
	env.RequestID = c.NextRequestID()
	_, err = c.Call(context.Background(), env)
	if err == nil {
		t.Fatal("the call was answered although the worker failed")
	}
	if got := speech.CodeOf(err); got != speech.CodeModelNotFound {
		t.Errorf("the call failed with %q, want %q", got, speech.CodeModelNotFound)
	}
	if got := c.PendingCount(); got != 0 {
		t.Errorf("the client holds %d pending requests, want 0", got)
	}
}

// TestTheClientEndsARequestWhoseDeadlineExpires asserts that a request that
// waits longer than the timeout of the client fails with DEADLINE_EXCEEDED.
func TestTheClientEndsARequestWhoseDeadlineExpires(t *testing.T) {
	c, _ := newTestClient(t, ClientOptions{RequestTimeout: 50 * time.Millisecond},
		func(w *fakeWorker, env protocol.Envelope) {
			if env.Type == protocol.CmdRuntimeCapabilities {
				// The worker keeps the request in flight.
				return
			}
			fakeHandler(w, env)
		})

	env, err := protocol.NewEnvelope(protocol.CmdRuntimeCapabilities, nil)
	if err != nil {
		t.Fatalf("cannot build the command: %v", err)
	}
	env.RequestID = c.NextRequestID()
	_, err = c.Call(context.Background(), env)
	if err == nil {
		t.Fatal("the call was answered although the worker kept the request")
	}
	if got := speech.CodeOf(err); got != speech.CodeDeadlineExceeded {
		t.Errorf("the call failed with %q, want %q", got, speech.CodeDeadlineExceeded)
	}
	if got := c.PendingCount(); got != 0 {
		t.Errorf("the client holds %d pending requests, want 0", got)
	}
}

// TestTheClientEndsARequestWhoseContextEnds asserts that the context of the
// caller ends a request with CANCELED.
func TestTheClientEndsARequestWhoseContextEnds(t *testing.T) {
	c, _ := newTestClient(t, ClientOptions{}, func(w *fakeWorker, env protocol.Envelope) {
		if env.Type == protocol.CmdRuntimeCapabilities {
			return
		}
		fakeHandler(w, env)
	})

	ctx, cancel := context.WithCancel(context.Background())
	env, err := protocol.NewEnvelope(protocol.CmdRuntimeCapabilities, nil)
	if err != nil {
		t.Fatalf("cannot build the command: %v", err)
	}
	env.RequestID = c.NextRequestID()

	done := make(chan error, 1)
	go func() {
		_, err := c.Call(ctx, env)
		done <- err
	}()
	waitFor(t, "the request to be pending", func() bool { return c.PendingCount() == 1 })
	cancel()

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("the call was answered although its context ended")
		}
		if got := speech.CodeOf(err); got != speech.CodeCanceled {
			t.Errorf("the call failed with %q, want %q", got, speech.CodeCanceled)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the call was not ended")
	}
}

// TestTheClientDeliversTheEventsOfTheWorker asserts that the events of the
// worker reach the consumer of their session.
func TestTheClientDeliversTheEventsOfTheWorker(t *testing.T) {
	c, _ := newTestClient(t, ClientOptions{}, func(w *fakeWorker, env protocol.Envelope) {
		fakeHandler(w, env)
		if env.Type != protocol.CmdSessionCreate {
			return
		}
		// The worker sends an event of the session.
		event, err := protocol.NewEnvelope(string(speech.EventTranscriptFinal), speech.Segment{
			SegmentID:   1,
			Revision:    1,
			StartSample: 0,
			EndSample:   1600,
			Text:        "hello",
		})
		if err != nil {
			return
		}
		event.SessionID = fakeSessionID(1)
		event.Seq = 2
		event.Generation = env.Generation
		w.send(event)
	})

	sub := c.Subscribe(fakeSessionID(1))

	// The worker sends its events when the client creates a session.
	env, err := protocol.NewEnvelope(protocol.CmdSessionCreate, protocol.SessionCreatePayload{
		Model: "sensevoice-int8",
	})
	if err != nil {
		t.Fatalf("cannot build the command: %v", err)
	}
	env.RequestID = c.NextRequestID()
	if _, err := c.Call(context.Background(), env); err != nil {
		t.Fatalf("the call failed: %v", err)
	}

	// The created event of the session is the answer of the command and
	// reaches the consumer of the session as well.
	select {
	case ev := <-sub.Events():
		if ev.Type != speech.EventSessionCreated {
			t.Fatalf("the first event has the type %q, want %q", ev.Type, speech.EventSessionCreated)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the created event of the worker did not arrive")
	}

	select {
	case ev := <-sub.Events():
		if ev.Type != speech.EventTranscriptFinal {
			t.Errorf("the event has the type %q, want %q", ev.Type, speech.EventTranscriptFinal)
		}
		if ev.SessionID != fakeSessionID(1) {
			t.Errorf("the event belongs to the session %q, want %q", ev.SessionID, fakeSessionID(1))
		}
		segment, ok := ev.Payload.(speech.Segment)
		if !ok {
			t.Fatalf("the event carries the payload %T, want speech.Segment", ev.Payload)
		}
		if segment.Text != "hello" {
			t.Errorf("the segment carries the text %q, want %q", segment.Text, "hello")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the event of the worker did not arrive")
	}
}

// TestTheClientSendsAudioFrames asserts that an audio frame reaches the
// worker with its sequence number and its offset.
func TestTheClientSendsAudioFrames(t *testing.T) {
	c, w := newTestClient(t, ClientOptions{}, nil)

	frame := ipc.AudioFrame{
		Seq:         1,
		StartSample: 0,
		PCM:         make([]byte, 320),
	}
	if err := c.SendAudio(frame); err != nil {
		t.Fatalf("the audio frame was refused: %v", err)
	}
	frames := w.waitAudio(t, 1)
	if len(frames[0].PCM) != 320 {
		t.Errorf("the worker received %d bytes of audio, want 320", len(frames[0].PCM))
	}
	if frames[0].Seq != 1 {
		t.Errorf("the worker received the frame %d, want 1", frames[0].Seq)
	}
}

// TestTheClosedClientRefusesRequests asserts that a client that its owner
// closed refuses every request with UNAVAILABLE.
func TestTheClosedClientRefusesRequests(t *testing.T) {
	c, _ := newTestClient(t, ClientOptions{}, nil)
	if err := c.Close(); err != nil {
		t.Fatalf("the close failed: %v", err)
	}
	// The close is idempotent.
	if err := c.Close(); err != nil {
		t.Fatalf("the second close failed: %v", err)
	}

	env, err := protocol.NewEnvelope(protocol.CmdRuntimeCapabilities, nil)
	if err != nil {
		t.Fatalf("cannot build the command: %v", err)
	}
	env.RequestID = c.NextRequestID()
	_, err = c.Call(context.Background(), env)
	if err == nil {
		t.Fatal("the closed client answered a request")
	}
	if got := speech.CodeOf(err); got != speech.CodeUnavailable {
		t.Errorf("the closed client failed with %q, want %q", got, speech.CodeUnavailable)
	}
}

func TestClientDuplicateCallerIDsHaveIndependentWireRequests(t *testing.T) {
	received := make(chan protocol.Envelope, 2)
	c, w := newTestClient(t, ClientOptions{}, func(_ *fakeWorker, env protocol.Envelope) { received <- env })
	env, err := protocol.NewEnvelope(protocol.CmdRuntimeCapabilities, nil)
	if err != nil {
		t.Fatal(err)
	}
	env.RequestID = "duplicate"
	env.Generation = 3
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	results := make(chan callResult, 2)
	for i := 0; i < 2; i++ {
		go func() { reply, err := c.Call(ctx, env); results <- callResult{env: reply, err: err} }()
	}
	first, second := <-received, <-received
	if first.RequestID == second.RequestID {
		t.Fatalf("duplicate wire request ID %q", first.RequestID)
	}
	w.answerCapabilities(first)
	w.answerCapabilities(second)
	for i := 0; i < 2; i++ {
		select {
		case result := <-results:
			if result.err != nil || result.env.RequestID != env.RequestID {
				t.Fatalf("reply: %+v", result)
			}
		case <-ctx.Done():
			t.Fatal("call not resolved")
		}
	}
}

func TestClientCallAndCancelIDCollision(t *testing.T) {
	received := make(chan protocol.Envelope, 2)
	c, w := newTestClient(t, ClientOptions{}, func(_ *fakeWorker, env protocol.Envelope) { received <- env })
	env, err := protocol.NewEnvelope(protocol.CmdRuntimeCapabilities, nil)
	if err != nil {
		t.Fatal(err)
	}
	env.RequestID = "cli-1"
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	call := make(chan error, 1)
	cancelResult := make(chan error, 1)
	go func() { _, err := c.Call(ctx, env); call <- err }()
	first := <-received
	go func() { cancelResult <- c.CancelSession(ctx, fakeSessionID(1)) }()
	second := <-received
	if first.RequestID == second.RequestID {
		t.Fatalf("cancel reused active wire ID %q", first.RequestID)
	}
	w.answerCapabilities(first)
	w.answerCanceled(second)
	for _, result := range []chan error{call, cancelResult} {
		select {
		case err := <-result:
			if err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal("request not resolved")
		}
	}
}

func TestClientRejectsLateWrongGenerationAndWrongType(t *testing.T) {
	received := make(chan protocol.Envelope, 2)
	c, w := newTestClient(t, ClientOptions{}, func(_ *fakeWorker, env protocol.Envelope) { received <- env })
	env, err := protocol.NewEnvelope(protocol.CmdRuntimeCapabilities, nil)
	if err != nil {
		t.Fatal(err)
	}
	env.RequestID = "reused"
	env.Generation = 7
	firstCtx, cancel := context.WithCancel(context.Background())
	firstDone := make(chan error, 1)
	go func() { _, err := c.Call(firstCtx, env); firstDone <- err }()
	old := <-received
	cancel()
	<-firstDone
	ctx, stop := context.WithTimeout(context.Background(), 2*time.Second)
	defer stop()
	done := make(chan callResult, 1)
	go func() { reply, err := c.Call(ctx, env); done <- callResult{env: reply, err: err} }()
	current := <-received
	w.answerCapabilities(old)
	invalid := current
	invalid.Generation++
	w.answerCapabilities(invalid)
	w.answerPong(current)
	select {
	case result := <-done:
		t.Fatalf("invalid reply completed request: %+v", result)
	case <-time.After(50 * time.Millisecond):
	}
	w.answerCapabilities(current)
	select {
	case result := <-done:
		if result.err != nil || result.env.RequestID != env.RequestID {
			t.Fatalf("valid reply: %+v", result)
		}
	case <-ctx.Done():
		t.Fatal("valid reply did not complete request")
	}
}

func TestClientDeliversLateTerminalToExistingSubscription(t *testing.T) {
	c, _ := newTestClient(t, ClientOptions{}, nil)
	sessionID := fakeSessionID(1)
	sub := c.Subscribe(sessionID)
	defer sub.Close()

	terminal, err := protocol.EventToEnvelope(speech.Event{
		Type: speech.EventSessionCompleted, SessionID: sessionID, Seq: 1,
		Payload: speech.Transcript{RawText: "complete", SelectedText: "complete"},
	})
	if err != nil {
		t.Fatal(err)
	}
	terminal.RequestID = "rpc-abandoned"
	unknown := terminal
	unknown.SessionID = fakeSessionID(2)
	c.handleEnvelope(unknown)
	c.mu.Lock()
	_, introduced := c.sinks[unknown.SessionID]
	c.mu.Unlock()
	if introduced {
		t.Fatal("a late terminal response created an unknown subscription")
	}

	c.handleEnvelope(terminal)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	select {
	case event, ok := <-sub.Events():
		if !ok || event.Type != speech.EventSessionCompleted {
			t.Fatalf("wanted the completed event, got %#v, open = %t", event, ok)
		}
	case <-ctx.Done():
		t.Fatal("the existing session lost its terminal event")
	}
	select {
	case event, ok := <-sub.Events():
		if ok {
			t.Fatalf("event after terminal: %#v", event)
		}
	case <-ctx.Done():
		t.Fatal("terminal event did not close the subscription")
	}
}

func TestClientCancelSessionUsesGenerationAndRejectsWrongSession(t *testing.T) {
	received := make(chan protocol.Envelope, 1)
	c, w := newTestClient(t, ClientOptions{}, func(_ *fakeWorker, env protocol.Envelope) { received <- env })
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	initial, err := protocol.NewEnvelope(protocol.CmdRuntimeCapabilities, nil)
	if err != nil {
		t.Fatal(err)
	}
	initial.RequestID, initial.Generation = "initial", 9
	ready := make(chan error, 1)
	go func() { _, err := c.Call(ctx, initial); ready <- err }()
	w.answerCapabilities(<-received)
	if err := <-ready; err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- c.CancelSession(ctx, fakeSessionID(1)) }()
	env := <-received
	if env.Generation != 9 {
		t.Fatalf("cancel generation = %d", env.Generation)
	}
	bad := env
	bad.Generation = 8
	w.answerCanceled(bad)
	bad = env
	bad.SessionID = fakeSessionID(2)
	w.answerCanceled(bad)
	select {
	case err := <-done:
		t.Fatalf("invalid cancel response resolved: %v", err)
	case <-time.After(30 * time.Millisecond):
	}
	w.answerCanceled(env)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("valid cancel response did not resolve")
	}
}

func TestClientRestoresNestedErrorRequestID(t *testing.T) {
	c, _ := newTestClient(t, ClientOptions{}, func(w *fakeWorker, env protocol.Envelope) { w.answerError(env, speech.CodeUnsupported, "unsupported") })
	env, err := protocol.NewEnvelope(protocol.CmdRuntimeCapabilities, nil)
	if err != nil {
		t.Fatal(err)
	}
	env.RequestID = "caller-id"
	reply, err := c.Call(context.Background(), env)
	if speech.CodeOf(err) != speech.CodeUnsupported || reply.RequestID != env.RequestID {
		t.Fatalf("reply %+v, error %v", reply, err)
	}
	var payload speech.ErrorPayload
	if err := reply.DecodePayload(&payload); err != nil {
		t.Fatal(err)
	}
	if payload.Error.RequestID != env.RequestID {
		t.Fatalf("nested request ID %q", payload.Error.RequestID)
	}
}

func TestClientReplyCancellationRaceSettlesOnce(t *testing.T) {
	c, _ := newTestClient(t, ClientOptions{MaxPending: 128}, func(w *fakeWorker, env protocol.Envelope) { w.answerCapabilities(env) })
	const count = 80
	var wg sync.WaitGroup
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithCancel(context.Background())
			env, err := protocol.NewEnvelope(protocol.CmdRuntimeCapabilities, nil)
			if err != nil {
				t.Error(err)
				cancel()
				return
			}
			env.RequestID = "reused"
			stopped := make(chan struct{})
			go func() {
				select {
				case <-stopped:
				case <-time.After(time.Millisecond):
					cancel()
				}
			}()
			reply, err := c.Call(ctx, env)
			close(stopped)
			cancel()
			if err != nil && speech.CodeOf(err) != speech.CodeCanceled && speech.CodeOf(err) != speech.CodeBackpressure {
				t.Errorf("unexpected error: %v", err)
			}
			if err == nil && reply.RequestID != env.RequestID {
				t.Errorf("wrong caller ID: %q", reply.RequestID)
			}
		}()
	}
	wg.Wait()
	if got := c.PendingCount(); got != 0 {
		t.Fatalf("%d pending requests left", got)
	}
}
