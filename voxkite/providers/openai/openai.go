// Package openai implements the rewrite.Rewriter on top of an OpenAI
// compatible chat completion endpoint.
//
// The package is safe by default: without an explicit opt-in the rewriter
// refuses every request before it touches the network. The endpoint is
// checked against a destination policy (scheme, host allowlist, port
// allowlist and the addresses the host resolves to) and a redirect is
// never followed.
//
// The rewriter has no tool permission: a request body carries only the
// model, the messages, the temperature, the token limit and the stream
// flag. A field that would give the model a tool is never sent.
package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/ipadroid/voxkite/pkg/rewrite"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// ProviderName is the name of the provider reported in the results.
const ProviderName = "openai"

// The limits of one rewrite.
//
// The output limit caps the answer of the model. The input limit keeps a
// transcript inside the context of the model: a longer text is refused and
// never truncated, because a truncated text is a different text.
const (
	// MaxOutputTokens is the number of tokens the model may generate.
	MaxOutputTokens = 512
	// MaxInputRunes is the largest number of runes one request may carry.
	MaxInputRunes = 4096
	// MaxResponseBytes is the largest response body the client reads.
	MaxResponseBytes = 1 << 20
	// MaxOutputRunes is the largest number of runes a suggestion of the
	// provider may hold. A text above the limit is refused and never
	// truncated.
	MaxOutputRunes = 4096
)

// DefaultTimeout is the timeout of one request when neither the options
// nor the request name one.
const DefaultTimeout = 30 * time.Second

// errNoRedirect is the cause of a refused redirect.
var errNoRedirect = errors.New("the endpoint tried to redirect the request")

// IPResolver resolves a host name to its addresses.
//
// The interface exists so that the tests can resolve a name to a private
// address without a name server.
type IPResolver interface {
	// LookupIPAddr returns the addresses of the host.
	LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error)
}

// Options configures the rewriter.
type Options struct {
	// Endpoint is the base url of an OpenAI compatible service. The
	// path is the prefix of the api, for example
	// "https://api.openai.com/v1". The client appends
	// "/chat/completions" to it.
	Endpoint string
	// Model is the id of the model. It is reported in the request and
	// in the result.
	Model string
	// APIKey is the key of the service. It is sent as a bearer token
	// and never appears in an error, a log or an url.
	APIKey string
	// APIKeyEnv names the environment variable that holds the key of
	// the service. The key itself is never part of the options.
	APIKeyEnv string
	// AllowNetwork is the explicit opt-in of the network access.
	// Without it the rewriter refuses every request with FORBIDDEN
	// before it resolves a name or opens a connection.
	AllowNetwork bool
	// AllowCloud permits a destination outside the device. It is the
	// explicit authorization of the cloud access: an address that
	// points outside the device never carries a transcript without it.
	// It is never derived from AllowNetwork.
	AllowCloud bool
	// AllowPrivateNetworks permits an endpoint that resolves to a
	// loopback, private or link-local address. It exists for a local
	// service and for the tests, never for a cloud endpoint.
	AllowPrivateNetworks bool
	// AllowInsecureHTTP permits the scheme http. It is only useful
	// together with AllowPrivateNetworks and only for a local service
	// and for the tests.
	AllowInsecureHTTP bool
	// AllowedHosts lists the host names the endpoint may use. An empty
	// list allows every host that passes the address policy.
	AllowedHosts []string
	// AllowedPorts lists the ports the endpoint may use. An empty list
	// allows the port 443.
	AllowedPorts []int
	// Timeout bounds one request. Zero means DefaultTimeout.
	Timeout time.Duration
	// Temperature is the sampling temperature of the model.
	Temperature float64
	// MaxTokens caps the length of the answer. Zero means
	// MaxOutputTokens.
	MaxTokens int
	// Resolver resolves the host of the endpoint. A nil resolver uses
	// the resolver of the system.
	Resolver IPResolver
	// Transport is the transport of the http client. It exists for the
	// tests. A nil transport selects the guarded transport of the
	// provider.
	Transport http.RoundTripper
	// Prompts holds the system prompt and the style fragments of the
	// provider. A nil value selects the prompts of this package.
	Prompts *Prompts
	// ProviderName is the name reported in the results. An empty value
	// selects ProviderName.
	ProviderName string
}

