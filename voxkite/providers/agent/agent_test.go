package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/rewrite"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// countingTransport counts the requests that reach the transport.
//
// A test uses it to assert that a request never left the adapter.
type countingTransport struct {
	calls atomic.Int64
}

func (t *countingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	t.calls.Add(1)
	return nil, errors.New("the transport must not be used")
}

// fakeResolver resolves every name to the addresses of the test.
type fakeResolver struct {
	addresses []net.IP
	calls     atomic.Int64
}

func (r *fakeResolver) LookupIPAddr(_ context.Context, _ string) ([]net.IPAddr, error) {
	r.calls.Add(1)
	records := make([]net.IPAddr, 0, len(r.addresses))
	for _, address := range r.addresses {
		records = append(records, net.IPAddr{IP: address})
	}
	return records, nil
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
	value, err := strconv.Atoi(port)
	if err != nil {
		t.Fatalf("the port %q is not a number", port)
	}
	return value
}

// liveOptions returns the options of an adapter that talks to a local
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

// newTestRewriter builds an adapter.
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
// the adapter.
func TestTheProviderImplementsTheSPI(t *testing.T) {
	var provider rewrite.Rewriter
	r, err := New(Options{
		Endpoint:     "https://agent.example.com/v1",
		AllowedHosts: []string{"agent.example.com"},
		AllowedPorts: []int{443},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	provider = r
	if provider == nil {
		t.Fatal("the adapter does not implement the rewrite.Rewriter interface")
	}
	if r.Provider() != ProviderName {
		t.Errorf("Provider() = %q, want %q", r.Provider(), ProviderName)
	}
	if ProviderName == "openai" {
		t.Error("the agent adapter uses the name of the cloud provider")
	}
}

// TestTheAgentNeedsItsDestination asserts that the adapter has no default
// destination: the endpoint, the host and the port must be named.
func TestTheAgentNeedsItsDestination(t *testing.T) {
	cases := map[string]Options{
		"no endpoint": {
			AllowedHosts: []string{"agent.example.com"},
			AllowedPorts: []int{443},
		},
		"no host": {
			Endpoint:     "https://agent.example.com/v1",
			AllowedPorts: []int{443},
		},
		"no port": {
			Endpoint:     "https://agent.example.com/v1",
			AllowedHosts: []string{"agent.example.com"},
		},
	}
	for name, opts := range cases {
		name := name
		opts := opts
		t.Run(name, func(t *testing.T) {
			if _, err := New(opts); err == nil {
				t.Fatal("New succeeded, want an error")
			}
		})
	}
}

// TestRewriteWithoutTheOptInRefusesTheRequest asserts that the adapter
// does not touch the network without an explicit opt-in.
func TestRewriteWithoutTheOptInRefusesTheRequest(t *testing.T) {
	transport := &countingTransport{}
	r := newTestRewriter(t, Options{
		Endpoint:     "https://agent.example.com/v1",
		Model:        "test-model",
		AllowedHosts: []string{"agent.example.com"},
		AllowedPorts: []int{443},
		Transport:    transport,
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
	if res.Provider != ProviderName {
		t.Errorf("Provider = %q, want %q", res.Provider, ProviderName)
	}
	if calls := transport.calls.Load(); calls != 0 {
		t.Errorf("the transport saw %d requests, want 0", calls)
	}
}

// TestTheOptInAllowsTheRequest asserts that the opt-in lets a request
// through and that the answer carries the name of the adapter.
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
			Endpoint:     "https://agent.example.com/v1",
			AllowNetwork: true,
			AllowedHosts: []string{"agent.example.com"},
			AllowedPorts: []int{443},
			Transport:    transport,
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
		Endpoint:     "https://agent.example.com/v1",
		AllowNetwork: true,
		AllowedHosts: []string{"agent.example.com"},
		AllowedPorts: []int{443},
		Transport:    transport,
	})
	_, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{
		Text: "今天 天气 很 好",
		Mode: speech.Mode("verbose"),
	})
	if err == nil {
		t.Fatal("Rewrite succeeded, want an error")
	}
	if code := speech.CodeOf(err); code != speech.CodeInvalidArgument {
		t.Errorf("code = %v, want INVALID_ARGUMENT", code)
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
		Endpoint:     "https://agent.example.com/v1",
		AllowNetwork: true,
		AllowedHosts: []string{"agent.example.com"},
		AllowedPorts: []int{443},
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
// style completely.
func TestTheSmartModeIgnoresTheStyle(t *testing.T) {
	var systemPrompt string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var payload struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Errorf("the body is not the request of the adapter: %v", err)
		}
		if len(payload.Messages) > 0 {
			systemPrompt = payload.Messages[0].Content
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, answerBody("今天天气很好。"))
	}))
	defer server.Close()
	r := newTestRewriter(t, liveOptions(t, server.URL))
	if _, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{
		Text:  "今天 天气 很 好",
		Mode:  speech.ModeSmart,
		Style: rewrite.Style("verbose"),
	}); err != nil {
		t.Fatalf("Rewrite: %v", err)
	}
	if systemPrompt != agentSystemPrompt {
		t.Errorf("the system prompt = %q, want the system prompt of the adapter", systemPrompt)
	}
	if strings.Contains(systemPrompt, "verbose") {
		t.Error("the system prompt holds the style of the request")
	}
}

