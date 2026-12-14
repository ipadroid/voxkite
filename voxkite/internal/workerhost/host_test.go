package workerhost

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/protocol/ipc"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// newTestLogger returns a logger that writes into a buffer.
func newTestLogger() (*slog.Logger, *bytes.Buffer) {
	buf := &bytes.Buffer{}
	return slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})), buf
}

// newTestHost creates a host for the tests.
func newTestHost(t *testing.T, opts Options) (*Host, *bytes.Buffer) {
	t.Helper()

	logger, buf := newTestLogger()
	if opts.Logger == nil {
		opts.Logger = logger
	}
	if opts.Runtime == nil {
		opts.Runtime = newFakeRuntime()
	}
	h, err := New(opts)
	if err != nil {
		t.Fatalf("the host cannot be created: %v", err)
	}
	return h, buf
}

// TestTheHandshakeRejectsAnotherMajorVersion checks that a peer that speaks
// another major version of the protocol is refused.
func TestTheHandshakeRejectsAnotherMajorVersion(t *testing.T) {
	h, _ := newTestHost(t, Options{})
	peer := startTestHost(t, h)

	peer.sendCommand(t, "req-1", protocol.CmdHello, protocol.HelloPayload{
		ProtocolMajor: protocol.Version + 1,
		ProtocolMinor: 0,
		Nonce:         "nonce",
	}, 0)

	env := peer.nextEnvelope(t)
	if env.Type != protocol.TypeError {
		t.Fatalf("the host answered the handshake with %q, want an error", env.Type)
	}
	var payload speech.ErrorPayload
	if err := env.DecodePayload(&payload); err != nil {
		t.Fatalf("the error of the host cannot be decoded: %v", err)
	}
	if payload.Error.Code != speech.CodeUnsupported {
		t.Fatalf("the host answered the handshake with the code %q, want %q",
			payload.Error.Code, speech.CodeUnsupported)
	}
	if err := peer.waitError(t); err == nil {
		t.Fatal("the host kept the connection of a peer with another major version")
	}
}

// TestTheHandshakeNegotiatesTheMinorVersionAndTheCapabilities checks that the
// answer of the handshake carries the minor version and the capabilities that
// the peer and the host have in common.
func TestTheHandshakeNegotiatesTheMinorVersionAndTheCapabilities(t *testing.T) {
	h, _ := newTestHost(t, Options{
		MinorVersion: 0,
		Capabilities: []string{"alpha", "charlie"},
	})
	peer := startTestHost(t, h)

	ack := peer.hello(t, "req-1", protocol.Version, 3, []string{"alpha", "beta"}, 0)

	var payload protocol.HelloAckPayload
	if err := ack.DecodePayload(&payload); err != nil {
		t.Fatalf("the acknowledgement cannot be decoded: %v", err)
	}
	if payload.ProtocolMajor != protocol.Version {
		t.Fatalf("the host acknowledged the major version %d, want %d",
			payload.ProtocolMajor, protocol.Version)
	}
	if payload.ProtocolMinor != 0 {
		t.Fatalf("the host acknowledged the minor version %d, want 0", payload.ProtocolMinor)
	}
	if len(payload.Capabilities) != 1 || payload.Capabilities[0] != "alpha" {
		t.Fatalf("the host acknowledged the capabilities %v, want [alpha]", payload.Capabilities)
	}
	if payload.ServerVersion == "" {
		t.Fatal("the host acknowledged no version")
	}
}

// TestThePendingRequestsAreBounded checks that the worker refuses a request
// when the number of pending requests is at its limit.
func TestThePendingRequestsAreBounded(t *testing.T) {
	block := make(chan struct{})
	t.Cleanup(func() { close(block) })

	rt := newFakeRuntime()
	rt.newSession = func(context.Context, speech.SessionConfig) (speech.Session, error) {
		<-block
		return newFakeSession(), nil
	}
	h, _ := newTestHost(t, Options{Runtime: rt, MaxPending: DefaultMaxPending})
	peer := startTestHost(t, h)
	peer.hello(t, "req-hello", protocol.Version, 0, nil, 0)

	for i := 0; i < DefaultMaxPending+1; i++ {
		peer.sendCommand(t, fmt.Sprintf("req-%d", i), protocol.CmdSessionCreate,
			protocol.SessionCreatePayload{Model: "fake-model"}, 0)
	}

	env := peer.nextEnvelopeOfType(t, protocol.TypeError)
	var payload speech.ErrorPayload
	if err := env.DecodePayload(&payload); err != nil {
		t.Fatalf("the error of the host cannot be decoded: %v", err)
	}
	if payload.Error.Code != speech.CodeBackpressure {
		t.Fatalf("the host refused the request with the code %q, want %q",
			payload.Error.Code, speech.CodeBackpressure)
	}
	if got := h.Stats().Pending; got != DefaultMaxPending {
		t.Fatalf("the host holds %d pending requests, want %d", got, DefaultMaxPending)
	}
}