// Rewriter cleans up a transcript with an OpenAI compatible service.
//
// The rewriter never returns a half finished suggestion: every failure
// returns the original text together with a warning and an error. It
// refuses an assessment transcript with speech.ErrAssessmentPolicy and it
// refuses every request without an explicit opt-in.
type Rewriter struct {
	opts      Options
	client    *http.Client
	transport *http.Transport
	resolver  IPResolver
	prompts   Prompts
	provider  string
}

// New creates a rewriter.
//
// The rewriter does not touch the network in the constructor: a request
// without an explicit opt-in fails with FORBIDDEN.
func New(opts Options) (*Rewriter, error) {
	endpoint := strings.TrimSpace(opts.Endpoint)
	if endpoint != "" {
		parsed, err := url.Parse(endpoint)
		if err != nil {
			return nil, speech.WrapError(speech.CodeInvalidArgument, err,
				"the endpoint of the cleanup service is not a valid url")
		}
		if parsed.User != nil {
			return nil, speech.NewError(speech.CodeInvalidArgument,
				"the endpoint of the cleanup service must not carry credentials")
		}
	}
	resolver := opts.Resolver
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	prompts := DefaultPrompts()
	if opts.Prompts != nil {
		prompts = *opts.Prompts
	}
	provider := strings.TrimSpace(opts.ProviderName)
	if provider == "" {
		provider = ProviderName
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	r := &Rewriter{
		opts:     opts,
		resolver: resolver,
		prompts:  prompts,
		provider: provider,
	}
	if opts.Transport != nil {
		r.client = &http.Client{
			Transport: opts.Transport,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return errNoRedirect
			},
			Timeout: timeout,
		}
		return r, nil
	}
	r.transport = &http.Transport{
		Proxy:                 nil,
		DialContext:           r.dialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          4,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
	r.client = &http.Client{
		Transport: r.transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errNoRedirect
		},
		Timeout: timeout,
	}
	return r, nil
}

// Provider returns the name the rewriter reports in its results.
func (r *Rewriter) Provider() string { return r.provider }

// Close releases the connections of the rewriter.
func (r *Rewriter) Close() error {
	if r.transport != nil {
		r.transport.CloseIdleConnections()
	}
	return nil
}

// Rewrite returns the suggestion of the rewriter.
//
// The order of the checks matters: the assessment policy, the style and the
// output limit are refused before the opt-in is looked at, so a request
// that is wrong in itself never reaches the network.
func (r *Rewriter) Rewrite(ctx context.Context, req rewrite.RewriteRequest) (rewrite.RewriteResult, error) {
	result := rewrite.RewriteResult{Text: req.Text, Provider: r.provider}
	fail := func(err error) (rewrite.RewriteResult, error) {
		result.Text = req.Text
		result.Warnings = []string{
			providerPrefix(r.provider) + "the rewrite failed (" + string(speech.CodeOf(err)) + ")",
		}
		return result, err
	}
	if err := checkMode(req.Mode); err != nil {
		return fail(err)
	}
	if err := checkStyle(req.Mode, req.Style); err != nil {
		return fail(err)
	}
	if err := checkMaxOutput(req.MaxOutput); err != nil {
		return fail(err)
	}
	if err := ctx.Err(); err != nil {
		return fail(speech.WrapError(speech.CodeCanceled, err, "the rewrite was cancelled"))
	}
	if !r.networkAllowed() {
		return fail(speech.NewError(speech.CodeForbidden,
			"the network access of the cleanup service is not enabled"))
	}
	if len([]rune(req.Text)) > MaxInputRunes {
		return fail(speech.NewError(speech.CodeInvalidArgument,
			"the transcript is longer than %d characters and is not rewritten", MaxInputRunes))
	}
	timeout := r.opts.Timeout
	if req.Timeout > 0 {
		timeout = req.Timeout
	}
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	dest, err := r.target()
	if err != nil {
		return fail(err)
	}
	if err := r.checkDestination(reqCtx, dest); err != nil {
		return fail(err)
	}
	apiKey, err := r.apiKey()
	if err != nil {
		return fail(err)
	}
	body, err := r.request(req)
	if err != nil {
		return fail(err)
	}
	content, err := r.post(reqCtx, dest.url, apiKey, body)
	if err != nil {
		return fail(err)
	}
	if err := checkOutputLength(req.MaxOutput, content); err != nil {
		return fail(err)
	}
	slog.Debug("openai: the rewrite finished",
		"provider", r.provider, "model", r.opts.Model, "runes", len([]rune(content)))
	return rewrite.RewriteResult{Text: content, Provider: r.provider}, nil
}

