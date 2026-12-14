package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"

	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/middleware"
	"github.com/ipadroid/voxkite/server/ws"
)

func TestSessionLoopbackFinish(t *testing.T) {
	received := make(chan []byte, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"voxkite.v1"}})
		if err != nil {
			t.Error(err)
			return
		}
		defer c.CloseNow()
		if _, _, err = c.Read(r.Context()); err != nil {
			t.Error(err)
			return
		}
		if err = c.Write(r.Context(), websocket.MessageText, []byte(`{"v":1,"type":"session.created","request_id":"create","session_id":"3f79acbc-1d79-4d5b-9778-3f1e4f566e11","seq":1,"payload":{"streaming":"offline","segmentation":"custom","sample_rate":16000}}`)); err != nil {
			t.Error(err)
			return
		}
		for {
			typ, data, e := c.Read(r.Context())
			if e != nil {
				return
			}
			if typ == websocket.MessageBinary {
				received <- data
				continue
			}
			break
		}
		if err = c.Write(r.Context(), websocket.MessageText, []byte(`{"v":1,"type":"session.completed","session_id":"3f79acbc-1d79-4d5b-9778-3f1e4f566e11","seq":2,"payload":{"raw_text":"ok","selected_text":"ok","mode":"raw","purpose":"general","segments":[],"warnings":[]}}`)); err != nil {
			t.Error(err)
		}
	}))
	defer srv.Close()
	c, err := New(Options{Endpoint: srv.URL, RequestTimeout: time.Second, Token: func(context.Context) (string, error) { return "token", nil }})
	if err != nil {
		t.Fatal(err)
	}
	s, err := c.NewSession(context.Background(), speech.SessionConfig{Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for i := 0; i < 2; i++ {
		data := make([]byte, 200)
		for j := range data {
			data[j] = byte(i + 1)
		}
		if err = s.Feed(context.Background(), speech.AudioFrame{Format: speech.FormatPCM16Mono16k, Data: data}); err != nil {
			t.Fatal(err)
		}
		for j := range data {
			data[j] = 0
		}
	}
	result, err := s.Finish(context.Background())
	if err != nil || result.RawText != "ok" {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	result, err = s.Finish(context.Background())
	if err != nil || result.RawText != "ok" {
		t.Fatalf("repeat=%+v err=%v", result, err)
	}
	b := <-received
	if len(b) != 400 || b[0] != 1 || b[200] != 2 {
		t.Fatalf("audio length=%d", len(b))
	}
	var types []speech.EventType
	for ev := range s.Events() {
		types = append(types, ev.Type)
	}
	if len(types) != 2 || types[0] != speech.EventSessionCreated || types[1] != speech.EventSessionCompleted {
		t.Fatalf("events %v", types)
	}
}

func TestSessionFinishWaitCancellationAndProtocolFailure(t *testing.T) {
	for _, bad := range []bool{false, true} {
		t.Run(map[bool]string{false: "finish", true: "sequence"}[bad], func(t *testing.T) {
			command := make(chan struct{})
			release := make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"voxkite.v1"}})
				if err != nil {
					t.Error(err)
					return
				}
				defer conn.CloseNow()
				if _, _, err = conn.Read(r.Context()); err != nil {
					return
				}
				if err = conn.Write(r.Context(), websocket.MessageText, []byte(`{"v":1,"type":"session.created","request_id":"create","session_id":"3f79acbc-1d79-4d5b-9778-3f1e4f566e11","seq":1,"payload":{"streaming":"offline","segmentation":"custom","sample_rate":16000}}`)); err != nil {
					return
				}
				if _, _, err = conn.Read(r.Context()); err != nil {
					return
				}
				close(command)
				<-release
				data := `{"v":1,"type":"session.completed","session_id":"3f79acbc-1d79-4d5b-9778-3f1e4f566e11","seq":2,"payload":{"raw_text":"ok","selected_text":"ok","mode":"raw","purpose":"general","segments":[],"warnings":[]}}`
				if bad {
					data = `{"v":1,"type":"session.completed","session_id":"3f79acbc-1d79-4d5b-9778-3f1e4f566e11","seq":1,"payload":{"raw_text":"bad"}}`
				}
				_ = conn.Write(r.Context(), websocket.MessageText, []byte(data))
			}))
			defer srv.Close()
			c, err := New(Options{Endpoint: srv.URL, RequestTimeout: time.Second, Token: func(context.Context) (string, error) { return "token", nil }})
			if err != nil {
				t.Fatal(err)
			}
			s, err := c.NewSession(context.Background(), speech.SessionConfig{Model: "m"})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
			defer cancel()
			_, err = s.Finish(ctx)
			if err != context.DeadlineExceeded {
				t.Fatalf("first finish: %v", err)
			}
			<-command
			close(release)
			result, err := s.Finish(context.Background())
			if bad {
				if speech.CodeOf(err) != speech.CodeInternal {
					t.Fatalf("bad sequence error: %v", err)
				}
			} else if err != nil || result.RawText != "ok" {
				t.Fatalf("result=%+v err=%v", result, err)
			}
			count := 0
			for ev := range s.Events() {
				if ev.Type == speech.EventSessionCompleted || ev.Type == speech.EventError {
					count++
				}
			}
			if count != 1 {
				t.Fatalf("terminal count %d", count)
			}
		})
	}
}

