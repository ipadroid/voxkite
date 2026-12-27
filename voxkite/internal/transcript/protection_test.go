package transcript

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/ipadroid/voxkite/pkg/rewrite"
	"github.com/ipadroid/voxkite/pkg/speech"
)

type fixedRewriter struct {
	output string
}

func (r fixedRewriter) Rewrite(_ context.Context, _ rewrite.RewriteRequest) (rewrite.RewriteResult, error) {
	return rewrite.RewriteResult{Text: r.output}, nil
}

func TestParseRewriteProtection(t *testing.T) {
	for _, tc := range []struct {
		in      string
		want    RewriteProtection
		wantErr bool
	}{
		{"", RewriteProtectionStrict, false},
		{"strict", RewriteProtectionStrict, false},
		{"balanced", RewriteProtectionBalanced, false},
		{"off", RewriteProtectionOff, false},
		{"relaxed", "", true},
		{"STRICT", "", true},
		{"OFF", "", true},
		{"disabled", "", true},
	} {
		got, err := ParseRewriteProtection(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Errorf("ParseRewriteProtection(%q) succeeded, want error", tc.in)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseRewriteProtection(%q) failed: %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("ParseRewriteProtection(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestDefaultSignaturesRemainStrict(t *testing.T) {
	cases := []struct {
		input  string
		output string
	}{
		{"明天能不能开会", "明天能否开会？"},
		{"你是不是已经发了", "你是否已经发了？"},
		{"这个方案挺好的，就是有点贵，咱们再看看吧。", "这个方案不错，但有点贵，咱们再看看。"},
	}
	normalizer, err := NewNormalizer(NormalizeOptions{Scope: GlobalScope})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range cases {
		if err := CheckRewriteOutput(tc.input, tc.input, tc.output, nil); err == nil {
			t.Errorf("CheckRewriteOutput(%q -> %q) succeeded under default strict, want violation", tc.input, tc.output)
		}
		p := NewProcessor(normalizer, fixedRewriter{output: tc.output})
		res, err := p.Process(context.Background(), Input{Text: tc.input, Mode: speech.ModeSmart})
		if err != nil {
			t.Fatalf("Process failed: %v", err)
		}
		if res.Selected != tc.input || res.Rewritten != "" {
			t.Errorf("NewProcessor(%q -> %q) accepted rewrite: Selected=%q Rewritten=%q", tc.input, tc.output, res.Selected, res.Rewritten)
		}
	}
}

func TestBalancedProtectionAcceptsPairedClauseEquivalents(t *testing.T) {
	cases := []struct {
		name   string
		input  string
		output string
		terms  [][]string
	}{
		{"能不能->能否", "明天能不能开会", "明天能否开会？", nil},
		{"能否->能不能", "明天能否开会", "明天能不能开会？", nil},
		{"是不是->是否", "你是不是已经发了", "你是否已经发了？", nil},
		{"是否->是不是", "你是否已经发了", "你是不是已经发了？", nil},
		{"挺好的->不错", "这个方案挺好的", "这个方案不错。", nil},
		{"不错->挺好的", "这个方案不错", "这个方案挺好的。", nil},
		{
			"兼容例_挺好的转不错",
			"这个方案挺好的，就是有点贵，咱们再看看吧。",
			"这个方案不错，但有点贵，咱们再看看。",
			nil,
		},
		{
			"无标点ASR原文加标点",
			"这个方案挺好的就是有点贵咱们再看看吧",
			"这个方案不错，但有点贵，咱们再看看。",
			nil,
		},
		{
			"多句各自成对等价",
			"明天能不能开会？另外你是不是已经发了？",
			"明天能否开会？另外你是否已经发了？",
			nil,
		},
		{
			"同分句内同词保留先抵销后再配对",
			"这个挺好的而且挺好的",
			"这个挺好的而且不错",
			nil,
		},
		{
			"包含术语和数字的成对等价",
			"Redis 这个方案挺好的，端口是 8080。",
			"Redis 这个方案不错，端口是 8080。",
			[][]string{{"Redis"}},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := CheckRewriteOutputWithProtection(tc.input, tc.input, tc.output, tc.terms, RewriteProtectionStrict); err == nil {
				t.Errorf("strict mode unexpectedly accepted %q -> %q", tc.input, tc.output)
			}
			if err := CheckRewriteOutputWithProtection(tc.input, tc.input, tc.output, tc.terms, RewriteProtectionBalanced); err != nil {
				t.Errorf("balanced mode rejected %q -> %q: %v", tc.input, tc.output, err)
			}
		})
	}
}

func TestBalancedProtectionRejectsNegationFlipsMismatchesAndProtectedChanges(t *testing.T) {
	cases := []struct {
		name   string
		input  string
		output string
		terms  [][]string
	}{
		{"不能->能", "这个不能用", "这个能用", nil},
		{"不要->要", "不要发出去", "要发出去", nil},
		{"不是->是", "这不是我的", "这是我的", nil},
		{"不允许->允许", "这里不允许停车", "这里允许停车", nil},
		{"没问题->有问题", "目前没问题", "目前有问题", nil},
		{"单方面删不_能不能->能", "明天能不能开会", "明天能开会", nil},
		{"单方面删不_是不是->是", "你是不是要去", "你是去了", nil},
		{"单方面变否定_挺好的->不好", "这个方案挺好的", "这个方案不好", nil},
		{"不允许把不错过当成不错", "这个挺好的", "这个不错过", nil},
		{"不允许把不错失当成不错", "这个挺好的", "这个不错失", nil},
		{"跨分句错配_这个挺好的要出发", "这个挺好的。要出发", "这个。不错要出发。", nil},
		{"两边已有不同数量分句_不跨分句猜测", "这个挺好的，今天开会。不要迟到", "这个不错。不要迟到", nil},
		{"无标点原文后半句变化不可匹配第一分句", "今天开会，这个方案挺好的", "今天开会这个方案不错", nil},
		{"单方面删不_不错->好", "这个方案不错", "这个方案好", nil},
		{
			"跨分句错配_分句0等价掩盖分句1否定反转",
			"这个方案挺好的，这个不能用",
			"这个方案不错，这个能用",
			nil,
		},
		{
			"跨句错配_句0挺好的变不错_句1删不能",
			"这个挺好的。那个不能用，别改。",
			"这个不错。那个能用，别改。",
			nil,
		},
		{
			"问法等价后删除后续不要",
			"能不能先确认一下，不要直接发出去",
			"能否先确认一下，直接发出去",
			nil,
		},
		{
			"同分句内等价短语共存但真正否定被删",
			"这个方案挺好的但是不能用",
			"这个方案不错但是能用",
			nil,
		},
		{
			"改变数字",
			"端口是 8080，这个方案挺好的。",
			"端口是 8081，这个方案不错。",
			nil,
		},
		{
			"丢失保护词术语",
			"使用 Redis 挺好的。",
			"使用 Memcached 不错。",
			[][]string{{"Redis"}},
		},
		{
			"英文否定词丢失",
			"Do not change it, 挺好的",
			"Change it, 不错",
			nil,
		},
		{
			"代码围栏格式错误",
			"这个方案挺好的",
			"```\n这个方案不错\n```",
			nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := CheckRewriteOutputWithProtection(tc.input, tc.input, tc.output, tc.terms, RewriteProtectionBalanced); err == nil {
				t.Errorf("balanced mode accepted unsafe rewrite %q -> %q", tc.input, tc.output)
			}
		})
	}
}

func TestProcessorProtectionInstanceIsolationAndConcurrency(t *testing.T) {
	normalizer, err := NewNormalizer(NormalizeOptions{Scope: GlobalScope})
	if err != nil {
		t.Fatal(err)
	}
	input := "这个方案挺好的，就是有点贵，咱们再看看吧。"
	output := "这个方案不错，但有点贵，咱们再看看。"

	strictProc, err := NewProcessorWithProtection(normalizer, fixedRewriter{output: output}, RewriteProtectionStrict)
	if err != nil {
		t.Fatal(err)
	}
	balancedProc, err := NewProcessorWithProtection(normalizer, fixedRewriter{output: output}, RewriteProtectionBalanced)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewProcessorWithProtection(normalizer, fixedRewriter{output: output}, RewriteProtection("unknown")); err == nil {
		t.Fatal("NewProcessorWithProtection accepted invalid protection, want error")
	}

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			res, err := strictProc.Process(context.Background(), Input{Text: input, Mode: speech.ModeSmart})
			if err != nil {
				t.Errorf("strict Process error: %v", err)
				return
			}
			if res.Selected != input || res.Rewritten != "" {
				t.Errorf("strict instance accepted balanced rewrite: Selected=%q", res.Selected)
			}
		}()
		go func() {
			defer wg.Done()
			res, err := balancedProc.Process(context.Background(), Input{Text: input, Mode: speech.ModeSmart})
			if err != nil {
				t.Errorf("balanced Process error: %v", err)
				return
			}
			if res.Selected != output || res.Rewritten != output {
				t.Errorf("balanced instance rejected equivalent rewrite: Selected=%q Warnings=%v", res.Selected, res.Warnings)
			}
		}()
	}
	wg.Wait()
}