// networkAllowed reports whether the operator opted into the network.
func (r *Rewriter) networkAllowed() bool {
	return r.opts.AllowNetwork || r.opts.AllowCloud
}

// apiKey returns the key of the service.
//
// The key comes from the options or from the environment variable the
// options name. It never reaches an error, a log or an url.
func (r *Rewriter) apiKey() (string, error) {
	if key := strings.TrimSpace(r.opts.APIKey); key != "" {
		return key, nil
	}
	name := strings.TrimSpace(r.opts.APIKeyEnv)
	if name == "" {
		return "", nil
	}
	key, ok := os.LookupEnv(name)
	if !ok || strings.TrimSpace(key) == "" {
		return "", speech.NewError(speech.CodeUnauthenticated,
			"the environment variable %q that holds the api key of the cleanup service is not set", name)
	}
	return key, nil
}

// chatMessage is one message of the chat completion request.
type chatMessage struct {
	// Role is the role of the message.
	Role string `json:"role"`
	// Content is the content of the message.
	Content string `json:"content"`
}

// chatRequest is the body of the chat completion request.
//
// The body holds no field that would give the model a tool: there is no
// tool list, no function list, no tool choice and no response format.
type chatRequest struct {
	// Model is the id of the model.
	Model string `json:"model"`
	// Messages holds the system prompt and the data of the transcript.
	Messages []chatMessage `json:"messages"`
	// Temperature is the sampling temperature.
	Temperature float64 `json:"temperature"`
	// MaxTokens caps the length of the answer.
	MaxTokens int `json:"max_tokens"`
	// Stream is always false: the rewriter needs the whole answer.
	Stream bool `json:"stream"`
}