// TestThePendingRequestsEndWithTheConnection checks that no request stays
// unanswered when the connection ends.
func TestThePendingRequestsEndWithTheConnection(t *testing.T) {
	block := make(chan struct{})
	t.Cleanup(func() { close(block) })

	rt := newFakeRuntime()
	rt.newSession = func(context.Context, speech.SessionConfig) (speech.Session, error) {
		<-block
		return newFakeSession(), nil
	}
	h, _ := newTestHost(t, Options{Runtime: rt})
	peer := startTestHost(t, h)
	peer.hello(t, "req-hello", protocol.Version, 0, nil, 0)

	for i := 0; i < 3; i++ {
		peer.sendCommand(t, fmt.Sprintf("req-%d", i), protocol.CmdSessionCreate,
			protocol.SessionCreatePayload{Model: "fake-model"}, 0)
	}

	deadline := time.Now().Add(5 * time.Second)
	for h.Stats().Pending < 3 {
		if time.Now().After(deadline) {
			t.Fatalf("the host holds %d pending requests, want 3", h.Stats().Pending)
		}
		time.Sleep(5 * time.Millisecond)
	}

	if err := peer.client.Close(); err != nil {
		t.Fatalf("the connection of the peer cannot be closed: %v", err)
	}
	if err := peer.waitError(t); err != nil {
		t.Fatalf("the host ended the connection with the error %v, want a clean end", err)
	}
	if got := h.Stats().Pending; got != 0 {
		t.Fatalf("the host holds %d pending requests after the end of the connection, want 0", got)
	}
}

// TestTheControlChannelIsNotBlockedByTheHeavyWork checks that a heartbeat and
// a cancellation are answered while a decoding runs.
func TestTheControlChannelIsNotBlockedByTheHeavyWork(t *testing.T) {
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })

	sess := newFakeSession()
	sess.finish = func(ctx context.Context) (speech.Transcript, error) {
		select {
		case <-release:
		case <-ctx.Done():
		}
		return speech.Transcript{RawText: "test", SelectedText: "test", Mode: speech.ModeRaw}, nil
	}

	rt := newFakeRuntime()
	rt.newSession = func(context.Context, speech.SessionConfig) (speech.Session, error) {
		return sess, nil
	}
	h, _ := newTestHost(t, Options{Runtime: rt})
	peer := startTestHost(t, h)
	peer.hello(t, "req-hello", protocol.Version, 0, nil, 0)

	peer.sendCommand(t, "req-create", protocol.CmdSessionCreate,
		protocol.SessionCreatePayload{Model: "fake-model"}, 0)
	created := peer.nextEnvelopeOfType(t, string(speech.EventSessionCreated))
	if created.SessionID == "" {
		t.Fatal("the host created no session")
	}

	// The finish of the session blocks in the decoding of the runtime.
	peer.sendCommand(t, "req-finish", protocol.CmdSessionFinish, nil, 0)

	start := time.Now()
	peer.sendCommand(t, "req-ping", protocol.CmdPing, nil, 0)
	pong := peer.nextEnvelopeWithRequestID(t, "req-ping")
	elapsed := time.Since(start)
	if pong.Type != protocol.CmdPong {
		t.Fatalf("the host answered the heartbeat with %q, want %q", pong.Type, protocol.CmdPong)
	}
	if elapsed > 500*time.Millisecond {
		t.Fatalf("the host answered the heartbeat after %v, want less than 500ms", elapsed)
	}

	start = time.Now()
	peer.sendSessionCommand(t, "req-cancel", protocol.CmdSessionCancel, created.SessionID, nil)
	canceled := peer.nextEnvelopeWithRequestID(t, "req-cancel")
	elapsed = time.Since(start)
	if canceled.Type != string(speech.EventSessionCanceled) && canceled.Type != protocol.TypeResponse {
		t.Fatalf("the host answered the cancellation with %q, want a cancellation or a response",
			canceled.Type)
	}
	if elapsed > 500*time.Millisecond {
		t.Fatalf("the host answered the cancellation after %v, want less than 500ms", elapsed)
	}
	if !sess.wasCanceled() {
		t.Fatal("the host did not cancel the session")
	}
}

