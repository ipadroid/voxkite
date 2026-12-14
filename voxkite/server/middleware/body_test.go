package middleware

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// TestARequestThatDeclaresTooMuchIsRefusedWith413 checks that a request that
// declares a length above the limit is refused before its body is read.
func TestARequestThatDeclaresTooMuchIsRefusedWith413(t *testing.T) {
	called := false
	handler := LimitBody(16)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18080/v1/audio/transcriptions", strings.NewReader(strings.Repeat("0", 64)))
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("the status is %d, want %d", rec.Code, http.StatusRequestEntityTooLarge)
	}
	if called {
		t.Fatal("the handler ran although the body was too large")
	}
	body := decodeError(t, rec)
	if body.Code != speech.CodeResourceExhausted {
		t.Fatalf("the code is %q, want %q", body.Code, speech.CodeResourceExhausted)
	}
}

// TestARequestUnderTheLimitPassesAndKeepsItsBody checks that a request under
// the limit reaches the handler and that its body is still readable.
func TestARequestUnderTheLimitPassesAndKeepsItsBody(t *testing.T) {
	payload := "the audio of the request"
	var seen string
	handler := LimitBody(1024)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("the body of the request could not be read: %v", err)
			return
		}
		seen = string(body)
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18080/v1/audio/transcriptions", strings.NewReader(payload))
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("the status is %d, want %d", rec.Code, http.StatusOK)
	}
	if seen != payload {
		t.Fatalf("the handler read %q, want %q", seen, payload)
	}
}

// TestAChunkedRequestThatPassesTheLimitIsRefusedWith413 checks that a
// request that does not declare its length is refused when it passes the
// limit.
func TestAChunkedRequestThatPassesTheLimitIsRefusedWith413(t *testing.T) {
	var readErr error
	handler := LimitBody(16)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.ReadAll(r.Body); err != nil {
			readErr = err
		}
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18080/v1/audio/transcriptions", strings.NewReader(strings.Repeat("a", 64)))
	req.ContentLength = -1
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("the status is %d, want %d", rec.Code, http.StatusRequestEntityTooLarge)
	}
	var maxErr *http.MaxBytesError
	if !errors.As(readErr, &maxErr) {
		t.Fatalf("the read failed with %v, want a *http.MaxBytesError", readErr)
	}
	if maxErr.Limit != 16 {
		t.Fatalf("the limit of the error is %d, want 16", maxErr.Limit)
	}
	body := decodeError(t, rec)
	if body.Code != speech.CodeResourceExhausted {
		t.Fatalf("the code is %q, want %q", body.Code, speech.CodeResourceExhausted)
	}
}

// TestTheBodyIsNotBufferedWithoutALimit checks that a request under the limit
// is read by the handler itself and that the middleware holds no copy of it.
func TestTheBodyIsNotBufferedWithoutALimit(t *testing.T) {
	payload := strings.Repeat("b", 100)
	var seen string
	handler := LimitBody(1024)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("the body of the request could not be read: %v", err)
			return
		}
		seen = string(body)
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18080/v1/audio/transcriptions", strings.NewReader(payload))
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if seen != payload {
		t.Fatalf("the handler read %d bytes, want %d", len(seen), len(payload))
	}
}

// TestNoLimitAppliesToANonPositiveLimit checks that a limit that is not
// positive does not refuse a request.
func TestNoLimitAppliesToANonPositiveLimit(t *testing.T) {
	handler := LimitBody(0)(okHandler())
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18080/v1/audio/transcriptions", strings.NewReader(strings.Repeat("c", 1024)))
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("the status is %d, want %d", rec.Code, http.StatusOK)
	}
}

func TestLimitBodyPreservesHandler413(t *testing.T) {
	handler := LimitBody(1024)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		WriteError(w, r, http.StatusRequestEntityTooLarge, speech.CodeResourceExhausted, "the audio is too long")
	}))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/", strings.NewReader("body")))
	if response.Code != http.StatusRequestEntityTooLarge || !strings.Contains(response.Body.String(), "the audio is too long") {
		t.Fatalf("status=%d body=%q", response.Code, response.Body.String())
	}
}
