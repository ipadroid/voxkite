package mock

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	"github.com/ipadroid/voxkite/internal/clock"
	"github.com/ipadroid/voxkite/pkg/rewrite"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// defaultRewriteProvider is the provider name reported when none is
// configured.
const defaultRewriteProvider = "mock"

// RewriterOptions configures the mock rewriter.
type RewriterOptions struct {
	// RewriteFunc produces the rewritten text. A nil RewriteFunc keeps the
	// original text and reports a warning.
	RewriteFunc func(req rewrite.RewriteRequest) (string, error)
	// Delay is waited out on the injected clock before every rewrite.
	Delay time.Duration
	// Provider is the provider name reported in the result. It defaults to
	// "mock".
	Provider string
}

// Rewriter is a deterministic mock rewriter. It never rewrites a text
// silently: on failure the original text is returned together with a
// warning.
type Rewriter struct {
	opts         RewriterOptions
	clk          clock.Clock
	rewriteCalls atomic.Int64
}

// NewRewriter returns a mock rewriter backed by the production clock.
func NewRewriter(opts RewriterOptions) *Rewriter {
	return NewRewriterWithClock(opts, clock.New())
}

// NewRewriterWithClock returns a mock rewriter that uses clk for its delays.
func NewRewriterWithClock(opts RewriterOptions, clk clock.Clock) *Rewriter {
	return &Rewriter{opts: opts, clk: clk}
}

// Rewrite returns the suggestion of the mock rewriter.
func (r *Rewriter) Rewrite(ctx context.Context, req rewrite.RewriteRequest) (rewrite.RewriteResult, error) {
	r.rewriteCalls.Add(1)
	provider := r.opts.Provider
	if provider == "" {
		provider = defaultRewriteProvider
	}
	if r.opts.Delay > 0 {
		if err := r.clk.Sleep(ctx, r.opts.Delay); err != nil {
			return rewrite.RewriteResult{Text: req.Text, Provider: provider}, err
		}
	}
	if r.opts.RewriteFunc == nil {
		return rewrite.RewriteResult{
			Text:     req.Text,
			Warnings: []string{"mock rewriter: no rewrite function"},
			Provider: provider,
		}, nil
	}
	text, err := r.opts.RewriteFunc(req)
	if err != nil {
		result := rewrite.RewriteResult{
			Text:     req.Text,
			Warnings: []string{"mock rewriter: " + err.Error()},
			Provider: provider,
		}
		var spe *speech.Error
		if errors.As(err, &spe) {
			return result, err
		}
		return result, speech.WrapError(speech.CodeUnavailable, err, "mock rewriter failed")
	}
	return rewrite.RewriteResult{Text: text, Provider: provider}, nil
}

// RewriteCalls returns the number of Rewrite calls.
func (r *Rewriter) RewriteCalls() int64 { return r.rewriteCalls.Load() }
