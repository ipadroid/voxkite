package client

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/ipadroid/voxkite/pkg/speech"
)

type dialTimeout struct{}

func (dialTimeout) Error() string   { return "private transport diagnostic" }
func (dialTimeout) Timeout() bool   { return true }
func (dialTimeout) Temporary() bool { return true }
func (dialTimeout) Unwrap() error   { return context.DeadlineExceeded }

func TestOpenRealtimeDoesNotRetryHandshakeTimeout(t *testing.T) {
	attempts := 0
	c, err := New(Options{
		Endpoint:    "https://example.test",
		MaxAttempts: 3,
		Token:       func(context.Context) (string, error) { return "secret", nil },
		HTTPClient: &http.Client{Transport: clientRoundTripFunc(func(*http.Request) (*http.Response, error) {
			attempts++
			return nil, dialTimeout{}
		})},
	})
	if err != nil {
		t.Fatal(err)
	}
	conn, _, err := c.openRealtime(context.Background(), speech.SessionConfig{Model: "model"})
	if conn != nil || !errors.Is(err, context.DeadlineExceeded) || attempts != 1 {
		t.Fatalf("conn=%v err=%v attempts=%d", conn, err, attempts)
	}
}

func TestOpenRealtimeRejectsOversizedCreateBeforeDial(t *testing.T) {
	c, err := New(Options{
		Endpoint: "https://example.test",
		Token: func(context.Context) (string, error) {
			t.Error("oversized command reached authorization")
			return "", speech.ErrUnauthenticated
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	conn, _, err := c.openRealtime(context.Background(), speech.SessionConfig{Model: strings.Repeat("x", 16*1024)})
	if conn != nil || speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("conn=%v err=%v", conn, err)
	}
}

func TestOpenRealtime(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		if r.URL.Path != "/prefix/v1/realtime" || r.Header.Get("Authorization") != "Bearer secret" {
			t.Errorf("bad request: %s", r.URL.Path)
			http.Error(w, "bad", 400)
			return
		}
		if attempts.Load() == 1 {
			http.Error(w, "private", 503)
			return
		}
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"voxkite.v1"}})
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.CloseNow()
		_, msg, err := conn.Read(r.Context())
		if err != nil {
			t.Error(err)
			return
		}
		if !strings.Contains(string(msg), `"request_id":"create"`) || !strings.Contains(string(msg), `"purpose":"general"`) {
			t.Errorf("create: %s", msg)
		}
		err = conn.Write(r.Context(), websocket.MessageText, []byte(`{"v":1,"type":"session.created","request_id":"create","session_id":"3f79acbc-1d79-4d5b-9778-3f1e4f566e11","seq":1,"payload":{"streaming":"offline","segmentation":"custom","sample_rate":16000}}`))
		if err != nil {
			t.Error(err)
			return
		}
		_, _, err = conn.Read(r.Context())
		if err != nil {
			t.Error(err)
			return
		}
		_ = conn.Write(r.Context(), websocket.MessageText, []byte("after"))
	}))
	defer server.Close()
	c, err := New(Options{Endpoint: server.URL + "/prefix", MaxAttempts: 2, Token: func(context.Context) (string, error) { return "secret", nil }})
	if err != nil {
		t.Fatal(err)
	}
	conn, ev, err := c.openRealtime(context.Background(), speech.SessionConfig{Model: "model"})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	if ev.Type != speech.EventSessionCreated || attempts.Load() != 2 {
		t.Fatalf("event=%v attempts=%d", ev, attempts.Load())
	}
	if err := conn.Write(context.Background(), websocket.MessageText, []byte("after")); err != nil {
		t.Fatal(err)
	}
	_, msg, err := conn.Read(context.Background())
	if err != nil || string(msg) != "after" {
		t.Fatalf("read %q: %v", msg, err)
	}
}

func TestOpenRealtimeRejectsCreateResponses(t *testing.T) {
	for _, body := range []string{
		`{"error":{"code":"UNAVAILABLE","message":"secret"}}`,
		`{"v":1,"type":"error","request_id":"create","payload":{"error":{"code":"FORBIDDEN","message":"secret"},"terminal":true}}`,
		`{"v":1,"type":"session.created","request_id":"create","session_id":"bad","seq":1,"payload":{}}`,
		`{"v":1,"type":"session.created","request_id":"create","session_id":"3f79acbc-1d79-4d5b-9778-3f1e4f566e11","seq":2,"payload":{"streaming":"offline","segmentation":"custom","sample_rate":16000}}`,
	} {
		t.Run(body, func(t *testing.T) {
			var attempts atomic.Int32
			closed := make(chan bool, 1)
			s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				attempts.Add(1)
				conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"voxkite.v1"}})
				if err != nil {
					t.Error(err)
					return
				}
				defer conn.CloseNow()
				if _, _, err = conn.Read(r.Context()); err != nil {
					t.Error(err)
					return
				}
				if err = conn.Write(r.Context(), websocket.MessageText, []byte(body)); err != nil {
					t.Error(err)
					return
				}
				_, _, err = conn.Read(r.Context())
				closed <- err != nil
			}))
			defer s.Close()
			c, err := New(Options{Endpoint: s.URL, HTTPClient: s.Client(), MaxAttempts: 3, Token: func(context.Context) (string, error) { return "secret", nil }})
			if err != nil {
				t.Fatal(err)
			}
			conn, _, err := c.openRealtime(context.Background(), speech.SessionConfig{Model: "m"})
			if conn != nil || err == nil || strings.Contains(err.Error(), "secret") {
				t.Fatalf("conn=%v err=%v", conn, err)
			}
			if attempts.Load() != 1 || !<-closed {
				t.Fatalf("attempts=%d or connection not closed", attempts.Load())
			}
		})
	}
}