// TestTheStyleFragmentComesFromTheTable asserts that the rewrite mode
// uses the fragment of the adapter and never the raw style.
func TestTheStyleFragmentComesFromTheTable(t *testing.T) {
	for style, fragment := range agentStylePrompts {
		style := style
		fragment := fragment
		t.Run(string(style), func(t *testing.T) {
			var systemPrompt string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				var payload struct {
					Messages []struct {
						Content string `json:"content"`
					} `json:"messages"`
				}
				if err := json.Unmarshal(body, &payload); err != nil {
					t.Errorf("the body is not the request of the adapter: %v", err)
				}
				if len(payload.Messages) > 0 {
					systemPrompt = payload.Messages[0].Content
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, answerBody("今天天气很好。"))
			}))
			defer server.Close()
			r := newTestRewriter(t, liveOptions(t, server.URL))
			if _, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{
				Text:  "今天 天气 很 好",
				Mode:  speech.ModeRewrite,
				Style: style,
			}); err != nil {
				t.Fatalf("Rewrite: %v", err)
			}
			if !strings.Contains(systemPrompt, fragment) {
				t.Error("the system prompt does not hold the fragment of the style")
			}
			if strings.Contains(systemPrompt, string(style)) {
				t.Error("the system prompt holds the raw style of the request")
			}
		})
	}
}

// TestANegativeMaxOutputIsRefused asserts that a negative output limit is
// an invalid argument.
func TestANegativeMaxOutputIsRefused(t *testing.T) {
	transport := &countingTransport{}
	r := newTestRewriter(t, Options{
		Endpoint:     "https://agent.example.com/v1",
		AllowNetwork: true,
		AllowedHosts: []string{"agent.example.com"},
		AllowedPorts: []int{443},
		Transport:    transport,
	})
	_, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{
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

// TestThePrivateAddressesAreRefused asserts that a name that resolves to a
// private address is refused before the request.
func TestThePrivateAddressesAreRefused(t *testing.T) {
	for _, address := range []string{
		"127.0.0.1",
		"10.1.2.3",
		"192.168.1.10",
		"169.254.10.1",
		"::1",
		"::ffff:192.168.1.10",
	} {
		address := address
		t.Run(address, func(t *testing.T) {
			resolver := &fakeResolver{addresses: []net.IP{net.ParseIP(address)}}
			transport := &countingTransport{}
			r := newTestRewriter(t, Options{
				Endpoint:     "https://agent.example.com/v1",
				AllowNetwork: true,
				AllowedHosts: []string{"agent.example.com"},
				AllowedPorts: []int{443},
				Resolver:     resolver,
				Transport:    transport,
			})
			_, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{
				Text: "今天 天气 很 好",
				Mode: speech.ModeSmart,
			})
			if err == nil {
				t.Fatal("Rewrite succeeded, want an error")
			}
			if code := speech.CodeOf(err); code != speech.CodeForbidden {
				t.Errorf("code = %v, want FORBIDDEN", code)
			}
			if calls := transport.calls.Load(); calls != 0 {
				t.Errorf("the transport saw %d requests, want 0", calls)
			}
		})
	}
}

// TestAHostOutsideTheAllowlistIsRefused asserts that a host that the
// allowlist does not name is refused.
func TestAHostOutsideTheAllowlistIsRefused(t *testing.T) {
	transport := &countingTransport{}
	r := newTestRewriter(t, Options{
		Endpoint:     "https://other.example.com/v1",
		AllowNetwork: true,
		AllowedHosts: []string{"agent.example.com"},
		AllowedPorts: []int{443},
		Transport:    transport,
	})
	_, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{
		Text: "今天 天气 很 好",
		Mode: speech.ModeSmart,
	})
	if err == nil {
		t.Fatal("Rewrite succeeded, want an error")
	}
	if code := speech.CodeOf(err); code != speech.CodeForbidden {
		t.Errorf("code = %v, want FORBIDDEN", code)
	}
	if calls := transport.calls.Load(); calls != 0 {
		t.Errorf("the transport saw %d requests, want 0", calls)
	}
}

