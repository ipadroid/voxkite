package middleware

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"os"
	"strings"
	"testing"
	"time"
)

type deadlineWriter struct {
	*httptest.ResponseRecorder
	deadlines []time.Time
	err       error
}

func (w *deadlineWriter) SetReadDeadline(d time.Time) error {
	w.deadlines = append(w.deadlines, d)
	return w.err
}

type readFailure struct{ err error }

func (b readFailure) Read([]byte) (int, error) { return 0, b.err }
func (b readFailure) Close() error             { return nil }

func TestUploadDeadlineLifecycle(t *testing.T) {
	for _, read := range []bool{true, false} {
		t.Run(fmt.Sprint(read), func(t *testing.T) {
			w := &deadlineWriter{ResponseRecorder: httptest.NewRecorder()}
			deadline := time.Now().Add(time.Minute)
			ctx, cancel := context.WithDeadline(context.Background(), deadline)
			defer cancel()
			r := httptest.NewRequest("POST", "/", strings.NewReader("abc")).WithContext(ctx)
			h := LimitUploadTime(time.Hour)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				if len(w.deadlines) != 1 || !w.deadlines[0].Equal(deadline) {
					t.Errorf("deadline: %v", w.deadlines)
				}
				if read {
					if _, err := io.ReadAll(r.Body); err != nil {
						t.Error(err)
					}
					if len(w.deadlines) != 2 || !w.deadlines[1].IsZero() {
						t.Errorf("EOF did not clear: %v", w.deadlines)
					}
				}
			}))
			h.ServeHTTP(&limitWriter{ResponseWriter: w}, r)
			if len(w.deadlines) != 2 || !w.deadlines[1].IsZero() {
				t.Fatalf("deadline lifecycle: %v", w.deadlines)
			}
		})
	}
}

func TestUploadDeadlineBypassAndFailure(t *testing.T) {
	for _, tc := range []struct {
		name string
		max  time.Duration
		body io.ReadCloser
		fail bool
	}{
		{"disabled", 0, io.NopCloser(strings.NewReader("x")), false}, {"nil", time.Second, nil, false}, {"no body", time.Second, http.NoBody, false}, {"unsupported", time.Second, io.NopCloser(strings.NewReader("x")), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			called := false
			w := httptest.NewRecorder()
			r := httptest.NewRequest("POST", "/", nil)
			r.Body = tc.body
			LimitUploadTime(tc.max)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true })).ServeHTTP(w, r)
			if called == tc.fail {
				t.Fatalf("called=%v", called)
			}
			if tc.fail && (w.Code != 500 || !strings.Contains(w.Body.String(), `"INTERNAL"`)) {
				t.Fatalf("response %d %s", w.Code, w.Body.String())
			}
		})
	}
	w := &deadlineWriter{ResponseRecorder: httptest.NewRecorder(), err: errors.New("secret failure")}
	called := false
	LimitUploadTime(time.Second)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true })).ServeHTTP(w, httptest.NewRequest("POST", "/", strings.NewReader("x")))
	if called || w.Code != 500 || strings.Contains(w.Body.String(), "secret failure") {
		t.Fatalf("called %v response %d %s", called, w.Code, w.Body.String())
	}
}

func TestUploadDeadlinePreservesReadError(t *testing.T) {
	sentinel := errors.New("read failure")
	w := &deadlineWriter{ResponseRecorder: httptest.NewRecorder()}
	r := httptest.NewRequest("POST", "/", nil)
	r.Body = readFailure{sentinel}
	LimitUploadTime(time.Second)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, err := io.ReadAll(r.Body)
		if !errors.Is(err, sentinel) {
			t.Errorf("read error %v", err)
		}
	})).ServeHTTP(w, r)
	if len(w.deadlines) != 2 || !w.deadlines[1].IsZero() {
		t.Fatal(w.deadlines)
	}
}

