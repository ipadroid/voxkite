package httpapi

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/transcript"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/middleware"
)

var serviceJSONRoutes = []struct {
	path, body string
	limit      int
}{
	{"/v1/text/normalize", `{"text":"hello","vocabulary_id":"test"}`, 64 << 10},
	{"/v1/text/rewrite", `{"text":"hello","mode":"rewrite"}`, 64 << 10},
	{"/v1/embedding/encode", `{"model":"m","input":"hello","profile":"raw-v1"}`, 128 << 10},
	{openAIEmbeddingsPath, `{"model":"m","input":"hello"}`, 128 << 10},
	{demoLLMGeneratePath, `{"model":"m","prompt":"hello"}`, demoMaxRequestBytes},
	{SpeechPath, `{"input":"hello","voice":"af"}`, 1024},
	{openAISpeechPath, `{"model":"m","input":"hello","voice":"af"}`, 1024},
}

type serviceJSONRuntime struct {
	serviceUploadRuntime
	process func(context.Context) error
}

func (r *serviceJSONRuntime) Process(ctx context.Context, in transcript.Input) (transcript.Result, error) {
	r.calls.Add(1)
	return transcript.Result{Selected: in.Text}, r.process(ctx)
}

func (r *serviceJSONRuntime) Generate(ctx context.Context, _, prompt string) (string, error) {
	r.calls.Add(1)
	return prompt, r.process(ctx)
}

func (r *serviceJSONRuntime) Embed(context.Context, speech.EmbeddingRequest) (speech.EmbeddingResponse, error) {
	r.calls.Add(1)
	return speech.EmbeddingResponse{}, speech.ErrUnavailable
}

func serviceJSONOptions(host string, timeout time.Duration, rt *serviceJSONRuntime) ServiceOptions {
	return ServiceOptions{
		AllowedHosts: []string{host}, AllowedOrigins: []string{"https://app.test"},
		Auth: func(context.Context, string) (middleware.Scopes, error) {
			return middleware.NewScopes(middleware.ScopeInference, middleware.ScopeAdmin), nil
		},
		AudioUploadReadTimeout: timeout, MaxUploadBytes: 1024,
		Speech: SpeechOptions{Enabled: true, Runtime: rt},
		Normalize: NormalizeOptions{LookupNormalizer: func(context.Context, string) (*transcript.Normalizer, bool) {
			rt.calls.Add(1)
			return nil, false
		}},
		Rewrite: RewriteOptions{Processor: rt}, Embedding: rt, Demo: &DemoOptions{LLM: rt},
	}
}

func dialServiceJSON(t *testing.T, host string) (net.Conn, *bufio.Reader) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", host, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if err := conn.SetDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	return conn, bufio.NewReader(conn)
}

func writeServiceJSON(t *testing.T, conn net.Conn, host, path, framing, body string) {
	t.Helper()
	_, err := fmt.Fprintf(conn, "POST %s HTTP/1.1\r\nHost: %s\r\nAuthorization: Bearer test\r\nOrigin: https://app.test\r\nContent-Type: application/json\r\n%s\r\n\r\n%s", path, host, framing, body)
	if err != nil {
		t.Fatal(err)
	}
}

func readServiceJSON(t *testing.T, reader *bufio.Reader) (*http.Response, []byte) {
	t.Helper()
	resp, err := http.ReadResponse(reader, &http.Request{Method: http.MethodPost})
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	if closeErr := resp.Body.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err != nil {
		t.Fatal(err)
	}
	return resp, body
}

