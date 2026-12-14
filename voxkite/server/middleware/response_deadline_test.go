package middleware

import (
	"bufio"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type responseDeadlineWriter struct {
	events                     []string
	setErr, flushErr, clearErr error
	deadline                   time.Time
}

func (w *responseDeadlineWriter) Header() http.Header { return http.Header{} }
func (w *responseDeadlineWriter) WriteHeader(int)     {}
func (w *responseDeadlineWriter) Write(p []byte) (int, error) {
	w.events = append(w.events, "write")
	return len(p), nil
}
func (w *responseDeadlineWriter) SetWriteDeadline(d time.Time) error {
	if d.IsZero() {
		w.events = append(w.events, "clear")
		return w.clearErr
	}
	w.events = append(w.events, "set")
	w.deadline = d
	return w.setErr
}
func (w *responseDeadlineWriter) FlushError() error {
	w.events = append(w.events, "flush")
	return w.flushErr
}

func TestWriteResponseWithin(t *testing.T) {
	setErr, writeErr, flushErr, clearErr := errors.New("set"), errors.New("write"), errors.New("flush"), errors.New("clear")
	for _, tc := range []struct {
		name                     string
		timeout                  time.Duration
		set, write, flush, clear error
		events                   string
		want                     []error
	}{
		{name: "disabled zero", events: "write"},
		{name: "disabled negative", timeout: -time.Second, events: "write", write: writeErr, want: []error{writeErr}},
		{name: "success", timeout: time.Second, events: "set,write,flush,clear"},
		{name: "set failure", timeout: time.Second, set: setErr, events: "set", want: []error{setErr}},
		{name: "write and clear failure", timeout: time.Second, write: writeErr, clear: clearErr, events: "set,write,clear", want: []error{writeErr, clearErr}},
		{name: "flush and clear failure", timeout: time.Second, flush: flushErr, clear: clearErr, events: "set,write,flush,clear", want: []error{flushErr, clearErr}},
		{name: "clear failure", timeout: time.Second, clear: clearErr, events: "set,write,flush,clear", want: []error{clearErr}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := &responseDeadlineWriter{setErr: tc.set, flushErr: tc.flush, clearErr: tc.clear}
			before := time.Now()
			err := WriteResponseWithin(w, tc.timeout, func() error { _, _ = w.Write([]byte("x")); return tc.write })
			if got := strings.Join(w.events, ","); got != tc.events {
				t.Fatalf("events %s, want %s", got, tc.events)
			}
			if len(tc.want) == 0 && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			for _, want := range tc.want {
				if !errors.Is(err, want) {
					t.Errorf("error %v does not contain %v", err, want)
				}
			}
			if tc.timeout <= 0 && err != tc.write {
				t.Errorf("disabled: got %v, want identical %v", err, tc.write)
			}
			if tc.timeout > 0 && (w.deadline.Before(before.Add(tc.timeout)) || w.deadline.After(time.Now().Add(tc.timeout))) {
				t.Errorf("unexpected deadline %v", w.deadline)
			}
		})
	}
}

func TestWriteResponseWithinHTTP11(t *testing.T) {
	type result struct {
		err     error
		elapsed time.Duration
		written int
	}
	results := make(chan result, 1)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/blocked" {
			start := time.Now()
			written := 0
			chunk := make([]byte, 64<<10)
			err := WriteResponseWithin(w, 150*time.Millisecond, func() error {
				for written < 32<<20 {
					n, e := w.Write(chunk)
					written += n
					if e != nil {
						return e
					}
				}
				return nil
			})
			results <- result{err, time.Since(start), written}
			return
		}
		if err := WriteResponseWithin(w, time.Second, func() error { _, err := io.WriteString(w, "healthy"); return err }); err != nil {
			t.Errorf("healthy write: %v", err)
		}
	}))
	srv.Start()
	defer srv.Close()
	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if tcp, ok := conn.(*net.TCPConn); ok {
		if err := tcp.SetReadBuffer(1024); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = io.WriteString(conn, "GET /blocked HTTP/1.1\r\nHost: localhost\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-results:
		var ne net.Error
		if got.err == nil || !errors.As(got.err, &ne) || !ne.Timeout() {
			t.Fatalf("expected timeout, got %+v", got)
		}
		if got.written >= 32<<20 {
			t.Fatalf("response did not block: %+v", got)
		}
		t.Logf("blocked write: %d bytes, %v, error %v", got.written, got.elapsed, got.err)
	case <-time.After(5 * time.Second):
		t.Fatal("blocked write did not finish")
	}
	healthy, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer healthy.Close()
	if err = healthy.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(healthy)
	for i := 0; i < 2; i++ {
		if _, err = io.WriteString(healthy, "GET /healthy HTTP/1.1\r\nHost: localhost\r\n\r\n"); err != nil {
			t.Fatal(err)
		}
		resp, e := http.ReadResponse(reader, &http.Request{Method: "GET"})
		if e != nil {
			t.Fatal(e)
		}
		body, e := io.ReadAll(resp.Body)
		if e != nil {
			t.Fatal(e)
		}
		if e = resp.Body.Close(); e != nil {
			t.Fatal(e)
		}
		if string(body) != "healthy" {
			t.Fatalf("body %q", body)
		}
	}
}

