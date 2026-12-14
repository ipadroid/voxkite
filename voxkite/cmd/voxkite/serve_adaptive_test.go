package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/internal/observability"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/middleware"
)

// This file covers the product surface of the adaptive slicing state machine
// of Voxkite-design/docs/SCHEDULER.md: the server answers a request that
// the overload state refused with the status of the contract and with the
// delay a client has to wait before it repeats the request.

// overloadedRuntime refuses every request with the backpressure error of the
// adaptive state machine.
type overloadedRuntime struct {
	speech.Runtime
}

// Transcribe refuses the request with a retryable backpressure error.
func (r *overloadedRuntime) Transcribe(context.Context, speech.TranscribeRequest) (speech.Transcript, error) {
	return speech.Transcript{}, speech.NewError(speech.CodeBackpressure, "adaptive capacity is overloaded")
}

// TestTheServeRuntimeAnswersAnOverloadedRequestWithARetryAfter checks that
// the server answers a request refused by the overload state with the status
// of the contract and with the delay a client has to wait.
func TestTheServeRuntimeAnswersAnOverloadedRequestWithARetryAfter(t *testing.T) {
	cfg := config.Default()
	answer := postTranscription(t, &serveRuntime{Runtime: &overloadedRuntime{}, config: cfg, metrics: observability.NewRegistry()})
	if answer.status != http.StatusTooManyRequests {
		t.Fatalf("the status is %d, want 429: %s", answer.status, answer.body)
	}
	if answer.retryAfter != strconv.Itoa(int(cfg.Adaptive.MinDwell.Std().Seconds())) {
		t.Fatalf("the Retry-After header is %q, want the minimum dwell of the state machine", answer.retryAfter)
	}
	var envelope struct {
		Error speech.ErrorBody `json:"error"`
	}
	if err := json.Unmarshal(answer.body, &envelope); err != nil {
		t.Fatalf("the answer is not an error envelope: %s (%v)", answer.body, err)
	}
	if envelope.Error.Code != speech.CodeBackpressure {
		t.Fatalf("the code is %q, want %q", envelope.Error.Code, speech.CodeBackpressure)
	}
	if !envelope.Error.Retryable {
		t.Fatal("the refusal is not retryable")
	}
	if bytes.Contains(answer.body, []byte("overloaded")) {
		t.Fatalf("the answer holds the detail of the runtime: %s", answer.body)
	}
}

// TestTheServeRuntimeOmitsTheRetryAfterWithoutTheAdaptiveMachine checks that
// the server omits the delay when it cannot determine one: the contract of
// the endpoint asks for the header only when the delay is known.
func TestTheServeRuntimeOmitsTheRetryAfterWithoutTheAdaptiveMachine(t *testing.T) {
	cfg := config.Default()
	cfg.Adaptive.Enabled = false
	answer := postTranscription(t, &serveRuntime{Runtime: &overloadedRuntime{}, config: cfg, metrics: observability.NewRegistry()})
	if answer.status != http.StatusTooManyRequests {
		t.Fatalf("the status is %d, want 429: %s", answer.status, answer.body)
	}
	if answer.retryAfter != "" {
		t.Fatalf("the Retry-After header is %q, want none", answer.retryAfter)
	}
}

// transcriptionAnswer is the answer of a transcription request.
type transcriptionAnswer struct {
	// status is the status of the answer.
	status int
	// retryAfter is the value of the Retry-After header.
	retryAfter string
	// body is the body of the answer.
	body []byte
}

// postTranscription sends a transcription request to the handler of the given
// runtime and returns the answer of the server.
func postTranscription(t *testing.T, r *serveRuntime) transcriptionAnswer {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	auth := func(context.Context, string) (middleware.Scopes, error) {
		return middleware.NewScopes(middleware.ScopeInference), nil
	}
	srv := httptest.NewUnstartedServer(nil)
	r.config.Server.AllowedHosts = []string{srv.Listener.Addr().String()}
	srv.Config.Handler = r.handler(ctx, auth, nil)
	srv.Start()
	defer srv.Close()

	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if err := form.WriteField("model", mockASRModelID); err != nil {
		t.Fatal(err)
	}
	part, err := form.CreateFormFile("file", "audio.wav")
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(writeWAV(t, t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = part.Write(data); err != nil {
		t.Fatal(err)
	}
	if err = form.Close(); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v1/audio/transcriptions", &body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer test")
	req.Header.Set("Content-Type", form.FormDataContentType())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	answer, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if err = resp.Body.Close(); err != nil {
		t.Fatal(err)
	}
	return transcriptionAnswer{status: resp.StatusCode, retryAfter: resp.Header.Get("Retry-After"), body: answer}
}
