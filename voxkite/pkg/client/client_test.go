package client

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestModelsTLSAndPrefix(t *testing.T) {
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/proxy/v1/models" || r.Header.Get("Authorization") != "Bearer secret" {
			t.Error("unexpected request")
		}
		w.Write([]byte(`{"models":[]}`))
	}))
	defer s.Close()
	o := Options{Endpoint: s.URL + "/proxy", Token: func(context.Context) (string, error) { return "secret", nil }}
	c, e := New(o)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = c.Models(context.Background()); e == nil {
		t.Fatal("untrusted TLS accepted")
	}
	o.HTTPClient = s.Client()
	c, e = New(o)
	if e != nil {
		t.Fatal(e)
	}
	m, e := c.Models(context.Background())
	if e != nil || m == nil || len(m) != 0 {
		t.Fatalf("%v %v", m, e)
	}
}
func TestRetry(t *testing.T) {
	n := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		if n == 1 {
			w.WriteHeader(503)
			w.Write([]byte(`{"error":{"code":"WORKER_LOST","message":"secret","retryable":true,"request_id":"req-1"}}`))
			return
		}
		w.Write([]byte(`{"models":[{"id":"x","version":"1","provider":"p","task":"asr","verification":"verified","capabilities":[]}]}`))
	}))
	defer s.Close()
	c, _ := New(Options{Endpoint: s.URL, MaxAttempts: 2, Token: func(context.Context) (string, error) { return "secret", nil }})
	m, e := c.Models(context.Background())
	if e != nil || n != 2 || len(m) != 1 || m[0].ID != "x" {
		t.Fatalf("%v %v %d", m, e, n)
	}
}
func TestInvalidAndContext(t *testing.T) {
	for _, ep := range []string{"http://example.com", "https://a/?x=1", "https://u:p@a", ""} {
		if _, e := New(Options{Endpoint: ep}); e == nil {
			t.Errorf("accepted %q", ep)
		}
	}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{"models":null}`)) }))
	defer s.Close()
	c, _ := New(Options{Endpoint: s.URL, Token: func(context.Context) (string, error) { return "secret", nil }})
	if _, e := c.Models(context.Background()); speech.CodeOf(e) != speech.CodeInternal {
		t.Fatalf("invalid: %v", e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e := c.Models(ctx); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	c, _ = New(Options{Endpoint: s.URL, Token: func(context.Context) (string, error) { return "", errors.New("secret") }})
	if _, e := c.Models(context.Background()); e == nil || strings.Contains(e.Error(), "secret") {
		t.Fatal(e)
	}
}
func TestRedirect(t *testing.T) {
	var n atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		w.Header().Set("Location", "/other")
		w.WriteHeader(http.StatusFound)
		_, _ = io.WriteString(w, `{"error":{"code":"UNAVAILABLE"}}`)
	}))
	defer s.Close()
	hc := s.Client()
	c, _ := New(Options{Endpoint: s.URL, HTTPClient: hc, MaxAttempts: 2, Token: func(context.Context) (string, error) { return "x", nil }})
	_, e := c.Models(context.Background())
	if e == nil || n.Load() != 1 || hc.CheckRedirect != nil {
		t.Fatalf("%v %d", e, n.Load())
	}
}

type clientRoundTripFunc func(*http.Request) (*http.Response, error)

func (f clientRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

type contextReader struct{ ctx context.Context }

func (r contextReader) Read([]byte) (int, error) {
	<-r.ctx.Done()
	return 0, r.ctx.Err()
}

func TestModelBodyDeadline(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusServiceUnavailable} {
		c, err := New(Options{
			Endpoint:       "https://example.test",
			Token:          func(context.Context) (string, error) { return "x", nil },
			RequestTimeout: 50 * time.Millisecond,
			HTTPClient: &http.Client{Transport: clientRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: status, Body: io.NopCloser(contextReader{r.Context()})}, nil
			})},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = c.Models(context.Background()); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("status %d: got %v, want context deadline", status, err)
		}
	}
}

func TestErrorAndRetryCancellation(t *testing.T) {
	n := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		w.Header().Set("Retry-After", "10")
		w.WriteHeader(503)
		_, _ = w.Write([]byte(`{"error":{"code":"WORKER_LOST","message":"secret","retryable":true,"request_id":"req-1"}}`))
	}))
	defer s.Close()
	token := func(context.Context) (string, error) { return "secret", nil }
	c, err := New(Options{Endpoint: s.URL, Token: token})
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Models(context.Background())
	var se *speech.Error
	if !errors.As(err, &se) || se.Code != speech.CodeWorkerLost || se.RequestID != "req-1" || strings.Contains(err.Error(), "secret") {
		t.Fatalf("unsafe error: %v", err)
	}
	c, err = New(Options{Endpoint: s.URL, Token: token, MaxAttempts: 2, RequestTimeout: 20 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Models(context.Background())
	if !errors.Is(err, context.DeadlineExceeded) || n != 2 {
		t.Fatalf("deadline: %v calls=%d", err, n)
	}
}

func TestModelsAcceptsEmbeddingTask(t *testing.T) {
	for _, task := range []string{"embedding", "unknown"} {
		t.Run(task, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, err := io.WriteString(w, `{"models":[{"id":"q8","version":"v1","provider":"llama.cpp","task":"`+task+`","verification":"blocked","capabilities":[]}]}`)
				if err != nil {
					t.Error(err)
				}
			}))
			defer srv.Close()
			c, err := New(Options{Endpoint: srv.URL, Token: func(context.Context) (string, error) { return "token", nil }})
			if err != nil {
				t.Fatal(err)
			}
			models, err := c.Models(context.Background())
			if task == "unknown" {
				if speech.CodeOf(err) != speech.CodeInternal {
					t.Fatalf("unknown task: %v", err)
				}
				return
			}
			if err != nil || len(models) != 1 || models[0].Task != "embedding" || models[0].Verification != "blocked" {
				t.Fatalf("result=%+v error=%v", models, err)
			}
		})
	}
}
