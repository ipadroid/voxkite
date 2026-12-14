package middleware

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// TestTheChainRefusesAnUnknownHostBeforeTheOrigin checks that the order of
// the design is kept: the Host check comes first, so that a request with an
// unknown host is refused with 421 and never reaches the origin check.
func TestTheChainRefusesAnUnknownHostBeforeTheOrigin(t *testing.T) {
	handler := Chain(
		okHandler(),
		RequestID(),
		HostAllowlist([]string{"127.0.0.1:18080"}),
		RequireScopes(staticAuth(), ScopeInference),
		RequireOrigin(NewOriginPolicy(OriginOptions{AllowedOrigins: []string{"http://localhost:5173"}})),
	)
	req := httptest.NewRequest(http.MethodGet, "http://attacker.example/v1/models", nil)
	req.Header.Set("Origin", "null")
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusMisdirectedRequest {
		t.Fatalf("the status is %d, want %d", rec.Code, http.StatusMisdirectedRequest)
	}
	body := decodeError(t, rec)
	if body.Code != speech.CodeInvalidArgument {
		t.Fatalf("the code is %q, want %q", body.Code, speech.CodeInvalidArgument)
	}
}

// TestThePreflightOfTheChainIsAnsweredByTheOrigin checks that the preflight
// of a browser passes the authentication, which carries no credential, and is
// answered by the origin check.
func TestThePreflightOfTheChainIsAnsweredByTheOrigin(t *testing.T) {
	handler := Chain(
		okHandler(),
		RequestID(),
		HostAllowlist([]string{"127.0.0.1:18080"}),
		RequireScopes(staticAuth(), ScopeInference),
		RequireOrigin(NewOriginPolicy(OriginOptions{AllowedOrigins: []string{"http://localhost:5173"}})),
	)
	req := httptest.NewRequest(http.MethodOptions, "http://127.0.0.1:18080/v1/audio/transcriptions", nil)
	req.Header.Set("Origin", "http://localhost:5173")
	req.Header.Set("Access-Control-Request-Method", "POST")
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("the status is %d, want %d", rec.Code, http.StatusNoContent)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "http://localhost:5173" {
		t.Fatalf("the allowed origin is %q, want %q", got, "http://localhost:5173")
	}
}

// TestThePreflightOfTheChainRefusesTheNullOrigin checks that the null origin
// is refused by the origin check of the chain.
func TestThePreflightOfTheChainRefusesTheNullOrigin(t *testing.T) {
	handler := Chain(
		okHandler(),
		RequestID(),
		HostAllowlist([]string{"127.0.0.1:18080"}),
		RequireScopes(staticAuth(), ScopeInference),
		RequireOrigin(NewOriginPolicy(OriginOptions{AllowedOrigins: []string{"http://localhost:5173"}})),
	)
	req := httptest.NewRequest(http.MethodOptions, "http://127.0.0.1:18080/v1/audio/transcriptions", nil)
	req.Header.Set("Origin", "null")
	req.Header.Set("Access-Control-Request-Method", "POST")
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("the status is %d, want %d", rec.Code, http.StatusForbidden)
	}
}

// TestTheChainLogsTheFailedRequests checks that the request log holds the
// code of the requests that the chain refused.
func TestTheChainLogsTheFailedRequests(t *testing.T) {
	var buffer bytes.Buffer
	redactor := NewRedactor("", nil)
	logger := slog.New(NewRedactingHandler(slog.NewTextHandler(&buffer, nil), redactor))

	handler := Chain(
		okHandler(),
		RequestID(),
		RequestLogger(logger, redactor),
		HostAllowlist([]string{"127.0.0.1:18080"}),
		RequireScopes(staticAuth(), ScopeInference),
	)
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:18080/v1/models", nil)
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("the status is %d, want %d", rec.Code, http.StatusUnauthorized)
	}
	got := buffer.String()
	if !contains(got, "code=UNAUTHENTICATED") {
		t.Fatalf("the log holds no code: %s", got)
	}
	if !contains(got, "request_id=") {
		t.Fatalf("the log holds no identifier: %s", got)
	}
}

// TestTheBodyLimitWorksBehindTheLogger checks that the body limit still
// refuses a request whose body is too large when the request log wraps the
// writer of the response.
func TestTheBodyLimitWorksBehindTheLogger(t *testing.T) {
	var buffer bytes.Buffer
	redactor := NewRedactor("", nil)
	logger := slog.New(NewRedactingHandler(slog.NewTextHandler(&buffer, nil), redactor))

	handler := Chain(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, err := io.ReadAll(r.Body); err != nil {
				t.Errorf("the body of the request could not be read: %v", err)
			}
			w.WriteHeader(http.StatusOK)
		}),
		RequestID(),
		RequestLogger(logger, redactor),
		LimitBody(16),
	)
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18080/v1/audio/transcriptions", strings.NewReader(strings.Repeat("a", 64)))
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("the status is %d, want %d", rec.Code, http.StatusRequestEntityTooLarge)
	}
	if got := buffer.String(); !contains(got, "status=413") {
		t.Fatalf("the log holds no status of the refusal: %s", got)
	}
}
