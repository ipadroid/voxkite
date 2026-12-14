// Package agent implements the rewrite.Rewriter on top of an agent endpoint
// that the user selected.
//
// The endpoint speaks the OpenAI compatible chat completion protocol, but
// the semantics are different: the endpoint belongs to the user and the
// agent adapter is therefore more conservative than the cloud adapter.
//
// The rules that separate this adapter from the cloud adapter:
//
//   - The endpoint must be named in the configuration. There is no default
//     endpoint and no managed mode: the adapter never starts a service.
//   - The host of the endpoint must be in the list of the allowed hosts.
//     The adapter does not fall back to "any host that passes the address
//     policy".
//   - The network access needs an explicit opt-in like every other cloud
//     adapter.
//   - The adapter never retries and never changes the endpoint: a failure
//     stays a failure.
package agent

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/ipadroid/voxkite/pkg/rewrite"
	"github.com/ipadroid/voxkite/pkg/speech"

	"github.com/ipadroid/voxkite/providers/openai"
)

// ProviderName is the name of the provider reported in the results.
const ProviderName = "agent"

// The limits of one rewrite. They are the limits of the protocol: the
// agent adapter does not widen them.
const (
	// MaxOutputTokens is the number of tokens the model may generate.
	MaxOutputTokens = openai.MaxOutputTokens
	// MaxInputRunes is the largest number of runes one request may carry.
	MaxInputRunes = openai.MaxInputRunes
	// MaxResponseBytes is the largest response body the client reads.
	MaxResponseBytes = openai.MaxResponseBytes
	// MaxOutputRunes is the largest number of runes a suggestion may
	// hold.
	MaxOutputRunes = openai.MaxOutputRunes
	// DefaultTimeout is the timeout of one request when neither the
	// options nor the request name one.
	DefaultTimeout = openai.DefaultTimeout
)

// IPResolver resolves a host name to its addresses.
type IPResolver = openai.IPResolver

// Options configures the adapter.
//
// Every field that names a destination is mandatory: the endpoint, the
// host and the port of the endpoint must be named by the configuration.
type Options struct {
	// Endpoint is the base url of the agent endpoint. It must be set.
	// The path is the prefix of the api, for example
	// "https://agent.example.com/v1".
	Endpoint string
	// Model is the id of the model. It is reported in the request and
	// in the result.
	Model string
	// APIKey is the key of the endpoint. It is sent as a bearer token
	// and never appears in an error, a log or an url.
	APIKey string
	// APIKeyEnv names the environment variable that holds the key of
	// the endpoint. The key itself is never part of the options.
	APIKeyEnv string
	// AllowNetwork is the explicit opt-in of the network access.
	// Without it the adapter refuses every request with FORBIDDEN.
	AllowNetwork bool
	// AllowCloud permits a destination outside the device. It is the
	// explicit authorization of the cloud access and it is never derived
	// from AllowNetwork.
	AllowCloud bool
	// AllowPrivateNetworks permits an endpoint that resolves to a
	// loopback, a private or a link-local address. It exists for a
	// local agent and for the tests.
	AllowPrivateNetworks bool
	// AllowInsecureHTTP permits the scheme http. It exists for a local
	// agent and for the tests.
	AllowInsecureHTTP bool
	// AllowedHosts lists the hosts the endpoint may use. It must not be
	// empty: the agent adapter always names its destination.
	AllowedHosts []string
	// AllowedPorts lists the ports the endpoint may use. It must not be
	// empty: the agent adapter always names the port of its destination.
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
	// tests.
	Transport http.RoundTripper
}

// Rewriter cleans up a transcript with an agent endpoint that the user
// selected.
//
// The rewriter never returns a half finished suggestion: every failure
// returns the original text together with a warning and an error. It
// refuses an assessment transcript with speech.ErrAssessmentPolicy and it
// refuses every request without an explicit opt-in.
type Rewriter struct {
	inner *openai.Rewriter
}

// New creates an adapter for an agent endpoint.
//
// The endpoint, the host and the port must be named by the configuration:
// the adapter has no default destination.
func New(opts Options) (*Rewriter, error) {
	if strings.TrimSpace(opts.Endpoint) == "" {
		return nil, speech.NewError(speech.CodeInvalidArgument,
			"the endpoint of the agent must not be empty")
	}
	if len(opts.AllowedHosts) == 0 {
		return nil, speech.NewError(speech.CodeInvalidArgument,
			"the agent must name at least one allowed host")
	}
	if len(opts.AllowedPorts) == 0 {
		return nil, speech.NewError(speech.CodeInvalidArgument,
			"the agent must name at least one allowed port")
	}
	inner, err := openai.New(openai.Options{
		Endpoint:             opts.Endpoint,
		Model:                opts.Model,
		APIKey:               opts.APIKey,
		APIKeyEnv:            opts.APIKeyEnv,
		AllowNetwork:         opts.AllowNetwork,
		AllowCloud:           opts.AllowCloud,
		AllowPrivateNetworks: opts.AllowPrivateNetworks,
		AllowInsecureHTTP:    opts.AllowInsecureHTTP,
		AllowedHosts:         opts.AllowedHosts,
		AllowedPorts:         opts.AllowedPorts,
		Timeout:              opts.Timeout,
		Temperature:          opts.Temperature,
		MaxTokens:            opts.MaxTokens,
		Resolver:             opts.Resolver,
		Transport:            opts.Transport,
		Prompts:              prompts(),
		ProviderName:         ProviderName,
	})
	if err != nil {
		return nil, err
	}
	return &Rewriter{inner: inner}, nil
}

// Provider returns the name the adapter reports in its results.
func (r *Rewriter) Provider() string { return ProviderName }

// Close releases the connections of the adapter.
func (r *Rewriter) Close() error {
	if r.inner == nil {
		return nil
	}
	return r.inner.Close()
}

// Rewrite returns the suggestion of the adapter.
//
// Every failure returns the original text together with a warning and an
// error: the adapter never returns a partially rewritten text.
func (r *Rewriter) Rewrite(ctx context.Context, req rewrite.RewriteRequest) (rewrite.RewriteResult, error) {
	if r.inner == nil {
		return rewrite.RewriteResult{Text: req.Text, Provider: ProviderName},
			speech.NewError(speech.CodeInternal, "the agent adapter is not initialized")
	}
	return r.inner.Rewrite(ctx, req)
}
