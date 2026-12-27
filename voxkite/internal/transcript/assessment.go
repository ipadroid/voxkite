package transcript

import (
	"context"
	"errors"
	"fmt"

	"github.com/ipadroid/voxkite/pkg/rewrite"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// Input is the request of a text post-processing step.
type Input struct {
	// Text is the raw transcript.
	Text string
	// Mode selects the post-processing. An empty mode means raw.
	Mode speech.Mode
	// Purpose declares what the transcript is used for. An empty purpose
	// means general.
	Purpose speech.Purpose
	// Scope selects the vocabulary scope.
	Scope string
	// Language is a hint for the rewriter.
	Language string
	// Style is the requested style of the rewrite. It is meaningful for the
	// rewrite mode only; the smart mode ignores it. An empty style means
	// that no style was requested.
	Style rewrite.Style
	// MaxOutput bounds the length of the suggestion in Unicode code points
	// (runes). Zero means the provider default. The value is handed to the
	// rewriter unchanged: the rewriter enforces the smaller of the
	// requested limit and its own hard limit.
	MaxOutput int
}

// Result is the outcome of a text post-processing step.
type Result struct {
	// Raw is the input text, byte for byte. It is never rewritten.
	Raw string
	// Normalized is the output of the normalizer. It is empty when no
	// normalizer ran.
	Normalized string
	// Rewritten is the output of the rewriter. It is empty when no rewriter
	// ran or when it failed.
	Rewritten string
	// Selected is the text the caller should present.
	Selected string
	// Warnings describes the degradations of the pipeline.
	Warnings []string
	// Changes is the audit trail of the fast rules.
	Changes []Change
}

// normalizer is the internal contract of the normalizer. It allows the tests
// to count the calls without changing the exported API.
type normalizer interface {
	NormalizeChecked(text string) (string, []Change, error)
}

// Processor applies the text post-processing policy. It holds no mutable
// state and is safe for concurrent use.
type Processor struct {
	normalizer normalizer
	rewriter   rewrite.Rewriter
	vocabulary *Vocabulary
	protection RewriteProtection
}

// NewProcessor builds a Processor with the default strict protection policy.
// The normalizer and the rewriter may both be nil, in which case the modes
// that need them fail with speech.ErrUnsupported.
func NewProcessor(normalizer *Normalizer, rewriter rewrite.Rewriter) *Processor {
	return newProcessor(normalizer, rewriter, RewriteProtectionStrict)
}

// NewProcessorWithProtection builds a Processor with an explicit rewrite
// protection policy.
func NewProcessorWithProtection(normalizer *Normalizer, rewriter rewrite.Rewriter, protection RewriteProtection) (*Processor, error) {
	parsed, err := ParseRewriteProtection(string(protection))
	if err != nil {
		return nil, err
	}
	return newProcessor(normalizer, rewriter, parsed), nil
}

func newProcessor(normalizer *Normalizer, rewriter rewrite.Rewriter, protection RewriteProtection) *Processor {
	p := &Processor{
		rewriter:   rewriter,
		protection: protection,
	}
	if normalizer != nil {
		p.normalizer = normalizer
		p.vocabulary = normalizer.vocabulary
	}
	return p
}

// Process applies the policy to in and returns the result.
//
// The assessment policy is enforced first: an assessment request may only use
// mode raw, every other mode is rejected with ASSESSMENT_POLICY and neither
// the normalizer nor the rewriter is called. The raw text is never modified
// and the mode is never upgraded.
//
// The smart and the rewrite mode fall back to the raw text when the rewriter
// fails, times out, answers with an empty text or produces an output that
// does not pass the deterministic check. The pipeline never degrades
// silently to the fast mode.
func (p *Processor) Process(ctx context.Context, in Input) (Result, error) {
	if err := speech.ValidatePurposeMode(in.Purpose, in.Mode); err != nil {
		return Result{Raw: in.Text}, err
	}
	purpose := in.Purpose
	if purpose == "" {
		purpose = speech.PurposeGeneral
	}
	mode := in.Mode
	if mode == "" {
		mode = speech.ModeRaw
	}
	if purpose == speech.PurposeAssessment || mode == speech.ModeRaw {
		return Result{Raw: in.Text, Selected: in.Text}, nil
	}
	if p.normalizer == nil {
		return Result{Raw: in.Text}, speech.ErrUnsupported
	}
	normalized, changes, err := p.normalizer.NormalizeChecked(in.Text)
	if err != nil {
		return Result{Raw: in.Text}, err
	}
	res := Result{Raw: in.Text, Normalized: normalized, Changes: changes}
	var warnings []string
	emptyOutput := in.Text != "" && normalized == ""
	if emptyOutput {
		warnings = append(warnings, "normalizer produced empty text")
	}
	if mode == speech.ModeFast {
		res.Selected = normalized
		if emptyOutput {
			res.Selected = in.Text
		}
		res.Warnings = warnings
		return res, nil
	}
	if p.rewriter == nil {
		return Result{Raw: in.Text}, speech.ErrUnsupported
	}
	out, rwErr := p.rewriter.Rewrite(ctx, rewrite.RewriteRequest{
		Text:       normalized,
		Mode:       mode,
		Language:   in.Language,
		Vocabulary: p.vocabularyTerms(in.Scope, normalized),
		Style:      in.Style,
		MaxOutput:  in.MaxOutput,
		Timeout:    0,
	})
	if rwErr != nil || ctx.Err() != nil {
		code := speech.CodeOf(rwErr)
		if rwErr == nil {
			code = speech.CodeOf(ctx.Err())
		}
		warnings = append(warnings, "rewriter failed: "+string(code))
		warnings = append(warnings, out.Warnings...)
		res.Warnings = warnings
		res.Selected = in.Text
		res.Rewritten = ""
		return res, nil
	}
	if out.Text == "" && normalized != "" {
		warnings = append(warnings, "rewriter returned empty text")
		res.Warnings = warnings
		res.Selected = in.Text
		res.Rewritten = ""
		return res, nil
	}
	if err := checkRequestedLength(in.MaxOutput, out.Text); err != nil {
		warnings = append(warnings, "rewriter output rejected: "+violationReason(err))
		res.Warnings = warnings
		res.Selected = in.Text
		res.Rewritten = ""
		return res, nil
	}
	alternatives := p.vocabularyAlternatives(in.Scope)
	protection := p.protection
	if protection == "" {
		protection = RewriteProtectionStrict
	}
	if err := checkRewriteOutputWithProtection(in.Text, normalized, out.Text, alternatives, protection); err != nil {
		warnings = append(warnings, "rewriter output rejected: "+violationReason(err))
		res.Warnings = warnings
		res.Selected = in.Text
		res.Rewritten = ""
		return res, nil
	}
	res.Rewritten = out.Text
	res.Selected = out.Text
	res.Warnings = append(warnings, out.Warnings...)
	return res, nil
}

// checkRequestedLength rejects a suggestion that is longer than the
// requested output limit.
//
// The limit is the smaller of the requested limit and the hard limit of the
// package. A request without a limit keeps the rules of the deterministic
// check. The suggestion is never truncated: a text above the limit is
// rejected, so the caller falls back to the raw transcript.
func checkRequestedLength(maxOutput int, output string) error {
	if maxOutput <= 0 {
		return nil
	}
	limit := MaxOutputRunes
	if maxOutput < limit {
		limit = maxOutput
	}
	runes := len([]rune(output))
	if runes > limit {
		return &Violation{Reason: fmt.Sprintf("the rewritten text is %d characters long, the limit is %d",
			runes, limit)}
	}
	return nil
}

// violationReason renders the reason of a rejected rewrite for the warnings
// of the result.
//
// The reason never carries the transcript itself: it names the kind of the
// violation and the token that caused it.
func violationReason(err error) string {
	var violation *Violation
	if errors.As(err, &violation) {
		return violation.Reason
	}
	return err.Error()
}

// vocabularyTerms returns the vocabulary terms that are visible in scope.
//
// The text holds the spelling the rewriter has to preserve: the normalizer
// already replaced the recognized spelling by the canonical one, so the
// canonical spelling is the one the rewriter sees. The recognized spelling
// is used when the text does not hold the canonical one.
func (p *Processor) vocabularyTerms(scope, text string) []string {
	if p.vocabulary == nil {
		return nil
	}
	terms := p.vocabulary.Terms(scope)
	if len(terms) == 0 {
		return nil
	}
	out := make([]string, 0, len(terms))
	for _, t := range terms {
		spelling := t.Source
		if t.Target != t.Source && termMatches(text, t.Target) {
			spelling = t.Target
		}
		out = append(out, spelling)
	}
	return out
}

// vocabularyAlternatives returns the accepted spellings of the vocabulary
// terms that are visible in scope.
//
// A term may appear as the recognized spelling or as the canonical one, so
// every group holds both spellings. The output check accepts a group when it
// holds any of them.
func (p *Processor) vocabularyAlternatives(scope string) [][]string {
	if p.vocabulary == nil {
		return nil
	}
	terms := p.vocabulary.Terms(scope)
	if len(terms) == 0 {
		return nil
	}
	out := make([][]string, 0, len(terms))
	for _, t := range terms {
		group := []string{t.Source}
		if t.Target != t.Source {
			group = append(group, t.Target)
		}
		out = append(out, group)
	}
	return out
}