// chatResponse is the decoded answer of the service.
type chatResponse struct {
	// Choices holds the answers of the model.
	Choices []struct {
		// Message is the answer of the model.
		Message struct {
			// Role is the role of the answer.
			Role string `json:"role"`
			// Content is the answer of the model.
			Content string `json:"content"`
			// ReasoningContent holds the thinking trace of the model.
			// It must be empty.
			ReasoningContent *string `json:"reasoning_content"`
			// ToolCalls holds the tool calls of the model. It must be
			// absent or empty.
			ToolCalls json.RawMessage `json:"tool_calls"`
			// FunctionCall holds the function call of the model. It must
			// be absent or null.
			FunctionCall json.RawMessage `json:"function_call"`
		} `json:"message"`
		// FinishReason is the reason the model stopped.
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
}

// request builds the body of the request.
//
// The system turn holds the prompt of the provider, the user turn holds
// the transcript and the terms as data. The transcript is never
// concatenated into the system prompt.
func (r *Rewriter) request(req rewrite.RewriteRequest) ([]byte, error) {
	maxTokens := r.opts.MaxTokens
	if maxTokens <= 0 {
		maxTokens = MaxOutputTokens
	}
	body := chatRequest{
		Model: r.opts.Model,
		Messages: []chatMessage{
			{Role: "system", Content: r.prompts.systemFor(req.Mode, req.Style)},
			{Role: "user", Content: userContent(req)},
		},
		Temperature: r.opts.Temperature,
		MaxTokens:   maxTokens,
		Stream:      false,
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, speech.WrapError(speech.CodeInternal, err, "the cleanup request cannot be encoded")
	}
	return payload, nil
}

// userContent renders the data of the request.
//
// The transcript and the terms travel in the user turn. They are marked as
// data so that the model does not mistake them for an instruction.
func userContent(req rewrite.RewriteRequest) string {
	var b strings.Builder
	b.WriteString("待纠错原文（data）：\n<transcript>\n")
	b.WriteString(req.Text)
	b.WriteString("\n</transcript>\n")
	if lang := strings.TrimSpace(req.Language); lang != "" {
		b.WriteString("\n语言提示（data）：")
		b.WriteString(lang)
		b.WriteString("\n")
	}
	if len(req.Vocabulary) > 0 {
		b.WriteString("\n必须原样保留的术语（data）：\n")
		for _, term := range req.Vocabulary {
			b.WriteString("- ")
			b.WriteString(term)
			b.WriteString("\n")
		}
	}
	return b.String()
}

// post sends the request and returns the answer of the model.
//
// The function asserts that the thinking mode of the service is really
// off: a response that carries a reasoning content or a thinking fragment
// is refused, because the text of such an answer is not a rewrite.
func (r *Rewriter) post(ctx context.Context, target string, apiKey string, body []byte) (string, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return "", speech.WrapError(speech.CodeInternal, err, "the cleanup request cannot be built")
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	if apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+apiKey)
	}
	resp, err := r.client.Do(httpReq)
	if err != nil {
		return "", transportError(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBytes+1))
	if err != nil {
		return "", speech.WrapError(speech.CodeUnavailable, err, "the answer of the cleanup service cannot be read")
	}
	if len(raw) > MaxResponseBytes {
		return "", speech.NewError(speech.CodeUnavailable,
			"the answer of the cleanup service is larger than %d bytes", MaxResponseBytes)
	}
	if resp.StatusCode != http.StatusOK {
		return "", statusError(resp.StatusCode)
	}
	var payload chatResponse
	if err := json.Unmarshal(raw, &payload); err != nil {
		return "", speech.WrapError(speech.CodeUnavailable, err, "the answer of the cleanup service is not valid json")
	}
	if len(payload.Choices) == 0 {
		return "", speech.NewError(speech.CodeUnavailable, "the answer of the cleanup service holds no choice")
	}
	choice := payload.Choices[0]
	if err := checkNoToolExecution(choice.Message.ToolCalls, choice.Message.FunctionCall, choice.FinishReason); err != nil {
		return "", err
	}
	if choice.Message.ReasoningContent != nil && strings.TrimSpace(*choice.Message.ReasoningContent) != "" {
		return "", speech.NewError(speech.CodeUnavailable,
			"the cleanup model produced a reasoning content, the thinking mode is not disabled")
	}
	content := choice.Message.Content
	if strings.Contains(strings.ToLower(content), "<think>") {
		return "", speech.NewError(speech.CodeUnavailable,
			"the cleanup model produced a thinking fragment, the thinking mode is not disabled")
	}
	content = strings.TrimSpace(content)
	if content == "" {
		return "", speech.NewError(speech.CodeUnavailable, "the cleanup model returned an empty text")
	}
	return content, nil
}

// checkNoToolExecution refuses an answer that asks for a tool.
//
// The rewriter has no tool permission: a tool call in the answer is not
// text and must never be adopted as a suggestion.
func checkNoToolExecution(toolCalls json.RawMessage, functionCall json.RawMessage, finishReason string) error {
	if hasContent(toolCalls) {
		return speech.NewError(speech.CodeForbidden,
			"the cleanup model asked for a tool call, the cleanup service has no tool permission")
	}
	if hasContent(functionCall) {
		return speech.NewError(speech.CodeForbidden,
			"the cleanup model asked for a function call, the cleanup service has no tool permission")
	}
	switch finishReason {
	case "stop":
		return nil
	case "tool_calls", "function_call":
		return speech.NewError(speech.CodeForbidden,
			"the cleanup model stopped with the reason %q, the cleanup service has no tool permission", finishReason)
	default:
		return speech.NewError(speech.CodeUnavailable,
			"the cleanup model stopped with the reason %q", finishReason)
	}
}

// hasContent reports whether a raw json field carries a value.
//
// A missing field and an explicit null are empty, an empty list is empty
// and everything else is content.
func hasContent(raw json.RawMessage) bool {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return false
	}
	if trimmed == "[]" || trimmed == "{}" {
		return false
	}
	return true
}

