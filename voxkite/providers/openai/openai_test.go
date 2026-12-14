package openai

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ipadroid/voxkite/pkg/rewrite"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// countingTransport counts the requests that reach the transport.
//
// A test uses it to assert that a request never left the provider.
type countingTransport struct {
	calls atomic.Int64
}

func (t *countingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	t.calls.Add(1)
	return nil, errors.New("the transport must not be used")
}

// newTestRewriter builds a rewriter that talks to the given endpoint.
func newTestRewriter(t *testing.T, opts Options) *Rewriter {
	t.Helper()
	r, err := New(opts)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() {
		if err := r.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return r
}

// liveOptions returns the options of a rewriter that talks to a local
// test server. The loopback address and the http scheme are permitted on
// purpose: the tests run without a network.
func liveOptions(t *testing.T, endpoint string) Options {
	t.Helper()
	return Options{
		Endpoint:             endpoint,
		Model:                "test-model",
		AllowNetwork:         true,
		AllowPrivateNetworks: true,
		AllowInsecureHTTP:    true,
		AllowedHosts:         []string{"127.0.0.1"},
		AllowedPorts:         []int{portOf(t, endpoint)},
	}
}

// portOf returns the port of an endpoint.
func portOf(t *testing.T, endpoint string) int {
	t.Helper()
	parsed, err := url.Parse(endpoint)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	port := parsed.Port()
	if port == "" {
		return 443
	}
	value := 0
	for _, r := range port {
		if r < '0' || r > '9' {
			t.Fatalf("the port %q is not a number", port)
		}
		value = value*10 + int(r-'0')
	}
	return value
}

// answerBody returns the body of a successful answer.
func answerBody(content string) string {
	payload := map[string]any{
		"choices": []any{
			map[string]any{
				"message":       map[string]any{"role": "assistant", "content": content},
				"finish_reason": "stop",
			},
		},
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		// The payload holds only strings and booleans: the encoding
		// cannot fail.
		return ""
	}
	return string(raw)
}

// TestTheProviderImplementsTheSPI asserts the compile time contract of
// the provider.
func TestTheProviderImplementsTheSPI(t *testing.T) {
	var provider rewrite.Rewriter
	r, err := New(Options{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	provider = r
	if provider == nil {
		t.Fatal("the provider does not implement the rewrite.Rewriter interface")
	}
	if r.Provider() != ProviderName {
		t.Errorf("Provider() = %q, want %q", r.Provider(), ProviderName)
	}
}

// TestRewriteWithoutTheOptInRefusesTheRequest asserts that the provider
// does not touch the network without an explicit opt-in.
//
// The test uses a transport that fails on every request: a request that
// reaches it would be an error, and the counter proves that no request
// was built at all.
func TestRewriteWithoutTheOptInRefusesTheRequest(t *testing.T) {
	transport := &countingTransport{}
	r := newTestRewriter(t, Options{
		Endpoint:  "https://api.example.com/v1",
		Model:     "test-model",
		Transport: transport,
	})
	res, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{
		Text: "今天 天气 很 好",
		Mode: speech.ModeSmart,
	})
	if err == nil {
		t.Fatal("Rewrite succeeded, want an error")
	}
	if code := speech.CodeOf(err); code != speech.CodeForbidden {
		t.Errorf("code = %v, want FORBIDDEN", code)
	}
	if speech.Retryable(err) {
		t.Error("the error is retryable, want a permanent refusal")
	}
	if res.Text != "今天 天气 很 好" {
		t.Errorf("Text = %q, want the original text", res.Text)
	}
	if calls := transport.calls.Load(); calls != 0 {
		t.Errorf("the transport saw %d requests, want 0", calls)
	}
}

// TestTheOptInIsNeededForEveryMode asserts that no mode bypasses the
// opt-in.
func TestTheOptInIsNeededForEveryMode(t *testing.T) {
	for _, mode := range []speech.Mode{speech.ModeSmart, speech.ModeRewrite} {
		transport := &countingTransport{}
		r := newTestRewriter(t, Options{
			Endpoint:  "https://api.example.com/v1",
			Transport: transport,
		})
		_, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{
			Text: "今天 天气 很 好",
			Mode: mode,
		})
		if err == nil {
			t.Fatalf("mode %q: Rewrite succeeded, want an error", mode)
		}
		if code := speech.CodeOf(err); code != speech.CodeForbidden {
			t.Errorf("mode %q: code = %v, want FORBIDDEN", mode, code)
		}
		if calls := transport.calls.Load(); calls != 0 {
			t.Errorf("mode %q: the transport saw %d requests, want 0", mode, calls)
		}
	}
}

// TestTheOptInAllowsTheRequest asserts that the opt-in lets a request
// through.
func TestTheOptInAllowsTheRequest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, answerBody("今天天气很好。"))
	}))
	defer server.Close()
	r := newTestRewriter(t, liveOptions(t, server.URL))
	res, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{
		Text: "今天 天气 很 好",
		Mode: speech.ModeSmart,
	})
	if err != nil {
		t.Fatalf("Rewrite: %v", err)
	}
	if res.Text != "今天天气很好。" {
		t.Errorf("Text = %q, want %q", res.Text, "今天天气很好。")
	}
	if res.Provider != ProviderName {
		t.Errorf("Provider = %q, want %q", res.Provider, ProviderName)
	}
}

