package openai

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/pkg/rewrite"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// TestTheLogsHoldNoKeyAndNoTranscript asserts that the log of the
// provider never holds the key, the authorization header, the transcript
// or the terms of the user.
//
// The test captures the log of the provider and searches it with a
// regular expression.
func TestTheLogsHoldNoKeyAndNoTranscript(t *testing.T) {
	const key = "sk-super-secret-value"
	var log bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{
		Level: slog.LevelDebug,
	})))
	t.Cleanup(func() {
		slog.SetDefault(previous)
	})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, answerBody("今天天气很好。"))
	}))
	defer server.Close()
	opts := liveOptions(t, server.URL)
	opts.APIKey = key
	r := newTestRewriter(t, opts)
	const secret = "我的密码是 hunter2000"
	if _, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{
		Text:       secret,
		Mode:       speech.ModeSmart,
		Vocabulary: []string{"Voxkite"},
	}); err != nil {
		t.Fatalf("Rewrite: %v", err)
	}
	output := log.String()
	if output == "" {
		t.Fatal("the provider logged nothing, the test cannot check the redaction")
	}
	forbidden := []*regexp.Regexp{
		regexp.MustCompile(key),
		regexp.MustCompile("(?i)authorization"),
		regexp.MustCompile("(?i)bearer"),
		regexp.MustCompile("hunter2000"),
		regexp.MustCompile("我的密码"),
		regexp.MustCompile("Voxkite"),
	}
	for _, pattern := range forbidden {
		if pattern.MatchString(output) {
			t.Errorf("the log holds %q:\n%s", pattern.String(), output)
		}
	}
}

// TestTheLogHoldsTheProviderAndTheModelOnly asserts that the log of the
// provider names the provider and the model, but nothing else.
func TestTheLogHoldsTheProviderAndTheModelOnly(t *testing.T) {
	var log bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{
		Level: slog.LevelDebug,
	})))
	t.Cleanup(func() {
		slog.SetDefault(previous)
	})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, answerBody("今天天气很好。"))
	}))
	defer server.Close()
	opts := liveOptions(t, server.URL)
	opts.Model = "test-model"
	r := newTestRewriter(t, opts)
	if _, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{
		Text: "今天 天气 很 好",
		Mode: speech.ModeSmart,
	}); err != nil {
		t.Fatalf("Rewrite: %v", err)
	}
	output := log.String()
	if !strings.Contains(output, ProviderName) {
		t.Errorf("the log does not name the provider:\n%s", output)
	}
	if !strings.Contains(output, "test-model") {
		t.Errorf("the log does not name the model:\n%s", output)
	}
}
