package transcript

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/ipadroid/voxkite/pkg/rewrite"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// countingNormalizer is a local fake that counts the calls of the
// normalizer.
type countingNormalizer struct {
	calls int
	out   string
	empty bool
}

func (c *countingNormalizer) NormalizeChecked(text string) (string, []Change, error) {
	c.calls++
	if c.empty {
		return "", nil, nil
	}
	if c.out != "" {
		return c.out, []Change{{Rule: "test", Start: 0, End: len(text), Before: text, After: c.out}}, nil
	}
	return text, nil, nil
}

// countingRewriter is a local fake that counts the calls of the rewriter.
type countingRewriter struct {
	calls  int
	reqs   []rewrite.RewriteRequest
	result rewrite.RewriteResult
	err    error
}

func (c *countingRewriter) Rewrite(ctx context.Context, req rewrite.RewriteRequest) (rewrite.RewriteResult, error) {
	c.calls++
	c.reqs = append(c.reqs, req)
	if c.err != nil {
		return rewrite.RewriteResult{}, c.err
	}
	return c.result, nil
}

// newTestProcessor builds a Processor with the fakes injected.
func newTestProcessor(n *countingNormalizer, r *countingRewriter) *Processor {
	p := &Processor{}
	if n != nil {
		p.normalizer = n
	}
	if r != nil {
		p.rewriter = r
	}
	return p
}

func TestProcessAssessmentRawCallsNothing(t *testing.T) {
	n := &countingNormalizer{}
	r := &countingRewriter{}
	p := newTestProcessor(n, r)
	in := Input{Text: "  原始文本  ", Mode: speech.ModeRaw, Purpose: speech.PurposeAssessment}
	res, err := p.Process(context.Background(), in)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if n.calls != 0 || r.calls != 0 {
		t.Fatalf("calls: normalizer=%d rewriter=%d, want 0/0", n.calls, r.calls)
	}
	if res.Raw != in.Text {
		t.Errorf("Raw = %q, want %q", res.Raw, in.Text)
	}
	if res.Selected != in.Text {
		t.Errorf("Selected = %q, want %q", res.Selected, in.Text)
	}
	if res.Normalized != "" || res.Rewritten != "" {
		t.Errorf("Normalized = %q, Rewritten = %q, want both empty", res.Normalized, res.Rewritten)
	}
	if len(res.Warnings) != 0 {
		t.Errorf("Warnings = %v, want none", res.Warnings)
	}
}

func TestProcessAssessmentRejectsNonRawMode(t *testing.T) {
	for _, mode := range []speech.Mode{speech.ModeFast, speech.ModeSmart, speech.ModeRewrite} {
		t.Run(string(mode), func(t *testing.T) {
			n := &countingNormalizer{}
			r := &countingRewriter{}
			p := newTestProcessor(n, r)
			res, err := p.Process(context.Background(), Input{
				Text:    "hello",
				Mode:    mode,
				Purpose: speech.PurposeAssessment,
			})
			if err == nil {
				t.Fatalf("expected an error, got %+v", res)
			}
			var se *speech.Error
			if !errors.As(err, &se) || se.Code != speech.CodeAssessmentPolicy {
				t.Fatalf("expected *speech.Error with code %q, got %v", speech.CodeAssessmentPolicy, err)
			}
			if se.Retryable {
				t.Fatalf("ASSESSMENT_POLICY must not be retryable")
			}
			if n.calls != 0 || r.calls != 0 {
				t.Fatalf("calls: normalizer=%d rewriter=%d, want 0/0", n.calls, r.calls)
			}
			if res.Raw != "hello" {
				t.Errorf("Raw = %q, want %q", res.Raw, "hello")
			}
		})
	}
}

func TestProcessGeneralRawCallsNothing(t *testing.T) {
	n := &countingNormalizer{}
	r := &countingRewriter{}
	p := newTestProcessor(n, r)
	in := Input{Text: "hello", Mode: speech.ModeRaw, Purpose: speech.PurposeGeneral}
	res, err := p.Process(context.Background(), in)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if n.calls != 0 || r.calls != 0 {
		t.Fatalf("calls: normalizer=%d rewriter=%d, want 0/0", n.calls, r.calls)
	}
	if res.Raw != in.Text || res.Selected != in.Text {
		t.Errorf("res = %+v", res)
	}
	if res.Normalized != "" || res.Rewritten != "" {
		t.Errorf("Normalized = %q, Rewritten = %q, want both empty", res.Normalized, res.Rewritten)
	}
}