func TestServiceJSONUploadDeadline(t *testing.T) {
	const timeout = 100 * time.Millisecond
	rt := &serviceJSONRuntime{process: func(context.Context) error { return nil }}
	srv := httptest.NewUnstartedServer(nil)
	host := srv.Listener.Addr().String()
	srv.Config.Handler = ServiceHandler(serviceJSONOptions(host, timeout, rt))
	srv.Start()
	t.Cleanup(srv.Close)

	for _, route := range serviceJSONRoutes {
		t.Run(route.path, func(t *testing.T) {
			for _, tc := range []struct{ name, framing, wire string }{
				{"partial-json", "Content-Length: " + fmt.Sprint(len(route.body)), route.body[:len(route.body)-1]},
				{"missing-final-chunk", "Transfer-Encoding: chunked", fmt.Sprintf("%x\r\n%s\r\n", len(route.body), route.body)},
			} {
				t.Run(tc.name, func(t *testing.T) {
					conn, reader := dialServiceJSON(t, host)
					before := time.Now()
					writeServiceJSON(t, conn, host, route.path, tc.framing, tc.wire)
					resp, body := readServiceJSON(t, reader)
					var envelope struct {
						Error struct{ Code string } `json:"error"`
					}
					wantCode := string(speech.CodeDeadlineExceeded)
					if strings.HasPrefix(route.path, "/openai/") {
						wantCode = "timeout"
					}
					t.Logf("status %d after %v, handler calls %d", resp.StatusCode, time.Since(before), rt.calls.Load())
					if resp.StatusCode != 408 || json.Unmarshal(body, &envelope) != nil || envelope.Error.Code != wantCode {
						t.Fatalf("status %d body %s, want 408 %s", resp.StatusCode, body, wantCode)
					}
					if resp.Header.Get("Access-Control-Allow-Origin") != "https://app.test" || rt.calls.Load() != 0 {
						t.Fatalf("CORS headers %v, handler calls %d", resp.Header, rt.calls.Load())
					}
				})
			}
		})
	}
}

type serviceJSONDeadlineWriter struct {
	http.ResponseWriter
	active, cleared *atomic.Int32
}

func (w serviceJSONDeadlineWriter) SetReadDeadline(d time.Time) error {
	if err := http.NewResponseController(w.ResponseWriter).SetReadDeadline(d); err != nil {
		return err
	}
	if d.IsZero() {
		w.active.Add(-1)
		w.cleared.Add(1)
	} else {
		w.active.Add(1)
	}
	return nil
}

func TestServiceJSONUploadDeadlineClearedBeforeProcessing(t *testing.T) {
	const timeout = 100 * time.Millisecond
	const processing = 2 * timeout
	var active, cleared atomic.Int32
	rt := &serviceJSONRuntime{process: func(ctx context.Context) error {
		if active.Load() != 0 || cleared.Load() == 0 {
			t.Error("upload deadline was not set and cleared before processing")
		}
		timer := time.NewTimer(processing)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return ctx.Err()
		}
	}}
	srv := httptest.NewUnstartedServer(nil)
	host := srv.Listener.Addr().String()
	h := ServiceHandler(serviceJSONOptions(host, timeout, rt))
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(serviceJSONDeadlineWriter{w, &active, &cleared}, r)
	})
	srv.Start()
	t.Cleanup(srv.Close)

	conn, reader := dialServiceJSON(t, host)
	const demoBody = `{"model":"m","prompt":"hello"}`
	const rewriteBody = `{"text":"hello","mode":"rewrite"}`
	for i, tc := range []struct{ path, framing, wire, result string }{
		{demoLLMGeneratePath, "Transfer-Encoding: chunked", fmt.Sprintf("%x\r\n%s\r\n0\r\n\r\n", len(demoBody), demoBody), `"text":"hello"`},
		{"/v1/text/rewrite", "Content-Length: " + fmt.Sprint(len(rewriteBody)), rewriteBody, `"selected_text":"hello"`},
	} {
		start := time.Now()
		writeServiceJSON(t, conn, host, tc.path, tc.framing, tc.wire)
		resp, body := readServiceJSON(t, reader)
		elapsed := time.Since(start)
		t.Logf("%s status %d after %v, body %s", tc.path, resp.StatusCode, elapsed, body)
		if resp.StatusCode != http.StatusOK || elapsed < processing || !strings.Contains(string(body), tc.result) {
			t.Fatalf("%s returned %d after %v: %s", tc.path, resp.StatusCode, elapsed, body)
		}
		if got := int32(i + 1); cleared.Load() != got || rt.calls.Load() != got {
			t.Fatalf("%s: deadline clears %d, calls %d, want %d", tc.path, cleared.Load(), rt.calls.Load(), got)
		}
	}
}