func TestOpenRealtimeHTTPErrorRedacted(t *testing.T) {
	var attempts atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		http.Error(w, `secret`, http.StatusUnauthorized)
	}))
	defer s.Close()
	c, err := New(Options{Endpoint: s.URL, MaxAttempts: 3, Token: func(context.Context) (string, error) { return "secret", nil }})
	if err != nil {
		t.Fatal(err)
	}
	conn, _, err := c.openRealtime(context.Background(), speech.SessionConfig{Model: "m"})
	if conn != nil || speech.CodeOf(err) != speech.CodeUnauthenticated || strings.Contains(err.Error(), "secret") || attempts.Load() != 1 {
		t.Fatalf("conn=%v err=%v attempts=%d", conn, err, attempts.Load())
	}
}

func TestAdmissionOutcomes(t *testing.T) {
	for _, tc := range []struct {
		name, reply string
		want        speech.Code
		unknown     bool
	}{
		{"accepted", `{"v":1,"type":"audio.admission","session_id":"3f79acbc-1d79-4d5b-9778-3f1e4f566e11","payload":{"frame_seq":1,"start_sample":0,"accepted_samples":1}}`, "", false},
		{"rejected", `{"v":1,"type":"audio.admission","session_id":"3f79acbc-1d79-4d5b-9778-3f1e4f566e11","payload":{"frame_seq":1,"start_sample":0,"accepted_samples":0,"error":{"code":"BACKPRESSURE","message":"full","retryable":true}}}`, speech.CodeBackpressure, false},
		{"mismatch", `{"v":1,"type":"audio.admission","session_id":"3f79acbc-1d79-4d5b-9778-3f1e4f566e11","payload":{"frame_seq":1,"start_sample":0,"accepted_samples":2}}`, "", true},
		{"disconnect", "", "", true},
		{"timeout", "wait", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"voxkite.v1"}})
				if err != nil {
					return
				}
				defer conn.CloseNow()
				_, create, err := conn.Read(r.Context())
				if err != nil {
					return
				}
				if !strings.Contains(string(create), `"audio_admission":"v1"`) {
					t.Error("missing offer")
				}
				err = conn.Write(r.Context(), websocket.MessageText, []byte(`{"v":1,"type":"session.created","request_id":"create","session_id":"3f79acbc-1d79-4d5b-9778-3f1e4f566e11","seq":1,"payload":{"streaming":"offline","segmentation":"custom","sample_rate":16000,"audio_admission":"v1"}}`))
				if err != nil {
					return
				}
				if _, _, err = conn.Read(r.Context()); err != nil {
					return
				}
				if tc.reply == "wait" {
					<-r.Context().Done()
					return
				}
				if tc.reply == "" {
					return
				}
				if err = conn.Write(r.Context(), websocket.MessageText, []byte(tc.reply)); err != nil {
					return
				}
				<-r.Context().Done()
			}))
			defer server.Close()
			c, err := New(Options{Endpoint: server.URL, RequestTimeout: 150 * time.Millisecond, ConfirmAudioAdmission: true, Token: func(context.Context) (string, error) { return "token", nil }})
			if err != nil {
				t.Fatal(err)
			}
			s, err := c.NewSession(context.Background(), speech.SessionConfig{Model: "m"})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			err = s.Feed(context.Background(), speech.AudioFrame{Format: speech.FormatPCM16Mono16k, Data: []byte{1, 2}})
			if errors.Is(err, speech.ErrAudioAdmissionUnknown) != tc.unknown || (tc.want != "" && speech.CodeOf(err) != tc.want) || (!tc.unknown && tc.want == "" && err != nil) {
				t.Fatalf("Feed = %v", err)
			}
		})
	}
}

