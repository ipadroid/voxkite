package remote

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/ipadroid/voxkite/pkg/client"
	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestLifecycleContract(t *testing.T) {
	var calls atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer secret" {
			w.WriteHeader(401)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"models":[{"id":"m","version":"1","provider":"p","task":"asr","verification":"verified","capabilities":["offline","languages:zh,en"]}]}`))
	}))
	defer s.Close()
	rt, err := New(client.Options{Endpoint: s.URL, Token: func(context.Context) (string, error) { return "secret", nil }})
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 0 {
		t.Fatal("constructor connected")
	}
	if _, err = rt.Capabilities(context.Background()); !errors.Is(err, speech.ErrUnavailable) {
		t.Fatalf("before start: %v", err)
	}
	if err = rt.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err = rt.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatalf("start calls: %d", calls.Load())
	}
	caps, err := rt.Capabilities(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if caps.Mode != "remote" || len(caps.Models) != 1 || caps.Models[0].Streaming != speech.StreamingOffline || len(caps.Models[0].Languages) != 2 {
		t.Fatalf("capabilities: %+v", caps)
	}
	if _, err = rt.Synthesize(context.Background(), speech.SynthesizeRequest{}); !errors.Is(err, speech.ErrUnsupported) {
		t.Fatalf("tts: %v", err)
	}
	if calls.Load() != 2 {
		t.Fatalf("unexpected requests: %d", calls.Load())
	}
	if err = rt.Close(); err != nil {
		t.Fatal(err)
	}
	if err = rt.Start(context.Background()); !errors.Is(err, speech.ErrUnavailable) {
		t.Fatalf("closed start: %v", err)
	}
}

const catalog = `{"models":[]}`

func TestStartPassesCallerValuesToTokenProvider(t *testing.T) {
	type tokenContextKey struct{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer scoped-test-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if _, err := io.WriteString(w, catalog); err != nil {
			t.Error(err)
		}
	}))
	defer srv.Close()
	opts := options(srv.URL)
	opts.Token = func(ctx context.Context) (string, error) {
		token, _ := ctx.Value(tokenContextKey{}).(string)
		return token, nil
	}
	rt, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	ctx := context.WithValue(context.Background(), tokenContextKey{}, "scoped-test-token")
	if err := rt.Start(ctx); err != nil {
		t.Fatalf("start with scoped authentication: %v", err)
	}
}

func options(url string) client.Options {
	return client.Options{Endpoint: url, RequestTimeout: time.Second, Token: func(context.Context) (string, error) { return "token", nil }}
}

func TestConcurrentStartAndRetry(t *testing.T) {
	var count atomic.Int32
	entered := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := count.Add(1)
		if n == 1 {
			w.WriteHeader(403)
			return
		}
		if n == 2 {
			close(entered)
			<-release
		}
		_, _ = io.WriteString(w, catalog)
	}))
	defer srv.Close()
	rt, _ := New(options(srv.URL))
	defer rt.Close()
	if err := rt.Start(context.Background()); speech.CodeOf(err) != speech.CodeForbidden {
		t.Fatalf("first: %v", err)
	}
	var wg sync.WaitGroup
	results := make(chan error, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); results <- rt.Start(context.Background()) }()
	}
	<-entered
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := rt.Start(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled: %v", err)
	}
	close(release)
	wg.Wait()
	close(results)
	for err := range results {
		if err != nil {
			t.Fatal(err)
		}
	}
	if count.Load() != 2 {
		t.Fatalf("requests: %d", count.Load())
	}
}

func TestHTTPAndSession(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			_, _ = io.WriteString(w, catalog)
		case "/v1/audio/transcriptions":
			_, err := io.Copy(io.Discard, r.Body)
			if err != nil {
				return
			}
			_, _ = io.WriteString(w, `{"raw_text":"原文","selected_text":"原文","mode":"raw","purpose":"general","segments":[],"warnings":[]}`)
		case "/v1/realtime":
			c, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"voxkite.v1"}})
			if err != nil {
				return
			}
			defer c.CloseNow()
			if _, _, err = c.Read(r.Context()); err != nil {
				return
			}
			if err = c.Write(r.Context(), websocket.MessageText, []byte(`{"v":1,"type":"session.created","request_id":"create","session_id":"3f79acbc-1d79-4d5b-9778-3f1e4f566e11","seq":1,"payload":{"streaming":"offline","segmentation":"custom","sample_rate":16000}}`)); err != nil {
				return
			}
			for {
				typ, _, err := c.Read(r.Context())
				if err != nil {
					return
				}
				if typ == websocket.MessageText {
					break
				}
			}
			_ = c.Write(r.Context(), websocket.MessageText, []byte(`{"v":1,"type":"session.completed","session_id":"3f79acbc-1d79-4d5b-9778-3f1e4f566e11","seq":2,"payload":{"raw_text":"原文","selected_text":"原文","mode":"raw","purpose":"general","segments":[],"warnings":[]}}`))
		}
	}))
	defer srv.Close()
	rt, _ := New(options(srv.URL))
	defer rt.Close()
	if err := rt.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	result, err := rt.Transcribe(context.Background(), speech.TranscribeRequest{Model: "m", Audio: strings.NewReader("audio")})
	if err != nil || result.RawText != "原文" {
		t.Fatalf("transcribe: %+v %v", result, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	session, err := rt.NewSession(ctx, speech.SessionConfig{Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	if err = session.Feed(context.Background(), speech.AudioFrame{Format: speech.FormatPCM16Mono16k, Data: make([]byte, 320)}); err != nil {
		t.Fatal(err)
	}
	result, err = session.Finish(context.Background())
	if err != nil || result.RawText != "原文" {
		t.Fatalf("session: %+v %v", result, err)
	}
	_ = session.Close()
}

func TestCloseCancelsProbe(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { close(entered); <-release }))
	defer srv.Close()
	defer close(release)
	rt, _ := New(options(srv.URL))
	result := make(chan error, 1)
	go func() { result <- rt.Start(context.Background()) }()
	<-entered
	_ = rt.Close()
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("probe succeeded")
		}
	case <-time.After(time.Second):
		t.Fatal("probe not canceled")
	}
}

func TestCloseCancelsOperations(t *testing.T) {
	for _, path := range []string{"/v1/models", "/v1/audio/transcriptions", "/v1/realtime"} {
		t.Run(path, func(t *testing.T) {
			entered := make(chan struct{})
			release := make(chan struct{})
			var models atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/models" && (path != "/v1/models" || models.Add(1) == 1) {
					_, _ = io.WriteString(w, catalog)
					return
				}
				close(entered)
				<-release
			}))
			defer srv.Close()
			defer close(release)
			rt, _ := New(options(srv.URL))
			if err := rt.Start(context.Background()); err != nil {
				t.Fatal(err)
			}
			result := make(chan error, 1)
			go func() {
				var err error
				switch path {
				case "/v1/models":
					_, err = rt.Capabilities(context.Background())
				case "/v1/audio/transcriptions":
					_, err = rt.Transcribe(context.Background(), speech.TranscribeRequest{Model: "m", Audio: strings.NewReader("audio")})
				case "/v1/realtime":
					_, err = rt.NewSession(context.Background(), speech.SessionConfig{Model: "m"})
				}
				result <- err
			}()
			<-entered
			_ = rt.Close()
			select {
			case err := <-result:
				if err == nil {
					t.Fatal("operation succeeded")
				}
			case <-time.After(time.Second):
				t.Fatal("operation not canceled")
			}
		})
	}
}

func TestCloseCancelsEstablishedSession(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			_, _ = io.WriteString(w, catalog)
			return
		}
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"voxkite.v1"}})
		if err != nil {
			return
		}
		defer c.CloseNow()
		if _, _, err = c.Read(r.Context()); err != nil {
			return
		}
		if err = c.Write(r.Context(), websocket.MessageText, []byte(`{"v":1,"type":"session.created","request_id":"create","session_id":"3f79acbc-1d79-4d5b-9778-3f1e4f566e11","seq":1,"payload":{"streaming":"offline","segmentation":"custom","sample_rate":16000}}`)); err != nil {
			return
		}
		_, _, _ = c.Read(r.Context())
	}))
	defer srv.Close()
	rt, _ := New(options(srv.URL))
	if err := rt.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	s, err := rt.NewSession(context.Background(), speech.SessionConfig{Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	_ = rt.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, err = s.Finish(ctx)
	if speech.CodeOf(err) != speech.CodeCanceled {
		t.Fatalf("finish: %v", err)
	}
}

func TestConflictingCatalogCapabilities(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"models":[{"id":"m","version":"1","provider":"p","task":"asr","verification":"unverified","capabilities":["offline","streaming:true_streaming","itn","languages:zh,en"]},{"id":"n","version":"1","provider":"p","task":"vad","verification":"blocked","capabilities":[]}]}`)
	}))
	defer srv.Close()
	rt, _ := New(options(srv.URL))
	defer rt.Close()
	if err := rt.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	caps, err := rt.Capabilities(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(caps.Models) != 2 || caps.Models[0].Streaming != "" || caps.Models[1].Streaming != "" || caps.Models[0].ITN || caps.Models[0].Timestamps != speech.TimestampsNone || caps.VAD != (speech.VADCapabilities{}) || caps.MaxSessions != 0 || caps.MaxAudioBytes != 0 {
		t.Fatalf("caps: %+v", caps)
	}
}
