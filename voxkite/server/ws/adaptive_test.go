package ws

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// This file covers the product surface of the adaptive slicing state machine
// of Voxkite-design/docs/SCHEDULER.md: the overload state refuses new
// sessions and new audio, the realtime endpoint reports the refusal as an
// error and ends the session, and the refusal is never silent.
//
// The runtime of the tests stands for the embedded runtime: it refuses a
// session with BACKPRESSURE when the adaptive state machine is overloaded and
// it refuses the audio of an overloaded session with the same code.

// overloadedRuntime refuses every session with BACKPRESSURE, the way the
// embedded runtime refuses a session while the adaptive state machine is in
// the overload state.
type overloadedRuntime struct {
	speech.Runtime
}

// NewSession refuses the session with a retryable backpressure error.
func (r *overloadedRuntime) NewSession(context.Context, speech.SessionConfig) (speech.Session, error) {
	return nil, speech.NewError(speech.CodeBackpressure, "adaptive capacity is overloaded")
}

// overloadConnection opens a realtime connection against a runtime that
// refuses every session.
func overloadConnection(t *testing.T, timeout time.Duration) (*websocket.Conn, context.Context, func()) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err == nil {
			serveRealtimeSession(r.Context(), c, RealtimeSessionOptions{Runtime: &overloadedRuntime{}, WriteTimeout: timeout})
		}
	}))
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		cancel()
		server.Close()
		t.Fatal(err)
	}
	return c, ctx, func() { _ = c.CloseNow(); cancel(); server.Close() }
}

// TestTheRealtimeSessionRefusesANewSessionWhenTheRuntimeIsOverloaded checks
// that the overload state refuses a new session: the client receives the
// backpressure error of the contract and the endpoint closes the connection.
func TestTheRealtimeSessionRefusesANewSessionWhenTheRuntimeIsOverloaded(t *testing.T) {
	c, ctx, done := overloadConnection(t, time.Second)
	defer done()
	if err := c.Write(ctx, websocket.MessageText, []byte(`{"v":1,"type":"session.create","request_id":"create","payload":{"model":"m"}}`)); err != nil {
		t.Fatal(err)
	}
	_, b, err := c.Read(ctx)
	if err != nil {
		t.Fatalf("the refusal was not delivered: %v", err)
	}
	var answer struct {
		Error speech.ErrorBody `json:"error"`
	}
	if err := json.Unmarshal(b, &answer); err != nil {
		t.Fatalf("the refusal is not an error envelope: %s (%v)", b, err)
	}
	if answer.Error.Code != speech.CodeBackpressure {
		t.Fatalf("the code is %q, want %q", answer.Error.Code, speech.CodeBackpressure)
	}
	if !answer.Error.Retryable {
		t.Fatal("the refusal is not retryable")
	}
	if answer.Error.RequestID != "create" {
		t.Fatalf("the request id is %q, want create", answer.Error.RequestID)
	}
	if strings.Contains(string(b), "overloaded") {
		t.Fatalf("the answer holds the detail of the runtime: %s", b)
	}
	// The endpoint ends the session: the connection is closed with the
	// close frame of a normal closure, not with an abrupt disconnect.
	_, _, err = c.Read(ctx)
	if err == nil {
		t.Fatal("the connection was not closed")
	}
	if status := websocket.CloseStatus(err); status != websocket.StatusNormalClosure {
		t.Fatalf("the close status is %d, want %d", status, websocket.StatusNormalClosure)
	}
}

// TestTheRealtimeSessionEndsTheSessionWhenTheRuntimeRefusesTheAudio checks
// that the overload state refuses new audio of a running session: the client
// receives one terminal error and the session ends.
func TestTheRealtimeSessionEndsTheSessionWhenTheRuntimeRefusesTheAudio(t *testing.T) {
	s := &testSession{events: make(chan speech.Event, 4), frames: make(chan speech.AudioFrame, 2), closed: make(chan struct{}), canceled: make(chan struct{}, 1)}
	s.feedHook = func(context.Context, speech.AudioFrame) error {
		return speech.NewError(speech.CodeBackpressure, "adaptive capacity is overloaded")
	}
	c, ctx, done := testConnection(t, s, time.Second)
	defer done()
	testCreate(t, c, ctx)
	if err := c.Write(ctx, websocket.MessageBinary, make([]byte, 320)); err != nil {
		t.Fatal(err)
	}
	envelope := readEnvelope(t, c, ctx)
	payload, ok := envelope["payload"].(map[string]any)
	if !ok {
		t.Fatalf("payload: %v", envelope)
	}
	failure, ok := payload["error"].(map[string]any)
	if !ok {
		t.Fatalf("error: %v", envelope)
	}
	if failure["code"] != string(speech.CodeBackpressure) {
		t.Fatalf("the code is %v, want %s", failure["code"], speech.CodeBackpressure)
	}
	if failure["retryable"] != true {
		t.Fatalf("the refusal is not retryable: %v", failure)
	}
	if payload["terminal"] != true {
		t.Fatalf("the refusal is not terminal: %v", envelope)
	}
	// The session ends with the refusal: the connection is closed with the
	// close frame of a normal closure.
	_, _, err := c.Read(ctx)
	if err == nil {
		t.Fatal("the connection was not closed")
	}
	if status := websocket.CloseStatus(err); status != websocket.StatusNormalClosure {
		t.Fatalf("the close status is %d, want %d", status, websocket.StatusNormalClosure)
	}
	select {
	case <-s.canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("the session was not canceled")
	}
}
