package regression

// This file holds the session cases of the real voice regression suite: the
// terminal event of a finished session, the order of the events of a
// realtime session and the release of the resources of a canceled session.
//
// The cases assert the structure of the result and never the exact wording
// of the model: a real model is not deterministic and its wording is not a
// contract.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/middleware"
	"github.com/ipadroid/voxkite/server/ws"
)

// TestRealVoiceSessionFinish runs a real session over real audio and
// checks its terminal event.
//
// The case asserts that the session ends with a completed transcript, that
// the segments are numbered in order and that the event stream carries the
// creation first and the completion last.
func TestRealVoiceSessionFinish(t *testing.T) {
	fixturesRoot(t)
	rt := realRuntime(t)
	entry := fixture(t, "sensevoice-zh")
	_, pcm := readFixture(t, fixtureFile(t, entry))

	ctx, cancel := context.WithTimeout(context.Background(), maxRealtimeDuration)
	defer cancel()
	sess, err := rt.NewSession(ctx, speech.SessionConfig{
		Model:    asrModelID,
		Language: "auto",
		Format:   speech.FormatPCM16Mono16k,
	})
	if err != nil {
		if isUnsupported(err) {
			t.Skipf("the build carries no native runtime: %v", err)
		}
		t.Fatalf("the session cannot be opened: %v", err)
	}
	log := collectEvents(sess.Events())
	feedPCM(t, sess, pcm)

	finishCtx, finishCancel := context.WithTimeout(context.Background(), maxFinishDuration)
	defer finishCancel()
	start := time.Now()
	transcript, err := sess.Finish(finishCtx)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("the session cannot be finished: %v", err)
	}
	if elapsed > maxFinishDuration {
		t.Errorf("the session finished in %v, the bound is %v", elapsed, maxFinishDuration)
	}
	if strings.TrimSpace(transcript.RawText) == "" {
		t.Fatal("the finished session carries no text")
	}
	if len(transcript.Segments) == 0 {
		t.Fatal("the finished session carries no segment")
	}
	previous := 0
	for i, segment := range transcript.Segments {
		if segment.SegmentID <= previous {
			t.Errorf("the segment %d has the identifier %d, the previous one has %d", i, segment.SegmentID, previous)
		}
		previous = segment.SegmentID
		if segment.EndSample <= segment.StartSample {
			t.Errorf("the segment %d ends at the sample %d and starts at %d", i, segment.EndSample, segment.StartSample)
		}
	}
	log.wait(t)
	events := log.list()
	assertEventOrder(t, events, speech.EventSessionCompleted)
	if len(events) > 0 && events[0].Type != speech.EventSessionCreated {
		t.Errorf("the first event is %q, want %q", events[0].Type, speech.EventSessionCreated)
	}
	t.Logf("the session finishes in %v with the text %q in %d segment(s)", elapsed, transcript.RawText, len(transcript.Segments))
	if entry.Reference != nil {
		t.Logf("the session transcript has the character error rate %v against the published reference", characterErrorRate(entry.Reference.Text, transcript.RawText))
	}
}