// TestThePeerOfAnotherUserIsRefused checks that a connection of a peer that
// belongs to another user is closed at once.
func TestThePeerOfAnotherUserIsRefused(t *testing.T) {
	h, _ := newTestHost(t, Options{})
	peer := startTestHostWithPeer(t, h, ipc.PeerInfo{UID: currentTestUID(t) + 1})

	err := peer.waitError(t)
	if err == nil {
		t.Fatal("the host accepted a peer of another user")
	}
	if code := speech.CodeOf(err); code != speech.CodeForbidden {
		t.Fatalf("the host refused the peer with the code %q, want %q", code, speech.CodeForbidden)
	}
	if stats := h.Stats(); stats.PeerFailures != 1 {
		t.Fatalf("the host counted %d refused peers, want 1", stats.PeerFailures)
	}
}

// TestTheFramesOfAnOlderGenerationAreDropped checks that the generation
// fences the frames of an older worker.
func TestTheFramesOfAnOlderGenerationAreDropped(t *testing.T) {
	h, _ := newTestHost(t, Options{Generation: 7})
	peer := startTestHost(t, h)

	peer.hello(t, "req-hello", protocol.Version, 0, nil, 7)

	// The heartbeat of the peer carries the generation of an older worker.
	peer.sendCommand(t, "req-stale", protocol.CmdPing, nil, 3)
	peer.expectNoEnvelopeWithRequestID(t, "req-stale", 300*time.Millisecond)
	if got := h.Stats().StaleFrames; got != 1 {
		t.Fatalf("the host dropped %d frames of an older generation, want 1", got)
	}

	// The heartbeat of the current generation is answered.
	peer.sendCommand(t, "req-fresh", protocol.CmdPing, nil, 7)
	pong := peer.nextEnvelopeWithRequestID(t, "req-fresh")
	if pong.Type != protocol.CmdPong {
		t.Fatalf("the host answered the heartbeat with %q, want %q", pong.Type, protocol.CmdPong)
	}
}

// TestTheHandshakeOfAnotherGenerationIsRefused checks that a peer that
// belongs to another generation of the worker is refused.
func TestTheHandshakeOfAnotherGenerationIsRefused(t *testing.T) {
	h, _ := newTestHost(t, Options{Generation: 7})
	peer := startTestHost(t, h)

	peer.sendCommand(t, "req-hello", protocol.CmdHello, protocol.HelloPayload{
		ProtocolMajor: protocol.Version,
		ProtocolMinor: 0,
		Nonce:         "nonce",
	}, 3)

	env := peer.nextEnvelope(t)
	if env.Type != protocol.TypeError {
		t.Fatalf("the host answered the handshake with %q, want an error", env.Type)
	}
	var payload speech.ErrorPayload
	if err := env.DecodePayload(&payload); err != nil {
		t.Fatalf("the error of the host cannot be decoded: %v", err)
	}
	if payload.Error.Code != speech.CodeUnsupported {
		t.Fatalf("the host refused the handshake with the code %q, want %q",
			payload.Error.Code, speech.CodeUnsupported)
	}
}

// TestTheConnectionEndsWithTheEndOfTheStream checks that the worker ends the
// connection when the peer closes it and that it releases the sessions.
func TestTheConnectionEndsWithTheEndOfTheStream(t *testing.T) {
	sess := newFakeSession()
	rt := newFakeRuntime()
	rt.newSession = func(context.Context, speech.SessionConfig) (speech.Session, error) {
		return sess, nil
	}
	h, _ := newTestHost(t, Options{Runtime: rt})
	peer := startTestHost(t, h)
	peer.hello(t, "req-hello", protocol.Version, 0, nil, 0)

	peer.sendCommand(t, "req-create", protocol.CmdSessionCreate,
		protocol.SessionCreatePayload{Model: "fake-model"}, 0)
	peer.nextEnvelopeOfType(t, string(speech.EventSessionCreated))

	if err := peer.client.Close(); err != nil {
		t.Fatalf("the connection of the peer cannot be closed: %v", err)
	}
	if err := peer.waitError(t); err != nil {
		t.Fatalf("the host ended the connection with the error %v, want a clean end", err)
	}
	if got := h.Stats().Sessions; got != 0 {
		t.Fatalf("the host holds %d sessions after the end of the connection, want 0", got)
	}
}

