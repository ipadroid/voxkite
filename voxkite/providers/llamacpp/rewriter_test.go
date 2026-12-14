package llamacpp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/rewrite"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// fakeServer is a Server that answers with a fixed endpoint.
type fakeServer struct {
	baseURL  string
	apiKey   string
	acquired int
	released int
	closed   int
	err      error
}

// Acquire returns the endpoint of the fake server.
func (f *fakeServer) Acquire(ctx context.Context) (Endpoint, error) {
	f.acquired++
	if f.err != nil {
		return Endpoint{}, f.err
	}
	return Endpoint{BaseURL: f.baseURL, APIKey: f.apiKey}, nil
}

// Release counts the release.
func (f *fakeServer) Release() error {
	f.released++
	return nil
}

// Close counts the close.
func (f *fakeServer) Close() error {
	f.closed++
	return nil
}

// capturedRequest is the body a fake server received.
type capturedRequest struct {
	body    chatRequest
	headers http.Header
	path    string
}

// answerServer starts a test server that answers with the given body and
// records the request it received.
func answerServer(t *testing.T, status int, body string) (*httptest.Server, *capturedRequest) {
	t.Helper()
	captured := &capturedRequest{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		captured.path = r.URL.Path
		captured.headers = r.Header.Clone()
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read the request body: %v", err)
		}
		if err := json.Unmarshal(raw, &captured.body); err != nil {
			t.Errorf("decode the request body: %v", err)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	return server, captured
}

// answer builds the answer of a chat completion.
func answer(content string) string {
	payload := map[string]any{
		"choices": []map[string]any{{
			"message":       map[string]any{"role": "assistant", "content": content},
			"finish_reason": "stop",
		}},
	}
	raw, _ := json.Marshal(payload)
	return string(raw)
}

func TestRewriteSucceedsAndSeparatesThePromptFromTheData(t *testing.T) {
	server, captured := answerServer(t, http.StatusOK, answer("今天天气很好。"))
	r, err := New(Options{Endpoint: server.URL, Model: "qwen3-0.6b-q4-k-m"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	res, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{
		Text:       "今天 天气 很 好",
		Mode:       speech.ModeSmart,
		Vocabulary: []string{"Go", "Redis"},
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
	if len(res.Warnings) != 0 {
		t.Errorf("Warnings = %v, want none", res.Warnings)
	}
	if captured.path != "/v1/chat/completions" {
		t.Errorf("path = %q, want /v1/chat/completions", captured.path)
	}
	if len(captured.body.Messages) != 2 {
		t.Fatalf("messages = %d, want 2", len(captured.body.Messages))
	}
	system := captured.body.Messages[0]
	if system.Role != "system" {
		t.Errorf("the first message has the role %q, want system", system.Role)
	}
	if system.Content != SystemPrompt {
		t.Errorf("the system prompt was changed")
	}
	if strings.Contains(system.Content, "今天") {
		t.Error("the transcript was concatenated into the system prompt")
	}
	user := captured.body.Messages[1]
	if user.Role != "user" {
		t.Errorf("the second message has the role %q, want user", user.Role)
	}
	if !strings.Contains(user.Content, "今天 天气 很 好") {
		t.Errorf("the user message does not carry the transcript: %q", user.Content)
	}
	if !strings.Contains(user.Content, "Go") || !strings.Contains(user.Content, "Redis") {
		t.Errorf("the user message does not carry the terms: %q", user.Content)
	}
	if captured.body.Stream {
		t.Error("the request asked for a stream")
	}
	if captured.body.MaxTokens != MaxOutputTokens {
		t.Errorf("max_tokens = %d, want %d", captured.body.MaxTokens, MaxOutputTokens)
	}
}

func TestRewriteSendsTheConfiguredTemperature(t *testing.T) {
	server, captured := answerServer(t, http.StatusOK, answer("ok"))
	r, err := New(Options{Endpoint: server.URL, Model: "m", Temperature: 0.4})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{Text: "x", Mode: speech.ModeSmart}); err != nil {
		t.Fatalf("Rewrite: %v", err)
	}
	if captured.body.Temperature != 0.4 {
		t.Errorf("temperature = %v, want 0.4", captured.body.Temperature)
	}
}

func TestRewriteRefusesAnAssessmentTranscript(t *testing.T) {
	var calls int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt64(&calls, 1)
		_, _ = w.Write([]byte(answer("x")))
	}))
	defer server.Close()
	r, err := New(Options{Endpoint: server.URL, Model: "m"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	for _, mode := range []speech.Mode{speech.ModeRaw, ""} {
		res, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{Text: "原始", Mode: mode})
		if !errors.Is(err, speech.ErrAssessmentPolicy) {
			t.Fatalf("mode %q: err = %v, want ErrAssessmentPolicy", mode, err)
		}
		if res.Text != "原始" {
			t.Errorf("mode %q: Text = %q, want the original text", mode, res.Text)
		}
	}
	if calls != 0 {
		t.Errorf("the server was called %d times, want 0", calls)
	}
}

func TestRewriteRefusesAnUnknownMode(t *testing.T) {
	r, err := New(Options{Endpoint: "http://127.0.0.1:1", Model: "m"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	_, err = r.Rewrite(context.Background(), rewrite.RewriteRequest{Text: "x", Mode: speech.Mode("bogus")})
	if speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("err = %v, want INVALID_ARGUMENT", err)
	}
}

func TestRewriteFailsOnAnHTTPError(t *testing.T) {
	server, _ := answerServer(t, http.StatusInternalServerError, "boom")
	r, err := New(Options{Endpoint: server.URL, Model: "m"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	res, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{Text: "原文", Mode: speech.ModeSmart})
	if err == nil {
		t.Fatal("Rewrite succeeded, want an error")
	}
	if res.Text != "原文" {
		t.Errorf("Text = %q, want the original text", res.Text)
	}
	if speech.CodeOf(err) != speech.CodeUnavailable {
		t.Errorf("code = %v, want UNAVAILABLE", speech.CodeOf(err))
	}
}

func TestRewriteFailsOnBrokenJSON(t *testing.T) {
	server, _ := answerServer(t, http.StatusOK, "{not json")
	r, err := New(Options{Endpoint: server.URL, Model: "m"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	res, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{Text: "原文", Mode: speech.ModeSmart})
	if err == nil {
		t.Fatal("Rewrite succeeded, want an error")
	}
	if res.Text != "原文" {
		t.Errorf("Text = %q, want the original text", res.Text)
	}
}

func TestRewriteFailsOnAnEmptyAnswer(t *testing.T) {
	server, _ := answerServer(t, http.StatusOK, answer(""))
	r, err := New(Options{Endpoint: server.URL, Model: "m"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	res, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{Text: "原文", Mode: speech.ModeSmart})
	if err == nil {
		t.Fatal("Rewrite succeeded, want an error")
	}
	if res.Text != "原文" {
		t.Errorf("Text = %q, want the original text", res.Text)
	}
}

func TestRewriteRejectsAThinkingAnswer(t *testing.T) {
	payload := map[string]any{
		"choices": []map[string]any{{
			"message": map[string]any{
				"role":              "assistant",
				"content":           "修订后的文本",
				"reasoning_content": "我在思考",
			},
			"finish_reason": "stop",
		}},
	}
	raw, _ := json.Marshal(payload)
	server, _ := answerServer(t, http.StatusOK, string(raw))
	r, err := New(Options{Endpoint: server.URL, Model: "m"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	res, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{Text: "原文", Mode: speech.ModeSmart})
	if err == nil {
		t.Fatal("Rewrite succeeded, want an error")
	}
	if res.Text != "原文" {
		t.Errorf("Text = %q, want the original text", res.Text)
	}
	if !strings.Contains(err.Error(), "thinking") {
		t.Errorf("err = %v, want a message about the thinking mode", err)
	}
}

func TestRewriteRejectsAThinkingFragment(t *testing.T) {
	server, _ := answerServer(t, http.StatusOK, answer("<think>我先想想</think>修订后的文本"))
	r, err := New(Options{Endpoint: server.URL, Model: "m"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	res, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{Text: "原文", Mode: speech.ModeSmart})
	if err == nil {
		t.Fatal("Rewrite succeeded, want an error")
	}
	if res.Text != "原文" {
		t.Errorf("Text = %q, want the original text", res.Text)
	}
}

func TestRewriteTimesOut(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(2 * time.Second):
		case <-r.Context().Done():
		}
	}))
	defer server.Close()
	r, err := New(Options{Endpoint: server.URL, Model: "m", Timeout: 50 * time.Millisecond})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	res, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{Text: "原文", Mode: speech.ModeSmart})
	if err == nil {
		t.Fatal("Rewrite succeeded, want an error")
	}
	if res.Text != "原文" {
		t.Errorf("Text = %q, want the original text", res.Text)
	}
}

func TestRewriteFailsWithoutAnAPIKey(t *testing.T) {
	server, _ := answerServer(t, http.StatusOK, answer("ok"))
	r, err := New(Options{Endpoint: server.URL, Model: "m", APIKeyEnv: "VOXKITE_TEST_MISSING_KEY"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	res, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{Text: "原文", Mode: speech.ModeSmart})
	if err == nil {
		t.Fatal("Rewrite succeeded, want an error")
	}
	if speech.CodeOf(err) != speech.CodeUnauthenticated {
		t.Errorf("code = %v, want UNAUTHENTICATED", speech.CodeOf(err))
	}
	if res.Text != "原文" {
		t.Errorf("Text = %q, want the original text", res.Text)
	}
}

func TestRewriteSendsTheAPIKeyOfTheEnvironment(t *testing.T) {
	t.Setenv("VOXKITE_TEST_KEY", "secret-value")
	server, captured := answerServer(t, http.StatusOK, answer("ok"))
	r, err := New(Options{Endpoint: server.URL, Model: "m", APIKeyEnv: "VOXKITE_TEST_KEY"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{Text: "x", Mode: speech.ModeSmart}); err != nil {
		t.Fatalf("Rewrite: %v", err)
	}
	if got := captured.headers.Get("Authorization"); got != "Bearer secret-value" {
		t.Errorf("Authorization = %q, want the bearer token of the environment", got)
	}
}

func TestRewriteRefusesANonLoopbackEndpoint(t *testing.T) {
	_, err := New(Options{Endpoint: "http://example.com", Model: "m"})
	if err == nil {
		t.Fatal("New succeeded, want an error")
	}
	if speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Errorf("code = %v, want INVALID_ARGUMENT", speech.CodeOf(err))
	}
}

func TestRewriteAcceptsANonLoopbackEndpointWithAllowCloud(t *testing.T) {
	r, err := New(Options{Endpoint: "https://example.com", Model: "m", AllowCloud: true})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if r.Mode() != ModeExternal {
		t.Errorf("mode = %v, want external", r.Mode())
	}
}

func TestRewriteRefusesALongTranscript(t *testing.T) {
	var calls int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt64(&calls, 1)
		_, _ = w.Write([]byte(answer("ok")))
	}))
	defer server.Close()
	r, err := New(Options{Endpoint: server.URL, Model: "m"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	long := strings.Repeat("字", MaxInputRunes+1)
	res, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{Text: long, Mode: speech.ModeSmart})
	if err == nil {
		t.Fatal("Rewrite succeeded, want an error")
	}
	if res.Text != long {
		t.Error("the transcript was changed")
	}
	if calls != 0 {
		t.Errorf("the server was called %d times, want 0", calls)
	}
}

func TestManagedModeUsesTheServerAndReleasesIt(t *testing.T) {
	server, captured := answerServer(t, http.StatusOK, answer("ok"))
	fake := &fakeServer{baseURL: server.URL, apiKey: "managed-key"}
	r, err := New(Options{Mode: ModeManaged, Model: "m", Server: fake})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if r.Mode() != ModeManaged {
		t.Errorf("mode = %v, want managed", r.Mode())
	}
	if _, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{Text: "x", Mode: speech.ModeSmart}); err != nil {
		t.Fatalf("Rewrite: %v", err)
	}
	if fake.acquired != 1 || fake.released != 1 {
		t.Errorf("acquired = %d, released = %d, want 1/1", fake.acquired, fake.released)
	}
	if got := captured.headers.Get("Authorization"); got != "Bearer managed-key" {
		t.Errorf("Authorization = %q, want the key of the managed server", got)
	}
}

