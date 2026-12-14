package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestStatusRun(t *testing.T) {
	var pathsMu sync.Mutex
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "" {
			t.Errorf("unexpected request %s auth=%q", r.Method, r.Header.Get("Authorization"))
		}
		pathsMu.Lock()
		paths = append(paths, r.URL.Path)
		pathsMu.Unlock()
		if r.URL.Path == "/readyz" {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	defer srv.Close()
	var out, errout bytes.Buffer
	code := run([]string{"status", "--endpoint", srv.URL, "--format", "json"}, &out, &errout)
	var result statusResult
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	pathsMu.Lock()
	defer pathsMu.Unlock()
	if code != 1 || !result.Live || result.Ready || result.HealthStatus != 200 || result.ReadyStatus != 503 || strings.Join(paths, ",") != "/healthz,/readyz" {
		t.Fatalf("code=%d result=%+v paths=%v", code, result, paths)
	}
}

func TestStatusArguments(t *testing.T) {
	for _, args := range [][]string{{"--help"}, {"--endpoint", "http://example.com"}, {"--endpoint", "http://u:p@localhost"}, {"--format", "bad"}, {"--timeout", "0s"}, {"extra"}} {
		var out, errout bytes.Buffer
		code := run(append([]string{"status"}, args...), &out, &errout)
		want := 2
		if args[0] == "--help" {
			want = 0
		}
		if code != want || out.Len() != 0 {
			t.Errorf("args=%v code=%d stdout=%q", args, code, out.String())
		}
	}
}

func TestStatusResponses(t *testing.T) {
	for _, tc := range []struct{ status, want int }{{200, 0}, {403, 1}, {503, 1}, {302, 1}} {
		t.Run(http.StatusText(tc.status), func(t *testing.T) {
			var count atomic.Int32
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				count.Add(1)
				w.Header().Set("Location", "/followed")
				w.WriteHeader(tc.status)
			}))
			defer s.Close()
			var out, errout bytes.Buffer
			code := run([]string{"status", "--endpoint", s.URL, "--format", "json"}, &out, &errout)
			var result statusResult
			if err := json.Unmarshal(out.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if n := count.Load(); code != tc.want || n != 2 || result.HealthStatus != tc.status || result.ReadyStatus != tc.status {
				t.Fatalf("code=%d count=%d result=%+v", code, n, result)
			}
		})
	}
}

func TestStatusTLSAndCancellation(t *testing.T) {
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer s.Close()
	var out, errout bytes.Buffer
	if code := run([]string{"status", "--endpoint", s.URL}, &out, &errout); code != 1 || !strings.Contains(errout.String(), "TLS certificate verification failed") {
		t.Fatalf("self signed: %d %q", code, errout.String())
	}
	out.Reset()
	errout.Reset()
	if code := runStatusContext(context.Background(), []string{"--endpoint", s.URL}, &out, &errout, s.Client()); code != 0 {
		t.Fatalf("trusted: %d %s", code, errout.String())
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	out.Reset()
	errout.Reset()
	if code := runStatusContext(ctx, []string{"--endpoint", s.URL, "--format", "json"}, &out, &errout, s.Client()); code != 1 {
		t.Fatalf("cancelled: %d", code)
	}
	var result statusResult
	if err := json.Unmarshal(out.Bytes(), &result); err != nil || result.HealthStatus != 0 || result.ReadyStatus != 0 {
		t.Fatalf("result=%+v err=%v", result, err)
	}
}

type statusRoundTripper func(*http.Request) (*http.Response, error)

func (f statusRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestStatusTimeoutAndOutputError(t *testing.T) {
	client := &http.Client{Transport: statusRoundTripper(func(r *http.Request) (*http.Response, error) { <-r.Context().Done(); return nil, r.Context().Err() })}
	var out, errout bytes.Buffer
	if code := runStatusContext(context.Background(), []string{"--timeout", "1ms"}, &out, &errout, client); code != 1 || !strings.Contains(errout.String(), "probe timed out") {
		t.Fatalf("timeout: %d %q", code, errout.String())
	}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer s.Close()
	if code := runStatusContext(context.Background(), []string{"--endpoint", s.URL}, failingStatusWriter{}, &errout, nil); code != 1 {
		t.Fatalf("write: %d", code)
	}
}

type failingStatusWriter struct{}

func (failingStatusWriter) Write([]byte) (int, error) { return 0, errors.New("write failed") }

func TestStatusUnreachableAndConfig(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	endpoint := s.URL
	s.Close()
	var out, errout bytes.Buffer
	if code := run([]string{"status", "--endpoint", endpoint, "--format", "json"}, &out, &errout); code != 1 {
		t.Fatalf("unreachable: %d", code)
	}
	var result statusResult
	if err := json.Unmarshal(out.Bytes(), &result); err != nil || result.HealthStatus != 0 || result.ReadyStatus != 0 {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	configFile := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(configFile, []byte("server:\n  port: 12345\n"), 0600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errout.Reset()
	offline := &http.Client{Transport: statusRoundTripper(func(*http.Request) (*http.Response, error) { return nil, errors.New("offline") })}
	if code := runStatusContext(context.Background(), []string{"--config", configFile, "--format", "json"}, &out, &errout, offline); code != 1 {
		t.Fatalf("config: %d", code)
	}
	if err := json.Unmarshal(out.Bytes(), &result); err != nil || result.Endpoint != "http://127.0.0.1:12345" {
		t.Fatalf("result=%+v err=%v", result, err)
	}
}