func TestOffProtectionSkipsContentConsistencyChecks(t *testing.T) {
	cases := []struct {
		name   string
		input  string
		output string
		terms  [][]string
	}{
		{"changed number", "端口是 8080", "端口是 8081", nil},
		{"changed port", "监听 127.0.0.1:8080", "监听 127.0.0.1:9090", nil},
		{"changed URL", "地址是 https://example.com/a", "地址是 https://example.com/b", nil},
		{"changed placeholder", "你好 {{name}}", "你好 {{user}}", nil},
		{"changed date", "日期是 2026-12-27", "日期是 2026-12-28", nil},
		{"changed path", "文件在 /usr/local/bin/tool", "文件在 /usr/local/bin/tools", nil},
		{"changed code token", "调用 my_func()", "调用 my_funcs()", nil},
		{"lost negation", "这个不能用", "这个能用", nil},
		{"added negation", "这个能用", "这个不能用", nil},
		{"lost vocabulary", "使用 Redis 存储", "使用 Memcached 存储", [][]string{{"Redis"}}},
		{"replaced vocabulary", "使用 Redis 存储", "使用 RedisDB 存储", [][]string{{"Redis", "RedisDB"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, policy := range []RewriteProtection{RewriteProtectionStrict, RewriteProtectionBalanced} {
				if err := CheckRewriteOutputWithProtection(tc.input, tc.input, tc.output, tc.terms, policy); err == nil {
					t.Errorf("%s accepted under %q, want violation", tc.name, policy)
				}
			}
			if err := CheckRewriteOutputWithProtection(tc.input, tc.input, tc.output, tc.terms, RewriteProtectionOff); err != nil {
				t.Errorf("off rejected %s (%q -> %q): %v", tc.name, tc.input, tc.output, err)
			}
		})
	}
}

func TestOffProtectionKeepsFormatLengthAndThinkingChecks(t *testing.T) {
	cases := []struct {
		name   string
		input  string
		output string
		want   string
	}{
		{"empty output", "你好", "   ", "the rewritten text is empty"},
		{"overlong output", "你好", strings.Repeat("字", MaxOutputRunes+1), "the limit is"},
		{"overgrown output", "你好", strings.Repeat("字", 2+maxOutputGrowth+1), "characters long"},
		{"conversation prefix", "你好", "Sure, 你好", "conversation prefix"},
		{"markdown fence", "你好", "```\n你好\n```", "markdown code fence"},
		{"punctuation only", "你好", "。。。", "holds no letters and no digits"},
		{"thinking fragment", "你好", "<think>先想想</think>你好", "thinking fragment"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := CheckRewriteOutputWithProtection(tc.input, tc.input, tc.output, nil, RewriteProtectionOff)
			if err == nil {
				t.Fatalf("off accepted %q, want violation", tc.output)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q does not contain %q", err.Error(), tc.want)
			}
		})
	}
}

