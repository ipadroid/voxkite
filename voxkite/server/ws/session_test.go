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

type testRuntime struct {
	speech.Runtime
	session *testSession
	id      string
}

func (r *testRuntime) NewSession(context.Context, speech.SessionConfig) (speech.Session, error) {
	id := r.id
	if id == "" {
		id = "3f79acbc-1d79-4d5b-9778-3f1e4f566e11"
	}
	r.session.events <- speech.Event{Type: speech.EventSessionCreated, SessionID: id, Seq: 1, Payload: speech.SessionCreatedPayload{Streaming: speech.StreamingOffline, Segmentation: speech.SegmentationCustom, SampleRate: 16000}}
	return r.session, nil
}

type testSession struct {
	events     chan speech.Event
	frames     chan speech.AudioFrame
	closed     chan struct{}
	canceled   chan struct{}
	feedHook   func(context.Context, speech.AudioFrame) error
	finishHook func(context.Context) (speech.Transcript, error)
	cancelHook func()
}

func (s *testSession) Events() <-chan speech.Event { return s.events }
func (s *testSession) Feed(ctx context.Context, f speech.AudioFrame) error {
	if s.feedHook != nil {
		return s.feedHook(ctx, f)
	}
	s.frames <- f
	return nil
}
func (s *testSession) Finish(ctx context.Context) (speech.Transcript, error) {
	if s.finishHook != nil {
		return s.finishHook(ctx)
	}
	s.events <- speech.Event{Type: speech.EventSessionCompleted, SessionID: "3f79acbc-1d79-4d5b-9778-3f1e4f566e11", Seq: 2, Payload: speech.Transcript{}}
	return speech.Transcript{}, nil
}
func (s *testSession) Cancel() error {
	if s.cancelHook != nil {
		s.cancelHook()
	}
	select {
	case s.canceled <- struct{}{}:
	default:
	}
	return nil
}
func (s *testSession) Close() error { close(s.closed); return nil }
func TestRealtimeFlow(t *testing.T) {
	s := &testSession{events: make(chan speech.Event, 4), frames: make(chan speech.AudioFrame, 2), closed: make(chan struct{}), canceled: make(chan struct{}, 1)}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, e := websocket.Accept(w, r, nil)
		if e != nil {
			return
		}
		serveRealtimeSession(r.Context(), c, RealtimeSessionOptions{Runtime: &testRuntime{session: s, id: "sess-1"}})
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	write := func(typ websocket.MessageType, b []byte) {
		t.Helper()
		if err := c.Write(ctx, typ, b); err != nil {
			t.Fatal(err)
		}
	}
	write(websocket.MessageText, []byte(`{"v":1,"type":"session.create","request_id":"create","payload":{"model":"m"}}`))
	_, b, err := c.Read(ctx)
	if err != nil {
		t.Fatalf("created %s %v", b, err)
	}
	created, err := protocol.Decode(b)
	if err != nil || created.RequestID != "create" || created.Type != string(speech.EventSessionCreated) {
		t.Fatalf("invalid created envelope: %s %v", b, err)
	}
	write(websocket.MessageBinary, make([]byte, 320))
	write(websocket.MessageBinary, make([]byte, 2))
	finish := protocol.Envelope{V: protocol.Version, Type: protocol.CmdSessionFinish, RequestID: "finish", SessionID: created.SessionID}
	command, err := protocol.Encode(finish)
	if err != nil {
		t.Fatal(err)
	}
	write(websocket.MessageText, command)
	_, b, err = c.Read(ctx)
	if err != nil {
		t.Fatalf("completed %s %v", b, err)
	}
	completed, err := protocol.Decode(b)
	if err != nil || completed.RequestID != "finish" || completed.Type != string(speech.EventSessionCompleted) || completed.SessionID != created.SessionID {
		t.Fatalf("invalid completed envelope: %s %v", b, err)
	}
	_ = c.Close(websocket.StatusNormalClosure, "")
	a := <-s.frames
	z := <-s.frames
	if a.StartSample != 0 || z.StartSample != 160 {
		t.Fatalf("offsets %d %d", a.StartSample, z.StartSample)
	}
	select {
	case <-s.closed:
	case <-ctx.Done():
		t.Fatal("not closed")
	}
}