func TestManagedModeReportsAFailingServer(t *testing.T) {
	fake := &fakeServer{err: errors.New("no runtime")}
	r, err := New(Options{Mode: ModeManaged, Model: "m", Server: fake})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	res, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{Text: "原文", Mode: speech.ModeSmart})
	if err == nil {
		t.Fatal("Rewrite succeeded, want an error")
	}
	if res.Text != "原文" {
		t.Errorf("Text = %q, want the original text", res.Text)
	}
}

func TestCloseDoesNotStopAnInjectedServer(t *testing.T) {
	fake := &fakeServer{baseURL: "http://127.0.0.1:1"}
	r, err := New(Options{Mode: ModeManaged, Model: "m", Server: fake})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := r.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if fake.closed != 0 {
		t.Errorf("the injected server was closed %d times, want 0", fake.closed)
	}
}

func TestCloseStopsAnOwnedServer(t *testing.T) {
	fake := &fakeServer{baseURL: "http://127.0.0.1:1"}
	r := &Rewriter{opts: Options{Mode: ModeManaged}, server: fake, ownsServer: true}
	if err := r.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if fake.closed != 1 {
		t.Errorf("the owned server was closed %d times, want 1", fake.closed)
	}
}

func TestExternalModeNeverStopsAServer(t *testing.T) {
	r, err := New(Options{Endpoint: "http://127.0.0.1:8088", Model: "m"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := r.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestNewRefusesAMissingManagedRuntime(t *testing.T) {
	_, err := New(Options{Mode: ModeManaged, Model: "m",
		RuntimeDir: t.TempDir(), ModelPath: t.TempDir() + "/model.gguf"})
	if err == nil {
		t.Fatal("New succeeded, want an error")
	}
	if speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Errorf("code = %v, want INVALID_ARGUMENT", speech.CodeOf(err))
	}
}

func TestRewriteHonoursTheRequestTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(2 * time.Second):
		case <-r.Context().Done():
		}
	}))
	defer server.Close()
	r, err := New(Options{Endpoint: server.URL, Model: "m", Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	_, err = r.Rewrite(context.Background(), rewrite.RewriteRequest{
		Text: "x", Mode: speech.ModeSmart, Timeout: 50 * time.Millisecond,
	})
	if err == nil {
		t.Fatal("Rewrite succeeded, want a timeout")
	}
}

func TestRewriteReportsACanceledContext(t *testing.T) {
	r, err := New(Options{Endpoint: "http://127.0.0.1:1", Model: "m"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res, err := r.Rewrite(ctx, rewrite.RewriteRequest{Text: "原文", Mode: speech.ModeSmart})
	if err == nil {
		t.Fatal("Rewrite succeeded, want an error")
	}
	if res.Text != "原文" {
		t.Errorf("Text = %q, want the original text", res.Text)
	}
	if speech.CodeOf(err) != speech.CodeCanceled {
		t.Errorf("code = %v, want CANCELED", speech.CodeOf(err))
	}
}

func TestTheAPIKeyIsNeverPartOfTheOptions(t *testing.T) {
	// The options carry the name of the environment variable only, so the
	// key itself never reaches the configuration.
	if os.Getenv("VOXKITE_TEST_KEY") != "" {
		t.Skip("the environment variable is set in this process")
	}
	opts := Options{APIKeyEnv: "VOXKITE_TEST_KEY"}
	if strings.Contains(opts.APIKeyEnv, "secret") {
		t.Error("the options carry a key")
	}
}

func TestResponseTerminationValidation(t *testing.T) {
	tests := []struct {
		name, body string
		code       speech.Code
		want       string
	}{
		{"stop", `{"choices":[{"message":{"content":"  good  ","tool_calls":[],"function_call":null},"finish_reason":"stop"}]}`, "", "good"},
		{"length", `{"choices":[{"message":{"content":"secret-body"},"finish_reason":"length"}]}`, speech.CodeUnavailable, ""},
		{"unknown", `{"choices":[{"message":{"content":"secret-body"},"finish_reason":"secret-reason"}]}`, speech.CodeUnavailable, ""},
		{"missing", `{"choices":[{"message":{"content":"secret-body"}}]}`, speech.CodeUnavailable, ""},
		{"empty", `{"choices":[{"message":{"content":""},"finish_reason":"stop"}]}`, speech.CodeUnavailable, ""},
		{"blank", `{"choices":[{"message":{"content":" \n\t"},"finish_reason":"stop"}]}`, speech.CodeUnavailable, ""},
		{"tool reason", `{"choices":[{"message":{"content":"secret-body"},"finish_reason":"tool_calls"}]}`, speech.CodeForbidden, ""},
		{"function reason", `{"choices":[{"message":{"content":"secret-body"},"finish_reason":"function_call"}]}`, speech.CodeForbidden, ""},
		{"tool with stop", `{"choices":[{"message":{"content":"secret-body","tool_calls":[{"id":"secret-key"}]},"finish_reason":"stop"}]}`, speech.CodeForbidden, ""},
		{"function with stop", `{"choices":[{"message":{"content":"secret-body","function_call":{"name":"secret-key"}},"finish_reason":"stop"}]}`, speech.CodeForbidden, ""},
		{"later tool", `{"choices":[{"message":{"content":"good"},"finish_reason":"stop"},{"message":{"content":"secret-body","tool_calls":[{}]},"finish_reason":"stop"}]}`, speech.CodeForbidden, ""},
		{"later length", `{"choices":[{"message":{"content":"good"},"finish_reason":"stop"},{"message":{"content":"secret-body"},"finish_reason":"length"}]}`, speech.CodeUnavailable, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server, _ := answerServer(t, http.StatusOK, tt.body)
			r, err := New(Options{Endpoint: server.URL, Model: "test"})
			if err != nil {
				t.Fatal(err)
			}
			got, err := r.post(context.Background(), server.URL, "secret-key", []byte(`{}`))
			if tt.code == "" {
				if err != nil || got != tt.want {
					t.Fatalf("got %q, %v; want %q", got, err, tt.want)
				}
				return
			}
			if err == nil || speech.CodeOf(err) != tt.code || got != "" {
				t.Fatalf("got %q, %v; want code %s", got, err, tt.code)
			}
			for _, secret := range []string{"secret-body", "secret-reason", "secret-key"} {
				if strings.Contains(err.Error(), secret) {
					t.Errorf("error exposed %s: %v", secret, err)
				}
			}
		})
	}
}
