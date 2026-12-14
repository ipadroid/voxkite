package mock

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/rewrite"
	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestRewriterSuccess(t *testing.T) {
	r := NewRewriter(RewriterOptions{
		RewriteFunc: func(req rewrite.RewriteRequest) (string, error) {
			return "rewritten: " + req.Text, nil
		},
	})
	res, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{Text: "hello", Mode: speech.ModeRewrite})
	if err != nil {
		t.Fatalf("Rewrite() error = %v", err)
	}
	if res.Text != "rewritten: hello" {
		t.Errorf("Text = %q, want %q", res.Text, "rewritten: hello")
	}
	if res.Provider != "mock" {
		t.Errorf("Provider = %q, want %q", res.Provider, "mock")
	}
	if len(res.Warnings) != 0 {
		t.Errorf("Warnings = %v, want none", res.Warnings)
	}
	if got := r.RewriteCalls(); got != 1 {
		t.Errorf("RewriteCalls() = %d, want 1", got)
	}
}

func TestRewriterCustomProviderName(t *testing.T) {
	r := NewRewriter(RewriterOptions{Provider: "mock-alt"})
	res, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{Text: "hello"})
	if err != nil {
		t.Fatalf("Rewrite() error = %v", err)
	}
	if res.Provider != "mock-alt" {
		t.Errorf("Provider = %q, want %q", res.Provider, "mock-alt")
	}
}

func TestRewriterFailureKeepsOriginalText(t *testing.T) {
	boom := speech.NewError(speech.CodeUnavailable, "model down")
	r := NewRewriter(RewriterOptions{
		RewriteFunc: func(req rewrite.RewriteRequest) (string, error) {
			return "ignored", boom
		},
	})
	res, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{Text: "original"})
	if !errors.Is(err, boom) {
		t.Fatalf("Rewrite() error = %v, want %v", err, boom)
	}
	if res.Text != "original" {
		t.Errorf("Text = %q, want the original text", res.Text)
	}
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "mock rewriter: ") {
		t.Errorf("Warnings = %v, want one warning naming the mock rewriter", res.Warnings)
	}
}

func TestRewriterFailureWrapsPlainError(t *testing.T) {
	plain := errors.New("boom")
	r := NewRewriter(RewriterOptions{
		RewriteFunc: func(req rewrite.RewriteRequest) (string, error) {
			return "", plain
		},
	})
	_, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{Text: "original"})
	var spe *speech.Error
	if !errors.As(err, &spe) {
		t.Fatalf("Rewrite() error = %v, want a *speech.Error", err)
	}
	if spe.Code != speech.CodeUnavailable {
		t.Errorf("error code = %q, want %q", spe.Code, speech.CodeUnavailable)
	}
	if !errors.Is(err, plain) {
		t.Errorf("Rewrite() error = %v, want it to wrap %v", err, plain)
	}
}

func TestRewriterWithoutFunctionKeepsOriginal(t *testing.T) {
	r := NewRewriter(RewriterOptions{})
	res, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{Text: "original"})
	if err != nil {
		t.Fatalf("Rewrite() error = %v", err)
	}
	if res.Text != "original" {
		t.Errorf("Text = %q, want the original text", res.Text)
	}
	if len(res.Warnings) != 1 || res.Warnings[0] != "mock rewriter: no rewrite function" {
		t.Errorf("Warnings = %v, want the no rewrite function warning", res.Warnings)
	}
}

func TestRewriterDelayUsesFakeClock(t *testing.T) {
	clk := NewFakeClock(testStart())
	r := NewRewriterWithClock(RewriterOptions{
		Delay: 200 * time.Millisecond,
		RewriteFunc: func(req rewrite.RewriteRequest) (string, error) {
			return req.Text, nil
		},
	}, clk)
	done := make(chan error, 1)
	go func() {
		_, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{Text: "hello"})
		done <- err
	}()
	waitFor(t, "the rewrite delay timer", func() bool { return clk.PendingTimers() == 1 })
	select {
	case err := <-done:
		t.Fatalf("Rewrite returned before the clock advanced: %v", err)
	default:
	}
	clk.Advance(200 * time.Millisecond)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Rewrite() error = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Rewrite did not return after the clock advanced")
	}
}