func TestRealtimeDisconnectAndInvalidAudio(t *testing.T) {
	for _, disconnect := range []bool{true, false} {
		t.Run(map[bool]string{true: "disconnect", false: "audio_before_create"}[disconnect], func(t *testing.T) {
			s := &testSession{events: make(chan speech.Event, 4), frames: make(chan speech.AudioFrame, 2), closed: make(chan struct{}), canceled: make(chan struct{}, 1)}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				c, e := websocket.Accept(w, r, nil)
				if e == nil {
					serveRealtimeSession(r.Context(), c, RealtimeSessionOptions{Runtime: &testRuntime{session: s}})
				}
			}))
			defer server.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer c.CloseNow()
			if disconnect {
				if err = c.Write(ctx, websocket.MessageText, []byte(`{"v":1,"type":"session.create","request_id":"a","payload":{"model":"m"}}`)); err != nil {
					t.Fatal(err)
				}
				if _, _, err = c.Read(ctx); err != nil {
					t.Fatal(err)
				}
				_ = c.CloseNow()
				select {
				case <-s.closed:
					select {
					case <-s.canceled:
					default:
						t.Fatal("session not canceled")
					}
				case <-ctx.Done():
					t.Fatal("session not closed")
				}
			} else {
				if err = c.Write(ctx, websocket.MessageBinary, make([]byte, 320)); err != nil {
					t.Fatal(err)
				}
				_, b, err := c.Read(ctx)
				if err != nil || !strings.Contains(string(b), "INVALID_ARGUMENT") {
					t.Fatalf("error %s %v", b, err)
				}
			}
		})
	}
}

func TestFeedDisconnect(t *testing.T) {
	s := &testSession{events: make(chan speech.Event, 4), frames: make(chan speech.AudioFrame, 2), closed: make(chan struct{}), canceled: make(chan struct{}, 1)}
	started := make(chan struct{})
	s.feedHook = func(ctx context.Context, _ speech.AudioFrame) error { close(started); <-ctx.Done(); return ctx.Err() }
	c, ctx, done := testConnection(t, s, time.Second)
	defer done()
	testCreate(t, c, ctx)
	if err := c.Write(ctx, websocket.MessageBinary, make([]byte, 320)); err != nil {
		t.Fatal(err)
	}
	<-started
	_ = c.CloseNow()
	select {
	case <-s.closed:
	case <-ctx.Done():
		t.Fatal("blocked feed prevented close")
	}
	select {
	case <-s.canceled:
	default:
		t.Fatal("session not canceled")
	}
}