func TestUploadDeadlineLoopback(t *testing.T) {
	const limit = 500 * time.Millisecond
	readResult := make(chan error, 1)
	s := httptest.NewServer(LimitUploadTime(limit)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, err := io.ReadAll(r.Body)
		if r.URL.Path == "/slow" {
			readResult <- err
			return
		}
		if err != nil {
			t.Error(err)
			return
		}
		if r.URL.Path == "/first" {
			time.Sleep(2 * limit)
		}
		_, _ = io.WriteString(w, "ok")
	})))
	defer s.Close()
	addr := strings.TrimPrefix(s.URL, "http://")
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	_, err = fmt.Fprint(conn, "POST /slow HTTP/1.1\r\nHost: localhost\r\nContent-Length: 100\r\n\r\na")
	if err != nil {
		t.Fatal(err)
	}
	ticker := time.NewTicker(limit / 4)
	defer ticker.Stop()
	timeout := time.After(4 * time.Second)
slowLoop:
	for {
		select {
		case err := <-readResult:
			var ne net.Error
			if !errors.As(err, &ne) || !ne.Timeout() {
				t.Fatalf("read error = %v", err)
			}
			break slowLoop
		case <-ticker.C:
			_, _ = io.WriteString(conn, "a")
		case <-timeout:
			t.Fatal("slow read did not time out")
		}
	}

	conn2, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn2.Close()
	_ = conn2.SetDeadline(time.Now().Add(5 * time.Second))
	reader := bufio.NewReader(conn2)
	for _, path := range []string{"/first", "/second"} {
		if _, err = fmt.Fprintf(conn2, "POST %s HTTP/1.1\r\nHost: localhost\r\nContent-Length: 1\r\n\r\nx", path); err != nil {
			t.Fatal(err)
		}
		resp, e := http.ReadResponse(reader, nil)
		if e != nil {
			t.Fatal(e)
		}
		data, e := io.ReadAll(resp.Body)
		if e != nil {
			t.Fatal(e)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != 200 || string(data) != "ok" {
			t.Fatalf("response %d %q", resp.StatusCode, data)
		}
	}
}

func TestUploadDeadlineBoundsUnreadBodyDrain(t *testing.T) {
	server := httptest.NewServer(LimitUploadTime(300 * time.Millisecond)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})))
	defer server.Close()
	conn, err := net.Dial("tcp", strings.TrimPrefix(server.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(conn, "POST / HTTP/1.1\r\nHost: localhost\r\nContent-Length: 100\r\n\r\nx"); err != nil {
		t.Fatal(err)
	}
	reply, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("server stalled draining the unread body: %v", err)
	}
	defer reply.Body.Close()
	if reply.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", reply.StatusCode)
	}
}

func TestUploadDeadlineResponses(t *testing.T) {
	for _, tc := range []struct {
		name             string
		readErr          error
		committed, write bool
		status           int
	}{
		{"write", os.ErrDeadlineExceeded, false, true, 408},
		{"no response", os.ErrDeadlineExceeded, false, false, 408},
		{"committed", os.ErrDeadlineExceeded, true, true, 201},
		{"ordinary error", errors.New("ordinary"), false, true, 202},
		{"cancelled", context.Canceled, false, true, 202},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := &deadlineWriter{ResponseRecorder: httptest.NewRecorder()}
			r := httptest.NewRequest("POST", "/", nil)
			r.Body = readFailure{tc.readErr}
			LimitUploadTime(time.Second)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.committed {
					w.WriteHeader(201)
				}
				_, err := io.ReadAll(r.Body)
				if !errors.Is(err, tc.readErr) {
					t.Errorf("read error: %v", err)
				}
				if tc.write {
					w.WriteHeader(202)
					_, _ = io.WriteString(w, "handler")
				}
			})).ServeHTTP(w, r)
			if w.Code != tc.status {
				t.Fatalf("status %d body %s", w.Code, w.Body.String())
			}
			if tc.status == 408 {
				assertUploadDeadlineJSON(t, w.Body.Bytes())
			} else if tc.write && w.Body.String() != "handler" {
				t.Fatalf("body %q", w.Body.String())
			}
		})
	}
}