// TestTheHostAnswersOneCreatedEventPerCreate checks that one session.create
// delivers exactly one session.created.
//
// The command answers the create with the request id of the peer, so the
// created event of the runtime must not be forwarded as well.
func TestTheHostAnswersOneCreatedEventPerCreate(t *testing.T) {
	sess := newFakeSession()
	rt := newFakeRuntime()
	rt.newSession = func(context.Context, speech.SessionConfig) (speech.Session, error) {
		return sess, nil
	}
	h, _ := newTestHost(t, Options{Runtime: rt})
	peer := startTestHost(t, h)
	peer.hello(t, "req-hello", protocol.Version, 0, nil, 0)

	peer.sendCommand(t, "req-create", protocol.CmdSessionCreate,
		protocol.SessionCreatePayload{Model: "fake-model"}, 0)
	// The runtime emits its own created event and one event behind it. The
	// host forwards the events of a session in order, so the event behind it
	// marks the end of the frames the host queued for the created event.
	sess.emit(speech.Event{
		Type:    speech.EventSessionCreated,
		Payload: speech.SessionCreatedPayload{SampleRate: 16000},
	})
	sess.emit(speech.Event{
		Type: speech.EventTranscriptFinal,
		Payload: speech.Segment{
			SegmentID: 1, Revision: 1, StartSample: 0, EndSample: 1600, Text: "x",
		},
	})

	created := 0
	ack := ""
	behind := false
	deadline := time.After(5 * time.Second)
	for ack == "" || !behind {
		select {
		case frame, ok := <-peer.frames:
			if !ok {
				t.Fatal("the connection of the host ended")
			}
			if frame.Kind != ipc.KindJSON {
				continue
			}
			env, err := ipc.DecodeJSON(frame)
			if err != nil {
				t.Fatalf("the host sent an invalid envelope: %v", err)
			}
			switch env.Type {
			case string(speech.EventSessionCreated):
				created++
				if env.RequestID != "" {
					ack = env.RequestID
				}
			case string(speech.EventTranscriptFinal):
				behind = true
			}
		case <-deadline:
			t.Fatalf("the host did not answer the create in time: created=%d, ack=%q, behind=%v",
				created, ack, behind)
		}
	}
	if created != 1 {
		t.Fatalf("the host delivered %d created events for one session.create, want 1", created)
	}
	if ack != "req-create" {
		t.Fatalf("the created event carries the request id %q, want %q", ack, "req-create")
	}
}

