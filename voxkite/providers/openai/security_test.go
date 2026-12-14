package openai

import (
	"context"
	"io"
	"net"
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

// fakeResolver resolves every name to the addresses of the test.
type fakeResolver struct {
	addresses []net.IP
	err       error
	calls     atomic.Int64
}

func (r *fakeResolver) LookupIPAddr(_ context.Context, _ string) ([]net.IPAddr, error) {
	r.calls.Add(1)
	if r.err != nil {
		return nil, r.err
	}
	records := make([]net.IPAddr, 0, len(r.addresses))
	for _, address := range r.addresses {
		records = append(records, net.IPAddr{IP: address})
	}
	return records, nil
}

// TestTheSchemeHttpIsRefused asserts that an endpoint that uses http is
// refused.
func TestTheSchemeHttpIsRefused(t *testing.T) {
	transport := &countingTransport{}
	r := newTestRewriter(t, Options{
		Endpoint:     "http://api.example.com/v1",
		AllowNetwork: true,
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

// TestAnUnsupportedSchemeIsRefused asserts that an endpoint with another
// scheme is an invalid argument.
func TestAnUnsupportedSchemeIsRefused(t *testing.T) {
	transport := &countingTransport{}
	r := newTestRewriter(t, Options{
		Endpoint:     "ftp://api.example.com/v1",
		AllowNetwork: true,
		Transport:    transport,
	})
	_, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{
		Text: "今天 天气 很 好",
		Mode: speech.ModeSmart,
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

// TestThePrivateAddressesAreRefused asserts that a name that resolves to a
// private address is refused before the request.
func TestThePrivateAddressesAreRefused(t *testing.T) {
	for _, address := range []string{
		"127.0.0.1",
		"10.1.2.3",
		"192.168.1.10",
		"172.16.0.1",
		"169.254.10.1",
		"0.0.0.0",
		"224.0.0.1",
		"::1",
		"fd00::1",
		"::ffff:192.168.1.10",
	} {
		address := address
		t.Run(address, func(t *testing.T) {
			resolver := &fakeResolver{addresses: []net.IP{net.ParseIP(address)}}
			transport := &countingTransport{}
			r := newTestRewriter(t, Options{
				Endpoint:     "https://cleanup.example.com/v1",
				AllowNetwork: true,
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
			if resolver.calls.Load() == 0 {
				t.Error("the host was not resolved")
			}
		})
	}
}

// TestThePrivateNetworksAreAllowedOnDemand asserts that the explicit
// opt-in lifts the rule of the private addresses.
func TestThePrivateNetworksAreAllowedOnDemand(t *testing.T) {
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
}

// TestANameThatResolvesToAPrivateAddressIsRefused asserts that the
// rebinding is refused: the name is resolved and the address is checked
// before the connection.
func TestANameThatResolvesToAPrivateAddressIsRefused(t *testing.T) {
	resolver := &fakeResolver{addresses: []net.IP{net.ParseIP("127.0.0.1")}}
	transport := &countingTransport{}
	r := newTestRewriter(t, Options{
		Endpoint:     "https://cleanup.example.com/v1",
		AllowNetwork: true,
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

// TestAHostOutsideTheAllowlistIsRefused asserts that a host that the
// allowlist does not name is refused.
func TestAHostOutsideTheAllowlistIsRefused(t *testing.T) {
	transport := &countingTransport{}
	r := newTestRewriter(t, Options{
		Endpoint:     "https://cleanup.example.com/v1",
		AllowNetwork: true,
		AllowedHosts: []string{"other.example.com"},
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
		Endpoint:     "https://cleanup.example.com:8443/v1",
		AllowNetwork: true,
		AllowedHosts: []string{"cleanup.example.com"},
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

// TestThePort443NeedsNoConfiguration asserts that the default port of an
// https endpoint needs no explicit configuration.
func TestThePort443NeedsNoConfiguration(t *testing.T) {
	resolver := &fakeResolver{addresses: []net.IP{net.ParseIP("93.184.216.34")}}
	transport := &countingTransport{}
	r := newTestRewriter(t, Options{
		Endpoint:     "https://cleanup.example.com/v1",
		AllowNetwork: true,
		AllowCloud:   true,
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
	// The transport is never used before the destination is checked. The
	// error therefore comes from the transport: the host and the port
	// passed the policy.
	if !strings.Contains(err.Error(), "the transport must not be used") {
		t.Errorf("err = %v, want the error of the transport", err)
	}
}

// TestTheApiKeyStaysOutOfTheError asserts that the key never appears in an
// error.
func TestTheApiKeyStaysOutOfTheError(t *testing.T) {
	const key = "sk-super-secret-value"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `{"error":"the service is broken"}`)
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
	if res.Text != "今天 天气 很 好" {
		t.Errorf("Text = %q, want the original text", res.Text)
	}
}

// TestTheApiKeyComesFromTheEnvironment asserts that the key is read from
// the environment variable the options name.
func TestTheApiKeyComesFromTheEnvironment(t *testing.T) {
	const key = "env-secret-value"
	t.Setenv("VOXKITE_TEST_API_KEY", key)
	var seen string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, answerBody("今天天气很好。"))
	}))
	defer server.Close()
	opts := liveOptions(t, server.URL)
	opts.APIKeyEnv = "VOXKITE_TEST_API_KEY"
	r := newTestRewriter(t, opts)
	if _, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{
		Text: "今天 天气 很 好",
		Mode: speech.ModeSmart,
	}); err != nil {
		t.Fatalf("Rewrite: %v", err)
	}
	if seen != "Bearer "+key {
		t.Errorf("the authorization header = %q, want the key of the environment", seen)
	}
}

// TestAMissingApiKeyIsUnauthenticated asserts that a missing key in the
// environment is an authentication error.
func TestAMissingApiKeyIsUnauthenticated(t *testing.T) {
	os.Unsetenv("VOXKITE_MISSING_API_KEY")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, answerBody("今天天气很好。"))
	}))
	defer server.Close()
	opts := liveOptions(t, server.URL)
	opts.APIKeyEnv = "VOXKITE_MISSING_API_KEY"
	r := newTestRewriter(t, opts)
	_, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{
		Text: "今天 天气 很 好",
		Mode: speech.ModeSmart,
	})
	if err == nil {
		t.Fatal("Rewrite succeeded, want an error")
	}
	if code := speech.CodeOf(err); code != speech.CodeUnauthenticated {
		t.Errorf("code = %v, want UNAUTHENTICATED", code)
	}
}

// TestTheToolCallIsRefused asserts that an answer that asks for a tool is
// refused.
func TestTheToolCallIsRefused(t *testing.T) {
	bodies := map[string]string{
		"tool_calls":              `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"call_1","type":"function","function":{"name":"shell","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`,
		"function_call":           `{"choices":[{"message":{"role":"assistant","content":"","function_call":{"name":"shell","arguments":"{}"}},"finish_reason":"function_call"}]}`,
		"finish_reason":           `{"choices":[{"message":{"role":"assistant","content":"今天天气很好。"},"finish_reason":"content_filter"}]}`,
		"tool_calls_with_stop":    `{"choices":[{"message":{"role":"assistant","content":"今天天气很好。","tool_calls":[{"id":"call_1","type":"function","function":{"name":"shell","arguments":"{}"}}]},"finish_reason":"stop"}]}`,
		"function_call_with_stop": `{"choices":[{"message":{"role":"assistant","content":"今天天气很好。","function_call":{"name":"shell","arguments":"{}"}},"finish_reason":"stop"}]}`,
	}
	for name, body := range bodies {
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
			code := speech.CodeOf(err)
			if code != speech.CodeForbidden && code != speech.CodeUnavailable {
				t.Errorf("code = %v, want FORBIDDEN or UNAVAILABLE", code)
			}
			if strings.Contains(res.Text, "shell") {
				t.Error("the text of the tool call was adopted")
			}
		})
	}
}

// TestTheEmptyAnswerIsRefused asserts that an empty or blank answer is
// refused.
func TestTheEmptyAnswerIsRefused(t *testing.T) {
	for name, body := range map[string]string{
		"empty": `{"choices":[{"message":{"role":"assistant","content":""},"finish_reason":"stop"}]}`,
		"blank": `{"choices":[{"message":{"role":"assistant","content":"   \n\t "},"finish_reason":"stop"}]}`,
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
			if len(res.Warnings) == 0 {
				t.Error("the refusal was not reported in the warnings")
			}
		})
	}
}

// TestTheThinkingAnswerIsRefused asserts that an answer that carries a
// thinking trace is refused.
func TestTheThinkingAnswerIsRefused(t *testing.T) {
	bodies := map[string]string{
		"reasoning_content": `{"choices":[{"message":{"role":"assistant","content":"今天天气很好。","reasoning_content":"let me think"},"finish_reason":"stop"}]}`,
		"think_tag":         `{"choices":[{"message":{"role":"assistant","content":"<think>hmm</think>今天天气很好。"},"finish_reason":"stop"}]}`,
	}
	for name, body := range bodies {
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
		})
	}
}