// TestTheAssessmentPolicyRefusesTheRequest asserts that an assessment
// transcript is refused before any request.
func TestTheAssessmentPolicyRefusesTheRequest(t *testing.T) {
	for _, mode := range []speech.Mode{speech.ModeRaw, ""} {
		transport := &countingTransport{}
		r := newTestRewriter(t, Options{
			Endpoint:             "https://api.example.com/v1",
			AllowNetwork:         true,
			AllowPrivateNetworks: true,
			Transport:            transport,
		})
		res, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{
			Text: "今天 天气 很 好",
			Mode: mode,
		})
		if err == nil {
			t.Fatalf("mode %q: Rewrite succeeded, want an error", mode)
		}
		if !errors.Is(err, speech.ErrAssessmentPolicy) {
			t.Errorf("mode %q: err = %v, want the assessment policy", mode, err)
		}
		if code := speech.CodeOf(err); code != speech.CodeAssessmentPolicy {
			t.Errorf("mode %q: code = %v, want ASSESSMENT_POLICY", mode, code)
		}
		if res.Text != "今天 天气 很 好" {
			t.Errorf("mode %q: Text = %q, want the original text", mode, res.Text)
		}
		if calls := transport.calls.Load(); calls != 0 {
			t.Errorf("mode %q: the transport saw %d requests, want 0", mode, calls)
		}
	}
}

// TestAnUnknownModeIsRefused asserts that an unknown mode is an invalid
// argument.
func TestAnUnknownModeIsRefused(t *testing.T) {
	transport := &countingTransport{}
	r := newTestRewriter(t, Options{
		Endpoint:     "https://api.example.com/v1",
		AllowNetwork: true,
		Transport:    transport,
	})
	res, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{
		Text: "今天 天气 很 好",
		Mode: speech.Mode("verbose"),
	})
	if err == nil {
		t.Fatal("Rewrite succeeded, want an error")
	}
	if code := speech.CodeOf(err); code != speech.CodeInvalidArgument {
		t.Errorf("code = %v, want INVALID_ARGUMENT", code)
	}
	if res.Text != "今天 天气 很 好" {
		t.Errorf("Text = %q, want the original text", res.Text)
	}
	if calls := transport.calls.Load(); calls != 0 {
		t.Errorf("the transport saw %d requests, want 0", calls)
	}
}

// TestAnUnknownStyleIsRefused asserts that the rewrite mode refuses an
// unknown style before any request.
func TestAnUnknownStyleIsRefused(t *testing.T) {
	transport := &countingTransport{}
	r := newTestRewriter(t, Options{
		Endpoint:     "https://api.example.com/v1",
		AllowNetwork: true,
		Transport:    transport,
	})
	res, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{
		Text:  "今天 天气 很 好",
		Mode:  speech.ModeRewrite,
		Style: rewrite.Style("verbose"),
	})
	if err == nil {
		t.Fatal("Rewrite succeeded, want an error")
	}
	if code := speech.CodeOf(err); code != speech.CodeInvalidArgument {
		t.Errorf("code = %v, want INVALID_ARGUMENT", code)
	}
	if res.Text != "今天 天气 很 好" {
		t.Errorf("Text = %q, want the original text", res.Text)
	}
	if calls := transport.calls.Load(); calls != 0 {
		t.Errorf("the transport saw %d requests, want 0", calls)
	}
}