// TestTheAudioIsRoutedToItsSession checks that an audio frame reaches the
// session that it names.
func TestTheAudioIsRoutedToItsSession(t *testing.T) {
	sess := newFakeSession()
	rt := newFakeRuntime()
	rt.newSession = func(context.Context, speech.SessionConfig) (speech.Session, error) {
		return sess, nil
	}
	h, _ := newTestHost(t, Options{Runtime: rt})
	peer := startTestHost(t, h)
	peer.hello(t, "req-hello", protocol.Version, 0, nil, 0)

	peer.sendCommand(t, "req-create", protocol.CmdSessionCreate,
		protocol.SessionCreatePayload{Model: "fake-model"}, 0)
	created := peer.nextEnvelopeOfType(t, string(speech.EventSessionCreated))

	uuid, ok := parseUUID(created.SessionID)
	if !ok {
		t.Fatalf("the session id %q is not a UUID", created.SessionID)
	}

	pcm := make([]byte, 320)
	for i := range pcm {
		pcm[i] = byte(i)
	}
	if err := peer.client.SendAudio(ipc.AudioFrame{
		SessionID:   uuid,
		Seq:         1,
		StartSample: 0,
		PCM:         pcm,
	}); err != nil {
		t.Fatalf("the audio frame could not be sent: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for sess.feedCount() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the audio frame did not reach the session")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := sess.feedCount(); got != 1 {
		t.Fatalf("the session received %d frames, want 1", got)
	}
}

// TestTheAudioOfAWrongOffsetCancelsTheSession checks that a session whose
// audio has a gap is canceled.
func TestTheAudioOfAWrongOffsetCancelsTheSession(t *testing.T) {
	sess := newFakeSession()
	rt := newFakeRuntime()
	rt.newSession = func(context.Context, speech.SessionConfig) (speech.Session, error) {
		return sess, nil
	}
	h, _ := newTestHost(t, Options{Runtime: rt})
	peer := startTestHost(t, h)
	peer.hello(t, "req-hello", protocol.Version, 0, nil, 0)

	peer.sendCommand(t, "req-create", protocol.CmdSessionCreate,
		protocol.SessionCreatePayload{Model: "fake-model"}, 0)
	created := peer.nextEnvelopeOfType(t, string(speech.EventSessionCreated))
	uuid, _ := parseUUID(created.SessionID)

	// The frame starts at the sample 100, but the session expects the
	// sample 0.
	if err := peer.client.SendAudio(ipc.AudioFrame{
		SessionID:   uuid,
		Seq:         1,
		StartSample: 100,
		PCM:         make([]byte, 320),
	}); err != nil {
		t.Fatalf("the audio frame could not be sent: %v", err)
	}

	errorEvent := peer.nextEnvelopeOfType(t, string(speech.EventError))
	var payload speech.ErrorPayload
	if err := errorEvent.DecodePayload(&payload); err != nil {
		t.Fatalf("the error event cannot be decoded: %v", err)
	}
	if payload.Error.Code != speech.CodeInvalidArgument {
		t.Fatalf("the host reported the code %q, want %q", payload.Error.Code, speech.CodeInvalidArgument)
	}
	if !sess.wasCanceled() {
		t.Fatal("the host did not cancel the session")
	}
}

// TestTheShutdownEndsTheConnection checks that a shutdown command ends the
// connection in an orderly way.
func TestTheShutdownEndsTheConnection(t *testing.T) {
	h, _ := newTestHost(t, Options{})
	peer := startTestHost(t, h)
	peer.hello(t, "req-hello", protocol.Version, 0, nil, 0)

	peer.sendCommand(t, "req-shutdown", protocol.CmdShutdown, nil, 0)
	response := peer.nextEnvelopeWithRequestID(t, "req-shutdown")
	if response.Type != protocol.TypeResponse {
		t.Fatalf("the host answered the shutdown with %q, want a response", response.Type)
	}
	if err := peer.waitError(t); err != nil {
		t.Fatalf("the host ended the connection with the error %v, want a clean end", err)
	}
}

// TestTheHostNeedsARuntime checks that a host without a runtime is refused.
func TestTheHostNeedsARuntime(t *testing.T) {
	if _, err := New(Options{}); err == nil {
		t.Fatal("the host was created without a runtime")
	} else if code := speech.CodeOf(err); code != speech.CodeInvalidArgument {
		t.Fatalf("the host refused the missing runtime with the code %q, want %q",
			code, speech.CodeInvalidArgument)
	}
}

// TestTheCapabilitiesAreAnswered checks that the capability commands of the
// peer are answered from the runtime.
func TestTheCapabilitiesAreAnswered(t *testing.T) {
	h, _ := newTestHost(t, Options{})
	peer := startTestHost(t, h)
	peer.hello(t, "req-hello", protocol.Version, 0, nil, 0)

	peer.sendCommand(t, "req-caps", protocol.CmdRuntimeCapabilities, nil, 0)
	response := peer.nextEnvelopeWithRequestID(t, "req-caps")
	if response.Type != protocol.TypeResponse {
		t.Fatalf("the host answered the capabilities with %q, want a response", response.Type)
	}
	var payload protocol.ResponsePayload
	if err := response.DecodePayload(&payload); err != nil {
		t.Fatalf("the result cannot be decoded: %v", err)
	}
	if !strings.Contains(string(payload.Result), "fake-model") {
		t.Fatalf("the capabilities of the host are %s, want the model of the runtime", payload.Result)
	}
}

// nextEnvelopeWithRequestID returns the next envelope that carries the given
// request id.
func (p *testPeer) nextEnvelopeWithRequestID(t *testing.T, requestID string) protocol.Envelope {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case frame, ok := <-p.frames:
			if !ok {
				t.Fatalf("the connection of the host ended before the answer of %q", requestID)
			}
			if frame.Kind != ipc.KindJSON {
				continue
			}
			env, err := ipc.DecodeJSON(frame)
			if err != nil {
				t.Fatalf("the host sent an invalid envelope: %v", err)
			}
			if env.RequestID == requestID {
				return env
			}
		case <-deadline:
			t.Fatalf("the host did not answer the request %q in time", requestID)
			return protocol.Envelope{}
		}
	}
}

