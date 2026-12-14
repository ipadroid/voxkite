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

	"github.com/coder/websocket"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/middleware"
	"github.com/ipadroid/voxkite/server/ws"
)

func TestServiceRoutingAndSecurity(t *testing.T) {
	calls := 0
	auth := func(_ context.Context, token string) (middleware.Scopes, error) {
		calls++
		switch token {
		case "inference":
			return middleware.NewScopes(middleware.ScopeInference), nil
		case "admin":
			return middleware.NewScopes(middleware.ScopeAdmin), nil
		}
		return nil, speech.ErrUnauthenticated
	}
	h := ServiceHandler(ServiceOptions{AllowedHosts: []string{"example.test"}, AllowedOrigins: []string{"https://app.test"}, Auth: auth})
	routes := []struct {
		path, method, token string
		want                int
	}{
		{"/healthz", "GET", "", 200}, {"/readyz", "GET", "", 503},
		{"/v1/audio/transcriptions", "GET", "inference", 405}, {"/v1/realtime/tickets", "GET", "inference", 405},
		{"/v1/models", "POST", "inference", 405}, {"/v1/text/normalize", "GET", "inference", 405},
		{"/v1/text/rewrite", "GET", "inference", 405},
		{"/metrics", "POST", "admin", 405}, {"/v1/models/a/status", "POST", "admin", 405},
		{"/v1/models/a/download", "GET", "admin", 405}, {"/v1/models/a/load", "GET", "admin", 405}, {"/v1/models/a/unload", "GET", "admin", 405},
		{"/v1/operations/0123456789abcdef0123456789abcdef", "POST", "admin", 405}, {"/v1/system/resources", "POST", "admin", 405},
		{"/v1/models//status", "GET", "admin", 404}, {"/v1/models/../status", "GET", "admin", 404}, {"/unknown", "GET", "", 404},
	}
	for _, tc := range routes {
		t.Run(tc.path+tc.method, func(t *testing.T) {
			r := httptest.NewRequest(tc.method, "http://example.test"+tc.path, nil)
			if tc.token != "" {
				r.Header.Set("Authorization", "Bearer "+tc.token)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.want {
				t.Fatalf("status %d want %d: %s", w.Code, tc.want, w.Body.String())
			}
			if tc.want == 405 && w.Header().Get("Allow") == "" {
				t.Fatal("missing Allow")
			}
		})
	}
	for _, tc := range routes {
		if tc.token == "" || tc.want != http.StatusMethodNotAllowed {
			continue
		}
		opposite := "admin"
		if tc.token == "admin" {
			opposite = "inference"
		}
		r := httptest.NewRequest(tc.method, "http://example.test"+tc.path, nil)
		r.Header.Set("Authorization", "Bearer "+opposite)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden {
			t.Fatalf("opposite scope %s: %d", tc.path, w.Code)
		}
	}
	for _, path := range []string{"/v1/realtime", "/v1/models"} {
		calls = 0
		r := httptest.NewRequest("GET", "http://evil.test"+path, nil)
		r.Header.Set("Authorization", "Bearer inference")
		r.Header.Set("X-Forwarded-Host", "example.test")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 421 || calls != 0 {
			t.Fatalf("host %s: %d calls %d", path, w.Code, calls)
		}
	}
	for _, tc := range []struct {
		host, token, origin string
		want, calls         int
	}{
		{"evil.test", "inference", "https://evil.test", 421, 0}, {"example.test", "", "https://evil.test", 401, 0}, {"example.test", "bad", "https://evil.test", 401, 1}, {"example.test", "inference", "https://evil.test", 403, 1}, {"example.test", "admin", "", 403, 1}, {"example.test", "inference", "", 503, 1},
	} {
		calls = 0
		r := httptest.NewRequest("GET", "http://"+tc.host+"/v1/models", nil)
		if tc.token != "" {
			r.Header.Set("Authorization", "Bearer "+tc.token)
		}
		if tc.origin != "" {
			r.Header.Set("Origin", tc.origin)
		}
		r.Header.Set("X-Forwarded-Host", "example.test")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.want || calls != tc.calls {
			t.Fatalf("%+v: got status %d calls %d", tc, w.Code, calls)
		}
		if w.Header().Get(middleware.RequestIDHeader) == "" {
			t.Fatal("missing request ID")
		}
	}
	for _, path := range []string{"/v1/models", "/v1/realtime", "/healthz"} {
		calls = 0
		r := httptest.NewRequest("OPTIONS", "http://example.test"+path, nil)
		r.Header.Set("Origin", "https://app.test")
		r.Header.Set("Access-Control-Request-Method", "GET")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 204 || calls != 0 || w.Header().Get("Access-Control-Allow-Origin") != "https://app.test" {
			t.Fatalf("preflight %s: %d calls %d", path, w.Code, calls)
		}
	}
}

func TestServiceUploadLimits(t *testing.T) {
	auth := func(context.Context, string) (middleware.Scopes, error) {
		return middleware.NewScopes(middleware.ScopeInference), nil
	}
	h := ServiceHandler(ServiceOptions{AllowedHosts: []string{"example.test"}, AllowedOrigins: []string{"https://app.test"}, Auth: auth, MaxUploadBytes: 64, Transcriptions: TranscriptionsOptions{Runtime: &stubRuntime{}}})
	for _, tc := range []struct {
		name, token, origin string
		chunked             bool
		want                int
	}{
		{"declared", "good", "", false, 413}, {"chunked", "good", "", true, 413}, {"auth", "", "", false, 401}, {"origin", "good", "null", false, 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body, contentType := buildBody(t, fileField(wavBytes(t, 16000, 1, 100), "audio/wav"))
			counter := &serviceCountingBody{Reader: body}
			r := httptest.NewRequest("POST", "http://example.test/v1/audio/transcriptions", counter)
			r.Header.Set("Content-Type", contentType)
			if tc.token != "" {
				r.Header.Set("Authorization", "Bearer "+tc.token)
			}
			if tc.origin != "" {
				r.Header.Set("Origin", tc.origin)
			}
			if tc.chunked {
				r.ContentLength = -1
			} else {
				r.ContentLength = 1000
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.want {
				t.Fatalf("status %d want %d: %s", w.Code, tc.want, w.Body.String())
			}
			if (tc.want == 401 || tc.want == 403 || !tc.chunked) && counter.read != 0 {
				t.Fatalf("read %d bytes", counter.read)
			}
		})
	}
}

type serviceCountingBody struct {
	io.Reader
	read int
}

func (b *serviceCountingBody) Read(p []byte) (int, error) {
	n, err := b.Reader.Read(p)
	b.read += n
	return n, err
}

func TestServiceRealtimeLoopback(t *testing.T) {
	const uploadTimeout = 100 * time.Millisecond
	auth := func(_ context.Context, token string) (middleware.Scopes, error) {
		if token == "good" {
			return middleware.NewScopes(middleware.ScopeInference), nil
		}
		return nil, speech.ErrUnauthenticated
	}
	srv := httptest.NewUnstartedServer(nil)
	srv.Config.Handler = ServiceHandler(ServiceOptions{
		AllowedHosts: []string{srv.Listener.Addr().String()}, AllowedOrigins: []string{"https://app.test"},
		Auth: auth, AudioUploadReadTimeout: uploadTimeout, Realtime: ws.RealtimeSessionOptions{Runtime: &stubRuntime{}},
	})
	srv.Start()
	defer srv.Close()
	req, err := http.NewRequest("POST", srv.URL+"/v1/realtime/tickets", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer good")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var ticket struct {
		Ticket string `json:"ticket"`
	}
	if resp.StatusCode != 201 {
		t.Fatalf("ticket status %d", resp.StatusCode)
	}
	if err = json.NewDecoder(resp.Body).Decode(&ticket); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	dial := func(protocols []string, header http.Header) (*websocket.Conn, *http.Response, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		return websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/v1/realtime", &websocket.DialOptions{Subprotocols: protocols, HTTPHeader: header})
	}
	protocols := []string{ws.Subprotocol, ws.TicketPrefix + ticket.Ticket}
	c, r, err := dial(protocols, http.Header{"Origin": {"https://denied.test"}})
	if c != nil {
		c.CloseNow()
	}
	if err == nil || r == nil || r.StatusCode != 403 {
		t.Fatalf("denied: %v %v", r, err)
	}
	c, r, err = dial(protocols, http.Header{"Origin": {"https://app.test"}})
	if err != nil {
		t.Fatalf("ticket: %v %v", r, err)
	}
	if c.Subprotocol() != ws.Subprotocol {
		t.Fatal(c.Subprotocol())
	}
	c.CloseNow()
	c, r, err = dial(protocols, nil)
	if c != nil {
		c.CloseNow()
	}
	if err == nil || r == nil || r.StatusCode != 401 {
		t.Fatalf("replay: %v %v", r, err)
	}
	c, r, err = dial([]string{ws.Subprotocol}, http.Header{"Authorization": {"Bearer good"}})
	if err != nil {
		t.Fatalf("bearer: %v %v", r, err)
	}
	defer c.CloseNow()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	c.CloseRead(ctx)
	time.Sleep(2 * uploadTimeout)
	if err := c.Ping(ctx); err != nil {
		t.Fatalf("websocket ping after upload deadline: %v", err)
	}
}

func TestServicePreflightAndNilAuth(t *testing.T) {
	h := ServiceHandler(ServiceOptions{AllowedHosts: []string{"example.test"}})
	for _, origin := range []string{"null", "https://unconfigured.test"} {
		r := httptest.NewRequest("OPTIONS", "http://example.test/v1/models", nil)
		r.Header.Set("Origin", origin)
		r.Header.Set("Access-Control-Request-Method", "GET")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 403 {
			t.Fatalf("origin %s: %d", origin, w.Code)
		}
	}
	r := httptest.NewRequest("GET", "http://example.test/v1/models", nil)
	r.Header.Set("Authorization", "Bearer anything")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 401 {
		t.Fatalf("nil auth: %d", w.Code)
	}
}

func TestServiceRejectsMalformedOriginHeaders(t *testing.T) {
	h := ServiceHandler(ServiceOptions{
		AllowedHosts:   []string{"example.test"},
		AllowedOrigins: []string{"https://app.test"},
		Auth: func(context.Context, string) (middleware.Scopes, error) {
			return middleware.NewScopes(middleware.ScopeInference), nil
		},
	})
	for _, method := range []string{http.MethodGet, http.MethodOptions} {
		for _, values := range [][]string{{""}, {"https://app.test", "null"}} {
			r := httptest.NewRequest(method, "http://example.test/v1/models", nil)
			r.Header["Origin"] = values
			if method == http.MethodOptions {
				r.Header.Set("Access-Control-Request-Method", http.MethodGet)
			} else {
				r.Header.Set("Authorization", "Bearer test")
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != http.StatusForbidden || w.Header().Get("Access-Control-Allow-Origin") != "" {
				t.Errorf("%s Origin %q: status %d, headers %v", method, values, w.Code, w.Header())
			}
		}
	}
}

func TestServiceEmbeddingRoute(t *testing.T) {
	const path = "/v1/embedding/encode"
	const body = `{"model":"m","profile":"raw-v1","input":"hello"}`
	calls := 0
	auth := func(_ context.Context, token string) (middleware.Scopes, error) {
		calls++
		switch token {
		case "inference":
			return middleware.NewScopes(middleware.ScopeInference), nil
		case "admin":
			return middleware.NewScopes(middleware.ScopeAdmin), nil
		default:
			return nil, speech.ErrUnauthenticated
		}
	}
	runtime := &embeddingFake{response: speech.EmbeddingResponse{Model: "m", VectorSpaceID: "space"}}
	opts := ServiceOptions{AllowedHosts: []string{"example.test"}, AllowedOrigins: []string{"https://app.test"}, Auth: auth, MaxUploadBytes: 1}
	request := func(h http.Handler, method, host, route, token, origin, payload string, chunked bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://"+host+route, strings.NewReader(payload))
		r.Header.Set("Content-Type", "application/json")
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if chunked {
			r.ContentLength = -1
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Header().Get(middleware.RequestIDHeader) == "" {
			t.Error("missing request ID")
		}
		return w
	}
	w := request(ServiceHandler(opts), "POST", "example.test", path, "inference", "", body, false)
	if w.Code != http.StatusNotFound || calls != 0 {
		t.Fatalf("default: status %d auth calls %d", w.Code, calls)
	}
	opts.Embedding = runtime
	h := ServiceHandler(opts)
	for _, tc := range []struct {
		name, host, token, origin, payload string
		chunked                            bool
		status, authCalls                  int
	}{
		{"success", "example.test", "inference", "https://app.test", body, false, 200, 1},
		{"host", "evil.test", "inference", "", body, false, 421, 0},
		{"missing auth", "example.test", "", "", body, false, 401, 0},
		{"bad auth", "example.test", "bad", "", body, false, 401, 1},
		{"scope", "example.test", "admin", "", body, false, 403, 1},
		{"origin", "example.test", "inference", "https://evil.test", body, false, 403, 1},
		{"declared limit", "example.test", "inference", "", strings.Repeat("x", 128*1024+1), false, 413, 1},
		{"stream limit", "example.test", "inference", "", strings.Repeat("x", 128*1024+1), true, 413, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls = 0
			before := runtime.calls
			w := request(h, "POST", tc.host, path, tc.token, tc.origin, tc.payload, tc.chunked)
			if w.Code != tc.status || calls != tc.authCalls {
				t.Fatalf("status %d auth calls %d body %s", w.Code, calls, w.Body.String())
			}
			if tc.status == 200 {
				var response speech.EmbeddingResponse
				if json.Unmarshal(w.Body.Bytes(), &response) != nil || response.VectorSpaceID != "space" || len(runtime.request.Input) != 1 || runtime.request.Input[0] != "hello" || runtime.calls != before+1 || w.Header().Get("Access-Control-Allow-Origin") != tc.origin {
					t.Fatalf("response %s request %+v headers %v", w.Body.String(), runtime.request, w.Header())
				}
			} else if runtime.calls != before {
				t.Fatal("runtime called on rejected request")
			}
		})
	}
	for _, route := range []string{"/v1/embeddings", "/v1/embedding/encode/", "/v1/embedding"} {
		w := request(h, "POST", "example.test", route, "inference", "", body, false)
		if w.Code != http.StatusNotFound {
			t.Errorf("%s: %d", route, w.Code)
		}
	}
	r := httptest.NewRequest("OPTIONS", "http://example.test"+path, nil)
	r.Header.Set("Origin", "https://app.test")
	r.Header.Set("Access-Control-Request-Method", "POST")
	calls = 0
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusNoContent || calls != 0 || w.Header().Get("Access-Control-Allow-Origin") != "https://app.test" {
		t.Fatalf("preflight: %d calls %d headers %v", w.Code, calls, w.Header())
	}
}

// serviceUploadRuntime records any inference or capability call during upload.
type serviceUploadRuntime struct {
	stubRuntime
	calls atomic.Int32
}

func (r *serviceUploadRuntime) Transcribe(ctx context.Context, req speech.TranscribeRequest) (speech.Transcript, error) {
	r.calls.Add(1)
	return r.stubRuntime.Transcribe(ctx, req)
}
func (r *serviceUploadRuntime) Capabilities(ctx context.Context) (speech.Capabilities, error) {
	r.calls.Add(1)
	return r.stubRuntime.Capabilities(ctx)
}
func (r *serviceUploadRuntime) Synthesize(ctx context.Context, req speech.SynthesizeRequest) (speech.AudioStream, error) {
	r.calls.Add(1)
	return r.stubRuntime.Synthesize(ctx, req)
}

func TestServiceAudioUploadDeadline(t *testing.T) {
	const timeout = 150 * time.Millisecond
	for _, tc := range []struct{ path, contentType, prefix string }{
		{TranscriptionsPath, "multipart/form-data; boundary=test", "--test\r\n"},
		{SpeechPath, "application/json", `{"input":"`},
	} {
		t.Run(tc.path, func(t *testing.T) {
			rt := &serviceUploadRuntime{}
			srv := httptest.NewUnstartedServer(nil)
			srv.Config.Handler = ServiceHandler(ServiceOptions{
				AllowedHosts: []string{srv.Listener.Addr().String()}, AllowedOrigins: []string{"https://app.test"},
				Auth: func(context.Context, string) (middleware.Scopes, error) {
					return middleware.NewScopes(middleware.ScopeInference), nil
				},
				MaxUploadBytes: 1024, AudioUploadReadTimeout: timeout,
				Transcriptions: TranscriptionsOptions{Runtime: rt}, Speech: SpeechOptions{Enabled: true, Runtime: rt},
			})
			srv.Start()
			defer srv.Close()
			request := func(auth, origin string, length int, prefix string) (*http.Response, []byte) {
				conn, err := net.Dial("tcp", srv.Listener.Addr().String())
				if err != nil {
					t.Fatal(err)
				}
				defer conn.Close()
				if err := conn.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
					t.Fatal(err)
				}
				_, err = fmt.Fprintf(conn, "POST %s HTTP/1.1\r\nHost: %s\r\nContent-Type: %s\r\nContent-Length: %d\r\n%s%s\r\n%s", tc.path, srv.Listener.Addr(), tc.contentType, length, auth, origin, prefix)
				if err != nil {
					t.Fatal(err)
				}
				resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
				if err != nil {
					t.Fatal(err)
				}
				body, err := io.ReadAll(resp.Body)
				if err != nil {
					t.Fatal(err)
				}
				if err := resp.Body.Close(); err != nil {
					t.Fatal(err)
				}
				return resp, body
			}
			for _, check := range []struct {
				name, auth, origin, prefix string
				length, status             int
				code                       string
			}{
				{"slow", "Authorization: Bearer good\r\n", "", tc.prefix, 100, 408, string(speech.CodeDeadlineExceeded)},
				{"oversize", "Authorization: Bearer good\r\n", "", strings.Repeat("x", 2048), 2048, 413, string(speech.CodeResourceExhausted)},
				{"auth", "", "", "", 0, 401, string(speech.CodeUnauthenticated)},
				{"origin", "Authorization: Bearer good\r\n", "Origin: https://evil.test\r\n", "", 0, 403, string(speech.CodeForbidden)},
			} {
				t.Run(check.name, func(t *testing.T) {
					resp, body := request(check.auth, check.origin, check.length, check.prefix)
					var got struct {
						Error struct {
							Code string `json:"code"`
						} `json:"error"`
					}
					if err := json.Unmarshal(body, &got); err != nil {
						t.Fatal(err)
					}
					if resp.StatusCode != check.status || got.Error.Code != check.code {
						t.Fatalf("status %d body %s", resp.StatusCode, body)
					}
					if rt.calls.Load() != 0 {
						t.Fatalf("runtime called %d times", rt.calls.Load())
					}
				})
			}
		})
	}
}

func TestServiceAudioUploadCompatibility(t *testing.T) {
	rt := &speechRuntime{models: []speech.ModelCapabilities{speechModel("kokoro", 16000)}}
	srv := httptest.NewUnstartedServer(nil)
	srv.Config.Handler = ServiceHandler(ServiceOptions{
		AllowedHosts: []string{srv.Listener.Addr().String()}, AudioUploadReadTimeout: 100 * time.Millisecond,
		Auth: func(context.Context, string) (middleware.Scopes, error) {
			return middleware.NewScopes(middleware.ScopeInference), nil
		},
		Speech: SpeechOptions{Enabled: true, Runtime: rt, MaxInputBytes: 8192, MaxChunkBytes: 512},
	})
	srv.Start()
	defer srv.Close()
	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(conn)
	body := `{"input":"hello","voice":"af"}`
	for i := 0; i < 2; i++ {
		if i > 0 {
			time.Sleep(200 * time.Millisecond)
		}
		_, err := fmt.Fprintf(conn, "POST %s HTTP/1.1\r\nHost: %s\r\nAuthorization: Bearer good\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n%s", SpeechPath, srv.Listener.Addr(), len(body), body)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.ReadResponse(reader, nil)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		if err := resp.Body.Close(); err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "audio/wav" {
			t.Fatalf("status %d body %s", resp.StatusCode, data)
		}
	}
}

func TestServiceAudioDeadlineScope(t *testing.T) {
	for _, timeout := range []time.Duration{0, -time.Second, time.Second} {
		h := ServiceHandler(ServiceOptions{AllowedHosts: []string{"example.test"}, AudioUploadReadTimeout: timeout,
			Auth: func(context.Context, string) (middleware.Scopes, error) {
				return middleware.NewScopes(middleware.ScopeInference), nil
			},
		})
		for _, path := range []string{TranscriptionsPath, SpeechPath} {
			for _, method := range []string{http.MethodGet, http.MethodPost} {
				// Recorder does not support read deadlines; POST with a positive timeout must fail closed.
				r := httptest.NewRequest(method, "http://example.test"+path, strings.NewReader("x"))
				r.Header.Set("Authorization", "Bearer good")
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)
				want := http.StatusMethodNotAllowed
				if method == http.MethodPost {
					want = http.StatusUnsupportedMediaType
					if path == SpeechPath {
						want = http.StatusUnprocessableEntity
					}
					if timeout > 0 {
						want = http.StatusInternalServerError
					}
				}
				if w.Code != want {
					t.Fatalf("timeout %v %s %s: %d want %d", timeout, method, path, w.Code, want)
				}
			}
		}
	}
}