// TestTheSmartModeIgnoresTheStyle asserts that the smart mode ignores the
// style completely, even an unknown one.
func TestTheSmartModeIgnoresTheStyle(t *testing.T) {
	var systemPrompt string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var payload chatRequest
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Errorf("the body is not the request of the provider: %v", err)
		}
		if len(payload.Messages) > 0 {
			systemPrompt = payload.Messages[0].Content
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, answerBody("今天天气很好。"))
	}))
	defer server.Close()
	r := newTestRewriter(t, liveOptions(t, server.URL))
	res, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{
		Text:  "今天 天气 很 好",
		Mode:  speech.ModeSmart,
		Style: rewrite.Style("verbose"),
	})
	if err != nil {
		t.Fatalf("Rewrite: %v", err)
	}
	if res.Text != "今天天气很好。" {
		t.Errorf("Text = %q, want %q", res.Text, "今天天气很好。")
	}
	if systemPrompt != defaultSystemPrompt {
		t.Errorf("the system prompt = %q, want the plain system prompt", systemPrompt)
	}
	if strings.Contains(systemPrompt, "verbose") {
		t.Error("the system prompt holds the style of the request")
	}
}

// TestTheStyleFragmentComesFromTheTable asserts that the rewrite mode
// uses the fragment of the provider and never the raw style.
func TestTheStyleFragmentComesFromTheTable(t *testing.T) {
	for style, fragment := range defaultStylePrompts {
		style := style
		fragment := fragment
		t.Run(string(style), func(t *testing.T) {
			var systemPrompt string
			var userContent string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				var payload chatRequest
				if err := json.Unmarshal(body, &payload); err != nil {
					t.Errorf("the body is not the request of the provider: %v", err)
				}
				if len(payload.Messages) > 0 {
					systemPrompt = payload.Messages[0].Content
				}
				if len(payload.Messages) > 1 {
					userContent = payload.Messages[1].Content
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, answerBody("今天天气很好。"))
			}))
			defer server.Close()
			r := newTestRewriter(t, liveOptions(t, server.URL))
			_, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{
				Text:  "今天 天气 很 好",
				Mode:  speech.ModeRewrite,
				Style: style,
			})
			if err != nil {
				t.Fatalf("Rewrite: %v", err)
			}
			if !strings.Contains(systemPrompt, fragment) {
				t.Errorf("the system prompt does not hold the fragment of the style")
			}
			if strings.Contains(systemPrompt, string(style)) {
				t.Error("the system prompt holds the raw style of the request")
			}
			if strings.Contains(systemPrompt, "今天") {
				t.Error("the system prompt holds the transcript")
			}
			if !strings.Contains(userContent, "今天") {
				t.Error("the user turn does not hold the transcript")
			}
		})
	}
}

// TestTheRewriteWithoutAStyleKeepsTheSmartRules asserts that a rewrite
// without a style keeps the rules of the smart mode.
func TestTheRewriteWithoutAStyleKeepsTheSmartRules(t *testing.T) {
	var systemPrompt string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var payload chatRequest
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Errorf("the body is not the request of the provider: %v", err)
		}
		if len(payload.Messages) > 0 {
			systemPrompt = payload.Messages[0].Content
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, answerBody("今天天气很好。"))
	}))
	defer server.Close()
	r := newTestRewriter(t, liveOptions(t, server.URL))
	_, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{
		Text: "今天 天气 很 好",
		Mode: speech.ModeRewrite,
	})
	if err != nil {
		t.Fatalf("Rewrite: %v", err)
	}
	if systemPrompt != defaultSystemPrompt {
		t.Errorf("the system prompt = %q, want the plain system prompt", systemPrompt)
	}
}

// TestANegativeMaxOutputIsRefused asserts that a negative output limit is
// an invalid argument.
func TestANegativeMaxOutputIsRefused(t *testing.T) {
	transport := &countingTransport{}
	r := newTestRewriter(t, Options{
		Endpoint:     "https://api.example.com/v1",
		AllowNetwork: true,
		Transport:    transport,
	})
	res, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{
		Text:      "今天 天气 很 好",
		Mode:      speech.ModeSmart,
		MaxOutput: -1,
	})
	if err == nil {
		t.Fatal("Rewrite succeeded, want an error")
	}
	if code := speech.CodeOf(err); code != speech.CodeInvalidArgument {
		t.Errorf("code = %v, want INVALID_ARGUMENT", code)
	}
	if res.Text != "今天 天气 很 好" {
		t.Errorf("Text = %q, want the original text", res.Text)
	}
	if calls := transport.calls.Load(); calls != 0 {
		t.Errorf("the transport saw %d requests, want 0", calls)
	}
}

