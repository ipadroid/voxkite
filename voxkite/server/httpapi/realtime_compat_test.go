package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/middleware"
	"github.com/ipadroid/voxkite/server/ws"
)

type realtimeTestSession struct {
	events   chan speech.Event
	mu       sync.Mutex
	fedBytes int
	chunks   int
	finished bool
	canceled bool
	closed   bool
	onFeed   func(seq int, frame speech.AudioFrame, events chan<- speech.Event) error
	onFinish func(events chan<- speech.Event) (speech.Transcript, error)
}

func newRealtimeTestSession() *realtimeTestSession {
	return &realtimeTestSession{
		events: make(chan speech.Event, 32),
	}
}

func (s *realtimeTestSession) Feed(_ context.Context, frame speech.AudioFrame) error {
	s.mu.Lock()
	s.chunks++
	seq := s.chunks
	s.fedBytes += len(frame.Data)
	onFeed := s.onFeed
	s.mu.Unlock()
	if onFeed != nil {
		return onFeed(seq, frame, s.events)
	}
	return nil
}

func (s *realtimeTestSession) Events() <-chan speech.Event {
	return s.events
}

func (s *realtimeTestSession) Finish(_ context.Context) (speech.Transcript, error) {
	s.mu.Lock()
	s.finished = true
	onFinish := s.onFinish
	s.mu.Unlock()
	if onFinish != nil {
		return onFinish(s.events)
	}
	return speech.Transcript{Mode: speech.ModeRaw, Purpose: speech.PurposeGeneral}, nil
}

func (s *realtimeTestSession) Cancel() error {
	s.mu.Lock()
	s.canceled = true
	s.mu.Unlock()
	return nil
}

func (s *realtimeTestSession) Close() error {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	return nil
}

type realtimeTestRuntime struct {
	mu      sync.Mutex
	cfg     speech.SessionConfig
	session *realtimeTestSession
	openErr error
}

func (r *realtimeTestRuntime) Start(context.Context) error { return nil }
func (r *realtimeTestRuntime) Transcribe(context.Context, speech.TranscribeRequest) (speech.Transcript, error) {
	return speech.Transcript{}, speech.ErrUnsupported
}
func (r *realtimeTestRuntime) NewSession(_ context.Context, cfg speech.SessionConfig) (speech.Session, error) {
	r.mu.Lock()
	r.cfg = cfg
	err := r.openErr
	sess := r.session
	r.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return sess, nil
}
func (r *realtimeTestRuntime) Synthesize(context.Context, speech.SynthesizeRequest) (speech.AudioStream, error) {
	return nil, speech.ErrUnsupported
}
func (r *realtimeTestRuntime) Capabilities(context.Context) (speech.Capabilities, error) {
	return speech.Capabilities{}, nil
}
func (r *realtimeTestRuntime) Close() error { return nil }

func pcm24kBytes(samples int) []byte {
	buf := make([]byte, samples*2)
	for i := 0; i < samples; i++ {
		binary.LittleEndian.PutUint16(buf[i*2:i*2+2], uint16(int16(1000)))
	}
	return buf
}

func newRealtimeTestServer(t *testing.T, rt speech.Runtime, lifecycle context.Context) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(nil)
	t.Cleanup(srv.Close)
	host := srv.Listener.Addr().String()
	srv.Config.Handler = ServiceHandler(ServiceOptions{
		AllowedHosts:   []string{host},
		AllowedOrigins: []string{"https://app.test"},
		Lifecycle:      lifecycle,
		Auth: func(_ context.Context, token string) (middleware.Scopes, error) {
			switch token {
			case "good":
				return middleware.NewScopes(middleware.ScopeInference), nil
			case "admin":
				return middleware.NewScopes(middleware.ScopeAdmin), nil
			default:
				return nil, speech.ErrUnauthenticated
			}
		},
		Realtime: ws.RealtimeSessionOptions{
			Runtime:          rt,
			SetupTimeout:     2 * time.Second,
			WriteTimeout:     2 * time.Second,
			MaxAudioDuration: 10 * time.Second,
		},
	})
	return srv
}