type serviceDeadlineRecorder struct{ *httptest.ResponseRecorder }

func (*serviceDeadlineRecorder) SetReadDeadline(time.Time) error { return nil }

func TestServiceAudioRejectsBeforeReading(t *testing.T) {
	rt := &serviceUploadRuntime{}
	h := ServiceHandler(ServiceOptions{
		AllowedHosts: []string{"example.test"}, AllowedOrigins: []string{"https://app.test"},
		AudioUploadReadTimeout: time.Second, MaxUploadBytes: 4,
		Auth: func(context.Context, string) (middleware.Scopes, error) {
			return middleware.NewScopes(middleware.ScopeInference), nil
		},
		Transcriptions: TranscriptionsOptions{Runtime: rt}, Speech: SpeechOptions{Enabled: true, Runtime: rt},
	})
	for _, path := range []string{TranscriptionsPath, SpeechPath} {
		for _, tc := range []struct {
			name, auth, origin string
			status             int
		}{
			{"size", "Bearer good", "", http.StatusRequestEntityTooLarge},
			{"auth", "", "", http.StatusUnauthorized},
			{"origin", "Bearer good", "https://evil.test", http.StatusForbidden},
		} {
			t.Run(path+tc.name, func(t *testing.T) {
				body := &serviceCountingBody{Reader: strings.NewReader("12345")}
				r := httptest.NewRequest(http.MethodPost, "http://example.test"+path, body)
				r.ContentLength = 5
				if tc.auth != "" {
					r.Header.Set("Authorization", tc.auth)
				}
				if tc.origin != "" {
					r.Header.Set("Origin", tc.origin)
				}
				w := &serviceDeadlineRecorder{httptest.NewRecorder()}
				h.ServeHTTP(w, r)
				if w.Code != tc.status || body.read != 0 || rt.calls.Load() != 0 {
					t.Fatalf("status %d reads %d runtime calls %d", w.Code, body.read, rt.calls.Load())
				}
			})
		}
	}
}
