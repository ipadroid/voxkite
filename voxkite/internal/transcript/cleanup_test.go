package transcript

import (
	"maps"
	"strings"
	"testing"
)

// cleanupCase is one case of the deterministic output check.
type cleanupCase struct {
	name    string
	input   string
	output  string
	terms   [][]string
	violate bool
}

// cleanupCases are the cases of the deterministic output check.
//
// Every violating case names the kind of the violation it triggers, every
// accepted case is a correction a smart rewrite may produce.
func cleanupCases() []cleanupCase {
	return []cleanupCase{
		{"a changed number", "端口是 8080", "端口是 8081", nil, true},
		{"a changed port", "监听 127.0.0.1:8080", "监听 127.0.0.1:9090", nil, true},
		{"a changed address", "地址是 192.168.1.10", "地址是 192.168.1.11", nil, true},
		{"a changed path", "文件在 /usr/local/bin/tool", "文件在 /usr/local/bin/tools", nil, true},
		{"a changed code token", "调用 my_func()", "调用 my_funcs()", nil, true},
		{"a lost negation", "这个不能用", "这个能用", nil, true},
		{"an added negation", "这个能用", "这个不能用", nil, true},
		{"a lost English contraction", "don't restart the service", "restart the service", nil, true},
		{"a lost uppercase curly contraction", "DON’T restart the service", "restart the service", nil, true},
		{"an added English contraction", "restart the service", "don't restart the service", nil, true},
		{"an expanded English contraction", "DON’T restart the service", "Do not restart the service.", nil, false},
		{"a replaced term", "使用 Redis 存储", "使用 RedisDB 存储", [][]string{{"Redis", "RedisDB"}}, true},
		{"a lost term", "使用 Redis 存储", "使用 Memcached 存储", [][]string{{"Redis"}}, true},
		{"a kept term", "使用 Redis 存储", "使用 Redis 存储。", [][]string{{"Redis"}}, false},
		{"an empty output", "你好", "   ", nil, true},
		{"an overlong output", "你好", strings.Repeat("字", MaxOutputRunes+1), nil, true},
		{"a conversation prefix", "你好", "Sure, 你好", nil, true},
		{"a markdown fence", "你好", markdownFence("你好"), nil, true},
		{"a thinking fragment", "你好", "<think>先想想</think>你好", nil, true},
		{"a punctuation only output", "你好", "。。。", nil, true},
		{"an accepted correction", "今天 天气 很 好", "今天天气很好。", nil, false},
		{"an accepted correction with a term", "使用 Redis 存储", "使用 Redis 存储。", [][]string{{"Redis"}}, false},
		{"an accepted correction of a number", "端口是 8080", "端口是 8080。", nil, false},
		{"an accepted correction that keeps the negation", "这个不能用", "这个不能用。", nil, false},
	}
}

func TestCheckRewriteOutput(t *testing.T) {
	for _, tc := range cleanupCases() {
		t.Run(tc.name, func(t *testing.T) {
			err := checkRewriteOutput(tc.input, tc.input, tc.output, tc.terms)
			if tc.violate {
				if err == nil {
					t.Fatalf("the output %q was accepted, want a violation", tc.output)
				}
				var violation *Violation
				if !asViolation(err, &violation) {
					t.Fatalf("the error %v is not a *Violation", err)
				}
				if violation.Reason == "" {
					t.Error("the violation carries no reason")
				}
				return
			}
			if err != nil {
				t.Fatalf("the output %q was rejected: %v", tc.output, err)
			}
		})
	}
}

// asViolation reports whether err carries a violation.
func asViolation(err error, target **Violation) bool {
	v, ok := err.(*Violation)
	if !ok {
		return false
	}
	*target = v
	return true
}

func TestCheckRewriteOutputIsReproducible(t *testing.T) {
	tc := cleanupCase{input: "端口是 8080", output: "端口是 8081"}
	first := checkRewriteOutput(tc.input, tc.input, tc.output, nil)
	second := checkRewriteOutput(tc.input, tc.input, tc.output, nil)
	if first == nil || second == nil {
		t.Fatal("the output was accepted, want a violation")
	}
	if first.Error() != second.Error() {
		t.Errorf("the reasons differ: %q and %q", first.Error(), second.Error())
	}
}