func assertUploadDeadlineJSON(t *testing.T, data []byte) {
	t.Helper()
	var body struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(data, &body); err != nil || body.Error.Code != "DEADLINE_EXCEEDED" || body.Error.Message != "upload deadline exceeded" {
		t.Fatalf("deadline JSON %s: %v", data, err)
	}
}

func TestUploadDeadlineSlowResponse(t *testing.T) {
	for _, write := range []bool{false, true} {
		t.Run(fmt.Sprint(write), func(t *testing.T) {
			server := httptest.NewServer(LimitUploadTime(150 * time.Millisecond)(LimitBody(200)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, err := io.ReadAll(r.Body)
				if !errors.Is(err, os.ErrDeadlineExceeded) {
					t.Errorf("read error: %v", err)
				}
				if write {
					w.Header().Set("Content-Length", "7")
					w.Header().Set("Content-Encoding", "gzip")
					w.WriteHeader(http.StatusAccepted)
					_, _ = io.WriteString(w, "handler")
				}
			}))))
			defer server.Close()
			conn, err := net.Dial("tcp", strings.TrimPrefix(server.URL, "http://"))
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if err := conn.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
				t.Fatal(err)
			}
			if _, err := io.WriteString(conn, "POST / HTTP/1.1\r\nHost: localhost\r\nContent-Length: 100\r\n\r\nx"); err != nil {
				t.Fatal(err)
			}
			resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			data, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			if resp.Header.Get("Content-Encoding") != "" {
				t.Fatal("replacement inherited handler content encoding")
			}
			if resp.StatusCode != 408 {
				t.Fatalf("status %d body %s", resp.StatusCode, data)
			}
			assertUploadDeadlineJSON(t, data)
		})
	}
}

func TestUploadDeadlineBodyLimitPriority(t *testing.T) {
	w := &deadlineWriter{ResponseRecorder: httptest.NewRecorder()}
	r := httptest.NewRequest("POST", "/", strings.NewReader("abcdef"))
	r.ContentLength = -1
	LimitUploadTime(time.Second)(LimitBody(3)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		_, _ = io.WriteString(w, "handler")
	}))).ServeHTTP(w, r)
	if w.Code != http.StatusRequestEntityTooLarge || !strings.Contains(w.Body.String(), `"RESOURCE_EXHAUSTED"`) {
		t.Fatalf("response %d %s", w.Code, w.Body.String())
	}
}