func TestProcessEmptyModeIsRaw(t *testing.T) {
	n := &countingNormalizer{}
	r := &countingRewriter{}
	p := newTestProcessor(n, r)
	res, err := p.Process(context.Background(), Input{Text: "hello"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if n.calls != 0 || r.calls != 0 {
		t.Fatalf("calls: normalizer=%d rewriter=%d, want 0/0", n.calls, r.calls)
	}
	if res.Selected != "hello" {
		t.Errorf("Selected = %q", res.Selected)
	}
}

func TestProcessGeneralFast(t *testing.T) {
	n := &countingNormalizer{out: "normalized"}
	r := &countingRewriter{}
	p := newTestProcessor(n, r)
	res, err := p.Process(context.Background(), Input{Text: "raw", Mode: speech.ModeFast, Purpose: speech.PurposeGeneral})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if n.calls != 1 {
		t.Fatalf("normalizer calls = %d, want 1", n.calls)
	}
	if r.calls != 0 {
		t.Fatalf("rewriter calls = %d, want 0", r.calls)
	}
	if res.Raw != "raw" {
		t.Errorf("Raw = %q, want %q", res.Raw, "raw")
	}
	if res.Normalized != "normalized" || res.Selected != "normalized" {
		t.Errorf("res = %+v", res)
	}
	if res.Rewritten != "" {
		t.Errorf("Rewritten = %q, want empty", res.Rewritten)
	}
}

func TestProcessGeneralFastEmptyNormalizerOutput(t *testing.T) {
	n := &countingNormalizer{empty: true}
	r := &countingRewriter{}
	p := newTestProcessor(n, r)
	res, err := p.Process(context.Background(), Input{Text: "raw text", Mode: speech.ModeFast})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Selected != "raw text" {
		t.Errorf("Selected = %q, want the raw text", res.Selected)
	}
	if !containsWarning(res.Warnings, "normalizer produced empty text") {
		t.Errorf("Warnings = %v", res.Warnings)
	}
	if res.Raw != "raw text" {
		t.Errorf("Raw = %q", res.Raw)
	}
}

func TestProcessGeneralSmart(t *testing.T) {
	n := &countingNormalizer{out: "normalized"}
	r := &countingRewriter{result: rewrite.RewriteResult{Text: "rewritten", Warnings: []string{"w1"}}}
	p := newTestProcessor(n, r)
	res, err := p.Process(context.Background(), Input{
		Text:     "raw",
		Mode:     speech.ModeSmart,
		Scope:    "app",
		Language: "zh",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if n.calls != 1 {
		t.Fatalf("normalizer calls = %d, want 1", n.calls)
	}
	if r.calls != 1 {
		t.Fatalf("rewriter calls = %d, want 1", r.calls)
	}
	req := r.reqs[0]
	if req.Text != "normalized" {
		t.Errorf("RewriteRequest.Text = %q, want %q", req.Text, "normalized")
	}
	if req.Mode != speech.ModeSmart {
		t.Errorf("RewriteRequest.Mode = %q, want %q", req.Mode, speech.ModeSmart)
	}
	if req.Language != "zh" {
		t.Errorf("RewriteRequest.Language = %q, want %q", req.Language, "zh")
	}
	if req.Timeout != 0 {
		t.Errorf("RewriteRequest.Timeout = %v, want 0", req.Timeout)
	}
	if res.Rewritten != "rewritten" || res.Selected != "rewritten" {
		t.Errorf("res = %+v", res)
	}
	if res.Raw != "raw" {
		t.Errorf("Raw = %q, want %q", res.Raw, "raw")
	}
	if !containsWarning(res.Warnings, "w1") {
		t.Errorf("Warnings = %v, want the rewriter warnings merged", res.Warnings)
	}
}

func TestProcessRewriteRequestVocabulary(t *testing.T) {
	v, _, err := NewVocabularyChecked([]Term{
		{Source: "Redis", Target: "RedisDB", Scope: "app"},
		{Source: "Golang", Target: "Go", Scope: GlobalScope},
	})
	if err != nil {
		t.Fatalf("NewVocabularyChecked: %v", err)
	}
	nm := mustNormalizer(t, NormalizeOptions{Vocabulary: v, Scope: "app"})
	r := &countingRewriter{result: rewrite.RewriteResult{Text: "ok"}}
	p := NewProcessor(nm, r)
	if _, err := p.Process(context.Background(), Input{Text: "x", Mode: speech.ModeRewrite, Scope: "app"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	req := r.reqs[0]
	if len(req.Vocabulary) != 2 {
		t.Fatalf("Vocabulary = %v, want 2 entries", req.Vocabulary)
	}
	if !containsString(req.Vocabulary, "Redis") || !containsString(req.Vocabulary, "Golang") {
		t.Errorf("Vocabulary = %v", req.Vocabulary)
	}
}

func TestProcessRewriterFailureIsNotFatal(t *testing.T) {
	n := &countingNormalizer{out: "normalized"}
	r := &countingRewriter{err: speech.NewError(speech.CodeUnavailable, "model is down")}
	p := newTestProcessor(n, r)
	res, err := p.Process(context.Background(), Input{Text: "raw", Mode: speech.ModeSmart})
	if err != nil {
		t.Fatalf("a failing rewriter must not fail the request: %v", err)
	}
	if res.Rewritten != "" {
		t.Errorf("Rewritten = %q, want empty", res.Rewritten)
	}
	if res.Selected != "raw" {
		t.Errorf("Selected = %q, want the raw text", res.Selected)
	}
	if res.Normalized != "normalized" {
		t.Errorf("Normalized = %q, want %q", res.Normalized, "normalized")
	}
	if !containsWarning(res.Warnings, "rewriter failed: "+string(speech.CodeUnavailable)) {
		t.Errorf("Warnings = %v", res.Warnings)
	}
	if res.Raw != "raw" {
		t.Errorf("Raw = %q", res.Raw)
	}
}

func TestProcessRewriterCanceledContext(t *testing.T) {
	n := &countingNormalizer{out: "normalized"}
	r := &countingRewriter{result: rewrite.RewriteResult{Text: "rewritten"}}
	p := newTestProcessor(n, r)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res, err := p.Process(ctx, Input{Text: "raw", Mode: speech.ModeSmart})
	if err != nil {
		t.Fatalf("a canceled context must not fail the request: %v", err)
	}
	if res.Selected != "raw" || res.Rewritten != "" {
		t.Errorf("res = %+v", res)
	}
	if !containsWarning(res.Warnings, "rewriter failed: "+string(speech.CodeCanceled)) {
		t.Errorf("Warnings = %v", res.Warnings)
	}
}

func TestProcessRewriterEmptyText(t *testing.T) {
	n := &countingNormalizer{out: "normalized"}
	r := &countingRewriter{result: rewrite.RewriteResult{Text: ""}}
	p := newTestProcessor(n, r)
	res, err := p.Process(context.Background(), Input{Text: "raw", Mode: speech.ModeSmart})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Rewritten != "" {
		t.Errorf("Rewritten = %q, want empty", res.Rewritten)
	}
	if res.Selected != "raw" {
		t.Errorf("Selected = %q, want the raw text", res.Selected)
	}
	if !containsWarning(res.Warnings, "rewriter returned empty text") {
		t.Errorf("Warnings = %v", res.Warnings)
	}
}

func TestProcessMissingNormalizerOrRewriter(t *testing.T) {
	r := &countingRewriter{}
	p := newTestProcessor(nil, r)
	_, err := p.Process(context.Background(), Input{Text: "x", Mode: speech.ModeFast})
	if !errors.Is(err, speech.ErrUnsupported) {
		t.Fatalf("fast without a normalizer: err = %v, want ErrUnsupported", err)
	}
	_, err = p.Process(context.Background(), Input{Text: "x", Mode: speech.ModeSmart})
	if !errors.Is(err, speech.ErrUnsupported) {
		t.Fatalf("smart without a normalizer: err = %v, want ErrUnsupported", err)
	}

	n := &countingNormalizer{}
	p2 := newTestProcessor(n, nil)
	_, err = p2.Process(context.Background(), Input{Text: "x", Mode: speech.ModeSmart})
	if !errors.Is(err, speech.ErrUnsupported) {
		t.Fatalf("smart without a rewriter: err = %v, want ErrUnsupported", err)
	}
	if r.calls != 0 {
		t.Fatalf("rewriter calls = %d, want 0", r.calls)
	}
}

func TestProcessRawIsNeverModified(t *testing.T) {
	inputs := []Input{
		{Text: "  raw  ", Mode: speech.ModeRaw},
		{Text: "  raw  ", Mode: speech.ModeFast},
		{Text: "  raw  ", Mode: speech.ModeSmart},
		{Text: "  raw  ", Mode: speech.ModeRewrite},
		{Text: "  raw  ", Mode: speech.ModeRaw, Purpose: speech.PurposeAssessment},
	}
	for _, in := range inputs {
		n := &countingNormalizer{out: "normalized"}
		r := &countingRewriter{result: rewrite.RewriteResult{Text: "rewritten"}}
		p := newTestProcessor(n, r)
		res, err := p.Process(context.Background(), in)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Raw != in.Text {
			t.Fatalf("Raw = %q, want %q", res.Raw, in.Text)
		}
	}
}

func TestProcessIsConcurrentSafe(t *testing.T) {
	var calls int64
	rw := &atomicRewriter{calls: &calls}
	nm := mustNormalizer(t, NormalizeOptions{CollapseWhitespace: true})
	p := NewProcessor(nm, rw)
	in := Input{Text: "  hello   world  ", Mode: speech.ModeSmart, Language: "en"}
	want, err := p.Process(context.Background(), in)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	var wg sync.WaitGroup
	results := make([]Result, 100)
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			res, err := p.Process(context.Background(), in)
			if err != nil {
				t.Errorf("unexpected error: %v", err)
				return
			}
			results[i] = res
		}(i)
	}
	wg.Wait()
	for i, res := range results {
		if res.Raw != want.Raw || res.Normalized != want.Normalized ||
			res.Rewritten != want.Rewritten || res.Selected != want.Selected {
			t.Fatalf("result %d = %+v, want %+v", i, res, want)
		}
		if len(res.Warnings) != len(want.Warnings) {
			t.Fatalf("result %d warnings = %v, want %v", i, res.Warnings, want.Warnings)
		}
		for j := range res.Warnings {
			if res.Warnings[j] != want.Warnings[j] {
				t.Fatalf("result %d warnings = %v, want %v", i, res.Warnings, want.Warnings)
			}
		}
	}
	if calls != 101 {
		t.Fatalf("rewriter calls = %d, want 101", calls)
	}
}

// atomicRewriter is a thread-safe fake rewriter.
type atomicRewriter struct {
	calls *int64
}

func (a *atomicRewriter) Rewrite(ctx context.Context, req rewrite.RewriteRequest) (rewrite.RewriteResult, error) {
	atomic.AddInt64(a.calls, 1)
	return rewrite.RewriteResult{Text: req.Text}, nil
}

func containsWarning(warnings []string, want string) bool {
	for _, w := range warnings {
		if w == want {
			return true
		}
	}
	return false
}

func containsString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func TestProcessSmartFallsBackToRawWhenTheOutputIsRejected(t *testing.T) {
	cases := []struct {
		name   string
		output string
	}{
		{"a changed number", "端口是 8081"},
		{"a lost negation", "这个能用"},
		{"an empty text", ""},
		{"a conversation prefix", "Sure, 端口是 8080"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			n := &countingNormalizer{out: "端口是 8080"}
			r := &countingRewriter{result: rewrite.RewriteResult{Text: tc.output}}
			p := newTestProcessor(n, r)
			res, err := p.Process(context.Background(), Input{Text: "端口是 8080", Mode: speech.ModeSmart})
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if res.Selected != "端口是 8080" {
				t.Errorf("Selected = %q, want the raw text", res.Selected)
			}
			if res.Rewritten != "" {
				t.Errorf("Rewritten = %q, want empty", res.Rewritten)
			}
			if res.Raw != "端口是 8080" {
				t.Errorf("Raw = %q, want the raw text", res.Raw)
			}
			if len(res.Warnings) == 0 {
				t.Error("the failure was not reported in the warnings")
			}
		})
	}
}

func TestProcessSmartReportsTheReasonOfARejectedOutput(t *testing.T) {
	n := &countingNormalizer{out: "端口是 8080"}
	r := &countingRewriter{result: rewrite.RewriteResult{Text: "端口是 8081"}}
	p := newTestProcessor(n, r)
	res, err := p.Process(context.Background(), Input{Text: "端口是 8080", Mode: speech.ModeSmart})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Selected != "端口是 8080" {
		t.Errorf("Selected = %q, want the raw text", res.Selected)
	}
	if !containsWarningPrefix(res.Warnings, "rewriter output rejected: ") {
		t.Errorf("Warnings = %v, want a warning that names the reason", res.Warnings)
	}
}

func TestProcessRewriteKeepsTheVocabularyTerms(t *testing.T) {
	v, _, err := NewVocabularyChecked([]Term{{Source: "狗朗", Target: "Golang", Scope: GlobalScope}})
	if err != nil {
		t.Fatalf("NewVocabularyChecked: %v", err)
	}
	nm := mustNormalizer(t, NormalizeOptions{Vocabulary: v, Scope: GlobalScope})
	r := &countingRewriter{result: rewrite.RewriteResult{Text: "Golang 很好用"}}
	p := NewProcessor(nm, r)
	res, err := p.Process(context.Background(), Input{Text: "狗朗很好用", Mode: speech.ModeRewrite})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Selected != "Golang 很好用" {
		t.Errorf("Selected = %q, want the rewritten text", res.Selected)
	}
}

func TestProcessRewriteFallsBackToRawWhenTheTermIsLost(t *testing.T) {
	v, _, err := NewVocabularyChecked([]Term{{Source: "狗朗", Target: "Golang", Scope: GlobalScope}})
	if err != nil {
		t.Fatalf("NewVocabularyChecked: %v", err)
	}
	nm := mustNormalizer(t, NormalizeOptions{Vocabulary: v, Scope: GlobalScope})
	r := &countingRewriter{result: rewrite.RewriteResult{Text: "很好用"}}
	p := NewProcessor(nm, r)
	res, err := p.Process(context.Background(), Input{Text: "狗朗很好用", Mode: speech.ModeRewrite})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Selected != "狗朗很好用" {
		t.Errorf("Selected = %q, want the raw text", res.Selected)
	}
	if res.Rewritten != "" {
		t.Errorf("Rewritten = %q, want empty", res.Rewritten)
	}
}

func TestProcessFastNeverCallsTheRewriter(t *testing.T) {
	n := &countingNormalizer{out: "normalized"}
	r := &countingRewriter{result: rewrite.RewriteResult{Text: "rewritten"}}
	p := newTestProcessor(n, r)
	if _, err := p.Process(context.Background(), Input{Text: "raw", Mode: speech.ModeFast}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if r.calls != 0 {
		t.Errorf("rewriter calls = %d, want 0", r.calls)
	}
}

// containsWarningPrefix reports whether a warning starts with the prefix.
func containsWarningPrefix(warnings []string, prefix string) bool {
	for _, w := range warnings {
		if strings.HasPrefix(w, prefix) {
			return true
		}
	}
	return false
}

func TestProcessURLRejectionFallsBackWithoutLeakingCanary(t *testing.T) {
	raw := "原始 访问 https://example.com/a?token=secretcanary#frag"
	base := "访问 https://example.com/a?token=secretcanary#frag"
	n := &countingNormalizer{out: base}
	r := &countingRewriter{result: rewrite.RewriteResult{Text: "访问 https://example.com/a?token=candidatecanary#frag"}}
	res, err := newTestProcessor(n, r).Process(context.Background(), Input{Text: raw, Mode: speech.ModeSmart})
	if err != nil {
		t.Fatal(err)
	}
	if res.Selected != raw || res.Raw != raw || res.Rewritten != "" {
		t.Fatalf("fallback result = %+v", res)
	}
	if len(res.Warnings) == 0 {
		t.Fatal("missing warning")
	}
	for _, warning := range res.Warnings {
		for _, sensitive := range []string{"secretcanary", "candidatecanary", "https://", "token="} {
			if strings.Contains(warning, sensitive) {
				t.Errorf("warning leaked %q: %s", sensitive, warning)
			}
		}
	}
}

func TestProcessDateRejectionFallsBackWithoutLeakingValues(t *testing.T) {
	raw := "原始 日期2024-01-02。"
	n := &countingNormalizer{out: "日期2024-01-02。"}
	r := &countingRewriter{result: rewrite.RewriteResult{Text: "日期2024-02-01。"}}
	res, err := newTestProcessor(n, r).Process(context.Background(), Input{Text: raw, Mode: speech.ModeSmart})
	if err != nil {
		t.Fatal(err)
	}
	if res.Selected != raw || res.Raw != raw || res.Rewritten != "" {
		t.Fatalf("fallback result = %+v", res)
	}
	if !containsWarning(res.Warnings, "rewriter output rejected: the rewrite changed a date") {
		t.Fatalf("warnings = %v", res.Warnings)
	}
}

func TestProcessPlaceholderRejectionFallsBackWithoutLeakingValues(t *testing.T) {
	raw := "原始 你好 {{secretcanary}}"
	n := &countingNormalizer{out: "你好 {{secretcanary}}"}
	r := &countingRewriter{result: rewrite.RewriteResult{Text: "你好 {{candidatecanary}}"}}
	res, err := newTestProcessor(n, r).Process(context.Background(), Input{Text: raw, Mode: speech.ModeSmart})
	if err != nil {
		t.Fatal(err)
	}
	if res.Selected != raw || res.Raw != raw || res.Rewritten != "" {
		t.Fatalf("fallback result = %+v", res)
	}
	if !containsWarning(res.Warnings, "rewriter output rejected: the rewrite changed a placeholder") {
		t.Fatalf("warnings = %v", res.Warnings)
	}
	for _, warning := range res.Warnings {
		if strings.Contains(warning, "secretcanary") || strings.Contains(warning, "candidatecanary") {
			t.Fatalf("warning leaked value: %s", warning)
		}
	}
}

func TestProcessVocabularyRejectionWarningDoesNotExposeTerms(t *testing.T) {
	const source = "源术语哨兵"
	const target = "目标术语哨兵"
	for _, tc := range []struct{ name, output, reason string }{
		{"lost", "很好用", "the rewrite lost a vocabulary term"},
		{"replaced", source + "很好用", "the rewrite replaced a vocabulary term"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v, _, err := NewVocabularyChecked([]Term{{Source: source, Target: target, Scope: GlobalScope}})
			if err != nil {
				t.Fatal(err)
			}
			p := NewProcessor(mustNormalizer(t, NormalizeOptions{Vocabulary: v, Scope: GlobalScope}), &countingRewriter{result: rewrite.RewriteResult{Text: tc.output}})
			raw := source + "很好用"
			res, err := p.Process(context.Background(), Input{Text: raw, Mode: speech.ModeRewrite})
			if err != nil {
				t.Fatal(err)
			}
			if res.Selected != raw || res.Rewritten != "" {
				t.Fatalf("fallback selected = %q, rewritten = %q", res.Selected, res.Rewritten)
			}
			if !containsWarning(res.Warnings, "rewriter output rejected: "+tc.reason) {
				t.Errorf("unexpected warnings: %v", res.Warnings)
			}
			for _, warning := range res.Warnings {
				if strings.Contains(warning, source) || strings.Contains(warning, target) {
					t.Errorf("warning exposes a term: %q", warning)
				}
			}
		})
	}
}