// TestRealVoiceRealtimeEventOrder runs a realtime session over real audio
// and checks the order of its events.
//
// The case asserts that the creation comes first, that the completion comes
// last, that no error event is delivered and that the transcript of the
// completion carries text.
func TestRealVoiceRealtimeEventOrder(t *testing.T) {
	fixturesRoot(t)
	rt := realRuntime(t)
	entry := fixture(t, "sensevoice-zh")
	_, pcm := readFixture(t, fixtureFile(t, entry))

	lifecycle, stop := context.WithCancel(context.Background())
	defer stop()
	server := httptest.NewServer(ws.RealtimeHandler(ws.RealtimeOptions{
		Auth:      realtimeAuth,
		Origins:   middleware.NewOriginPolicy(middleware.OriginOptions{AllowedOrigins: []string{"https://allowed.example"}}),
		Session:   ws.RealtimeSessionOptions{Runtime: rt},
		Lifecycle: lifecycle,
	}))
	defer server.Close()

	ctx, cancel := context.WithTimeout(context.Background(), maxRealtimeDuration)
	defer cancel()
	header := http.Header{"Authorization": []string{"Bearer regression"}}
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/v1/realtime",
		&websocket.DialOptions{Subprotocols: []string{ws.Subprotocol}, HTTPHeader: header})
	if err != nil {
		t.Fatalf("the realtime connection cannot be opened: %v", err)
	}
	defer conn.CloseNow()

	create, err := json.Marshal(map[string]any{
		"v":          protocol.Version,
		"type":       protocol.CmdSessionCreate,
		"request_id": "create",
		"payload":    map[string]any{"model": asrModelID},
	})
	if err != nil {
		t.Fatalf("the create command cannot be encoded: %v", err)
	}
	if err := conn.Write(ctx, websocket.MessageText, create); err != nil {
		t.Fatalf("the create command cannot be sent: %v", err)
	}
	first, err := readEnvelope(conn, ctx)
	if err != nil {
		t.Fatalf("the first event cannot be read: %v", err)
	}
	if first.Type != string(speech.EventSessionCreated) {
		t.Fatalf("the first event is %q, want %q", first.Type, speech.EventSessionCreated)
	}
	for offset := 0; offset < len(pcm); offset += frameBytes {
		end := offset + frameBytes
		if end > len(pcm) {
			end = len(pcm)
		}
		if err := conn.Write(ctx, websocket.MessageBinary, pcm[offset:end]); err != nil {
			t.Fatalf("the audio frame at the sample %d cannot be sent: %v", offset/2, err)
		}
	}
	finish, err := json.Marshal(map[string]any{
		"v":          protocol.Version,
		"type":       protocol.CmdSessionFinish,
		"request_id": "finish",
	})
	if err != nil {
		t.Fatalf("the finish command cannot be encoded: %v", err)
	}
	if err := conn.Write(ctx, websocket.MessageText, finish); err != nil {
		t.Fatalf("the finish command cannot be sent: %v", err)
	}

	var events []protocol.Envelope
	events = append(events, first)
	for {
		envelope, err := readEnvelope(conn, ctx)
		if err != nil {
			t.Fatalf("the events of the realtime session cannot be read: %v", err)
		}
		events = append(events, envelope)
		if envelope.Type == string(speech.EventSessionCompleted) || envelope.Type == string(speech.EventSessionCanceled) {
			break
		}
	}
	if events[len(events)-1].Type != string(speech.EventSessionCompleted) {
		t.Fatalf("the last event is %q, want %q", events[len(events)-1].Type, speech.EventSessionCompleted)
	}
	previous := uint64(0)
	for i, envelope := range events {
		if envelope.Type == string(speech.EventError) {
			t.Errorf("the event %d is an error event: %s", i, envelope.Payload)
		}
		if envelope.Seq <= previous {
			t.Errorf("the event %d has the sequence %d, the previous one has %d", i, envelope.Seq, previous)
		}
		previous = envelope.Seq
	}
	var transcript speech.Transcript
	if err := json.Unmarshal(events[len(events)-1].Payload, &transcript); err != nil {
		t.Fatalf("the transcript of the completion cannot be decoded: %v", err)
	}
	if strings.TrimSpace(transcript.RawText) == "" {
		t.Fatal("the realtime session carries no text")
	}
	t.Logf("the realtime session delivers %d event(s) and the text %q", len(events), transcript.RawText)
}

// TestRealVoiceCancelReleasesResources cancels a session that carries real
// audio and checks that its resources come back.
//
// The case asserts that the session ends with a cancellation and that the
// budget of the runtime holds no lease and no byte of the canceled session
// any more.
func TestRealVoiceCancelReleasesResources(t *testing.T) {
	fixturesRoot(t)
	rt := realRuntime(t)
	entry := fixture(t, "sensevoice-zh")
	_, pcm := readFixture(t, fixtureFile(t, entry))

	before := rt.BudgetSnapshot()
	ctx, cancel := context.WithTimeout(context.Background(), maxRealtimeDuration)
	defer cancel()
	sess, err := rt.NewSession(ctx, speech.SessionConfig{
		Model:    asrModelID,
		Language: "auto",
		Format:   speech.FormatPCM16Mono16k,
	})
	if err != nil {
		if isUnsupported(err) {
			t.Skipf("the build carries no native runtime: %v", err)
		}
		t.Fatalf("the session cannot be opened: %v", err)
	}
	log := collectEvents(sess.Events())
	feedPCM(t, sess, pcm[:frameBytes*2])
	if err := sess.Cancel(); err != nil {
		t.Fatalf("the session cannot be canceled: %v", err)
	}
	log.wait(t)
	events := log.list()
	if len(events) == 0 {
		t.Fatal("the canceled session carries no event")
	}
	if events[len(events)-1].Type != speech.EventSessionCanceled {
		t.Errorf("the last event is %q, want %q", events[len(events)-1].Type, speech.EventSessionCanceled)
	}
	for i, event := range events {
		if event.Type == speech.EventError {
			t.Errorf("the event %d is an error event: %+v", i, event.Payload)
		}
	}
	if err := sess.Close(); err != nil {
		t.Fatalf("the canceled session cannot be closed: %v", err)
	}
	after := rt.BudgetSnapshot()
	if after.ActiveLeases != before.ActiveLeases {
		t.Errorf("the runtime holds %d lease(s), it held %d before the session", after.ActiveLeases, before.ActiveLeases)
	}
	if after.UsedBytes > before.UsedBytes {
		t.Errorf("the runtime holds %d byte(s), it held %d before the session", after.UsedBytes, before.UsedBytes)
	}
	t.Logf("the canceled session leaves %d lease(s) and %d byte(s) in the budget", after.ActiveLeases, after.UsedBytes)
}