func TestFeedEventBeforeReturn(t *testing.T) {
	s := &testSession{events: make(chan speech.Event), frames: make(chan speech.AudioFrame, 2), closed: make(chan struct{}), canceled: make(chan struct{}, 1)}
	// The create event must fit before NewSession returns.
	s.events = make(chan speech.Event, 1)
	delivered := make(chan struct{})
	s.feedHook = func(ctx context.Context, _ speech.AudioFrame) error {
		s.events <- speech.Event{Type: speech.EventAudioAccepted, SessionID: "3f79acbc-1d79-4d5b-9778-3f1e4f566e11", Seq: 2, Payload: speech.AudioAcceptedPayload{AcceptedSamples: 160}}
		select {
		case <-delivered:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	c, ctx, done := testConnection(t, s, time.Second)
	defer done()
	testCreate(t, c, ctx)
	if err := c.Write(ctx, websocket.MessageBinary, make([]byte, 320)); err != nil {
		t.Fatal(err)
	}
	_, b, err := c.Read(ctx)
	if err != nil || !strings.Contains(string(b), "audio.accepted") {
		t.Fatalf("event %s %v", b, err)
	}
	close(delivered)
}

func testConnection(t *testing.T, s *testSession, timeout time.Duration) (*websocket.Conn, context.Context, func()) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err == nil {
			serveRealtimeSession(r.Context(), c, RealtimeSessionOptions{Runtime: &testRuntime{session: s}, WriteTimeout: timeout})
		}
	}))
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	return c, ctx, func() { _ = c.CloseNow(); cancel(); server.Close() }
}
func testCreate(t *testing.T, c *websocket.Conn, ctx context.Context) {
	t.Helper()
	if err := c.Write(ctx, websocket.MessageText, []byte(`{"v":1,"type":"session.create","request_id":"create","payload":{"model":"m"}}`)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.Read(ctx); err != nil {
		t.Fatal(err)
	}
}

func readEnvelope(t *testing.T, c *websocket.Conn, ctx context.Context) map[string]any {
	t.Helper()
	_, b, err := c.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	return v
}
func sendCommand(t *testing.T, c *websocket.Conn, ctx context.Context, typ, id string) {
	t.Helper()
	b, err := json.Marshal(map[string]any{"v": 1, "type": typ, "request_id": id, "payload": map[string]any{}})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Write(ctx, websocket.MessageText, b); err != nil {
		t.Fatal(err)
	}
}
func TestShortCancel(t *testing.T) {
	s := &testSession{events: make(chan speech.Event, 4), frames: make(chan speech.AudioFrame, 2), closed: make(chan struct{}), canceled: make(chan struct{}, 1)}
	s.cancelHook = func() {
		s.events <- speech.Event{Type: speech.EventSessionCanceled, SessionID: "3f79acbc-1d79-4d5b-9778-3f1e4f566e11", Seq: 2, Payload: speech.SessionCanceledPayload{}}
	}
	c, ctx, done := testConnection(t, s, time.Second)
	defer done()
	testCreate(t, c, ctx)
	if err := c.Write(ctx, websocket.MessageBinary, make([]byte, 2)); err != nil {
		t.Fatal(err)
	}
	sendCommand(t, c, ctx, "session.cancel", "cancel")
	v := readEnvelope(t, c, ctx)
	if v["type"] != "session.canceled" || v["request_id"] != "cancel" {
		t.Fatalf("unexpected event: %v", v)
	}
	select {
	case <-s.frames:
		t.Fatal("short frame admitted")
	default:
	}
	if _, _, err := c.Read(ctx); err == nil {
		t.Fatal("second terminal")
	}
}
func TestRepeatedFinish(t *testing.T) {
	s := &testSession{events: make(chan speech.Event, 4), frames: make(chan speech.AudioFrame, 2), closed: make(chan struct{}), canceled: make(chan struct{}, 1)}
	started, release := make(chan struct{}), make(chan struct{})
	s.finishHook = func(ctx context.Context) (speech.Transcript, error) {
		close(started)
		select {
		case <-release:
			s.events <- speech.Event{Type: speech.EventSessionCompleted, SessionID: "3f79acbc-1d79-4d5b-9778-3f1e4f566e11", Seq: 2, Payload: speech.Transcript{}}
			return speech.Transcript{}, nil
		case <-ctx.Done():
			return speech.Transcript{}, ctx.Err()
		}
	}
	c, ctx, done := testConnection(t, s, time.Second)
	defer done()
	testCreate(t, c, ctx)
	sendCommand(t, c, ctx, "session.finish", "finish")
	<-started
	sendCommand(t, c, ctx, "session.finish", "finish")
	sendCommand(t, c, ctx, "session.finish", "another")
	close(release)
	v := readEnvelope(t, c, ctx)
	if v["type"] != "session.completed" || v["request_id"] != "finish" {
		t.Fatalf("unexpected event: %v", v)
	}
	if _, _, err := c.Read(ctx); err == nil {
		t.Fatal("second terminal")
	}
}
func TestFeedTimeoutBackpressure(t *testing.T) {
	s := &testSession{events: make(chan speech.Event, 4), frames: make(chan speech.AudioFrame, 2), closed: make(chan struct{}), canceled: make(chan struct{}, 1)}
	s.feedHook = func(ctx context.Context, _ speech.AudioFrame) error {
		<-ctx.Done()
		return speech.WrapError(speech.CodeDeadlineExceeded, ctx.Err(), "admission timed out")
	}
	c, ctx, done := testConnection(t, s, 100*time.Millisecond)
	defer done()
	testCreate(t, c, ctx)
	if err := c.Write(ctx, websocket.MessageBinary, make([]byte, 320)); err != nil {
		t.Fatal(err)
	}
	v := readEnvelope(t, c, ctx)
	payload, ok := v["payload"].(map[string]any)
	if !ok {
		t.Fatalf("payload: %v", v)
	}
	e, ok := payload["error"].(map[string]any)
	if !ok || e["code"] != "BACKPRESSURE" || payload["terminal"] != true {
		t.Fatalf("event: %v", v)
	}
	if _, _, err := c.Read(ctx); err == nil {
		t.Fatal("second terminal")
	}
}

func TestRuntimeSlowConsumerClosesWithInternalError(t *testing.T) {
	s := &testSession{events: make(chan speech.Event, 4), frames: make(chan speech.AudioFrame, 2), closed: make(chan struct{}), canceled: make(chan struct{}, 1)}
	c, ctx, done := testConnection(t, s, time.Second)
	defer done()
	testCreate(t, c, ctx)
	s.events <- speech.Event{
		Type:      speech.EventError,
		SessionID: "3f79acbc-1d79-4d5b-9778-3f1e4f566e11",
		Seq:       2,
		Payload: speech.ErrorPayload{
			Error:    speech.ErrorBody{Code: speech.CodeSlowConsumer, Message: "private detail"},
			Terminal: true,
		},
	}
	_, b, err := c.Read(ctx)
	if err != nil || !strings.Contains(string(b), "SLOW_CONSUMER") || strings.Contains(string(b), "private detail") {
		t.Fatalf("terminal: %s, %v", b, err)
	}
	if _, _, err := c.Read(ctx); websocket.CloseStatus(err) != websocket.StatusInternalError {
		t.Fatalf("close: %v, want status 1011", err)
	}
}

func TestAdmissionWorkerUnknownClosesWithoutRejection(t *testing.T) {
	s := &testSession{events: make(chan speech.Event, 4), closed: make(chan struct{}), canceled: make(chan struct{}, 1), feedHook: func(context.Context, speech.AudioFrame) error { return speech.ErrAudioAdmissionUnknown }}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		serveRealtimeSession(r.Context(), c, RealtimeSessionOptions{Runtime: &testRuntime{session: s}})
	}))
	defer server.Close()
	conn, _, err := websocket.Dial(context.Background(), "ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	if err = conn.Write(context.Background(), websocket.MessageText, []byte(`{"v":1,"type":"session.create","request_id":"create","payload":{"model":"m","audio_admission":"v1"}}`)); err != nil {
		t.Fatal(err)
	}
	if _, _, err = conn.Read(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err = conn.Write(context.Background(), websocket.MessageBinary, []byte{1, 2}); err != nil {
		t.Fatal(err)
	}
	_, msg, err := conn.Read(context.Background())
	if err == nil {
		t.Fatalf("unexpected confirmation: %s", msg)
	}
}