type flushRootWriter struct {
	*httptest.ResponseRecorder
	flushErr error
}

func (w *flushRootWriter) FlushError() error                { return w.flushErr }
func (w *flushRootWriter) SetWriteDeadline(time.Time) error { return nil }

func TestWrappedResponseFlush(t *testing.T) {
	flushErr := errors.New("server flush failed")
	for _, tc := range []struct {
		name string
		wrap func(http.ResponseWriter, *http.Request) http.ResponseWriter
	}{
		{"recorder", func(w http.ResponseWriter, _ *http.Request) http.ResponseWriter {
			return &responseRecorder{ResponseWriter: w}
		}},
		{"limit", func(w http.ResponseWriter, r *http.Request) http.ResponseWriter {
			return &limitWriter{ResponseWriter: w, request: r, body: &limitedBody{}}
		}},
		{"upload", func(w http.ResponseWriter, r *http.Request) http.ResponseWriter {
			return &uploadDeadlineWriter{ResponseWriter: w, request: r, body: &uploadDeadlineBody{}}
		}},
		{"production chain", func(w http.ResponseWriter, r *http.Request) http.ResponseWriter {
			return &limitWriter{ResponseWriter: &uploadDeadlineWriter{ResponseWriter: &responseRecorder{ResponseWriter: w}, request: r, body: &uploadDeadlineBody{}}, request: r, body: &limitedBody{}}
		}},
	} {
		for _, failure := range []bool{false, true} {
			t.Run(tc.name+map[bool]string{false: "/success", true: "/failure"}[failure], func(t *testing.T) {
				root := &flushRootWriter{ResponseRecorder: httptest.NewRecorder()}
				if failure {
					root.flushErr = flushErr
				}
				w := tc.wrap(root, httptest.NewRequest("POST", "/", nil))
				err := WriteResponseWithin(w, time.Second, func() error { _, err := w.Write([]byte("ok")); return err })
				if failure && !errors.Is(err, flushErr) {
					t.Fatalf("flush error lost: %v", err)
				}
				if !failure && err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
			})
		}
	}
}

func TestFlushCommitsWriterDecision(t *testing.T) {
	for _, tc := range []struct {
		name                         string
		overflow, expired, committed bool
		want                         int
	}{
		{"normal", false, false, false, http.StatusOK},
		{"overflow", true, false, false, http.StatusRequestEntityTooLarge},
		{"expired", false, true, false, http.StatusRequestTimeout},
		{"already committed", true, true, true, http.StatusCreated},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := &flushRootWriter{ResponseRecorder: httptest.NewRecorder()}
			r := httptest.NewRequest("POST", "/", nil)
			body := &limitedBody{overflow: tc.overflow}
			r.Body = body
			upload := &uploadDeadlineWriter{ResponseWriter: &responseRecorder{ResponseWriter: root}, request: r, body: &uploadDeadlineBody{expired: tc.expired}}
			limit := &limitWriter{ResponseWriter: upload, request: r, body: body}
			if tc.committed {
				body.overflow = false
				upload.body.expired = false
				limit.WriteHeader(http.StatusCreated)
				body.overflow = tc.overflow
				upload.body.expired = tc.expired
			}
			if err := http.NewResponseController(limit).Flush(); err != nil {
				t.Fatal(err)
			}
			if root.Code != tc.want {
				t.Fatalf("status = %d, want %d", root.Code, tc.want)
			}
		})
	}
}