// TestRealVoiceLongSessionDoesNotDropSamples runs a long session over the
// long fixture of the machine and checks that no sample is lost.
//
// The case asserts that the session admits every sample it is given and
// that it ends with a terminal event. It asserts nothing about the content
// of the transcript: the spoken content of the fixture is not documented on
// this machine.
func TestRealVoiceLongSessionDoesNotDropSamples(t *testing.T) {
	fixturesRoot(t)
	rt := realRuntime(t)
	entry := fixture(t, "silero-vad-60s")
	_, pcm := readFixture(t, fixtureFile(t, entry))

	ctx, cancel := context.WithTimeout(context.Background(), maxRealtimeDuration)
	defer cancel()
	sess, err := rt.NewSession(ctx, speech.SessionConfig{
		Model:    asrModelID,
		Language: "auto",
		Format:   speech.FormatPCM16Mono16k,
	})
	if err != nil {
		if isUnsupported(err) {
			t.Skipf("the build carries no native runtime: %v", err)
		}
		t.Fatalf("the session cannot be opened: %v", err)
	}
	log := collectEvents(sess.Events())
	feedPCM(t, sess, pcm)

	finishCtx, finishCancel := context.WithTimeout(context.Background(), maxFinishDuration)
	defer finishCancel()
	start := time.Now()
	transcript, err := sess.Finish(finishCtx)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("the session cannot be finished: %v", err)
	}
	if elapsed > maxFinishDuration {
		t.Errorf("the session finished in %v, the bound is %v", elapsed, maxFinishDuration)
	}
	log.wait(t)
	events := log.list()
	assertEventOrder(t, events, speech.EventSessionCompleted)
	admitted := int64(0)
	for _, event := range events {
		if payload, ok := event.Payload.(speech.AudioAcceptedPayload); ok && payload.AcceptedSamples > admitted {
			admitted = payload.AcceptedSamples
		}
	}
	// The audio.accepted event is a coalesced progress counter: the session
	// reports it every second of audio, so the last report may lag behind
	// the admission by that interval. A lag beyond it would mean that the
	// session lost audio.
	given := int64(len(pcm) / 2)
	if admitted > given {
		t.Errorf("the session reported %d admitted sample(s), it was given %d", admitted, given)
	}
	if given-admitted > acceptedReportInterval {
		t.Errorf("the session reported %d admitted sample(s), it was given %d: the lag is beyond the reporting interval of %d", admitted, given, acceptedReportInterval)
	}
	t.Logf("the long session reports %d admitted sample(s) out of %d and finishes in %v with %d segment(s)", admitted, given, elapsed, len(transcript.Segments))
}

// realtimeAuth authenticates the realtime client of the suite.
func realtimeAuth(_ context.Context, _ string) (middleware.Scopes, error) {
	return middleware.NewScopes(middleware.ScopeInference), nil
}

// readEnvelope reads one event of a realtime session.
func readEnvelope(conn *websocket.Conn, ctx context.Context) (protocol.Envelope, error) {
	_, data, err := conn.Read(ctx)
	if err != nil {
		return protocol.Envelope{}, err
	}
	var envelope protocol.Envelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return protocol.Envelope{}, err
	}
	return envelope, nil
}

// assertEventOrder checks the order of the events of a session.
//
// The events are numbered by the session and the terminal event closes the
// stream: the sequence grows and no error event is delivered.
func assertEventOrder(t *testing.T, events []speech.Event, terminal speech.EventType) {
	t.Helper()
	if len(events) == 0 {
		t.Fatal("the session carries no event")
	}
	previous := uint64(0)
	for i, event := range events {
		if event.Type == speech.EventError {
			t.Errorf("the event %d is an error event: %+v", i, event.Payload)
		}
		if event.Seq <= previous {
			t.Errorf("the event %d has the sequence %d, the previous one has %d", i, event.Seq, previous)
		}
		previous = event.Seq
	}
	last := events[len(events)-1].Type
	if last != terminal {
		t.Errorf("the last event is %q, want %q", last, terminal)
	}
	terminals := 0
	for _, event := range events {
		switch event.Type {
		case speech.EventSessionCompleted, speech.EventSessionCanceled:
			terminals++
		}
	}
	if terminals != 1 {
		t.Errorf("the session carries %d terminal event(s), want 1", terminals)
	}
}