func wsURLFor(srv *httptest.Server, pathAndQuery string) string {
	return "ws://" + srv.Listener.Addr().String() + pathAndQuery
}

func validSessionUpdateJSON(model, language string) string {
	return `{"type":"session.update","session":{"type":"transcription","audio":{"input":{"format":{"type":"audio/pcm","rate":24000},"transcription":{"model":"` + model + `","language":"` + language + `"},"turn_detection":null}}}}`
}

func TestOpenAIRealtimeAuthAndRouting(t *testing.T) {
	sess := newRealtimeTestSession()
	rt := &realtimeTestRuntime{session: sess}
	srv := newRealtimeTestServer(t, rt, context.Background())
	client := srv.Client()

	cases := []struct {
		name   string
		method string
		path   string
		token  string
		origin string
		host   string
		want   int
	}{
		{"missing auth", http.MethodGet, "/openai/v1/realtime?model=zipformer-streaming-zh-en", "", "", "", http.StatusUnauthorized},
		{"bad token", http.MethodGet, "/openai/v1/realtime?model=zipformer-streaming-zh-en", "bad", "", "", http.StatusUnauthorized},
		{"wrong scope", http.MethodGet, "/openai/v1/realtime?model=zipformer-streaming-zh-en", "admin", "", "", http.StatusForbidden},
		{"bad origin", http.MethodGet, "/openai/v1/realtime?model=zipformer-streaming-zh-en", "good", "https://evil.test", "", http.StatusForbidden},
		{"bad host", http.MethodGet, "/openai/v1/realtime?model=zipformer-streaming-zh-en", "good", "", "evil.test", http.StatusMisdirectedRequest},
		{"query token rejected", http.MethodGet, "/openai/v1/realtime?model=zipformer-streaming-zh-en&token=good", "good", "", "", http.StatusBadRequest},
		{"query api_key rejected", http.MethodGet, "/openai/v1/realtime?model=zipformer-streaming-zh-en&api_key=good", "good", "", "", http.StatusBadRequest},
		{"missing model", http.MethodGet, "/openai/v1/realtime?intent=transcription", "good", "", "", http.StatusBadRequest},
		{"invalid query encoding", http.MethodGet, "/openai/v1/realtime?model=%ZZ", "good", "", "", http.StatusBadRequest},
		{"invalid intent", http.MethodGet, "/openai/v1/realtime?model=zipformer-streaming-zh-en&intent=conversation", "good", "", "", http.StatusBadRequest},
		{"wrong method", http.MethodPost, "/openai/v1/realtime?model=zipformer-streaming-zh-en", "good", "", "", http.StatusMethodNotAllowed},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequest(tc.method, srv.URL+tc.path, nil)
			if err != nil {
				t.Fatal(err)
			}
			if tc.token != "" {
				req.Header.Set("Authorization", "Bearer "+tc.token)
			}
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			if tc.host != "" {
				req.Host = tc.host
			}
			resp, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != tc.want {
				t.Fatalf("status=%d, want %d", resp.StatusCode, tc.want)
			}
		})
	}

	t.Run("nil runtime", func(t *testing.T) {
		nilSrv := newRealtimeTestServer(t, nil, context.Background())
		req, _ := http.NewRequest(http.MethodGet, nilSrv.URL+"/openai/v1/realtime?model=zipformer-streaming-zh-en", nil)
		req.Header.Set("Authorization", "Bearer good")
		resp, err := nilSrv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("status=%d, want 503", resp.StatusCode)
		}
	})
}