// TestAPortOutsideTheAllowlistIsRefused asserts that a port that the
// configuration does not name is refused.
func TestAPortOutsideTheAllowlistIsRefused(t *testing.T) {
	transport := &countingTransport{}
	r := newTestRewriter(t, Options{
		Endpoint:     "https://agent.example.com:8443/v1",
		AllowNetwork: true,
		AllowedHosts: []string{"agent.example.com"},
		AllowedPorts: []int{443},
		Transport:    transport,
	})
	_, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{
		Text: "今天 天气 很 好",
		Mode: speech.ModeSmart,
	})
	if err == nil {
		t.Fatal("Rewrite succeeded, want an error")
	}
	if code := speech.CodeOf(err); code != speech.CodeForbidden {
		t.Errorf("code = %v, want FORBIDDEN", code)
	}
	if calls := transport.calls.Load(); calls != 0 {
		t.Errorf("the transport saw %d requests, want 0", calls)
	}
}

// TestARedirectIsRefused asserts that a redirect is never followed.
func TestARedirectIsRefused(t *testing.T) {
	var redirect atomic.Int64
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirect.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, answerBody("今天天气很好。"))
	}))
	defer target.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/v1/chat/completions", http.StatusFound)
	}))
	defer server.Close()
	r := newTestRewriter(t, liveOptions(t, server.URL))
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
	if res.Text != "今天 天气 很 好" {
		t.Errorf("Text = %q, want the original text", res.Text)
	}
	if calls := redirect.Load(); calls != 0 {
		t.Errorf("the redirect target saw %d requests, want 0", calls)
	}
}