// transportError maps the error of the http client to a code.
//
// The codes of the closed set are used: a cancelled request and a request
// that ran into its deadline keep their own code, a refused redirect is
// forbidden and every other failure is unavailable.
func transportError(err error) error {
	switch {
	case errors.Is(err, context.Canceled):
		return speech.WrapError(speech.CodeCanceled, err, "the rewrite was cancelled")
	case errors.Is(err, context.DeadlineExceeded):
		return speech.WrapError(speech.CodeDeadlineExceeded, err, "the rewrite ran into its deadline")
	case errors.Is(err, errNoRedirect):
		return speech.WrapError(speech.CodeForbidden, err, "the cleanup service tried to redirect the request")
	default:
		// A refusal of the policy of the provider keeps its own code:
		// the address of the endpoint was refused by the dialer, and
		// the refusal is not a failure of the service.
		var coded *speech.Error
		if errors.As(err, &coded) {
			return coded
		}
		return speech.WrapError(speech.CodeUnavailable, err, "the cleanup service cannot be reached")
	}
}

// statusError maps the status of the service to a code.
func statusError(status int) error {
	switch {
	case status == http.StatusUnauthorized:
		return speech.NewError(speech.CodeUnauthenticated,
			"the cleanup service answered with the status %d", status)
	case status == http.StatusForbidden:
		return speech.NewError(speech.CodeForbidden,
			"the cleanup service answered with the status %d", status)
	case status == http.StatusTooManyRequests:
		return speech.NewError(speech.CodeResourceExhausted,
			"the cleanup service answered with the status %d", status)
	case status >= 400 && status < 500:
		return speech.NewError(speech.CodeInvalidArgument,
			"the cleanup service answered with the status %d", status)
	default:
		return speech.NewError(speech.CodeUnavailable,
			"the cleanup service answered with the status %d", status)
	}
}

// checkStyle refuses a request whose style is not part of the closed set.
//
// The smart mode ignores the style completely: a style is only meaningful
// for the rewrite mode. The rewrite mode refuses an unknown style instead
// of ignoring it or passing it to the model.
func checkStyle(mode speech.Mode, style rewrite.Style) error {
	if mode != speech.ModeRewrite {
		return nil
	}
	if !style.Valid() {
		return speech.NewError(speech.CodeInvalidArgument,
			"the rewrite style %q is not a known style", string(style))
	}
	return nil
}

// checkMaxOutput refuses a request whose output limit is negative.
//
// A negative limit is a mistake of the caller: the provider has no
// meaning for it.
func checkMaxOutput(maxOutput int) error {
	if maxOutput < 0 {
		return speech.NewError(speech.CodeInvalidArgument, "the output limit must not be negative")
	}
	return nil
}

// checkOutputLength refuses a suggestion that is longer than the limit.
//
// The limit is the smaller of the requested limit and the hard limit of
// the provider. A request without a limit uses the hard limit of the
// provider as its default. The suggestion is never truncated: a text
// above the limit is refused, so the caller falls back to the raw
// transcript.
func checkOutputLength(maxOutput int, output string) error {
	limit := MaxOutputRunes
	if maxOutput > 0 && maxOutput < limit {
		limit = maxOutput
	}
	runes := len([]rune(output))
	if runes > limit {
		return speech.NewError(speech.CodeUnavailable,
			"the rewritten text is %d characters long, the limit is %d", runes, limit)
	}
	return nil
}

// checkMode refuses a request the rewriter must not serve.
//
// The assessment policy forces the mode raw, so an assessment transcript
// can only reach the rewriter as a raw request. The rewriter refuses it
// with speech.ErrAssessmentPolicy, even when it is called directly.
func checkMode(mode speech.Mode) error {
	switch mode {
	case speech.ModeSmart, speech.ModeRewrite:
		return nil
	case speech.ModeRaw, "":
		return speech.NewError(speech.CodeAssessmentPolicy,
			"an assessment transcript must not be rewritten")
	default:
		return speech.NewError(speech.CodeInvalidArgument, "unknown text mode %q", mode)
	}
}

// providerPrefix returns the prefix of a warning of the provider.
func providerPrefix(provider string) string {
	if provider == "" {
		return "cleanup: "
	}
	return provider + ": "
}