func TestUploadDeadlineLoopbackCommitted(t *testing.T) {
	server := httptest.NewServer(LimitUploadTime(150 * time.Millisecond)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := http.NewResponseController(w).EnableFullDuplex(); err != nil {
			t.Error(err)
		}
		w.WriteHeader(http.StatusCreated)
		w.(http.Flusher).Flush()
		_, err := io.ReadAll(r.Body)
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Errorf("read error: %v", err)
		}
		_, _ = io.WriteString(w, "committed")
	})))
	defer server.Close()
	conn, err := net.Dial("tcp", strings.TrimPrefix(server.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(conn, "POST / HTTP/1.1\r\nHost: localhost\r\nContent-Length: 100\r\n\r\nx"); err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusCreated || string(data) != "committed" {
		t.Fatalf("response %d %q", resp.StatusCode, data)
	}
}

// TestUploadDeadlineHTTP2Isolation exercises independent streams over one TLS connection.
func TestUploadDeadlineHTTP2Isolation(t *testing.T) {
	const limit = 400 * time.Millisecond
	for _, enabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("middleware=%v", enabled), func(t *testing.T) {
			started := make(chan time.Time, 1)
			readResult := make(chan error, 1)
			var handler http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.ProtoMajor != 2 {
					t.Errorf("server protocol = %s", r.Proto)
				}
				if r.URL.Path == "/slow" {
					started <- time.Now()
					_, err := io.ReadAll(r.Body)
					readResult <- err
					return
				}
				if _, err := io.ReadAll(r.Body); err != nil {
					t.Errorf("healthy read: %v", err)
					return
				}
				if _, err := io.WriteString(w, "ok"); err != nil {
					t.Errorf("healthy write: %v", err)
				}
			})
			if enabled {
				handler = LimitUploadTime(limit)(handler)
			}
			server := httptest.NewUnstartedServer(handler)
			server.EnableHTTP2 = true
			server.StartTLS()
			defer server.Close()
			client := server.Client()
			transport := client.Transport.(*http.Transport)
			transport.ForceAttemptHTTP2 = true
			transport.TLSClientConfig.NextProtos = []string{"h2", "http/1.1"}
			defer transport.CloseIdleConnections()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			pipeReader, pipeWriter := io.Pipe()
			defer pipeReader.Close()
			defer pipeWriter.Close()
			connections := make(chan net.Conn, 3)
			trace := &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) { connections <- info.Conn }}
			requestContext := httptrace.WithClientTrace(ctx, trace)
			slow, err := http.NewRequestWithContext(requestContext, http.MethodPost, server.URL+"/slow", pipeReader)
			if err != nil {
				t.Fatal(err)
			}
			type result struct {
				response *http.Response
				err      error
			}
			slowResult := make(chan result, 1)
			go func() { resp, err := client.Do(slow); slowResult <- result{resp, err} }()
			var start time.Time
			select {
			case start = <-started:
			case <-ctx.Done():
				t.Fatal("slow handler did not start")
			}
			slowConn := <-connections
			healthy := func() {
				t.Helper()
				req, err := http.NewRequestWithContext(requestContext, http.MethodPost, server.URL+"/healthy", strings.NewReader("healthy"))
				if err != nil {
					t.Fatal(err)
				}
				resp, err := client.Do(req)
				if err != nil {
					t.Fatalf("healthy request: %v", err)
				}
				defer resp.Body.Close()
				data, err := io.ReadAll(resp.Body)
				if err != nil || resp.StatusCode != http.StatusOK || string(data) != "ok" || resp.ProtoMajor != 2 || resp.TLS == nil || resp.TLS.NegotiatedProtocol != "h2" {
					t.Fatalf("healthy response: protocol=%s TLS=%v status=%d body=%q err=%v", resp.Proto, resp.TLS, resp.StatusCode, data, err)
				}
				select {
				case conn := <-connections:
					if conn != slowConn {
						t.Fatal("healthy stream used another connection")
					}
				case <-ctx.Done():
					t.Fatal("missing connection trace")
				}
			}
			healthy()
			if enabled {
				select {
				case err := <-readResult:
					elapsed := time.Since(start)
					if !errors.Is(err, os.ErrDeadlineExceeded) || elapsed < limit-50*time.Millisecond || elapsed > 3*time.Second {
						t.Fatalf("slow read: err=%v elapsed=%v", err, elapsed)
					}
				case <-ctx.Done():
					t.Fatal("slow read did not reach deadline")
				}
				select {
				case got := <-slowResult:
					if got.err == nil {
						defer got.response.Body.Close()
						data, err := io.ReadAll(got.response.Body)
						if err != nil || got.response.ProtoMajor != 2 || got.response.StatusCode != http.StatusRequestTimeout {
							t.Fatalf("slow response: %v status=%d body=%q", err, got.response.StatusCode, data)
						}
						assertUploadDeadlineJSON(t, data)
					} else if !strings.Contains(got.err.Error(), "stream error") {
						t.Fatalf("unexpected slow request error: %v", got.err)
					} else {
						t.Logf("slow stream reset: %v", got.err)
					}
				case <-ctx.Done():
					t.Fatal("slow request did not finish")
				}
				healthy()
			} else {
				timer := time.NewTimer(2 * limit)
				defer timer.Stop()
				select {
				case err := <-readResult:
					t.Fatalf("control read ended before cancellation: %v", err)
				case <-timer.C:
				case <-ctx.Done():
					t.Fatal("control timed out")
				}
				cancel()
				_ = pipeWriter.CloseWithError(context.Canceled)
				select {
				case <-readResult:
				case <-time.After(time.Second):
					t.Fatal("control handler did not exit")
				}
				select {
				case got := <-slowResult:
					if got.response != nil {
						got.response.Body.Close()
					}
				case <-time.After(time.Second):
					t.Fatal("control request did not exit")
				}
			}
		})
	}
}