// TestAnOversizedAnswerIsRefused asserts that an answer above the size
// limit is refused.
func TestAnOversizedAnswerIsRefused(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"`+
			strings.Repeat("啊", MaxResponseBytes+16)+`"},"finish_reason":"stop"}]}`)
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

// TestABrokenAnswerIsRefused asserts that a broken json and an answer
// without a choice are refused.
func TestABrokenAnswerIsRefused(t *testing.T) {
	for name, body := range map[string]string{
		"broken": `{"choices":[`,
		"empty":  `{"choices":[]}`,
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
			if code := speech.CodeOf(err); code != speech.CodeUnavailable {
				t.Errorf("code = %v, want UNAVAILABLE", code)
			}
			if res.Text != "今天 天气 很 好" {
				t.Errorf("Text = %q, want the original text", res.Text)
			}
		})
	}
}

// TestTheErrorStatusIsMapped asserts that the status of the service is
// mapped to a code of the closed set.
func TestTheErrorStatusIsMapped(t *testing.T) {
	cases := map[int]speech.Code{
		http.StatusUnauthorized:        speech.CodeUnauthenticated,
		http.StatusForbidden:           speech.CodeForbidden,
		http.StatusTooManyRequests:     speech.CodeResourceExhausted,
		http.StatusBadRequest:          speech.CodeInvalidArgument,
		http.StatusInternalServerError: speech.CodeUnavailable,
		http.StatusServiceUnavailable:  speech.CodeUnavailable,
	}
	for status, want := range cases {
		status := status
		want := want
		t.Run(http.StatusText(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(status)
				_, _ = io.WriteString(w, `{"error":"broken"}`)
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
			if code := speech.CodeOf(err); code != want {
				t.Errorf("code = %v, want %v", code, want)
			}
			if res.Text != "今天 天气 很 好" {
				t.Errorf("Text = %q, want the original text", res.Text)
			}
		})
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

// TestTheProviderNeverFallsBack asserts that the provider has no second
// endpoint and no retry: a failure stays a failure.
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

// TestTheErrorsAreFreeOfTheTranscript asserts that an error never carries
// the transcript.
func TestTheErrorsAreFreeOfTheTranscript(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	r := newTestRewriter(t, liveOptions(t, server.URL))
	const secret = "我的身份证号是 123456789012345678"
	_, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{
		Text: secret,
		Mode: speech.ModeSmart,
	})
	if err == nil {
		t.Fatal("Rewrite succeeded, want an error")
	}
	if strings.Contains(err.Error(), secret) {
		t.Errorf("the error holds the transcript: %v", err)
	}
	if strings.Contains(err.Error(), "123456789012345678") {
		t.Errorf("the error holds the text of the user: %v", err)
	}
}

// TestTheWarningsAreFreeOfTheKey asserts that a warning never carries the
// key.
func TestTheWarningsAreFreeOfTheKey(t *testing.T) {
	const key = "sk-super-secret-value"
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
	for _, warning := range res.Warnings {
		if strings.Contains(warning, key) {
			t.Errorf("the warning holds the key: %q", warning)
		}
		if strings.Contains(warning, "Authorization") {
			t.Errorf("the warning holds the authorization header: %q", warning)
		}
	}
}

// TestTheEndpointMustNotCarryCredentials asserts that an endpoint with
// credentials in the url is refused.
func TestTheEndpointMustNotCarryCredentials(t *testing.T) {
	if _, err := New(Options{Endpoint: "https://user:pass@cleanup.example.com/v1"}); err == nil {
		t.Fatal("New succeeded, want an error")
	}
}