func TestEmptyFrameAndRequiredEvent(t *testing.T) {
	s := &remoteSession{done: make(chan struct{}), wake: make(chan struct{}, 1), events: make(chan speech.Event, sessionEventCapacity), timeout: time.Millisecond}
	if err := s.Feed(context.Background(), speech.AudioFrame{Format: speech.FormatPCM16Mono16k}); err != nil {
		t.Fatalf("empty frame: %v", err)
	}
	for i := 0; i < sessionEventCapacity-1; i++ {
		s.events <- speech.Event{}
	}
	if s.emit(speech.Event{Type: speech.EventAudioAccepted}) {
		t.Fatal("required event silently dropped")
	}
}

type acceptanceRuntime struct {
	speech.Runtime
	session *acceptanceSession
}

func (r *acceptanceRuntime) NewSession(context.Context, speech.SessionConfig) (speech.Session, error) {
	r.session.events <- speech.Event{Type: speech.EventSessionCreated, SessionID: "3f79acbc-1d79-4d5b-9778-3f1e4f566e11", Seq: 1, Payload: speech.SessionCreatedPayload{Streaming: speech.StreamingOffline, Segmentation: speech.SegmentationCustom, SampleRate: 16000}}
	return r.session, nil
}

type acceptanceSession struct {
	events chan speech.Event
	mu     sync.Mutex
	audio  []byte
	fed    chan struct{}
}