// expectNoEnvelopeWithRequestID checks that the host does not answer the
// request with the given id.
func (p *testPeer) expectNoEnvelopeWithRequestID(t *testing.T, requestID string, wait time.Duration) {
	t.Helper()
	deadline := time.After(wait)
	for {
		select {
		case frame, ok := <-p.frames:
			if !ok {
				return
			}
			if frame.Kind != ipc.KindJSON {
				continue
			}
			env, err := ipc.DecodeJSON(frame)
			if err != nil {
				t.Fatalf("the host sent an invalid envelope: %v", err)
			}
			if env.RequestID == requestID {
				t.Fatalf("the host answered the request %q with %q, want no answer",
					requestID, env.Type)
			}
		case <-deadline:
			return
		}
	}
}

// TestTheConnectionLeaksNoGoroutine checks that the worker releases the
// goroutines of a connection when the connection ends.
func TestTheConnectionLeaksNoGoroutine(t *testing.T) {
	before := runtime.NumGoroutine()

	sess := newFakeSession()
	rt := newFakeRuntime()
	rt.newSession = func(context.Context, speech.SessionConfig) (speech.Session, error) {
		return sess, nil
	}
	h, _ := newTestHost(t, Options{Runtime: rt})
	peer := startTestHost(t, h)
	peer.hello(t, "req-hello", protocol.Version, 0, nil, 0)
	peer.sendCommand(t, "req-create", protocol.CmdSessionCreate,
		protocol.SessionCreatePayload{Model: "fake-model"}, 0)
	peer.nextEnvelopeOfType(t, string(speech.EventSessionCreated))

	if err := peer.client.Close(); err != nil {
		t.Fatalf("the connection of the peer cannot be closed: %v", err)
	}
	if err := peer.waitError(t); err != nil {
		t.Fatalf("the host ended the connection with the error %v, want a clean end", err)
	}

	deadline := time.Now().Add(10 * time.Second)
	for runtime.NumGoroutine() > before+1 {
		if time.Now().After(deadline) {
			buf := make([]byte, 1<<16)
			buf = buf[:runtime.Stack(buf, true)]
			t.Fatalf("the worker leaked a goroutine, want at most one more than %d:\n%s", before, buf)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestAudioAdmissionRequiresExplicitNegotiation(t *testing.T) {
	h, _ := newTestHost(t, Options{})
	for _, tc := range []struct {
		name    string
		offered []string
		want    bool
	}{
		{"new peer", []string{protocol.AudioAdmission}, true},
		{"old peer", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			peer := startTestHost(t, h)
			ack := peer.hello(t, "hello", protocol.Version, 0, tc.offered, 1)
			var payload protocol.HelloAckPayload
			if err := ack.DecodePayload(&payload); err != nil {
				t.Fatal(err)
			}
			got := false
			for _, capability := range payload.Capabilities {
				if capability == protocol.AudioAdmission {
					got = true
				}
			}
			if got != tc.want {
				t.Fatalf("admission negotiated = %v, want %v; capabilities %v", got, tc.want, payload.Capabilities)
			}
		})
	}
}

func TestAdmissionOfferPreservesLegacyCapabilities(t *testing.T) {
	h, _ := newTestHost(t, Options{Capabilities: []string{"asr", "synthetic"}})
	for _, tc := range []struct {
		name       string
		offered    []string
		generation uint64
		want       []string
	}{
		{"legacy", nil, 1, []string{"asr", "synthetic"}},
		{"admission offer", []string{protocol.AudioAdmission}, 1, []string{"asr", "synthetic", protocol.AudioAdmission}},
		{"zero generation", []string{protocol.AudioAdmission}, 0, []string{"asr", "synthetic"}},
		{"explicit ordinary subset", []string{"asr", protocol.AudioAdmission}, 1, []string{"asr", "synthetic", protocol.AudioAdmission}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			peer := startTestHost(t, h)
			ack := peer.hello(t, "hello", protocol.Version, 0, tc.offered, tc.generation)
			var payload protocol.HelloAckPayload
			if err := ack.DecodePayload(&payload); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(payload.Capabilities, tc.want) {
				t.Fatalf("capabilities = %v, want %v", payload.Capabilities, tc.want)
			}
		})
	}
}

func TestAudioAdmissionDuplicateAndConflict(t *testing.T) {
	sess := newFakeSession()
	rt := newFakeRuntime()
	rt.newSession = func(context.Context, speech.SessionConfig) (speech.Session, error) { return sess, nil }
	h, _ := newTestHost(t, Options{Runtime: rt})
	peer := startTestHost(t, h)
	peer.hello(t, "hello", protocol.Version, 0, []string{protocol.AudioAdmission}, 3)
	peer.sendCommand(t, "create", protocol.CmdSessionCreate, protocol.SessionCreatePayload{Model: "fake"}, 3)
	created := peer.nextEnvelopeOfType(t, string(speech.EventSessionCreated))
	id, ok := parseUUID(created.SessionID)
	if !ok {
		t.Fatal("invalid session ID")
	}
	frame := ipc.AudioFrame{SessionID: id, Seq: 1, PCM: []byte{1, 2}}
	for i := 0; i < 2; i++ {
		if err := peer.client.SendAudio(frame); err != nil {
			t.Fatal(err)
		}
		ack := peer.nextEnvelopeOfType(t, protocol.AudioAdmission)
		result, err := ack.DecodeAudioAdmission()
		if err != nil || result.Error != nil || result.AcceptedSamples != 1 {
			t.Fatalf("admission: %+v %v", result, err)
		}
	}
	if got := sess.feedCount(); got != 1 {
		t.Fatalf("duplicate fed %d times", got)
	}
	frame.PCM = []byte{3, 4}
	if err := peer.client.SendAudio(frame); err != nil {
		t.Fatal(err)
	}
	ack := peer.nextEnvelopeOfType(t, protocol.AudioAdmission)
	result, err := ack.DecodeAudioAdmission()
	if err != nil || result.Error == nil || result.AcceptedSamples != 1 {
		t.Fatalf("conflict: %+v %v", result, err)
	}
}

func TestAudioAdmissionReportsRuntimeRejection(t *testing.T) {
	release := make(chan struct{})
	close(release)
	sess := &gatedAudioSession{fakeSession: newFakeSession(), release: release, feedErr: speech.NewError(speech.CodeBackpressure, "full")}
	rt := newFakeRuntime()
	rt.newSession = func(context.Context, speech.SessionConfig) (speech.Session, error) { return sess, nil }
	h, _ := newTestHost(t, Options{Runtime: rt, Capabilities: []string{"asr"}})
	peer := startTestHost(t, h)
	peer.hello(t, "hello", protocol.Version, 0, []string{protocol.AudioAdmission}, 4)
	peer.sendCommand(t, "create", protocol.CmdSessionCreate, protocol.SessionCreatePayload{Model: "fake"}, 4)
	created := peer.nextEnvelopeOfType(t, string(speech.EventSessionCreated))
	id, ok := parseUUID(created.SessionID)
	if !ok {
		t.Fatal("invalid session ID")
	}
	if err := peer.client.SendAudio(ipc.AudioFrame{SessionID: id, Seq: 1, PCM: []byte{1, 2}}); err != nil {
		t.Fatal(err)
	}
	ack := peer.nextEnvelope(t)
	if ack.Type != protocol.AudioAdmission {
		t.Fatalf("first response = %s, want admission", ack.Type)
	}
	result, err := ack.DecodeAudioAdmission()
	if err != nil || result.Error == nil || result.Error.Code != speech.CodeBackpressure || result.AcceptedSamples != 0 {
		t.Fatalf("rejection: %+v %v", result, err)
	}
	terminal := peer.nextEnvelopeOfType(t, string(speech.EventError))
	if terminal.Seq != 2 {
		t.Fatalf("terminal event seq = %d", terminal.Seq)
	}
}

func TestSyntheticMarkerSurvivesCapabilityFiltering(t *testing.T) {
	got := negotiateCapabilities([]string{"asr", "vad", "synthetic"}, []string{"asr"})
	if !reflect.DeepEqual(got, []string{"asr", "synthetic"}) {
		t.Fatalf("negotiated = %v", got)
	}
}