type recordingProtectionRewriter struct {
	output string
	err    error
	calls  int
	reqs   []rewrite.RewriteRequest
}

func (r *recordingProtectionRewriter) Rewrite(_ context.Context, req rewrite.RewriteRequest) (rewrite.RewriteResult, error) {
	r.calls++
	r.reqs = append(r.reqs, req)
	return rewrite.RewriteResult{Text: r.output}, r.err
}

func TestOffProtectionProcessorModesAndFallbacks(t *testing.T) {
	vocabulary, _, err := NewVocabularyChecked([]Term{{Source: "狗朗", Target: "Golang", Scope: GlobalScope}})
	if err != nil {
		t.Fatalf("NewVocabularyChecked: %v", err)
	}
	normalizer, err := NewNormalizer(NormalizeOptions{Vocabulary: vocabulary, Scope: GlobalScope})
	if err != nil {
		t.Fatalf("NewNormalizer: %v", err)
	}
	raw := "狗朗端口是 8080，不能用"

	t.Run("off accepts content-changing smart and rewrite output while still applying the dictionary", func(t *testing.T) {
		const output = "端口是 8081，能用了"
		for _, mode := range []speech.Mode{speech.ModeSmart, speech.ModeRewrite} {
			rewriter := &recordingProtectionRewriter{output: output}
			proc, err := NewProcessorWithProtection(normalizer, rewriter, RewriteProtectionOff)
			if err != nil {
				t.Fatalf("NewProcessorWithProtection(%q): %v", mode, err)
			}
			res, err := proc.Process(context.Background(), Input{Text: raw, Mode: mode})
			if err != nil {
				t.Fatalf("Process(%q): %v", mode, err)
			}
			if res.Selected != output || res.Rewritten != output {
				t.Errorf("mode %q: Selected=%q Rewritten=%q, want %q (warnings=%v)", mode, res.Selected, res.Rewritten, output, res.Warnings)
			}
			if !strings.Contains(res.Normalized, "Golang") {
				t.Errorf("mode %q: Normalized=%q, want the dictionary term applied", mode, res.Normalized)
			}
			if len(rewriter.reqs) != 1 || len(rewriter.reqs[0].Vocabulary) != 1 || rewriter.reqs[0].Vocabulary[0] != "Golang" {
				t.Errorf("mode %q: Vocabulary=%v, want [Golang]", mode, rewriter.reqs[0].Vocabulary)
			}
		}
	})

	t.Run("off still falls back to raw on rewriter failure empty output format length and thinking", func(t *testing.T) {
		cases := []struct {
			name   string
			output string
			err    error
			max    int
			want   string
		}{
			{"failure", "端口是 8081", errors.New("boom"), 0, "rewriter failed"},
			{"empty output", "", nil, 0, "rewriter returned empty text"},
			{"format", "Sure, 端口是 8081", nil, 0, "rewriter output rejected: the rewritten text starts with the conversation prefix"},
			{"thinking", "<think>想</think> 端口是 8081", nil, 0, "the rewritten text holds a thinking fragment"},
			{"length", strings.Repeat("长", MaxOutputRunes+1), nil, 0, "the rewritten text is"},
			{"requested length", "端口是 8081 并且不能再长了", nil, 4, "the rewritten text is"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				proc, err := NewProcessorWithProtection(normalizer, &recordingProtectionRewriter{output: tc.output, err: tc.err}, RewriteProtectionOff)
				if err != nil {
					t.Fatalf("NewProcessorWithProtection: %v", err)
				}
				res, err := proc.Process(context.Background(), Input{Text: raw, Mode: speech.ModeSmart, MaxOutput: tc.max})
				if err != nil {
					t.Fatalf("Process: %v", err)
				}
				if res.Selected != raw || res.Rewritten != "" {
					t.Errorf("Selected=%q Rewritten=%q, want fallback to raw", res.Selected, res.Rewritten)
				}
				joined := strings.Join(res.Warnings, " | ")
				if !strings.Contains(joined, tc.want) {
					t.Errorf("Warnings=%v, want %q", res.Warnings, tc.want)
				}
			})
		}
	})

	t.Run("off keeps raw fast and assessment from calling the rewriter", func(t *testing.T) {
		cases := []struct {
			name string
			in   Input
		}{
			{"raw", Input{Text: raw, Mode: speech.ModeRaw}},
			{"fast", Input{Text: raw, Mode: speech.ModeFast}},
			{"assessment", Input{Text: raw, Mode: speech.ModeRaw, Purpose: speech.PurposeAssessment}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				rewriter := &recordingProtectionRewriter{output: "端口是 8081"}
				proc, err := NewProcessorWithProtection(normalizer, rewriter, RewriteProtectionOff)
				if err != nil {
					t.Fatalf("NewProcessorWithProtection: %v", err)
				}
				res, err := proc.Process(context.Background(), tc.in)
				if err != nil {
					t.Fatalf("Process: %v", err)
				}
				if rewriter.calls != 0 {
					t.Errorf("rewriter calls = %d, want 0", rewriter.calls)
				}
				if tc.name == "fast" {
					if res.Selected != res.Normalized || !strings.Contains(res.Selected, "Golang") {
						t.Errorf("fast Selected=%q Normalized=%q, want the normalized dictionary text", res.Selected, res.Normalized)
					}
					return
				}
				if res.Selected != raw || res.Rewritten != "" {
					t.Errorf("Selected=%q Rewritten=%q, want raw unchanged", res.Selected, res.Rewritten)
				}
			})
		}
	})

	t.Run("assessment smart is still rejected under off", func(t *testing.T) {
		rewriter := &recordingProtectionRewriter{output: "端口是 8081"}
		proc, err := NewProcessorWithProtection(normalizer, rewriter, RewriteProtectionOff)
		if err != nil {
			t.Fatalf("NewProcessorWithProtection: %v", err)
		}
		if _, err := proc.Process(context.Background(), Input{Text: raw, Mode: speech.ModeSmart, Purpose: speech.PurposeAssessment}); !errors.Is(err, speech.ErrAssessmentPolicy) {
			t.Errorf("err = %v, want ErrAssessmentPolicy", err)
		}
		if rewriter.calls != 0 {
			t.Errorf("rewriter calls = %d, want 0", rewriter.calls)
		}
	})

	t.Run("invalid case variants are rejected", func(t *testing.T) {
		for _, invalid := range []RewriteProtection{RewriteProtection("OFF"), RewriteProtection("disabled")} {
			if _, err := NewProcessorWithProtection(normalizer, &recordingProtectionRewriter{}, invalid); err == nil {
				t.Errorf("NewProcessorWithProtection(%q) succeeded, want error", invalid)
			}
		}
	})
}