func TestServiceJSONUploadDeadlinePreservesBodyErrors(t *testing.T) {
	rt := &serviceJSONRuntime{process: func(context.Context) error { return nil }}
	srv := httptest.NewUnstartedServer(nil)
	host := srv.Listener.Addr().String()
	srv.Config.Handler = ServiceHandler(serviceJSONOptions(host, time.Second, rt))
	srv.Start()
	t.Cleanup(srv.Close)

	for _, route := range serviceJSONRoutes {
		t.Run(route.path, func(t *testing.T) {
			oversize := route.body + strings.Repeat(" ", route.limit-len(route.body)+1)
			sizeStatus := http.StatusRequestEntityTooLarge
			if route.path == demoLLMGeneratePath {
				sizeStatus = http.StatusBadRequest
			}
			for _, tc := range []struct {
				name, framing, wire string
				status              int
			}{
				{"malformed", "Content-Length: 1", "{", http.StatusBadRequest},
				{"oversize-fixed-length", "Content-Length: " + fmt.Sprint(len(oversize)), oversize, sizeStatus},
				{"oversize-chunked", "Transfer-Encoding: chunked", fmt.Sprintf("%x\r\n%s\r\n0\r\n\r\n", len(oversize), oversize), sizeStatus},
			} {
				t.Run(tc.name, func(t *testing.T) {
					conn, reader := dialServiceJSON(t, host)
					writeServiceJSON(t, conn, host, route.path, tc.framing, tc.wire)
					resp, body := readServiceJSON(t, reader)
					t.Logf("sent %d wire body bytes, status %d", len(tc.wire), resp.StatusCode)
					if resp.StatusCode != tc.status || rt.calls.Load() != 0 {
						t.Fatalf("status %d body %s, want %d; handler calls %d", resp.StatusCode, body, tc.status, rt.calls.Load())
					}
				})
			}
		})
	}
}

func TestServiceJSONUploadDeadlineScope(t *testing.T) {
	const host = "example.test"
	for _, tc := range []struct {
		name, method, path, token, origin string
		timeout                           time.Duration
		status                            int
	}{
		{"get", "GET", "/v1/text/rewrite", "test", "", time.Second, 405},
		{"preflight", "OPTIONS", demoLLMGeneratePath, "", "https://app.test", time.Second, 204},
		{"missing-auth", "POST", "/v1/text/normalize", "", "", time.Second, 401},
		{"denied-origin", "POST", "/v1/embedding/encode", "test", "https://denied.test", time.Second, 403},
		{"zero", "POST", "/v1/text/rewrite", "test", "", 0, 400},
		{"negative", "POST", demoLLMGeneratePath, "test", "", -time.Second, 400},
		{"ticket", "POST", "/v1/realtime/tickets", "test", "", time.Second, 201},
		{"admin", "POST", "/v1/models/m/load", "test", "", time.Second, 400},
		{"demo-model-list", "POST", demoModelsPath, "test", "", time.Second, 405},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := ServiceHandler(serviceJSONOptions(host, tc.timeout, &serviceJSONRuntime{}))
			r := httptest.NewRequest(tc.method, "http://"+host+tc.path, strings.NewReader("{"))
			r.Header.Set("Content-Type", "application/json")
			if tc.token != "" {
				r.Header.Set("Authorization", "Bearer "+tc.token)
			}
			if tc.origin != "" {
				r.Header.Set("Origin", tc.origin)
			}
			if tc.method == http.MethodOptions {
				r.Header.Set("Access-Control-Request-Method", http.MethodPost)
			}
			// The recorder has no deadline support, so any attempt to
			// install an upload deadline would produce 500.
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.status {
				t.Fatalf("status %d body %s, want %d", w.Code, w.Body, tc.status)
			}
		})
	}
}