func TestCheckRewriteOutputDetectsAnAddedNumber(t *testing.T) {
	err := checkRewriteOutput("你好", "你好", "你好，版本 2", nil)
	if err == nil {
		t.Fatal("the added number was accepted, want a violation")
	}
}

func TestCheckRewriteOutputDetectsAnAddedPath(t *testing.T) {
	err := checkRewriteOutput("你好", "你好", "你好 /etc/passwd", nil)
	if err == nil {
		t.Fatal("the added path was accepted, want a violation")
	}
}

func TestCheckRewriteOutputAcceptsTheCanonicalSpellingOfATerm(t *testing.T) {
	err := checkRewriteOutput("使用 RedisDB 存储", "使用 RedisDB 存储", "使用 RedisDB 存储。",
		[][]string{{"Redis", "RedisDB"}})
	if err != nil {
		t.Fatalf("the output was rejected: %v", err)
	}
}

func TestCheckRewriteOutputRejectsAnOverlongGrowth(t *testing.T) {
	input := "你好"
	output := strings.Repeat("字", len([]rune(input))+maxOutputGrowth+1)
	err := checkRewriteOutput(input, input, output, nil)
	if err == nil {
		t.Fatal("the overlong output was accepted, want a violation")
	}
}

// markdownFence wraps a text into a markdown code fence.
func markdownFence(text string) string {
	var b strings.Builder
	b.WriteString("```")
	b.WriteString("\n")
	b.WriteString(text)
	b.WriteString("\n")
	b.WriteString("```")
	return b.String()
}

func TestProtectedURLsAndRedactedReasons(t *testing.T) {
	cases := []struct {
		name, base, output string
		reject             bool
	}{
		{"query", "访问 https://example.com/a?key=secret#part", "访问 https://example.com/a?key=other#part", true},
		{"fragment", "访问 https://example.com/a?key=secret#part", "访问 https://example.com/a?key=secret#else", true},
		{"scheme", "访问 https://example.com/a", "访问 http://example.com/a", true},
		{"host", "访问 https://example.com/a", "访问 https://example.org/a", true},
		{"path", "访问 https://example.com/a", "访问 https://example.com/b", true},
		{"duplicates", "访问 https://example.com/a 和 https://example.com/a", "访问 https://example.com/a 和 https://example.com/b", true},
		{"punctuation", "访问（https://example.com/a?key=secret#part），好吗", "访问「https://example.com/a?key=secret#part」。好吗", false},
		{"path punctuation", "访问 https://example.com/path.", "访问 https://example.com/path！", false},
		{"ascii punctuation", "访问 (https://example.com/a?key=secret#part), 好吗", "访问 \"https://example.com/a?key=secret#part\". 好吗", false},
		{"balanced parentheses", "访问 https://example.com/a(b)", "访问 https://example.com/a(c)", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := checkRewriteOutput(tc.base, tc.base, tc.output, nil)
			if (err != nil) != tc.reject {
				t.Fatalf("error = %v, reject = %v", err, tc.reject)
			}
			if err != nil && err.Error() != "text cleanup rejected the rewrite: the rewrite changed a URL" {
				t.Errorf("unexpected reason: %v", err)
			}
		})
	}
}

func TestProtectedTokenReasonsOnlyNameKind(t *testing.T) {
	cases := []struct{ base, output, kind string }{
		{"192.168.1.10", "192.168.1.11", "IP address"},
		{"端口 :8080", "端口 :9090", "port"},
		{"数字 12345", "数字 67890", "number"},
		{"路径 /private_canary", "路径 /other_canary", "path"},
		{"调用 secret_func()", "调用 other_func()", "code token"},
	}
	for _, tc := range cases {
		err := checkProtectedTokens(tc.base, tc.output)
		want := "text cleanup rejected the rewrite: the rewrite changed a " + tc.kind
		if err == nil || err.Error() != want {
			t.Errorf("kind %s: got %v, want %s", tc.kind, err, want)
		}
	}
}