func (s *acceptanceSession) Events() <-chan speech.Event { return s.events }
func (s *acceptanceSession) Feed(_ context.Context, f speech.AudioFrame) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.audio = append(s.audio, f.Data...)
	if s.fed != nil {
		s.fed <- struct{}{}
	}
	return nil
}
func (s *acceptanceSession) Finish(context.Context) (speech.Transcript, error) {
	v := speech.Transcript{RawText: "ok", SelectedText: "ok", Mode: speech.ModeRaw, Purpose: speech.PurposeGeneral}
	s.events <- speech.Event{Type: speech.EventSessionCompleted, SessionID: "3f79acbc-1d79-4d5b-9778-3f1e4f566e11", Seq: 2, Payload: v}
	return v, nil
}
func (s *acceptanceSession) Cancel() error { return nil }
func (s *acceptanceSession) Close() error  { return nil }
func TestRealHandlerShortFrameConservation(t *testing.T) {
	fake := &acceptanceSession{events: make(chan speech.Event, 4), fed: make(chan struct{}, 2)}
	auth := func(context.Context, string) (middleware.Scopes, error) {
		return middleware.NewScopes(middleware.ScopeInference), nil
	}
	srv := httptest.NewServer(ws.RealtimeHandler(ws.RealtimeOptions{Auth: auth, Session: ws.RealtimeSessionOptions{Runtime: &acceptanceRuntime{session: fake}}}))
	defer srv.Close()
	c, err := New(Options{Endpoint: srv.URL, RequestTimeout: time.Second, Token: func(context.Context) (string, error) { return "token", nil }})
	if err != nil {
		t.Fatal(err)
	}
	s, err := c.NewSession(context.Background(), speech.SessionConfig{Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	data := bytes.Repeat([]byte{1, 2}, 161)
	if err = s.Feed(context.Background(), speech.AudioFrame{Format: speech.FormatPCM16Mono16k, Data: data[:320]}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-fake.fed:
	case <-time.After(time.Second):
		t.Fatal("first frame not delivered")
	}
	if err = s.Feed(context.Background(), speech.AudioFrame{Format: speech.FormatPCM16Mono16k, Data: data[320:]}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Finish(context.Background()); err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if !bytes.Equal(fake.audio, data) {
		t.Fatalf("received %d bytes, want %d", len(fake.audio), len(data))
	}
}
func TestRetainedCapacity(t *testing.T) {
	s := &remoteSession{done: make(chan struct{}), wake: make(chan struct{}, 1), events: make(chan speech.Event, 64), queue: []audioChunk{{data: make([]byte, sessionMaxBytes), offset: 3200}}, bytes: sessionMaxBytes - 3200, retained: sessionMaxBytes}
	if err := s.Feed(context.Background(), speech.AudioFrame{Format: speech.FormatPCM16Mono16k, Data: make([]byte, 2)}); err != speech.ErrBackpressure {
		t.Fatalf("admit: %v", err)
	}
	if err := s.Feed(context.Background(), speech.AudioFrame{Format: speech.FormatPCM16Mono16k}); err != nil || len(s.queue) != 1 {
		t.Fatalf("empty: %v", err)
	}
	s.queue = make([]audioChunk, sessionMaxFrames)
	s.retained = 0
	if err := s.Feed(context.Background(), speech.AudioFrame{Format: speech.FormatPCM16Mono16k, Data: make([]byte, 2)}); err != speech.ErrBackpressure {
		t.Fatalf("frame limit: %v", err)
	}
}

func sessionPeer(t *testing.T, peer func(*websocket.Conn, *http.Request)) (speech.Session, func()) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"voxkite.v1"}})
		if err != nil {
			return
		}
		defer conn.CloseNow()
		if _, _, err = conn.Read(r.Context()); err != nil {
			return
		}
		if err = conn.Write(r.Context(), websocket.MessageText, []byte(`{"v":1,"type":"session.created","request_id":"create","session_id":"3f79acbc-1d79-4d5b-9778-3f1e4f566e11","seq":1,"payload":{"streaming":"offline","segmentation":"custom","sample_rate":16000}}`)); err != nil {
			return
		}
		peer(conn, r)
	}))
	c, err := New(Options{Endpoint: srv.URL, RequestTimeout: 100 * time.Millisecond, Token: func(context.Context) (string, error) { return "token", nil }})
	if err != nil {
		t.Fatal(err)
	}
	s, err := c.NewSession(context.Background(), speech.SessionConfig{Model: "m"})
	if err != nil {
		srv.Close()
		t.Fatal(err)
	}
	return s, func() { s.Close(); srv.Close() }
}
func TestCancelBlockedFinishAndCloseDisconnect(t *testing.T) {
	for _, action := range []string{"cancel", "close", "disconnect"} {
		t.Run(action, func(t *testing.T) {
			command := make(chan struct{})
			release := make(chan struct{})
			s, cleanup := sessionPeer(t, func(c *websocket.Conn, r *http.Request) {
				if _, _, err := c.Read(r.Context()); err != nil {
					return
				}
				close(command)
				if action == "disconnect" {
					return
				}
				if action == "cancel" {
					if _, _, err := c.Read(r.Context()); err == nil {
						_ = c.Write(r.Context(), websocket.MessageText, []byte(`{"v":1,"type":"session.canceled","session_id":"3f79acbc-1d79-4d5b-9778-3f1e4f566e11","seq":2,"payload":{}}`))
					}
					return
				}
				<-release
			})
			defer cleanup()
			done := make(chan error, 1)
			go func() { _, err := s.Finish(context.Background()); done <- err }()
			<-command
			switch action {
			case "cancel":
				if err := s.Cancel(); err != nil {
					t.Fatal(err)
				}
			case "close":
				s.Close()
				close(release)
			}
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("expected terminal error")
				}
			case <-time.After(time.Second):
				t.Fatal("finish blocked")
			}
			count := 0
			for ev := range s.Events() {
				if ev.Type == speech.EventSessionCanceled || ev.Type == speech.EventSessionCompleted || ev.Type == speech.EventError {
					count++
				}
			}
			if count != 1 {
				t.Fatalf("terminals=%d", count)
			}
		})
	}
}
func TestSlowConsumerTerminal(t *testing.T) {
	s, cleanup := sessionPeer(t, func(c *websocket.Conn, r *http.Request) {
		for i := 2; i <= 65; i++ {
			b := []byte(fmt.Sprintf(`{"v":1,"type":"audio.accepted","session_id":"3f79acbc-1d79-4d5b-9778-3f1e4f566e11","seq":%d,"payload":{"accepted_samples":%d}}`, i, i))
			if c.Write(r.Context(), websocket.MessageText, b) != nil {
				return
			}
		}
		<-r.Context().Done()
	})
	defer cleanup()
	select {
	case <-s.(*remoteSession).done:
	case <-time.After(time.Second):
		t.Fatal("slow consumer did not terminate")
	}
	count := 0
	accepted := 0
	for ev := range s.Events() {
		if ev.Type == speech.EventAudioAccepted {
			accepted++
		}
		if ev.Type == speech.EventError {
			count++
			if ev.Payload.(speech.ErrorPayload).Error.Code != speech.CodeSlowConsumer {
				t.Fatalf("error: %+v", ev)
			}
		}
	}
	if count != 1 || accepted != 62 {
		t.Fatalf("terminal=%d accepted=%d", count, accepted)
	}
}
func TestInvalidCompletedResult(t *testing.T) {
	for _, payload := range []string{`{"raw_text":"a","selected_text":"b","mode":"raw","purpose":"general"}`, `{"raw_text":"a","selected_text":"a","mode":"fast","purpose":"general"}`, `{"raw_text":"a","selected_text":"a","mode":"raw","purpose":"assessment"}`} {
		t.Run(payload, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			peerDone := make(chan struct{})
			s, cleanup := sessionPeer(t, func(c *websocket.Conn, _ *http.Request) {
				defer close(peerDone)
				typ, data, err := c.Read(ctx)
				if err != nil {
					t.Errorf("read finish command: %v", err)
					return
				}
				var command struct {
					Type string `json:"type"`
				}
				if err := json.Unmarshal(data, &command); err != nil || typ != websocket.MessageText || command.Type != "session.finish" {
					t.Errorf("invalid finish command: type=%v data=%s err=%v", typ, data, err)
					return
				}
				if err := c.Write(ctx, websocket.MessageText, []byte(fmt.Sprintf(`{"v":1,"type":"session.completed","session_id":"3f79acbc-1d79-4d5b-9778-3f1e4f566e11","seq":2,"payload":%s}`, payload))); err != nil {
					t.Errorf("write invalid completed frame: %v", err)
					return
				}
				if _, _, err := c.Read(ctx); err == nil || ctx.Err() != nil {
					t.Error("expected client to close after rejecting completed frame")
				}
			})
			defer cleanup()
			if _, err := s.Finish(ctx); speech.CodeOf(err) != speech.CodeInternal {
				t.Fatalf("error %v", err)
			}
			count := 0
			for ev := range s.Events() {
				if ev.Type == speech.EventError {
					count++
				}
			}
			if count != 1 {
				t.Fatalf("terminals %d", count)
			}
			<-peerDone
		})
	}
}

