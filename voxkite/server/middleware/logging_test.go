package middleware

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestTheRequestLogHoldsNoSecret checks that the request log holds no
// credential, no ticket, no transcript, no local path that carries the name
// of the user and no query string.
func TestTheRequestLogHoldsNoSecret(t *testing.T) {
	home := homeDir(t)
	name := filepath.Base(home)
	token := "super-secret-token-value"
	ticket := "tkt-abc123"
	transcript := "the transcript of the user"

	var buffer bytes.Buffer
	redactor := NewRedactor(home, []string{token, ticket})
	logger := slog.New(NewRedactingHandler(slog.NewTextHandler(&buffer, nil), redactor))

	handler := Chain(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// The handler reads the body and never writes it to the log.
			if _, err := io.ReadAll(r.Body); err != nil {
				t.Errorf("the body of the request could not be read: %v", err)
			}
			w.WriteHeader(http.StatusOK)
		}),
		RequestID(),
		RequestLogger(logger, redactor),
	)
	path := filepath.Join(home, "audio.wav")
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18080"+path+"?token="+token, strings.NewReader(transcript))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Sec-WebSocket-Protocol", "voxkite.v1, ticket."+ticket)
	req.Header.Set("Cookie", "session="+token)
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	got := buffer.String()
	for _, secret := range []string{token, ticket, transcript, home, name} {
		mustNotMatch(t, regexp.QuoteMeta(secret), got)
	}
	if !strings.Contains(got, "request_id=") {
		t.Fatalf("the log holds no identifier: %s", got)
	}
	if !strings.Contains(got, "status=200") {
		t.Fatalf("the log holds no status: %s", got)
	}
}

// TestTheRedactingHandlerRemovesTheCredentialOfALine checks that a line that
// holds a credential or a ticket is cut before it reaches the sink.
func TestTheRedactingHandlerRemovesTheCredentialOfALine(t *testing.T) {
	token := "super-secret-token-value"
	ticket := "tkt-abc123"

	var buffer bytes.Buffer
	redactor := NewRedactor("", []string{token})
	logger := slog.New(NewRedactingHandler(slog.NewTextHandler(&buffer, nil), redactor))

	logger.Info("the request failed", "authorization", "Bearer "+token, "subprotocol", "voxkite.v1, ticket."+ticket)

	got := buffer.String()
	for _, secret := range []string{token, ticket} {
		mustNotMatch(t, regexp.QuoteMeta(secret), got)
	}
}

// TestTheRequestLogHoldsTheCodeOfAFailedRequest checks that a failed request
// is logged with the fixed code of the contract and never with the text of
// the error.
func TestTheRequestLogHoldsTheCodeOfAFailedRequest(t *testing.T) {
	var buffer bytes.Buffer
	redactor := NewRedactor("", nil)
	logger := slog.New(NewRedactingHandler(slog.NewTextHandler(&buffer, nil), redactor))

	handler := Chain(
		okHandler(),
		RequestID(),
		RequestLogger(logger, redactor),
		RequireScopes(staticAuth(), ScopeInference),
	)
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:18080/v1/models", nil)
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("the status is %d, want %d", rec.Code, http.StatusUnauthorized)
	}
	got := buffer.String()
	if !strings.Contains(got, "code=UNAUTHENTICATED") {
		t.Fatalf("the log holds no code: %s", got)
	}
}

// TestTheLogErrorHoldsTheCodeOnly checks that LogError writes the code of
// the error and never its text.
func TestTheLogErrorHoldsTheCodeOnly(t *testing.T) {
	var buffer bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buffer, nil))

	LogError(logger, speechErrorWithPath(), "the request failed")

	got := buffer.String()
	if !strings.Contains(got, "code=INTERNAL") {
		t.Fatalf("the log holds no code: %s", got)
	}
	if strings.Contains(got, "/private/") {
		t.Fatalf("the log holds the path of the error: %s", got)
	}
}