func TestProtectedISODates(t *testing.T) {
	cases := []struct {
		name, base, output string
		reject             bool
	}{
		{"swapped month day", "日期2024-01-02。", "日期2024-02-01！", true},
		{"recombined", "2024-01-02 和 2025-03-04", "2024-01-04 和 2025-03-02", true},
		{"duplicate", "2024-01-02 2024-01-02 2024-02-01", "2024-01-02 2024-02-01 2024-02-01", true},
		{"reordered dates", "日期2024-01-02，2025-03-04。", "日期2025-03-04，2024-01-02！", false},
		{"unchanged with punctuation", "日期（2024-01-02）。", "日期2024-01-02!", false},
		{"long prefix is not date", "12024-01-02", "12024-02-01", false},
		{"long suffix is not date", "2024-01-020", "2024-020-01", false},
		{"version prefix is not date", "1.2024-01-02", "1.2024-02-01", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := checkProtectedTokens(tc.base, tc.output)
			if (err != nil) != tc.reject {
				t.Fatalf("error = %v, reject = %v", err, tc.reject)
			}
			if err != nil && err.Error() != "text cleanup rejected the rewrite: the rewrite changed a date" {
				t.Fatalf("unexpected reason: %v", err)
			}
		})
	}
}

func TestISODatesExcludeNumericAndVersionSubstrings(t *testing.T) {
	for _, text := range []string{"12024-01-02", "2024-01-020", "1.2024-01-02", "2024-01-02.1", "1-2024-01-02", "2024-01-02-1", "v2024-01-02"} {
		if got := protectedISODates(text); len(got) != 0 {
			t.Errorf("%q: got %v", text, got)
		}
	}
}

func TestNamedPlaceholderFidelity(t *testing.T) {
	cases := []struct {
		name, base, output string
		reject             bool
	}{
		{"mustache rename", "你好 {{name}}", "你好 {{other}}", true},
		{"shell rename", "你好 ${NAME}", "你好 ${OTHER}", true},
		{"case", "你好 {{name}}", "你好 {{Name}}", true},
		{"delete", "你好 {{name}}", "你好", true},
		{"add", "你好", "你好 ${NAME}", true},
		{"duplicates", "{{name}} {{name}} {{other}}", "{{name}} {{other}} {{other}}", true},
		{"spaced unchanged", "你好 {{ name }}", "你好，{{ name }}。", false},
		{"spaced changed", "你好 {{ name }}", "你好 {{name}}", true},
		{"punctuation and order", "你好 {{name}}，${NAME}。", "你好：${NAME}、{{name}}！", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := checkRewriteOutput(tc.base, tc.base, tc.output, nil)
			if (err != nil) != tc.reject {
				t.Fatalf("error = %v, reject = %v", err, tc.reject)
			}
			if err != nil && err.Error() != "text cleanup rejected the rewrite: the rewrite changed a placeholder" {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestNamedPlaceholderSyntax(t *testing.T) {
	text := "{{_a1}} {{ name }} ${NAME_2} {{_a1}} {{1bad}} ${1bad} {{a.b}} ${a-b} {{{triple}}}"
	want := map[string]int{"{{_a1}}": 2, "{{ name }}": 1, "${NAME_2}": 1}
	got := protectedPlaceholders(text)
	if !maps.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestVocabularyViolationReasonsDoNotExposeTerms(t *testing.T) {
	const reference = "canaryReferenceTerm"
	const replacement = "canaryReplacementTerm"
	for _, tc := range []struct{ name, output, reason string }{
		{"lost", "ordinary text", "the rewrite lost a vocabulary term"},
		{"replaced", replacement, "the rewrite replaced a vocabulary term"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := CheckRewriteOutput(reference, reference, tc.output, [][]string{{reference, replacement}})
			if err == nil {
				t.Fatal("expected a vocabulary violation")
			}
			v, ok := err.(*Violation)
			if !ok || v.Reason != tc.reason {
				t.Fatalf("violation = %v, want reason %q", err, tc.reason)
			}
			if strings.Contains(err.Error(), reference) || strings.Contains(err.Error(), replacement) {
				t.Fatal("violation exposes a term")
			}
		})
	}
}
