package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// TestTheRequestIDIsGeneratedAndEchoed checks that a request without an
// identifier receives one and that the answer holds it.
func TestTheRequestIDIsGeneratedAndEchoed(t *testing.T) {
	var seen string
	handler := Chain(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			seen = RequestIDFromContext(r.Context())
			w.WriteHeader(http.StatusOK)
		}),
		RequestID(),
	)
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:18080/v1/models", nil)
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if seen == "" {
		t.Fatal("the request holds no identifier")
	}
	if got := rec.Header().Get(RequestIDHeader); got != seen {
		t.Fatalf("the answer holds the identifier %q, want %q", got, seen)
	}
	if !strings.HasPrefix(seen, "req-") {
		t.Fatalf("the identifier %q does not start with req-", seen)
	}
}

// TestTheRequestIDOfTheClientIsKept checks that a safe identifier of the
// client is kept.
func TestTheRequestIDOfTheClientIsKept(t *testing.T) {
	var seen string
	handler := Chain(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			seen = RequestIDFromContext(r.Context())
			w.WriteHeader(http.StatusOK)
		}),
		RequestID(),
	)
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:18080/v1/models", nil)
	req.Header.Set(RequestIDHeader, "req-client-42")
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if seen != "req-client-42" {
		t.Fatalf("the identifier is %q, want %q", seen, "req-client-42")
	}
	if got := rec.Header().Get(RequestIDHeader); got != "req-client-42" {
		t.Fatalf("the answer holds the identifier %q, want %q", got, "req-client-42")
	}
}

// TestAnUnsafeRequestIDIsReplaced checks that an identifier that could carry
// an arbitrary text is replaced.
func TestAnUnsafeRequestIDIsReplaced(t *testing.T) {
	for _, value := range []string{
		"req with spaces",
		"req\r\nX-Injected: 1",
		"req\n",
		strings.Repeat("a", maxRequestIDLength+1),
		"req;drop",
	} {
		var seen string
		handler := Chain(
			http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				seen = RequestIDFromContext(r.Context())
				w.WriteHeader(http.StatusOK)
			}),
			RequestID(),
		)
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:18080/v1/models", nil)
		req.Header.Set(RequestIDHeader, value)
		rec := httptest.NewRecorder()

		handler.ServeHTTP(rec, req)

		if seen == value {
			t.Fatalf("the unsafe identifier %q was kept", value)
		}
		if !strings.HasPrefix(seen, "req-") {
			t.Fatalf("the identifier %q does not start with req-", seen)
		}
		if got := rec.Header().Get(RequestIDHeader); got != seen {
			t.Fatalf("the answer holds the identifier %q, want %q", got, seen)
		}
	}
}

// TestTheRequestIDNeverHoldsTheCredential checks that the identifier of a
// request is not built from the credential of the request.
func TestTheRequestIDNeverHoldsTheCredential(t *testing.T) {
	var seen string
	handler := Chain(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			seen = RequestIDFromContext(r.Context())
			w.WriteHeader(http.StatusOK)
		}),
		RequestID(),
	)
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:18080/v1/models", nil)
	req.Header.Set("Authorization", "Bearer super-secret-token")
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if contains(seen, "super-secret-token") {
		t.Fatalf("the identifier holds the credential: %q", seen)
	}
}

// TestTheErrorBodyHoldsTheIdentifierOfTheRequest checks that an error of a
// request holds its identifier.
func TestTheErrorBodyHoldsTheIdentifierOfTheRequest(t *testing.T) {
	handler := Chain(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			WriteError(w, r, http.StatusBadRequest, speech.CodeInvalidArgument, "invalid argument")
		}),
		RequestID(),
	)
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:18080/v1/models", nil)
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	body := decodeError(t, rec)
	if body.RequestID == "" {
		t.Fatal("the error body holds no identifier")
	}
	if got := rec.Header().Get(RequestIDHeader); got != body.RequestID {
		t.Fatalf("the answer holds the identifier %q, want %q", got, body.RequestID)
	}
}