func TestAdmissionPrecedesConcurrentTerminal(t *testing.T) {
	release := make(chan struct{})
	s := &testSession{events: make(chan speech.Event, 4), closed: make(chan struct{}), canceled: make(chan struct{}, 1)}
	s.feedHook = func(ctx context.Context, _ speech.AudioFrame) error {
		s.events <- speech.Event{Type: speech.EventError, SessionID: "3f79acbc-1d79-4d5b-9778-3f1e4f566e11", Seq: 2, Payload: &speech.ErrorPayload{Error: speech.ErrorBody{Code: speech.CodeWorkerLost, Message: "lost"}, Terminal: true}}
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, e := websocket.Accept(w, r, nil)
		if e == nil {
			serveRealtimeSession(r.Context(), c, RealtimeSessionOptions{Runtime: &testRuntime{session: s}, WriteTimeout: time.Second})
		}
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	if err = c.Write(ctx, websocket.MessageText, []byte(`{"v":1,"type":"session.create","request_id":"create","payload":{"model":"m","audio_admission":"v1"}}`)); err != nil {
		t.Fatal(err)
	}
	if _, _, err = c.Read(ctx); err != nil {
		t.Fatal(err)
	}
	if err = c.Write(ctx, websocket.MessageBinary, []byte{1, 2}); err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(100*time.Millisecond, func() { close(release) })
	_, data, err := c.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	env, err := protocol.DecodeRealtime(data)
	if err != nil || env.Type != protocol.AudioAdmission {
		t.Fatalf("first message = %s (%v)", data, err)
	}
	_, data, err = c.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	env, err = protocol.DecodeRealtime(data)
	if err != nil || env.Type != string(speech.EventError) {
		t.Fatalf("second message = %s (%v)", data, err)
	}
}