// TestAnOutputAboveTheLimitIsRefused asserts that a suggestion above the
// limit is refused and never truncated.
func TestAnOutputAboveTheLimitIsRefused(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, answerBody("今天天气很好，我们去公园吧。"))
	}))
	defer server.Close()
	r := newTestRewriter(t, liveOptions(t, server.URL))
	res, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{
		Text:      "今天 天气 很 好",
		Mode:      speech.ModeSmart,
		MaxOutput: 4,
	})
	if err == nil {
		t.Fatal("Rewrite succeeded, want an error")
	}
	if res.Text != "今天 天气 很 好" {
		t.Errorf("Text = %q, want the original text", res.Text)
	}
	if len(res.Warnings) == 0 {
		t.Error("the refusal was not reported in the warnings")
	}
}

// TestTheHardLimitWinsOverTheRequest asserts that the hard limit of the
// provider wins over a larger request limit.
func TestTheHardLimitWinsOverTheRequest(t *testing.T) {
	long := strings.Repeat("啊", MaxOutputRunes+1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, answerBody(long))
	}))
	defer server.Close()
	r := newTestRewriter(t, liveOptions(t, server.URL))
	res, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{
		Text:      "今天 天气 很 好",
		Mode:      speech.ModeSmart,
		MaxOutput: MaxOutputRunes * 10,
	})
	if err == nil {
		t.Fatal("Rewrite succeeded, want an error")
	}
	if res.Text != "今天 天气 很 好" {
		t.Errorf("Text = %q, want the original text", res.Text)
	}
}

// TestAnOutputBelowTheLimitIsAccepted asserts that a suggestion below the
// limit is accepted.
func TestAnOutputBelowTheLimitIsAccepted(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, answerBody("今天天气很好。"))
	}))
	defer server.Close()
	r := newTestRewriter(t, liveOptions(t, server.URL))
	res, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{
		Text:      "今天 天气 很 好",
		Mode:      speech.ModeSmart,
		MaxOutput: 32,
	})
	if err != nil {
		t.Fatalf("Rewrite: %v", err)
	}
	if res.Text != "今天天气很好。" {
		t.Errorf("Text = %q, want %q", res.Text, "今天天气很好。")
	}
}

// TestTheRequestHoldsNoToolField asserts that the request never carries a
// field that would give the model a tool.
func TestTheRequestHoldsNoToolField(t *testing.T) {
	var raw []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, answerBody("今天天气很好。"))
	}))
	defer server.Close()
	r := newTestRewriter(t, liveOptions(t, server.URL))
	_, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{
		Text: "今天 天气 很 好",
		Mode: speech.ModeSmart,
	})
	if err != nil {
		t.Fatalf("Rewrite: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("the body is not json: %v", err)
	}
	for _, forbidden := range []string{
		"tools", "functions", "tool_choice", "function_call", "response_format",
		"parallel_tool_calls", "tool",
	} {
		if _, ok := payload[forbidden]; ok {
			t.Errorf("the request holds the field %q", forbidden)
		}
	}
	for _, expected := range []string{"model", "messages", "temperature", "max_tokens", "stream"} {
		if _, ok := payload[expected]; !ok {
			t.Errorf("the request does not hold the field %q", expected)
		}
	}
	if stream, _ := payload["stream"].(bool); stream {
		t.Error("the request asks for a stream")
	}
}

// TestTheMessagesSeparateThePromptFromTheData asserts that the prompt and
// the data travel in two different turns.
func TestTheMessagesSeparateThePromptFromTheData(t *testing.T) {
	var payload chatRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Errorf("the body is not the request of the provider: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, answerBody("今天天气很好。"))
	}))
	defer server.Close()
	r := newTestRewriter(t, liveOptions(t, server.URL))
	_, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{
		Text:       "今天 天气 很 好",
		Mode:       speech.ModeSmart,
		Vocabulary: []string{"Voxkite"},
	})
	if err != nil {
		t.Fatalf("Rewrite: %v", err)
	}
	if len(payload.Messages) != 2 {
		t.Fatalf("the request holds %d messages, want 2", len(payload.Messages))
	}
	if payload.Messages[0].Role != "system" {
		t.Errorf("the first message has the role %q, want system", payload.Messages[0].Role)
	}
	if payload.Messages[1].Role != "user" {
		t.Errorf("the second message has the role %q, want user", payload.Messages[1].Role)
	}
	if strings.Contains(payload.Messages[0].Content, "今天") {
		t.Error("the system turn holds the transcript")
	}
	if !strings.Contains(payload.Messages[1].Content, "今天") {
		t.Error("the user turn does not hold the transcript")
	}
	if !strings.Contains(payload.Messages[1].Content, "Voxkite") {
		t.Error("the user turn does not hold the terms")
	}
}
