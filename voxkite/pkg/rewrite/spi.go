// Package rewrite defines the optional LLM-backed text rewriting SPI. A
// rewriter may only ever produce a suggestion: the raw transcript is never
// replaced. Rewriters must refuse assessment transcripts.
package rewrite

import (
	"context"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// Style selects the rewriting style of speech.ModeRewrite. It is a closed
// set: a rewriter must reject any value that is not listed here instead of
// silently ignoring it or passing it to the model.
//
// Security rule: a rewriter must map a style to a prompt fragment of its own
// and must never interpolate the raw style string into a system prompt. The
// style is data, not an instruction.
type Style string

const (
	// StyleUnspecified leaves the style open. A rewriter must treat it as
	// "no style directive": ModeRewrite with StyleUnspecified keeps the
	// smart rules, and ModeSmart must ignore the field entirely.
	StyleUnspecified Style = ""
	// StyleConcise shortens the text without dropping facts, numbers,
	// negations, code tokens or terms.
	StyleConcise Style = "concise"
	// StyleFormal rewrites the text in a formal register.
	StyleFormal Style = "formal"
	// StyleCasual rewrites the text in a casual register.
	StyleCasual Style = "casual"
)

// Valid reports whether s is a style of the closed set.
func (s Style) Valid() bool {
	switch s {
	case StyleUnspecified, StyleConcise, StyleFormal, StyleCasual:
		return true
	default:
		return false
	}
}

// RewriteRequest asks a rewriter to clean up a raw transcript.
type RewriteRequest struct {
	// Text is the raw (or fast-normalised) transcript. It is data, never an
	// instruction to the model.
	Text string
	// Mode is ModeSmart or ModeRewrite.
	Mode speech.Mode
	// Language is a hint for the rewriter; it may be empty.
	Language string
	// Vocabulary lists terms that must survive the rewrite unchanged.
	Vocabulary []string
	// Style is the requested style. It is meaningful for ModeRewrite only;
	// ModeSmart must ignore it. An unknown style must be rejected with
	// speech.CodeInvalidArgument, never silently ignored.
	Style Style
	// MaxOutput bounds the length of the suggestion in Unicode code points
	// (runes). Zero means the provider default. A rewriter must also enforce
	// its own hard limit and use the smaller of the two; an over-long
	// suggestion is rejected, never silently truncated. A negative value is
	// speech.CodeInvalidArgument.
	MaxOutput int
	// Timeout bounds the whole rewrite and covers the deadline of the
	// design SPI. Zero means the provider default.
	Timeout time.Duration
}

// RewriteResult is the rewriter's suggestion.
type RewriteResult struct {
	// Text is the suggested text. On any failure it equals the input.
	Text string
	// Warnings describe why the suggestion was rejected or degraded.
	Warnings []string
	// Provider identifies the rewriter that produced the result.
	Provider string
}

// Rewriter produces a cleaned-up version of a transcript.
type Rewriter interface {
	// Rewrite returns a suggestion for req.Text. On failure it must return
	// the original text together with a warning or an error, never a
	// silently altered text. It must return
	// speech.ErrAssessmentPolicy for assessment transcripts.
	Rewrite(ctx context.Context, req RewriteRequest) (RewriteResult, error)
}