func TestAdmissionFinishAndCancelRace(t *testing.T) {
	for _, canceling := range []bool{false, true} {
		t.Run(fmt.Sprint(canceling), func(t *testing.T) {
			received := make(chan struct{})
			release := make(chan struct{})
			commands := make(chan string, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"voxkite.v1"}})
				if err != nil {
					return
				}
				defer conn.CloseNow()
				if _, _, err = conn.Read(r.Context()); err != nil {
					return
				}
				if err = conn.Write(r.Context(), websocket.MessageText, []byte(`{"v":1,"type":"session.created","request_id":"create","session_id":"3f79acbc-1d79-4d5b-9778-3f1e4f566e11","seq":1,"payload":{"streaming":"offline","segmentation":"custom","sample_rate":16000,"audio_admission":"v1"}}`)); err != nil {
					return
				}
				if _, _, err = conn.Read(r.Context()); err != nil {
					return
				}
				close(received)
				if !canceling {
					<-release
					if err = conn.Write(r.Context(), websocket.MessageText, []byte(`{"v":1,"type":"audio.admission","session_id":"3f79acbc-1d79-4d5b-9778-3f1e4f566e11","payload":{"frame_seq":1,"start_sample":0,"accepted_samples":1}}`)); err != nil {
						return
					}
				}
				_, msg, err := conn.Read(r.Context())
				if err != nil {
					return
				}
				commands <- string(msg)
				if canceling {
					_ = conn.Write(r.Context(), websocket.MessageText, []byte(`{"v":1,"type":"session.canceled","request_id":"cancel","session_id":"3f79acbc-1d79-4d5b-9778-3f1e4f566e11","seq":2,"payload":{}}`))
				} else {
					_ = conn.Write(r.Context(), websocket.MessageText, []byte(`{"v":1,"type":"session.completed","request_id":"finish","session_id":"3f79acbc-1d79-4d5b-9778-3f1e4f566e11","seq":2,"payload":{"raw_text":"","selected_text":"","mode":"raw","purpose":"general","segments":[],"warnings":[]}}`))
				}
			}))
			defer server.Close()
			c, err := New(Options{Endpoint: server.URL, RequestTimeout: time.Second, ConfirmAudioAdmission: true, Token: func(context.Context) (string, error) { return "token", nil }})
			if err != nil {
				t.Fatal(err)
			}
			s, err := c.NewSession(context.Background(), speech.SessionConfig{Model: "m"})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			fed := make(chan error, 1)
			go func() {
				fed <- s.Feed(context.Background(), speech.AudioFrame{Format: speech.FormatPCM16Mono16k, Data: []byte{1, 2}})
			}()
			<-received
			done := make(chan error, 1)
			go func() {
				if canceling {
					done <- s.Cancel()
				} else {
					_, e := s.Finish(context.Background())
					done <- e
				}
			}()
			if !canceling {
				select {
				case cmd := <-commands:
					t.Fatalf("finish before confirmation: %s", cmd)
				case <-time.After(30 * time.Millisecond):
				}
				close(release)
			}
			cmd := <-commands
			expected := "session.finish"
			if canceling {
				expected = "session.cancel"
			}
			if !strings.Contains(cmd, expected) {
				t.Fatalf("command %s", cmd)
			}
			feedErr := <-fed
			if canceling && !errors.Is(feedErr, speech.ErrAudioAdmissionUnknown) {
				t.Fatalf("feed = %v", feedErr)
			}
			if !canceling && feedErr != nil {
				t.Fatal(feedErr)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestConfirmedFeedDeadlineDuringWrite(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"voxkite.v1"}})
		if err != nil {
			return
		}
		defer conn.CloseNow()
		if _, _, err = conn.Read(r.Context()); err != nil {
			return
		}
		if err = conn.Write(r.Context(), websocket.MessageText, []byte(`{"v":1,"type":"session.created","request_id":"create","session_id":"3f79acbc-1d79-4d5b-9778-3f1e4f566e11","seq":1,"payload":{"streaming":"offline","segmentation":"custom","sample_rate":16000,"audio_admission":"v1"}}`)); err != nil {
			return
		}
		<-r.Context().Done()
	}))
	defer server.Close()
	c, err := New(Options{Endpoint: server.URL, RequestTimeout: time.Second, ConfirmAudioAdmission: true, Token: func(context.Context) (string, error) { return "token", nil }})
	if err != nil {
		t.Fatal(err)
	}
	session, err := c.NewSession(context.Background(), speech.SessionConfig{Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	s := session.(*remoteSession)
	writer, err := s.conn.Writer(context.Background(), websocket.MessageText)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	err = s.Feed(ctx, speech.AudioFrame{Format: speech.FormatPCM16Mono16k, Data: []byte{1, 2}})
	if !errors.Is(err, speech.ErrAudioAdmissionUnknown) || time.Since(start) > 500*time.Millisecond {
		t.Fatalf("Feed = %v after %v", err, time.Since(start))
	}
}
