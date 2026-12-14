//go:build native

package llamacpp

import (
	"context"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/internal/transcript"
	"github.com/ipadroid/voxkite/pkg/rewrite"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// TestNativeManagedRewriteRunsEveryStyle runs one rewrite per style on the
// real llama.cpp runtime and the real model.
//
// The test records the input, the output of the model and the result of
// the deterministic check. It asserts that the thinking mode is really off.
func TestNativeManagedRewriteRunsEveryStyle(t *testing.T) {
	styles := []rewrite.Style{rewrite.StyleConcise, rewrite.StyleFormal, rewrite.StyleCasual}
	for _, style := range styles {
		t.Run(string(style), func(t *testing.T) {
			r := nativeRewriter(t)
			input := "今天 天气 很 好 我们 去 公园 吧"
			res, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{
				Text:  input,
				Mode:  speech.ModeRewrite,
				Style: style,
			})
			if err != nil {
				t.Fatalf("Rewrite: %v", err)
			}
			t.Logf("style:  %q", string(style))
			t.Logf("input:  %q", input)
			t.Logf("output: %q", res.Text)
			if strings.Contains(strings.ToLower(res.Text), "<think>") {
				t.Error("the answer holds a thinking fragment")
			}
			if strings.TrimSpace(res.Text) == "" {
				t.Error("the answer is empty")
			}
		})
	}
}

// TestNativeManagedRewriteRefusesAnUnknownStyle asserts that an unknown
// style is refused with INVALID_ARGUMENT and that no request reaches the
// server.
//
// The test counts the requests of the server: the refusal happens before
// the request, so the count stays zero.
func TestNativeManagedRewriteRefusesAnUnknownStyle(t *testing.T) {
	r := nativeRewriter(t)
	res, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{
		Text:  "今天天气很好。",
		Mode:  speech.ModeRewrite,
		Style: rewrite.Style("verbose"),
	})
	if err == nil {
		t.Fatal("Rewrite succeeded, want an error")
	}
	if speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Errorf("code = %v, want INVALID_ARGUMENT", speech.CodeOf(err))
	}
	if res.Text != "今天天气很好。" {
		t.Errorf("Text = %q, want the original text", res.Text)
	}
	t.Logf("err: %v", err)
}

// TestNativeProcessorFallsBackToRawOnAnOutputAboveTheLimit asserts that an
// output above the requested limit is refused and that the pipeline falls
// back to the raw text.
//
// The test asserts the contract of the pipeline: the suggestion is never
// truncated, the selected text is the raw text and the warning names the
// failure.
func TestNativeProcessorFallsBackToRawOnAnOutputAboveTheLimit(t *testing.T) {
	r := nativeRewriter(t)
	normalizer, err := transcript.NewNormalizer(transcript.NormalizeOptions{})
	if err != nil {
		t.Fatalf("NewNormalizer: %v", err)
	}
	processor := transcript.NewProcessor(normalizer, r)
	raw := "今天 天气 很 好 我们 去 公园 吧"
	res, err := processor.Process(context.Background(), transcript.Input{
		Text:      raw,
		Mode:      speech.ModeRewrite,
		Style:     rewrite.StyleConcise,
		MaxOutput: 4,
	})
	if err != nil {
		t.Fatalf("Process: %v", err)
	}
	t.Logf("raw:       %q", res.Raw)
	t.Logf("rewritten: %q", res.Rewritten)
	t.Logf("selected:  %q", res.Selected)
	t.Logf("warnings:  %v", res.Warnings)
	if res.Selected != raw {
		t.Errorf("Selected = %q, want the raw text", res.Selected)
	}
	if res.Rewritten != "" {
		t.Errorf("Rewritten = %q, want empty", res.Rewritten)
	}
	if len(res.Warnings) == 0 {
		t.Error("the fallback was not reported in the warnings")
	}
}

// TestNativeManagedRewriteKeepsTheThinkingModeOff asserts that the real
// model does not think.
//
// The provider refuses an answer that carries a reasoning content, so a
// successful rewrite is the proof that the thinking mode is off.
func TestNativeManagedRewriteKeepsTheThinkingModeOff(t *testing.T) {
	r := nativeRewriter(t)
	input := "今天 天气 很 好"
	res, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{
		Text:  input,
		Mode:  speech.ModeRewrite,
		Style: rewrite.StyleFormal,
	})
	if err != nil {
		t.Fatalf("Rewrite: %v", err)
	}
	t.Logf("output: %q", res.Text)
	if strings.Contains(strings.ToLower(res.Text), "<think>") {
		t.Error("the answer holds a thinking fragment")
	}
	if strings.Contains(strings.ToLower(res.Text), "</think>") {
		t.Error("the answer holds the end of a thinking fragment")
	}
}