// TestTheToolCallIsRefused asserts that an answer that asks for a tool is
// refused.
func TestTheToolCallIsRefused(t *testing.T) {
	body := `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"call_1","type":"function","function":{"name":"shell","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
	}))
	defer server.Close()
	r := newTestRewriter(t, liveOptions(t, server.URL))
	res, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{
		Text: "今天 天气 很 好",
		Mode: speech.ModeSmart,
	})
	if err == nil {
		t.Fatal("Rewrite succeeded, want an error")
	}
	if res.Text != "今天 天气 很 好" {
		t.Errorf("Text = %q, want the original text", res.Text)
	}
	if code := speech.CodeOf(err); code != speech.CodeForbidden {
		t.Errorf("code = %v, want FORBIDDEN", code)
	}
}

// TestTheToolCallWithAStopReasonIsRefused asserts that an answer that
// carries a tool call is refused even when the service reports the reason
// "stop": a tool call is not text, so the answer must never be adopted.
func TestTheToolCallWithAStopReasonIsRefused(t *testing.T) {
	for name, body := range map[string]string{
		"tool_calls":    `{"choices":[{"message":{"role":"assistant","content":"今天天气很好。","tool_calls":[{"id":"call_1","type":"function","function":{"name":"shell","arguments":"{}"}}]},"finish_reason":"stop"}]}`,
		"function_call": `{"choices":[{"message":{"role":"assistant","content":"今天天气很好。","function_call":{"name":"shell","arguments":"{}"}},"finish_reason":"stop"}]}`,
	} {
		name := name
		body := body
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, body)
			}))
			defer server.Close()
			r := newTestRewriter(t, liveOptions(t, server.URL))
			res, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{
				Text: "今天 天气 很 好",
				Mode: speech.ModeSmart,
			})
			if err == nil {
				t.Fatal("Rewrite succeeded, want an error")
			}
			if res.Text != "今天 天气 很 好" {
				t.Errorf("Text = %q, want the original text", res.Text)
			}
			if code := speech.CodeOf(err); code != speech.CodeForbidden {
				t.Errorf("code = %v, want FORBIDDEN", code)
			}
		})
	}
}

// TestTheApiKeyStaysOutOfTheError asserts that the key never appears in an
// error.
func TestTheApiKeyStaysOutOfTheError(t *testing.T) {
	const key = "agent-super-secret-value"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	opts := liveOptions(t, server.URL)
	opts.APIKey = key
	r := newTestRewriter(t, opts)
	res, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{
		Text: "今天 天气 很 好",
		Mode: speech.ModeSmart,
	})
	if err == nil {
		t.Fatal("Rewrite succeeded, want an error")
	}
	if strings.Contains(err.Error(), key) {
		t.Errorf("the error holds the key: %v", err)
	}
	if strings.Contains(err.Error(), "Authorization") {
		t.Errorf("the error holds the authorization header: %v", err)
	}
	for _, warning := range res.Warnings {
		if strings.Contains(warning, key) {
			t.Errorf("the warning holds the key: %q", warning)
		}
	}
}

// TestTheEmptyAnswerIsRefused asserts that an empty answer is refused.
func TestTheEmptyAnswerIsRefused(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"   "},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()
	r := newTestRewriter(t, liveOptions(t, server.URL))
	res, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{
		Text: "今天 天气 很 好",
		Mode: speech.ModeSmart,
	})
	if err == nil {
		t.Fatal("Rewrite succeeded, want an error")
	}
	if res.Text != "今天 天气 很 好" {
		t.Errorf("Text = %q, want the original text", res.Text)
	}
}

// TestTheTimeoutIsADeadline asserts that a request that runs into its
// deadline is a deadline error.
func TestTheTimeoutIsADeadline(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
	}))
	defer func() {
		close(release)
		server.Close()
	}()
	r := newTestRewriter(t, liveOptions(t, server.URL))
	res, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{
		Text:    "今天 天气 很 好",
		Mode:    speech.ModeSmart,
		Timeout: 80 * time.Millisecond,
	})
	if err == nil {
		t.Fatal("Rewrite succeeded, want an error")
	}
	if code := speech.CodeOf(err); code != speech.CodeDeadlineExceeded {
		t.Errorf("code = %v, want DEADLINE_EXCEEDED", code)
	}
	if res.Text != "今天 天气 很 好" {
		t.Errorf("Text = %q, want the original text", res.Text)
	}
}

// TestTheCancellationIsACancel asserts that a cancelled request is a
// cancel error.
func TestTheCancellationIsACancel(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
	}))
	defer func() {
		close(release)
		server.Close()
	}()
	r := newTestRewriter(t, liveOptions(t, server.URL))
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(80 * time.Millisecond)
		cancel()
	}()
	res, err := r.Rewrite(ctx, rewrite.RewriteRequest{
		Text: "今天 天气 很 好",
		Mode: speech.ModeSmart,
	})
	if err == nil {
		t.Fatal("Rewrite succeeded, want an error")
	}
	if code := speech.CodeOf(err); code != speech.CodeCanceled {
		t.Errorf("code = %v, want CANCELED", code)
	}
	if res.Text != "今天 天气 很 好" {
		t.Errorf("Text = %q, want the original text", res.Text)
	}
}

// TestTheProviderNeverFallsBack asserts that the adapter never retries
// and never changes the endpoint.
func TestTheProviderNeverFallsBack(t *testing.T) {
	var calls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	r := newTestRewriter(t, liveOptions(t, server.URL))
	for i := 0; i < 3; i++ {
		if _, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{
			Text: "今天 天气 很 好",
			Mode: speech.ModeSmart,
		}); err == nil {
			t.Fatal("Rewrite succeeded, want an error")
		}
	}
	if got := calls.Load(); got != 3 {
		t.Errorf("the service saw %d requests, want 3 (no retry)", got)
	}
}

// TestThePublicAddressNeedsTheCloudAccess asserts that the adapter refuses
// a destination outside the device without the explicit cloud access: the
// authorizations of the local networks never cover it and no request
// leaves the process.
func TestThePublicAddressNeedsTheCloudAccess(t *testing.T) {
	resolver := &fakeResolver{addresses: []net.IP{net.ParseIP("192.0.2.1")}}
	transport := &countingTransport{}
	r := newTestRewriter(t, Options{
		Endpoint:             "https://agent.example.com/v1",
		AllowNetwork:         true,
		AllowCloud:           false,
		AllowPrivateNetworks: true,
		AllowInsecureHTTP:    true,
		AllowedHosts:         []string{"agent.example.com"},
		AllowedPorts:         []int{443},
		Resolver:             resolver,
		Transport:            transport,
	})
	_, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{
		Text: "今天 天气 很 好",
		Mode: speech.ModeSmart,
	})
	if err == nil {
		t.Fatal("Rewrite succeeded, want an error")
	}
	if code := speech.CodeOf(err); code != speech.CodeForbidden {
		t.Errorf("code = %v, want FORBIDDEN", code)
	}
	if calls := transport.calls.Load(); calls != 0 {
		t.Errorf("the transport saw %d requests, want 0", calls)
	}
}
