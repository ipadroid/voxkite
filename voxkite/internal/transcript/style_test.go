package transcript

import (
	"context"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/pkg/rewrite"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// TestProcessPassesTheStyleAndTheOutputLimitToTheRewriter asserts that the
// processor hands the style and the output limit to the rewriter unchanged.
//
// The processor is only a wiring: it neither translates the style nor
// computes the limit.
func TestProcessPassesTheStyleAndTheOutputLimitToTheRewriter(t *testing.T) {
	styles := []rewrite.Style{rewrite.StyleUnspecified, rewrite.StyleConcise, rewrite.StyleFormal, rewrite.StyleCasual}
	for _, style := range styles {
		t.Run(string(style), func(t *testing.T) {
			n := &countingNormalizer{out: "normalized"}
			r := &countingRewriter{result: rewrite.RewriteResult{Text: "rewritten"}}
			p := newTestProcessor(n, r)
			if _, err := p.Process(context.Background(), Input{
				Text:      "raw",
				Mode:      speech.ModeRewrite,
				Style:     style,
				MaxOutput: 128,
			}); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if r.calls != 1 {
				t.Fatalf("rewriter calls = %d, want 1", r.calls)
			}
			req := r.reqs[0]
			if req.Style != style {
				t.Errorf("RewriteRequest.Style = %q, want %q", req.Style, style)
			}
			if req.MaxOutput != 128 {
				t.Errorf("RewriteRequest.MaxOutput = %d, want 128", req.MaxOutput)
			}
		})
	}
}

// TestProcessPassesTheZeroValuesToTheRewriter asserts that a request
// without a style and without a limit reaches the rewriter unchanged.
//
// The zero values keep the behaviour of the pipeline that existed before
// the style and the limit became part of the request.
func TestProcessPassesTheZeroValuesToTheRewriter(t *testing.T) {
	n := &countingNormalizer{out: "normalized"}
	r := &countingRewriter{result: rewrite.RewriteResult{Text: "rewritten"}}
	p := newTestProcessor(n, r)
	if _, err := p.Process(context.Background(), Input{Text: "raw", Mode: speech.ModeSmart}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	req := r.reqs[0]
	if req.Style != rewrite.StyleUnspecified {
		t.Errorf("RewriteRequest.Style = %q, want the unspecified style", req.Style)
	}
	if req.MaxOutput != 0 {
		t.Errorf("RewriteRequest.MaxOutput = %d, want 0", req.MaxOutput)
	}
}

// TestProcessRejectsASuggestionThatIsLongerThanTheRequestedLimit asserts
// that a suggestion above the requested limit is refused and never
// truncated.
//
// The test asserts the contract of the pipeline: the selected text is the
// raw text, the rewritten text is empty and the warning names the reason.
func TestProcessRejectsASuggestionThatIsLongerThanTheRequestedLimit(t *testing.T) {
	n := &countingNormalizer{out: "normalized"}
	r := &countingRewriter{result: rewrite.RewriteResult{Text: strings.Repeat("字", 32)}}
	p := newTestProcessor(n, r)
	res, err := p.Process(context.Background(), Input{
		Text:      "raw",
		Mode:      speech.ModeRewrite,
		MaxOutput: 10,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Selected != "raw" {
		t.Errorf("Selected = %q, want the raw text", res.Selected)
	}
	if res.Rewritten != "" {
		t.Errorf("Rewritten = %q, want empty", res.Rewritten)
	}
	if !containsWarningPrefix(res.Warnings, "rewriter output rejected") {
		t.Errorf("Warnings = %v, want a warning that names the reason", res.Warnings)
	}
}

// TestProcessUsesTheHardLimitOfThePackage asserts that a limit above the
// hard limit of the package does not widen the limit.
//
// The hard limit wins, so a suggestion above it is refused.
func TestProcessUsesTheHardLimitOfThePackage(t *testing.T) {
	n := &countingNormalizer{out: "normalized"}
	r := &countingRewriter{result: rewrite.RewriteResult{Text: strings.Repeat("字", MaxOutputRunes+1)}}
	p := newTestProcessor(n, r)
	res, err := p.Process(context.Background(), Input{
		Text:      "raw",
		Mode:      speech.ModeRewrite,
		MaxOutput: MaxOutputRunes * 4,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Selected != "raw" {
		t.Errorf("Selected = %q, want the raw text", res.Selected)
	}
	if res.Rewritten != "" {
		t.Errorf("Rewritten = %q, want empty", res.Rewritten)
	}
	if len(res.Warnings) == 0 {
		t.Error("the fallback was not reported in the warnings")
	}
}

// TestTheStyleDoesNotWeakenTheDeterministicCheck asserts that a styled
// rewrite is checked exactly like a plain one.
//
// The numbers, the negations and the terms must survive a rewrite in every
// style.
func TestTheStyleDoesNotWeakenTheDeterministicCheck(t *testing.T) {
	const base = "端口是 8080 地址是 192.168.1.10 这个不能用"
	cases := []struct {
		name   string
		output string
		reason string
	}{
		{"a changed number", "端口是 8081 地址是 192.168.1.10 这个不能用", "number"},
		{"a lost negation", "端口是 8080 地址是 192.168.1.10 这个能用", "negation"},
		{"a changed address", "端口是 8080 地址是 192.168.1.11 这个不能用", "IP address"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			n := &countingNormalizer{out: base}
			r := &countingRewriter{result: rewrite.RewriteResult{Text: tc.output}}
			p := newTestProcessor(n, r)
			res, err := p.Process(context.Background(), Input{
				Text:  base,
				Mode:  speech.ModeRewrite,
				Style: rewrite.StyleFormal,
			})
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if res.Selected != base {
				t.Errorf("Selected = %q, want the raw text", res.Selected)
			}
			if res.Rewritten != "" {
				t.Errorf("Rewritten = %q, want empty", res.Rewritten)
			}
			if !containsWarningPrefix(res.Warnings, "rewriter output rejected") {
				t.Errorf("Warnings = %v, want a warning that names the reason", res.Warnings)
			}
			if !strings.Contains(strings.Join(res.Warnings, " "), tc.reason) {
				t.Errorf("Warnings = %v, want a warning about the %s", res.Warnings, tc.reason)
			}
		})
	}
}

// TestTheRawAndTheFastModeCallNoRewriter asserts that the raw mode and the
// fast mode never call the rewriter.
//
// The style and the limit must not open a call of the model in a mode that
// does not use it.
func TestTheRawAndTheFastModeCallNoRewriter(t *testing.T) {
	modes := []speech.Mode{speech.ModeRaw, speech.ModeFast, ""}
	for _, mode := range modes {
		t.Run(string(mode), func(t *testing.T) {
			n := &countingNormalizer{out: "normalized"}
			r := &countingRewriter{result: rewrite.RewriteResult{Text: "rewritten"}}
			p := newTestProcessor(n, r)
			if _, err := p.Process(context.Background(), Input{
				Text:      "raw",
				Mode:      mode,
				Style:     rewrite.StyleConcise,
				MaxOutput: 64,
			}); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if r.calls != 0 {
				t.Errorf("rewriter calls = %d, want 0", r.calls)
			}
		})
	}
}

// TestTheAssessmentCallsNoRewriter asserts that the assessment mode never
// calls the rewriter.
//
// The assessment policy forbids every post-processing step.
func TestTheAssessmentCallsNoRewriter(t *testing.T) {
	n := &countingNormalizer{out: "normalized"}
	r := &countingRewriter{result: rewrite.RewriteResult{Text: "rewritten"}}
	p := newTestProcessor(n, r)
	res, err := p.Process(context.Background(), Input{
		Text:      "raw",
		Mode:      speech.ModeRaw,
		Purpose:   speech.PurposeAssessment,
		Style:     rewrite.StyleConcise,
		MaxOutput: 64,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if r.calls != 0 {
		t.Errorf("rewriter calls = %d, want 0", r.calls)
	}
	if res.Selected != "raw" {
		t.Errorf("Selected = %q, want the raw text", res.Selected)
	}
}

// TestAFailingRewriterStillFallsBackToRaw asserts that a rewriter that
// refuses an unknown style does not change the fallback of the pipeline.
//
// The processor reports the failure as a warning and selects the raw text.
func TestAFailingRewriterStillFallsBackToRaw(t *testing.T) {
	n := &countingNormalizer{out: "normalized"}
	r := &countingRewriter{err: speech.NewError(speech.CodeInvalidArgument, "the rewrite style is not known")}
	p := newTestProcessor(n, r)
	res, err := p.Process(context.Background(), Input{
		Text:  "raw",
		Mode:  speech.ModeRewrite,
		Style: rewrite.Style("verbose"),
	})
	if err != nil {
		t.Fatalf("a failing rewriter must not fail the request: %v", err)
	}
	if res.Selected != "raw" {
		t.Errorf("Selected = %q, want the raw text", res.Selected)
	}
	if res.Rewritten != "" {
		t.Errorf("Rewritten = %q, want empty", res.Rewritten)
	}
	if !containsWarning(res.Warnings, "rewriter failed: "+string(speech.CodeInvalidArgument)) {
		t.Errorf("Warnings = %v", res.Warnings)
	}
}
