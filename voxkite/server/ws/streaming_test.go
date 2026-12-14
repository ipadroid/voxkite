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
	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// streamingRuntime records the configuration of the session it opens.
type streamingRuntime struct {
	speech.Runtime
	session *testSession
	config  speech.SessionConfig
}

func (r *streamingRuntime) NewSession(_ context.Context, cfg speech.SessionConfig) (speech.Session, error) {
	r.config = cfg
	r.session.events <- speech.Event{Type: speech.EventSessionCreated, SessionID: "3f79acbc-1d79-4d5b-9778-3f1e4f566e11", Seq: 1, Payload: speech.SessionCreatedPayload{Streaming: speech.StreamingTrue, Segmentation: speech.SegmentationNative, SampleRate: 16000}}
	return r.session, nil
}

// unsupportedRuntime refuses every session.
type unsupportedRuntime struct {
	speech.Runtime
}

func (unsupportedRuntime) NewSession(context.Context, speech.SessionConfig) (speech.Session, error) {
	return nil, speech.ErrUnsupported
}

// streamingConnection opens a realtime connection whose runtime records the
// configuration of the session.
func streamingConnection(t *testing.T, s *testSession, runtime speech.Runtime) (*websocket.Conn, context.Context, func()) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err == nil {
			serveRealtimeSession(r.Context(), c, RealtimeSessionOptions{Runtime: runtime, WriteTimeout: time.Second})
		}
	}))
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	return c, ctx, func() { _ = c.CloseNow(); cancel(); server.Close() }
}

// streamingPayload builds the payload of a session create command.
func streamingPayload(t *testing.T, streaming string) []byte {
	t.Helper()
	payload := map[string]any{"model": "m"}
	if streaming != "" {
		payload["streaming"] = streaming
	}
	b, err := json.Marshal(map[string]any{"v": 1, "type": "session.create", "request_id": "create", "payload": payload})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestTheRealtimeStreamingSelectorIsOptional(t *testing.T) {
	for _, tc := range []struct {
		payload   string
		streaming speech.Streaming
		code      speech.Code
	}{
		{payload: `{"model":"m"}`},
		{payload: `{"model":"m","streaming":"true_streaming"}`, streaming: speech.StreamingTrue},
		{payload: `{"model":"m","streaming":"offline"}`},
		{payload: `{"model":"m","streaming":"simulated_streaming"}`},
		{payload: `{"model":"m","streaming":"telepathy"}`, code: speech.CodeInvalidArgument},
	} {
		e := protocol.Envelope{Type: protocol.CmdSessionCreate, Payload: []byte(tc.payload)}
		cfg, err := realtimeSessionConfig(e)
		if speech.CodeOf(err) != tc.code {
			t.Fatalf("%s: %v", tc.payload, err)
		}
		if err != nil {
			continue
		}
		if cfg.Streaming != tc.streaming {
			t.Fatalf("%s: streaming = %q, want %q", tc.payload, cfg.Streaming, tc.streaming)
		}
	}
}

func TestTheRealtimeSessionAsksForTheSelectedPipeline(t *testing.T) {
	s := &testSession{events: make(chan speech.Event, 4), frames: make(chan speech.AudioFrame, 2), closed: make(chan struct{}), canceled: make(chan struct{}, 1)}
	runtime := &streamingRuntime{session: s}
	c, ctx, done := streamingConnection(t, s, runtime)
	defer done()
	if err := c.Write(ctx, websocket.MessageText, streamingPayload(t, "true_streaming")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.Read(ctx); err != nil {
		t.Fatal(err)
	}
	if runtime.config.Streaming != speech.StreamingTrue {
		t.Fatalf("streaming = %q, want %q", runtime.config.Streaming, speech.StreamingTrue)
	}
}

func TestTheRealtimeSessionKeepsTheOfflinePipelineWithoutTheSelector(t *testing.T) {
	s := &testSession{events: make(chan speech.Event, 4), frames: make(chan speech.AudioFrame, 2), closed: make(chan struct{}), canceled: make(chan struct{}, 1)}
	runtime := &streamingRuntime{session: s}
	c, ctx, done := streamingConnection(t, s, runtime)
	defer done()
	if err := c.Write(ctx, websocket.MessageText, streamingPayload(t, "")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.Read(ctx); err != nil {
		t.Fatal(err)
	}
	if runtime.config.Streaming != "" {
		t.Fatalf("streaming = %q, want an empty value", runtime.config.Streaming)
	}
}

func TestTheRealtimeSessionDeliversThePartialsInOrder(t *testing.T) {
	s := &testSession{events: make(chan speech.Event, 8), frames: make(chan speech.AudioFrame, 2), closed: make(chan struct{}), canceled: make(chan struct{}, 1)}
	runtime := &streamingRuntime{session: s}
	c, ctx, done := streamingConnection(t, s, runtime)
	defer done()
	if err := c.Write(ctx, websocket.MessageText, streamingPayload(t, "true_streaming")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.Read(ctx); err != nil {
		t.Fatal(err)
	}
	s.events <- speech.Event{Type: speech.EventTranscriptPartial, SessionID: "3f79acbc-1d79-4d5b-9778-3f1e4f566e11", Seq: 2, Payload: speech.Segment{SegmentID: 1, Revision: 1, Text: "hel"}}
	s.events <- speech.Event{Type: speech.EventTranscriptPartial, SessionID: "3f79acbc-1d79-4d5b-9778-3f1e4f566e11", Seq: 3, Payload: speech.Segment{SegmentID: 1, Revision: 2, Text: "hello"}}
	s.events <- speech.Event{Type: speech.EventTranscriptFinal, SessionID: "3f79acbc-1d79-4d5b-9778-3f1e4f566e11", Seq: 4, Payload: speech.Segment{SegmentID: 1, Revision: 3, Text: "hello world"}}

	want := []string{"transcript.partial", "transcript.partial", "transcript.final"}
	for _, typ := range want {
		v := readEnvelope(t, c, ctx)
		if v["type"] != typ {
			t.Fatalf("event = %v, want the type %q", v, typ)
		}
	}
}

func TestTheRealtimeSessionReportsTheUnsupportedStreaming(t *testing.T) {
	s := &testSession{events: make(chan speech.Event, 4), frames: make(chan speech.AudioFrame, 2), closed: make(chan struct{}), canceled: make(chan struct{}, 1)}
	c, ctx, done := streamingConnection(t, s, unsupportedRuntime{})
	defer done()
	if err := c.Write(ctx, websocket.MessageText, streamingPayload(t, "true_streaming")); err != nil {
		t.Fatal(err)
	}
	_, b, err := c.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	e, ok := v["error"].(map[string]any)
	if !ok || e["code"] != "UNSUPPORTED" {
		t.Fatalf("event: %v", v)
	}
}
