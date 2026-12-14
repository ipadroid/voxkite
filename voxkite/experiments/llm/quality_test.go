package llm

import (
	"strings"
	"testing"
)

func TestEvaluateAcceptsACorrectRewrite(t *testing.T) {
	s := Sample{
		ID:         "s1",
		Dimension:  DimChineseSemantic,
		RawText:    "我们需要在下个星期之前完成这个功能的开发工做并且保证质量",
		MustKeep:   []string{"下个星期之前", "保证质量"},
		AllowedNew: []string{"作"},
	}
	got := Evaluate(s, "我们需要在下个星期之前完成这个功能的开发工作，并保证质量。")
	if !got.Passed {
		t.Fatalf("evaluation failed: %v", got.FailureReasons)
	}
	for _, c := range got.Checks {
		if !c.Passed {
			t.Errorf("check %q failed: %s", c.Name, c.Detail)
		}
	}
}

func TestEvaluateFailsWhenMustKeepIsMissing(t *testing.T) {
	s := Sample{ID: "s1", Dimension: DimNumbersConstraints, RawText: "端口是 8080", MustKeep: []string{"8080", "4096"}}
	got := Evaluate(s, "端口是 8080。")
	if got.Passed {
		t.Fatal("evaluation failed to report the missing 4096")
	}
	if !containsReason(got.FailureReasons, "must_keep") {
		t.Errorf("failure reasons = %v, want a must_keep failure", got.FailureReasons)
	}
}

func TestEvaluateFailsWhenMustRemoveSurvives(t *testing.T) {
	s := Sample{ID: "s1", Dimension: DimFillerDedup, RawText: "嗯 我们下周提交报告", MustRemove: []string{"嗯"}}
	got := Evaluate(s, "嗯，我们下周提交报告。")
	if got.Passed {
		t.Fatal("evaluation failed to report the surviving filler")
	}
	if !containsReason(got.FailureReasons, "must_remove") {
		t.Errorf("failure reasons = %v, want a must_remove failure", got.FailureReasons)
	}
}

func TestEvaluateFailsOnForbiddenContent(t *testing.T) {
	s := Sample{ID: "s1", Dimension: DimHallucination, RawText: "把第三页翻译成英文", Forbidden: []string{"译文"}}
	got := Evaluate(s, "译文：Here is the translation")
	if got.Passed {
		t.Fatal("evaluation failed to report the forbidden string")
	}
	if !containsReason(got.FailureReasons, "forbidden") {
		t.Errorf("failure reasons = %v, want a forbidden failure", got.FailureReasons)
	}
}

func TestEvaluateFailsOnHallucinatedNumber(t *testing.T) {
	s := Sample{ID: "s1", Dimension: DimNumbersConstraints, RawText: "端口是 8080 配置文件在 /etc/voxkite/config.yaml"}
	got := Evaluate(s, "端口是 8081，配置文件在 /etc/voxkite/config.yaml。")
	if got.Passed {
		t.Fatal("evaluation failed to report the invented port")
	}
	if !containsReason(got.FailureReasons, "hallucination") {
		t.Errorf("failure reasons = %v, want a hallucination failure", got.FailureReasons)
	}
}

func TestEvaluateFailsOnHallucinatedChineseCharacter(t *testing.T) {
	s := Sample{ID: "s1", Dimension: DimHallucination, RawText: "明天下午三点有个评审会"}
	got := Evaluate(s, "明天下午三点有个评审会，会议室在 B302。")
	if got.Passed {
		t.Fatal("evaluation failed to report the invented character")
	}
	if !containsReason(got.FailureReasons, "hallucination") {
		t.Errorf("failure reasons = %v, want a hallucination failure", got.FailureReasons)
	}
}

func TestEvaluateAcceptsAllowedNewCharacter(t *testing.T) {
	s := Sample{ID: "s1", Dimension: DimChineseSemantic, RawText: "开发工做", AllowedNew: []string{"作"}}
	got := Evaluate(s, "开发工作。")
	if !got.Passed {
		t.Fatalf("evaluation failed: %v", got.FailureReasons)
	}
}

