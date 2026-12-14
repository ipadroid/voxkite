package compat_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/ipadroid/voxkite/pkg/client"
	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestRealtimeStreamingNegotiation(t *testing.T) {
	const created = `{"v":1,"type":"session.created","request_id":"create","session_id":"3f79acbc-1d79-4d5b-9778-3f1e4f566e11","seq":1,"payload":{"streaming":%q,"segmentation":"custom","sample_rate":16000}}`
	for _, tt := range []struct {
		name                string
		request, negotiated speech.Streaming
		confirm             bool
		wantErr             string
	}{
		{name: "legacy", negotiated: speech.StreamingOffline},
		{name: "offline", request: speech.StreamingOffline, negotiated: speech.StreamingOffline},
		{name: "simulated", request: speech.StreamingSimulated, negotiated: speech.StreamingOffline},
		{name: "true", request: speech.StreamingTrue, negotiated: speech.StreamingTrue, confirm: true},
		{name: "offline downgrade", request: speech.StreamingTrue, negotiated: speech.StreamingOffline, wantErr: "true_streaming"},
		{name: "simulated downgrade", request: speech.StreamingTrue, negotiated: speech.StreamingSimulated, wantErr: "true_streaming"},
		{name: "unsupported peer", request: speech.StreamingTrue, wantErr: "remote request failed"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			captured := make(chan []byte, 1)
			disconnected := make(chan bool, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer test-token" {
					t.Error("missing inference authorization")
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"voxkite.v1"}})
				if err != nil {
					t.Error(err)
					return
				}
				defer conn.CloseNow()
				typ, data, err := conn.Read(ctx)
				if err != nil || typ != websocket.MessageText {
					t.Errorf("session.create message type %v: %v", typ, err)
					return
				}
				captured <- data
				response := `{"error":{"code":"UNSUPPORTED","message":"private"}}`
				if tt.negotiated != "" {
					response = fmt.Sprintf(created, tt.negotiated)
				}
				if err := conn.Write(ctx, websocket.MessageText, []byte(response)); err != nil {
					t.Error(err)
					return
				}
				_, _, err = conn.Read(ctx)
				disconnected <- err != nil && ctx.Err() == nil
			}))
			defer srv.Close()
			c, err := client.New(client.Options{Endpoint: srv.URL, ConfirmAudioAdmission: tt.confirm, Token: func(context.Context) (string, error) { return "test-token", nil }})
			if err != nil {
				t.Fatal(err)
			}
			session, err := c.NewSession(ctx, speech.SessionConfig{Model: "m", Streaming: tt.request})
			if session != nil {
				defer session.Close()
			}
			select {
			case data := <-captured:
				env, decodeErr := protocol.Decode(data)
				if decodeErr != nil || env.Type != protocol.CmdSessionCreate || env.RequestID != "create" {
					t.Fatalf("session.create = %s, %v", data, decodeErr)
				}
				want := `{"model":"m","mode":"raw","purpose":"general"`
				if tt.request != "" {
					want += fmt.Sprintf(`,"streaming":%q`, tt.request)
				}
				if tt.confirm {
					want += fmt.Sprintf(`,"audio_admission":%q`, protocol.RealtimeAudioAdmissionV1)
				}
				if string(env.Payload) != want+"}" {
					t.Fatalf("session.create payload = %s, want %s}", env.Payload, want)
				}
			default:
				t.Fatalf("SDK sent no session.create frame: %v", err)
			}
			if tt.wantErr != "" {
				if session != nil || !errors.Is(err, speech.ErrUnsupported) || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("session=%v error=%v, want UNSUPPORTED mentioning %q", session, err, tt.wantErr)
				}
				select {
				case closed := <-disconnected:
					if !closed {
						t.Fatal("peer did not observe the SDK closing the rejected connection")
					}
				case <-ctx.Done():
					t.Fatal("peer did not observe a disconnect")
				}
				return
			}
			if err != nil || session == nil {
				t.Fatalf("session=%v error=%v", session, err)
			}
			event := <-session.Events()
			if p, ok := event.Payload.(speech.SessionCreatedPayload); event.Type != speech.EventSessionCreated || !ok || p.Streaming != tt.negotiated {
				t.Fatalf("created = %+v, want streaming %q", event, tt.negotiated)
			}
		})
	}
}

func TestRealtimeStreamingRejectsUnknownBeforeAuthorization(t *testing.T) {
	c, err := client.New(client.Options{
		Endpoint: "https://example.test",
		Token: func(context.Context) (string, error) {
			t.Error("unknown streaming value reached authorization")
			return "", speech.ErrUnauthenticated
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	session, err := c.NewSession(context.Background(), speech.SessionConfig{Model: "m", Streaming: "telepathy"})
	if session != nil || !errors.Is(err, speech.ErrInvalidArgument) {
		t.Fatalf("session=%v error=%v, want INVALID_ARGUMENT", session, err)
	}
}