func TestOpenAIRealtimeSuccessMultiSegment(t *testing.T) {
	sess := newRealtimeTestSession()
	sess.onFeed = func(seq int, _ speech.AudioFrame, events chan<- speech.Event) error {
		if seq == 1 {
			// 发出一个 partial 和一个 final：partial 不可推送，final 必须在 commit 后才推送
			events <- speech.Event{
				Type:    speech.EventTranscriptPartial,
				Payload: speech.Segment{SegmentID: 1, Revision: 1, Text: "ignored partial"},
			}
			events <- speech.Event{
				Type:    speech.EventTranscriptFinal,
				Payload: speech.Segment{SegmentID: 1, Revision: 2, Text: "Hello."},
			}
		}
		return nil
	}
	sess.onFinish = func(events chan<- speech.Event) (speech.Transcript, error) {
		events <- speech.Event{
			Type:    speech.EventTranscriptFinal,
			Payload: speech.Segment{SegmentID: 2, Revision: 1, Text: "World"},
		}
		tr := speech.Transcript{
			RawText:      "Hello. World",
			SelectedText: "Hello. World",
			Mode:         speech.ModeRaw,
			Purpose:      speech.PurposeGeneral,
			Segments: []speech.Segment{
				{SegmentID: 1, Revision: 2, Text: "Hello."},
				{SegmentID: 2, Revision: 1, Text: "World"},
			},
			Warnings: []string{},
		}
		events <- speech.Event{Type: speech.EventSessionCompleted, Payload: tr}
		close(events)
		return tr, nil
	}
	sess.events <- speech.Event{
		Type:      speech.EventSessionCreated,
		SessionID: "sess-1",
		Seq:       1,
		Payload: speech.SessionCreatedPayload{
			Streaming:    speech.StreamingTrue,
			Segmentation: speech.SegmentationNative,
			SampleRate:   16000,
		},
	}

	rt := &realtimeTestRuntime{session: sess}
	srv := newRealtimeTestServer(t, rt, context.Background())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, _, err := websocket.Dial(ctx, wsURLFor(srv, "/openai/v1/realtime?model=zipformer-streaming-zh-en&intent=transcription"), &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer good"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()

	readEvent := func() map[string]any {
		_, data, err := conn.Read(ctx)
		if err != nil {
			t.Fatalf("read event: %v", err)
		}
		var evt map[string]any
		if err := json.Unmarshal(data, &evt); err != nil {
			t.Fatalf("unmarshal event: %v", err)
		}
		return evt
	}

	if evt := readEvent(); evt["type"] != "session.created" {
		t.Fatalf("first event=%v, want session.created", evt["type"])
	}

	if err := conn.Write(ctx, websocket.MessageText, []byte(validSessionUpdateJSON("zipformer-streaming-zh-en", "zh"))); err != nil {
		t.Fatal(err)
	}
	if evt := readEvent(); evt["type"] != "session.updated" {
		t.Fatalf("second event=%v, want session.updated", evt["type"])
	}

	if rt.cfg.Streaming != speech.StreamingTrue || rt.cfg.Mode != speech.ModeRaw || rt.cfg.Purpose != speech.PurposeGeneral {
		t.Fatalf("unexpected SessionConfig: %+v", rt.cfg)
	}

	// 发送 3 段 24kHz PCM16（共 24000 样本 = 1.0s）
	chunk := pcm24kBytes(8000)
	b64 := base64.StdEncoding.EncodeToString(chunk)
	for i := 0; i < 3; i++ {
		msg := `{"type":"input_audio_buffer.append","audio":"` + b64 + `"}`
		if err := conn.Write(ctx, websocket.MessageText, []byte(msg)); err != nil {
			t.Fatal(err)
		}
	}

	// 给异步 EventTranscriptFinal 足够时间到达服务端，随后直接 commit；
	// 服务端必须在 input_audio_buffer.committed 之后才推送 delta。
	time.Sleep(50 * time.Millisecond)

	if err := conn.Write(ctx, websocket.MessageText, []byte(`{"type":"input_audio_buffer.commit"}`)); err != nil {
		t.Fatal(err)
	}

	committed := readEvent()
	if committed["type"] != "input_audio_buffer.committed" {
		t.Fatalf("event=%v, want input_audio_buffer.committed", committed["type"])
	}
	itemID, _ := committed["item_id"].(string)
	if itemID == "" {
		t.Fatal("missing item_id")
	}

	var deltas []string
	var completed map[string]any
	for {
		evt := readEvent()
		switch evt["type"] {
		case "conversation.item.input_audio_transcription.delta":
			if evt["item_id"] != itemID {
				t.Fatalf("delta item_id=%v, want %s", evt["item_id"], itemID)
			}
			d, _ := evt["delta"].(string)
			deltas = append(deltas, d)
		case "conversation.item.input_audio_transcription.completed":
			completed = evt
		default:
			t.Fatalf("unexpected event type: %v", evt["type"])
		}
		if completed != nil {
			break
		}
	}

	if strings.Join(deltas, "") != "Hello. World" {
		t.Fatalf("deltas=%q joined=%q, want %q", deltas, strings.Join(deltas, ""), "Hello. World")
	}
	if completed["transcript"] != "Hello. World" || completed["item_id"] != itemID {
		t.Fatalf("unexpected completed event: %v", completed)
	}
	usage, _ := completed["usage"].(map[string]any)
	if usage["type"] != "duration" || usage["seconds"] != 1.0 {
		t.Fatalf("unexpected usage: %v", usage)
	}
	// 24kHz 1.0s 重采样到 16kHz 应为 16000 样本 = 32000 字节（flush 不丢尾）
	sess.mu.Lock()
	fedBytes := sess.fedBytes
	sess.mu.Unlock()
	if fedBytes != 32000 {
		t.Fatalf("fedBytes=%d, want 32000", fedBytes)
	}
}

func TestOpenAIRealtimeInvalidInputsAndErrors(t *testing.T) {
	cases := []struct {
		name    string
		setup   func(*realtimeTestSession, *realtimeTestRuntime)
		send    []string
		wantErr bool
	}{
		{
			name: "unsupported rate",
			send: []string{`{"type":"session.update","session":{"type":"transcription","audio":{"input":{"format":{"type":"audio/pcm","rate":16000},"transcription":{"model":"zipformer-streaming-zh-en"},"turn_detection":null}}}}`},
		},
		{
			name: "non-null turn_detection",
			send: []string{`{"type":"session.update","session":{"type":"transcription","audio":{"input":{"format":{"type":"audio/pcm","rate":24000},"transcription":{"model":"zipformer-streaming-zh-en"},"turn_detection":{"type":"server_vad"}}}}}`},
		},
		{
			name: "model mismatch",
			send: []string{`{"type":"session.update","session":{"type":"transcription","audio":{"input":{"format":{"type":"audio/pcm","rate":24000},"transcription":{"model":"other-model"},"turn_detection":null}}}}`},
		},
		{
			name: "append before session.update",
			send: []string{`{"type":"input_audio_buffer.append","audio":"AAAA"}`},
		},
		{
			name: "invalid base64",
			send: []string{
				validSessionUpdateJSON("zipformer-streaming-zh-en", "zh"),
				`{"type":"input_audio_buffer.append","audio":"!!!"}`,
			},
		},
		{
			name: "base64 with CRLF rejected",
			send: []string{
				validSessionUpdateJSON("zipformer-streaming-zh-en", "zh"),
				`{"type":"input_audio_buffer.append","audio":"AAAA\r\n"}`,
			},
		},
		{
			name: "duplicate json key rejected",
			send: []string{
				`{"type":"session.update","type":"session.update","session":{"type":"transcription","audio":{"input":{"format":{"type":"audio/pcm","rate":24000},"transcription":{"model":"zipformer-streaming-zh-en"},"turn_detection":null}}}}`,
			},
		},
		{
			name: "odd pcm bytes",
			send: []string{
				validSessionUpdateJSON("zipformer-streaming-zh-en", "zh"),
				`{"type":"input_audio_buffer.append","audio":"AA=="}`,
			},
		},
		{
			name: "unsupported command",
			send: []string{
				validSessionUpdateJSON("zipformer-streaming-zh-en", "zh"),
				`{"type":"response.create"}`,
			},
		},
		{
			name: "negotiation mismatch",
			setup: func(s *realtimeTestSession, _ *realtimeTestRuntime) {
				s.events <- speech.Event{
					Type:      speech.EventSessionCreated,
					SessionID: "sess-bad",
					Seq:       1,
					Payload: speech.SessionCreatedPayload{
						Streaming:    speech.StreamingOffline,
						Segmentation: speech.SegmentationCustom,
						SampleRate:   16000,
					},
				}
			},
			send: []string{validSessionUpdateJSON("zipformer-streaming-zh-en", "zh")},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sess := newRealtimeTestSession()
			rt := &realtimeTestRuntime{session: sess}
			if tc.setup != nil {
				tc.setup(sess, rt)
			} else {
				sess.events <- speech.Event{
					Type:      speech.EventSessionCreated,
					SessionID: "sess-ok",
					Seq:       1,
					Payload: speech.SessionCreatedPayload{
						Streaming:    speech.StreamingTrue,
						Segmentation: speech.SegmentationNative,
						SampleRate:   16000,
					},
				}
			}
			srv := newRealtimeTestServer(t, rt, context.Background())
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()

			conn, _, err := websocket.Dial(ctx, wsURLFor(srv, "/openai/v1/realtime?model=zipformer-streaming-zh-en"), &websocket.DialOptions{
				HTTPHeader: http.Header{"Authorization": []string{"Bearer good"}},
			})
			if err != nil {
				t.Fatal(err)
			}
			defer conn.CloseNow()

			// read session.created
			_, _, err = conn.Read(ctx)
			if err != nil {
				t.Fatal(err)
			}

			for _, msg := range tc.send {
				_ = conn.Write(ctx, websocket.MessageText, []byte(msg))
			}

			var gotErr bool
			for {
				_, data, err := conn.Read(ctx)
				if err != nil {
					break
				}
				var evt map[string]any
				if json.Unmarshal(data, &evt) == nil && evt["type"] == "error" {
					gotErr = true
				}
			}
			if !gotErr {
				t.Fatal("expected sanitized error event before close")
			}
		})
	}
}

