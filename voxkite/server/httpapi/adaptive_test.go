package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/middleware"
)

// This file covers the product surface of the adaptive slicing state machine
// of Voxkite-design/docs/SCHEDULER.md at the level of the service: the
// overload state refuses a request, the answer holds the status of the
// contract and the delay a client has to wait, and it holds no text.

// TestTheServiceRefusesAnOverloadedTranscription checks that the service
// answers a request refused by the overload state of the adaptive state
// machine with the status of the contract, with the delay a client has to
// wait before it repeats the request and without any text of the request.
func TestTheServiceRefusesAnOverloadedTranscription(t *testing.T) {
	auth := func(context.Context, string) (middleware.Scopes, error) {
		return middleware.NewScopes(middleware.ScopeInference), nil
	}
	delay := 3 * time.Second
	h := ServiceHandler(ServiceOptions{
		AllowedHosts: []string{"example.test"},
		Auth:         auth,
		Transcriptions: TranscriptionsOptions{
			Runtime:    &stubRuntime{err: speech.NewError(speech.CodeBackpressure, "adaptive capacity is overloaded")},
			RetryAfter: func(error) time.Duration { return delay },
		},
	})
	body, contentType := buildBody(t, textField(fieldModel, "m"), fileField(wavBytes(t, 16000, 1, 100), "audio/wav"))
	r := httptest.NewRequest(http.MethodPost, "http://example.test/v1/audio/transcriptions", body)
	r.Header.Set("Content-Type", contentType)
	r.Header.Set("Authorization", "Bearer good")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("the status is %d, want 429: %s", w.Code, w.Body.String())
	}
	if got := w.Header().Get("Retry-After"); got != "3" {
		t.Fatalf("the Retry-After header is %q, want 3", got)
	}
	var envelope struct {
		Error speech.ErrorBody `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("the answer is not an error envelope: %s (%v)", w.Body.String(), err)
	}
	if envelope.Error.Code != speech.CodeBackpressure {
		t.Fatalf("the code is %q, want %q", envelope.Error.Code, speech.CodeBackpressure)
	}
	if !envelope.Error.Retryable {
		t.Fatal("the refusal is not retryable")
	}
	if strings.Contains(w.Body.String(), "overloaded") {
		t.Fatalf("the answer holds the detail of the runtime: %s", w.Body.String())
	}
}

// TestTheServiceOmitsTheRetryAfterWhenTheDelayIsUnknown checks that the
// service omits the delay when the product cannot determine one: the
// contract of the endpoint asks for the header only when the delay is known.
func TestTheServiceOmitsTheRetryAfterWhenTheDelayIsUnknown(t *testing.T) {
	auth := func(context.Context, string) (middleware.Scopes, error) {
		return middleware.NewScopes(middleware.ScopeInference), nil
	}
	h := ServiceHandler(ServiceOptions{
		AllowedHosts:   []string{"example.test"},
		Auth:           auth,
		Transcriptions: TranscriptionsOptions{Runtime: &stubRuntime{err: speech.NewError(speech.CodeBackpressure, "adaptive capacity is overloaded")}},
	})
	body, contentType := buildBody(t, textField(fieldModel, "m"), fileField(wavBytes(t, 16000, 1, 100), "audio/wav"))
	r := httptest.NewRequest(http.MethodPost, "http://example.test/v1/audio/transcriptions", body)
	r.Header.Set("Content-Type", contentType)
	r.Header.Set("Authorization", "Bearer good")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("the status is %d, want 429: %s", w.Code, w.Body.String())
	}
	if got := w.Header().Get("Retry-After"); got != "" {
		t.Fatalf("the Retry-After header is %q, want none", got)
	}
}