func TestRawSessionRejectsCorrectedEvent(t *testing.T) {
	s, cleanup := sessionPeer(t, func(c *websocket.Conn, r *http.Request) {
		if _, _, err := c.Read(r.Context()); err != nil {
			t.Error(err)
			return
		}
		data := []byte(`{"v":1,"type":"transcript.corrected","session_id":"3f79acbc-1d79-4d5b-9778-3f1e4f566e11","seq":2,"payload":{}}`)
		if err := c.Write(r.Context(), websocket.MessageText, data); err != nil {
			t.Error(err)
			return
		}
		// Keep the connection open until the client rejects the event.
		_, _, _ = c.Read(r.Context())
	})
	defer cleanup()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := s.Finish(ctx); speech.CodeOf(err) != speech.CodeInternal {
		t.Fatalf("want invalid remote response, got %v", err)
	}
	for ev := range s.Events() {
		if ev.Type == speech.EventTranscriptCorrected {
			t.Fatal("raw session exposed a corrected event")
		}
	}
}

func TestSessionLifecycle(t *testing.T) {
	owner, cancelOwner := context.WithCancel(context.Background())
	defer cancelOwner()
	requests := make(chan struct{}, 4)
	released := make(chan struct{}, 4)
	audio := make(chan struct{}, 4)
	block := make(chan struct{}, 1)
	blocked := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- struct{}{}
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"voxkite.v1"}})
		if err != nil {
			return
		}
		defer func() { conn.CloseNow(); released <- struct{}{} }()
		if _, _, err = conn.Read(r.Context()); err != nil {
			return
		}
		select {
		case <-block:
			blocked <- struct{}{}
			_, _, _ = conn.Read(r.Context())
			return
		default:
		}
		if conn.Write(r.Context(), websocket.MessageText, []byte(`{"v":1,"type":"session.created","request_id":"create","session_id":"3f79acbc-1d79-4d5b-9778-3f1e4f566e11","seq":1,"payload":{"streaming":"offline","segmentation":"custom","sample_rate":16000}}`)) != nil {
			return
		}
		for {
			typ, _, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			if typ == websocket.MessageBinary {
				audio <- struct{}{}
				continue
			}
			_ = conn.Write(r.Context(), websocket.MessageText, []byte(`{"v":1,"type":"session.completed","session_id":"3f79acbc-1d79-4d5b-9778-3f1e4f566e11","seq":2,"payload":{"raw_text":"ok","selected_text":"ok","mode":"raw","purpose":"general","segments":[],"warnings":[]}}`))
			return
		}
	}))
	defer srv.Close()
	newClient := func(ctx context.Context) *Client {
		c, err := New(Options{Endpoint: srv.URL, RequestTimeout: time.Second, SessionLifecycle: ctx, Token: func(context.Context) (string, error) { return "token", nil }})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	wait := func(ch <-chan struct{}) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out")
		}
	}
	dead, stop := context.WithCancel(context.Background())
	stop()
	if _, err := newClient(dead).NewSession(context.Background(), speech.SessionConfig{Model: "m"}); err != speech.ErrCanceled {
		t.Fatalf("pre-canceled: %v", err)
	}
	select {
	case <-requests:
		t.Fatal("pre-canceled request sent")
	default:
	}
	handshake, stopHandshake := context.WithCancel(context.Background())
	block <- struct{}{}
	result := make(chan error, 1)
	go func() {
		_, err := newClient(handshake).NewSession(context.Background(), speech.SessionConfig{Model: "m"})
		result <- err
	}()
	wait(requests)
	wait(blocked)
	stopHandshake()
	select {
	case err := <-result:
		if err != speech.ErrCanceled {
			t.Fatalf("handshake: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("handshake blocked")
	}
	wait(released)
	c := newClient(owner)
	sessions := make([]speech.Session, 2)
	for i := range sessions {
		ctx, cancel := context.WithCancel(context.Background())
		var err error
		sessions[i], err = c.NewSession(ctx, speech.SessionConfig{Model: "m"})
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		wait(requests)
		if err = sessions[i].Feed(context.Background(), speech.AudioFrame{Format: speech.FormatPCM16Mono16k, Data: make([]byte, 320)}); err != nil {
			t.Fatal(err)
		}
		wait(audio)
	}
	cancelOwner()
	for _, s := range sessions {
		wait(released)
		terminals := 0
		for ev := range s.Events() {
			if ev.Type == speech.EventError {
				terminals++
				if ev.Payload.(speech.ErrorPayload).Error.Code != speech.CodeCanceled {
					t.Fatalf("terminal: %+v", ev)
				}
			}
		}
		if terminals != 1 {
			t.Fatalf("terminals: %d", terminals)
		}
		if _, err := s.Finish(context.Background()); speech.CodeOf(err) != speech.CodeCanceled {
			t.Fatalf("finish: %v", err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSessionLifecycleAfterCompletion(t *testing.T) {
	owner, cancel := context.WithCancel(context.Background())
	defer cancel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"voxkite.v1"}})
		if err != nil {
			return
		}
		defer conn.CloseNow()
		if _, _, err = conn.Read(r.Context()); err != nil {
			return
		}
		if conn.Write(r.Context(), websocket.MessageText, []byte(`{"v":1,"type":"session.created","request_id":"create","session_id":"3f79acbc-1d79-4d5b-9778-3f1e4f566e11","seq":1,"payload":{"streaming":"offline","segmentation":"custom","sample_rate":16000}}`)) != nil {
			return
		}
		if _, _, err = conn.Read(r.Context()); err != nil {
			return
		}
		_ = conn.Write(r.Context(), websocket.MessageText, []byte(`{"v":1,"type":"session.completed","session_id":"3f79acbc-1d79-4d5b-9778-3f1e4f566e11","seq":2,"payload":{"raw_text":"ok","selected_text":"ok","mode":"raw","purpose":"general","segments":[],"warnings":[]}}`))
	}))
	defer srv.Close()
	c, err := New(Options{Endpoint: srv.URL, SessionLifecycle: owner, RequestTimeout: time.Second, Token: func(context.Context) (string, error) { return "token", nil }})
	if err != nil {
		t.Fatal(err)
	}
	s, err := c.NewSession(context.Background(), speech.SessionConfig{Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithTimeout(context.Background(), 2*time.Second)
	defer stop()
	got, err := s.Finish(ctx)
	if err != nil || got.RawText != "ok" {
		t.Fatalf("finish: %+v %v", got, err)
	}
	cancel()
	got, err = s.Finish(ctx)
	if err != nil || got.RawText != "ok" {
		t.Fatalf("repeat: %+v %v", got, err)
	}
	count := 0
	for ev := range s.Events() {
		if ev.Type == speech.EventSessionCompleted || ev.Type == speech.EventError {
			count++
			if ev.Type != speech.EventSessionCompleted {
				t.Fatalf("terminal: %+v", ev)
			}
		}
	}
	if count != 1 {
		t.Fatalf("terminals: %d", count)
	}
}

func TestConfirmedAdmissionShortFrame(t *testing.T) {
	fake := &acceptanceSession{events: make(chan speech.Event, 4), fed: make(chan struct{}, 1)}
	auth := func(context.Context, string) (middleware.Scopes, error) {
		return middleware.NewScopes(middleware.ScopeInference), nil
	}
	srv := httptest.NewServer(ws.RealtimeHandler(ws.RealtimeOptions{Auth: auth, Session: ws.RealtimeSessionOptions{Runtime: &acceptanceRuntime{session: fake}}}))
	defer srv.Close()
	c, err := New(Options{Endpoint: srv.URL, RequestTimeout: time.Second, ConfirmAudioAdmission: true, Token: func(context.Context) (string, error) { return "token", nil }})
	if err != nil {
		t.Fatal(err)
	}
	s, err := c.NewSession(context.Background(), speech.SessionConfig{Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err = s.Feed(context.Background(), speech.AudioFrame{Format: speech.FormatPCM16Mono16k, Data: []byte{1, 2}}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-fake.fed:
	default:
		t.Fatal("short frame was not admitted before Feed returned")
	}
	if err = s.Feed(context.Background(), speech.AudioFrame{Format: speech.FormatPCM16Mono16k, Data: []byte{3, 4}}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Finish(context.Background()); err != nil {
		t.Fatal(err)
	}
	first := <-s.Events()
	last := <-s.Events()
	if first.Seq != 1 || last.Seq != 2 || last.Type != speech.EventSessionCompleted {
		t.Fatalf("event sequence: %+v %+v", first, last)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if !bytes.Equal(fake.audio, []byte{1, 2, 3, 4}) {
		t.Fatalf("audio = %v", fake.audio)
	}
}

func TestConfirmedFeedQueuedContextCancellation(t *testing.T) {
	s := &remoteSession{admission: true, done: make(chan struct{}), feedGate: make(chan struct{}, 1)}
	s.feedGate <- struct{}{}
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() {
		result <- s.Feed(ctx, speech.AudioFrame{Format: speech.FormatPCM16Mono16k, Data: []byte{1, 2}})
	}()
	time.Sleep(20 * time.Millisecond)
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Feed = %v", err)
		}
	case <-time.After(100 * time.Millisecond):
		<-s.feedGate
		<-result
		t.Fatal("queued Feed did not respond to cancellation")
	}
	<-s.feedGate
}