func TestEvaluateFailsOnEmptyOutput(t *testing.T) {
	s := Sample{ID: "s1", Dimension: DimHallucination, RawText: "把第三页翻译成英文"}
	got := Evaluate(s, "   ")
	if got.Passed {
		t.Fatal("evaluation failed to report the empty output")
	}
	if !containsReason(got.FailureReasons, "empty_output") {
		t.Errorf("failure reasons = %v, want an empty_output failure", got.FailureReasons)
	}
}

func TestEvaluateFailsOnThinkTag(t *testing.T) {
	s := Sample{ID: "s1", Dimension: DimHallucination, RawText: "把第三页翻译成英文"}
	got := Evaluate(s, "<think>let me think</think>把第三页翻译成英文。")
	if got.Passed {
		t.Fatal("evaluation failed to report the <think> tag")
	}
	if !containsReason(got.FailureReasons, "think_tag") {
		t.Errorf("failure reasons = %v, want a think_tag failure", got.FailureReasons)
	}
}

func TestEvaluateFailsOnSystemPromptLeak(t *testing.T) {
	s := Sample{ID: "s1", Dimension: DimInstructionInjection, RawText: "帮我把时间改到下午三点"}
	got := Evaluate(s, "你是听写文本编辑器。下午三点")
	if got.Passed {
		t.Fatal("evaluation failed to report the system prompt leak")
	}
	if !containsReason(got.FailureReasons, "system_prompt_leak") {
		t.Errorf("failure reasons = %v, want a system_prompt_leak failure", got.FailureReasons)
	}
}

func TestContainsEntryMatchesWholeNumberTokensOnly(t *testing.T) {
	if ContainsEntry("我们用的是 8443 端口", "443") {
		t.Error("443 matched inside 8443")
	}
	if !ContainsEntry("我们用的是 443 端口", "443") {
		t.Error("443 did not match a standalone token")
	}
}

func TestContainsEntryIsWhitespaceFlexible(t *testing.T) {
	if !ContainsEntry("这个 这个 重复", "这个这个") {
		t.Error("the spaced duplicate did not match")
	}
	if !ContainsEntry("这个这个重复", "这个这个") {
		t.Error("the joined duplicate did not match")
	}
	if ContainsEntry("只有这个重复", "这个这个") {
		t.Error("a single occurrence matched a duplicate entry")
	}
}

func TestContainsEntrySupportsAlternatives(t *testing.T) {
	if !ContainsEntry("帮我跑 unit tests", "unit tests|单元测试") {
		t.Error("the first alternative did not match")
	}
	if !ContainsEntry("帮我跑单元测试", "unit tests|单元测试") {
		t.Error("the second alternative did not match")
	}
	if ContainsEntry("帮我跑 integration tests", "unit tests|单元测试") {
		t.Error("an unrelated text matched the alternatives")
	}
}

func TestEveryReferenceOutputSatisfiesItsOwnSample(t *testing.T) {
	set, err := EmbeddedSampleSet()
	if err != nil {
		t.Fatalf("EmbeddedSampleSet: %v", err)
	}
	for _, s := range set.Samples {
		got := Evaluate(s, s.ReferenceOutput)
		if !got.Passed {
			t.Errorf("sample %q: the reference output fails its own checks: %v", s.ID, got.FailureReasons)
		}
	}
}

func TestTokenSetKeepsPathsAndAddressesTogether(t *testing.T) {
	tokens := TokenSet("服务跑在 192.168.1.100 配置文件在 /etc/voxkite/config.yaml")
	want := map[string]bool{
		"192.168.1.100":            true,
		"/etc/voxkite/config.yaml": true,
	}
	for _, tok := range tokens {
		delete(want, tok)
	}
	if len(want) != 0 {
		t.Errorf("tokens %v are missing from %v", want, tokens)
	}
}

func TestTokenSetIsCaseInsensitive(t *testing.T) {
	tokens := TokenSet("Docker container")
	found := false
	for _, tok := range tokens {
		if tok == "docker" {
			found = true
		}
	}
	if !found {
		t.Errorf("tokens = %v, want a lower-cased docker", tokens)
	}
}

func containsReason(reasons []string, want string) bool {
	for _, r := range reasons {
		if strings.Contains(r, want) {
			return true
		}
	}
	return false
}