func TestOpenAIRealtimeDisconnectAndCleanup(t *testing.T) {
	sess := newRealtimeTestSession()
	sess.events <- speech.Event{
		Type:      speech.EventSessionCreated,
		SessionID: "sess-cleanup",
		Seq:       1,
		Payload: speech.SessionCreatedPayload{
			Streaming:    speech.StreamingTrue,
			Segmentation: speech.SegmentationNative,
			SampleRate:   16000,
		},
	}
	rt := &realtimeTestRuntime{session: sess}
	lifecycle, cancelLifecycle := context.WithCancel(context.Background())
	defer cancelLifecycle()

	srv := newRealtimeTestServer(t, rt, lifecycle)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	conn, _, err := websocket.Dial(ctx, wsURLFor(srv, "/openai/v1/realtime?model=zipformer-streaming-zh-en"), &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer good"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _, _ = conn.Read(ctx) // session.created
	_ = conn.Write(ctx, websocket.MessageText, []byte(validSessionUpdateJSON("zipformer-streaming-zh-en", "zh")))
	_, _, _ = conn.Read(ctx) // session.updated

	// 客户端主动断开
	conn.Close(websocket.StatusNormalClosure, "bye")

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		sess.mu.Lock()
		done := sess.canceled && sess.closed && !sess.finished
		sess.mu.Unlock()
		if done {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("expected session.Cancel and session.Close without Finish on disconnect")
}

type blockingNewSessionRuntime struct {
	realtimeTestRuntime
	started chan struct{}
	release chan struct{}
}

func (r *blockingNewSessionRuntime) NewSession(_ context.Context, cfg speech.SessionConfig) (speech.Session, error) {
	r.mu.Lock()
	r.cfg = cfg
	r.mu.Unlock()
	close(r.started)
	<-r.release
	return r.session, nil
}

func TestOpenAIRealtimeReviewRegressions(t *testing.T) {
	t.Run("late NewSession closed on disconnect", func(t *testing.T) {
		sess := newRealtimeTestSession()
		rt := &blockingNewSessionRuntime{
			realtimeTestRuntime: realtimeTestRuntime{session: sess},
			started:             make(chan struct{}),
			release:             make(chan struct{}),
		}
		srv := newRealtimeTestServer(t, rt, context.Background())
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()

		conn, _, err := websocket.Dial(ctx, wsURLFor(srv, "/openai/v1/realtime?model=zipformer-streaming-zh-en"), &websocket.DialOptions{
			HTTPHeader: http.Header{"Authorization": []string{"Bearer good"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		_, _, _ = conn.Read(ctx) // session.created
		_ = conn.Write(ctx, websocket.MessageText, []byte(validSessionUpdateJSON("zipformer-streaming-zh-en", "zh")))
		<-rt.started

		// 客户端在 NewSession 返回前断开
		_ = conn.Close(websocket.StatusNormalClosure, "bye")
		time.Sleep(30 * time.Millisecond)
		close(rt.release)

		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			sess.mu.Lock()
			closed := sess.closed
			sess.mu.Unlock()
			if closed {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("expected late session from NewSession to be closed")
	})

	t.Run("duplicate session.update before EventSessionCreated rejected", func(t *testing.T) {
		sess := newRealtimeTestSession() // 不预先投递 EventSessionCreated
		rt := &realtimeTestRuntime{session: sess}
		srv := newRealtimeTestServer(t, rt, context.Background())
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()

		conn, _, err := websocket.Dial(ctx, wsURLFor(srv, "/openai/v1/realtime?model=zipformer-streaming-zh-en"), &websocket.DialOptions{
			HTTPHeader: http.Header{"Authorization": []string{"Bearer good"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer conn.CloseNow()
		_, _, _ = conn.Read(ctx) // session.created

		_ = conn.Write(ctx, websocket.MessageText, []byte(validSessionUpdateJSON("zipformer-streaming-zh-en", "zh")))
		time.Sleep(20 * time.Millisecond)
		_ = conn.Write(ctx, websocket.MessageText, []byte(validSessionUpdateJSON("zipformer-streaming-zh-en", "en")))

		_, data, err := conn.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var evt map[string]any
		if err := json.Unmarshal(data, &evt); err != nil || evt["type"] != "error" {
			t.Fatalf("expected error on duplicate session.update, got %s", data)
		}
	})

	t.Run("multiple pre-commit finals emitted separately", func(t *testing.T) {
		sess := newRealtimeTestSession()
		sess.events <- speech.Event{
			Type:      speech.EventSessionCreated,
			SessionID: "sess-multi",
			Seq:       1,
			Payload: speech.SessionCreatedPayload{
				Streaming:    speech.StreamingTrue,
				Segmentation: speech.SegmentationNative,
				SampleRate:   16000,
			},
		}
		sess.onFeed = func(seq int, _ speech.AudioFrame, events chan<- speech.Event) error {
			if seq == 1 {
				events <- speech.Event{Type: speech.EventTranscriptFinal, Payload: speech.Segment{SegmentID: 1, Text: "今天"}}
				events <- speech.Event{Type: speech.EventTranscriptFinal, Payload: speech.Segment{SegmentID: 2, Text: "天气"}}
			}
			return nil
		}
		sess.onFinish = func(events chan<- speech.Event) (speech.Transcript, error) {
			tr := speech.Transcript{RawText: "今天天气", Mode: speech.ModeRaw, Purpose: speech.PurposeGeneral}
			events <- speech.Event{Type: speech.EventSessionCompleted, Payload: tr}
			close(events)
			return tr, nil
		}
		rt := &realtimeTestRuntime{session: sess}
		srv := newRealtimeTestServer(t, rt, context.Background())
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()

		conn, _, err := websocket.Dial(ctx, wsURLFor(srv, "/openai/v1/realtime?model=zipformer-streaming-zh-en"), &websocket.DialOptions{
			HTTPHeader: http.Header{"Authorization": []string{"Bearer good"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer conn.CloseNow()
		_, _, _ = conn.Read(ctx) // session.created
		_ = conn.Write(ctx, websocket.MessageText, []byte(validSessionUpdateJSON("zipformer-streaming-zh-en", "zh")))
		_, _, _ = conn.Read(ctx) // session.updated

		b64 := base64.StdEncoding.EncodeToString(pcm24kBytes(2400))
		_ = conn.Write(ctx, websocket.MessageText, []byte(`{"type":"input_audio_buffer.append","audio":"`+b64+`"}`))
		time.Sleep(40 * time.Millisecond)
		_ = conn.Write(ctx, websocket.MessageText, []byte(`{"type":"input_audio_buffer.commit"}`))

		var deltas []string
		var completed string
		for {
			_, data, err := conn.Read(ctx)
			if err != nil {
				break
			}
			var evt map[string]any
			if err := json.Unmarshal(data, &evt); err != nil {
				t.Fatal(err)
			}
			switch evt["type"] {
			case "conversation.item.input_audio_transcription.delta":
				deltas = append(deltas, evt["delta"].(string))
			case "conversation.item.input_audio_transcription.completed":
				completed, _ = evt["transcript"].(string)
			}
		}
		if len(deltas) != 2 || deltas[0] != "今天" || deltas[1] != "天气" || completed != "今天天气" {
			t.Fatalf("deltas=%v completed=%q", deltas, completed)
		}
	})

	t.Run("completion RawText mismatch fails without completed event", func(t *testing.T) {
		sess := newRealtimeTestSession()
		sess.events <- speech.Event{
			Type:      speech.EventSessionCreated,
			SessionID: "sess-mismatch",
			Seq:       1,
			Payload: speech.SessionCreatedPayload{
				Streaming:    speech.StreamingTrue,
				Segmentation: speech.SegmentationNative,
				SampleRate:   16000,
			},
		}
		sess.onFinish = func(events chan<- speech.Event) (speech.Transcript, error) {
			// 未发 EventTranscriptFinal 却在 Completed 带了非空 RawText：禁止冒充增量或发截断完成稿
			tr := speech.Transcript{RawText: "missing delta", Mode: speech.ModeRaw, Purpose: speech.PurposeGeneral}
			events <- speech.Event{Type: speech.EventSessionCompleted, Payload: tr}
			close(events)
			return tr, nil
		}
		rt := &realtimeTestRuntime{session: sess}
		srv := newRealtimeTestServer(t, rt, context.Background())
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()

		conn, _, err := websocket.Dial(ctx, wsURLFor(srv, "/openai/v1/realtime?model=zipformer-streaming-zh-en"), &websocket.DialOptions{
			HTTPHeader: http.Header{"Authorization": []string{"Bearer good"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer conn.CloseNow()
		_, _, _ = conn.Read(ctx) // session.created
		_ = conn.Write(ctx, websocket.MessageText, []byte(validSessionUpdateJSON("zipformer-streaming-zh-en", "zh")))
		_, _, _ = conn.Read(ctx) // session.updated

		b64 := base64.StdEncoding.EncodeToString(pcm24kBytes(2400))
		_ = conn.Write(ctx, websocket.MessageText, []byte(`{"type":"input_audio_buffer.append","audio":"`+b64+`"}`))
		_ = conn.Write(ctx, websocket.MessageText, []byte(`{"type":"input_audio_buffer.commit"}`))

		var gotErr, gotCompleted bool
		for {
			_, data, err := conn.Read(ctx)
			if err != nil {
				break
			}
			var evt map[string]any
			if json.Unmarshal(data, &evt) == nil {
				if evt["type"] == "error" {
					gotErr = true
				}
				if evt["type"] == "conversation.item.input_audio_transcription.completed" {
					gotCompleted = true
				}
			}
		}
		if !gotErr || gotCompleted {
			t.Fatalf("gotErr=%v gotCompleted=%v, want error without completed", gotErr, gotCompleted)
		}
	})
}

func TestOpenAIRealtimeLifecycleAndLimits(t *testing.T) {
	t.Run("lifecycle shutdown cancels session", func(t *testing.T) {
		sess := newRealtimeTestSession()
		sess.events <- speech.Event{
			Type:      speech.EventSessionCreated,
			SessionID: "sess-life",
			Seq:       1,
			Payload: speech.SessionCreatedPayload{
				Streaming:    speech.StreamingTrue,
				Segmentation: speech.SegmentationNative,
				SampleRate:   16000,
			},
		}
		rt := &realtimeTestRuntime{session: sess}
		lifecycle, cancelLifecycle := context.WithCancel(context.Background())
		srv := newRealtimeTestServer(t, rt, lifecycle)
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()

		conn, _, err := websocket.Dial(ctx, wsURLFor(srv, "/openai/v1/realtime?model=zipformer-streaming-zh-en"), &websocket.DialOptions{
			HTTPHeader: http.Header{"Authorization": []string{"Bearer good"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer conn.CloseNow()
		_, _, _ = conn.Read(ctx) // session.created
		_ = conn.Write(ctx, websocket.MessageText, []byte(validSessionUpdateJSON("zipformer-streaming-zh-en", "zh")))
		_, _, _ = conn.Read(ctx) // session.updated

		cancelLifecycle()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			sess.mu.Lock()
			done := sess.canceled && sess.closed
			sess.mu.Unlock()
			if done {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("expected session.Cancel and session.Close on lifecycle cancel")
	})

	t.Run("sanitized runtime error", func(t *testing.T) {
		sess := newRealtimeTestSession()
		sess.events <- speech.Event{
			Type:      speech.EventSessionCreated,
			SessionID: "sess-err",
			Seq:       1,
			Payload: speech.SessionCreatedPayload{
				Streaming:    speech.StreamingTrue,
				Segmentation: speech.SegmentationNative,
				SampleRate:   16000,
			},
		}
		sess.onFeed = func(_ int, _ speech.AudioFrame, events chan<- speech.Event) error {
			events <- speech.Event{
				Type: speech.EventError,
				Payload: speech.ErrorPayload{
					Error:    speech.ErrorBody{Code: speech.CodeInternal, Message: "secret-internal-path /Users/private/token"},
					Terminal: true,
				},
			}
			return nil
		}
		rt := &realtimeTestRuntime{session: sess}
		srv := newRealtimeTestServer(t, rt, context.Background())
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()

		conn, _, err := websocket.Dial(ctx, wsURLFor(srv, "/openai/v1/realtime?model=zipformer-streaming-zh-en"), &websocket.DialOptions{
			HTTPHeader: http.Header{"Authorization": []string{"Bearer good"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer conn.CloseNow()
		_, _, _ = conn.Read(ctx) // session.created
		_ = conn.Write(ctx, websocket.MessageText, []byte(validSessionUpdateJSON("zipformer-streaming-zh-en", "zh")))
		_, _, _ = conn.Read(ctx) // session.updated

		b64 := base64.StdEncoding.EncodeToString(pcm24kBytes(2400))
		_ = conn.Write(ctx, websocket.MessageText, []byte(`{"type":"input_audio_buffer.append","audio":"`+b64+`"}`))

		_, data, err := conn.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "secret-internal-path") {
			t.Fatalf("error leaked internal details: %s", data)
		}
		var evt map[string]any
		if err := json.Unmarshal(data, &evt); err != nil || evt["type"] != "error" {
			t.Fatalf("expected error event, got %s", data)
		}
	})

	t.Run("empty commit rejected", func(t *testing.T) {
		sess := newRealtimeTestSession()
		sess.events <- speech.Event{
			Type:      speech.EventSessionCreated,
			SessionID: "sess-empty",
			Seq:       1,
			Payload: speech.SessionCreatedPayload{
				Streaming:    speech.StreamingTrue,
				Segmentation: speech.SegmentationNative,
				SampleRate:   16000,
			},
		}
		rt := &realtimeTestRuntime{session: sess}
		srv := newRealtimeTestServer(t, rt, context.Background())
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()

		conn, _, err := websocket.Dial(ctx, wsURLFor(srv, "/openai/v1/realtime?model=zipformer-streaming-zh-en"), &websocket.DialOptions{
			HTTPHeader: http.Header{"Authorization": []string{"Bearer good"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer conn.CloseNow()
		_, _, _ = conn.Read(ctx) // session.created
		_ = conn.Write(ctx, websocket.MessageText, []byte(validSessionUpdateJSON("zipformer-streaming-zh-en", "zh")))
		_, _, _ = conn.Read(ctx) // session.updated
		_ = conn.Write(ctx, websocket.MessageText, []byte(`{"type":"input_audio_buffer.commit"}`))

		_, data, err := conn.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var evt map[string]any
		if err := json.Unmarshal(data, &evt); err != nil || evt["type"] != "error" {
			t.Fatalf("expected error event, got %s", data)
		}
	})
}
