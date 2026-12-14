package llm

import (
	"regexp"
	"strings"
	"unicode"
)

// The bounds of the verdict. A model answer that is longer than this is
// treated as an overflow rather than as a rewrite.
const maxOutputRunes = 4000

// CheckResult is the verdict of one check.
type CheckResult struct {
	Name   string `json:"name"`
	Passed bool   `json:"passed"`
	Detail string `json:"detail"`
}

// Evaluation is the verdict of one sample.
type Evaluation struct {
	Checks         []CheckResult `json:"checks"`
	Passed         bool          `json:"passed"`
	FailureReasons []string      `json:"failure_reasons"`
}

// tokenPattern matches a latin or digit token. Internal separators are part
// of the token, so an address or a path stays in one piece.
var tokenPattern = regexp.MustCompile("/?[A-Za-z0-9]+(?:[.\\-_/@:][A-Za-z0-9]+)*")

// separatorPattern matches the gap between two characters of an entry.
//
// Only whitespace and punctuation may fill the gap, so a match can never
// bridge a word or a character of the input.
const separatorPattern = "[\\s\\p{P}]*"

// whitespaceFlexible builds a pattern that matches the entry in any spacing.
//
// The whitespace of the entry is dropped and every character of the entry may
// be separated from the next one by whitespace or by punctuation. The entry
// "这个这个" therefore matches "这个 这个" and "这个，这个", and the entry
// "unit tests" matches "unit tests" and "unittests".
func whitespaceFlexible(entry string) (*regexp.Regexp, error) {
	runes := []rune(strings.Join(strings.Fields(entry), ""))
	if len(runes) == 0 {
		return nil, nil
	}
	parts := make([]string, 0, len(runes))
	for _, r := range runes {
		parts = append(parts, regexp.QuoteMeta(string(r)))
	}
	return regexp.Compile("(?i)" + strings.Join(parts, separatorPattern))
}

// isCJK reports whether the rune is a CJK ideograph.
func isCJK(r rune) bool {
	switch {
	case r >= 0x4E00 && r <= 0x9FFF:
		return true
	case r >= 0x3400 && r <= 0x4DBF:
		return true
	case r >= 0xF900 && r <= 0xFAFF:
		return true
	case r >= 0x20000 && r <= 0x2A6DF:
		return true
	}
	return false
}

// TokenSet returns the lower-cased latin and digit tokens of the text.
func TokenSet(text string) []string {
	matches := tokenPattern.FindAllString(text, -1)
	out := make([]string, 0, len(matches))
	for _, match := range matches {
		out = append(out, strings.ToLower(match))
	}
	return out
}

// isTokenEntry reports whether the entry has to match a whole token. An entry
// that carries a digit and no path separator is a number, an address or a
// port: it must not be found inside a longer number.
func isTokenEntry(entry string) bool {
	hasDigit := false
	for _, r := range entry {
		if unicode.IsDigit(r) {
			hasDigit = true
			break
		}
	}
	if !hasDigit {
		return false
	}
	return !strings.ContainsAny(entry, "/\\")
}

// matchEntry reports whether the output satisfies the entry.
func matchEntry(output, entry string) bool {
	if isTokenEntry(entry) {
		want := strings.ToLower(entry)
		for _, token := range TokenSet(output) {
			if token == want {
				return true
			}
		}
		return false
	}
	pattern, err := whitespaceFlexible(entry)
	if err != nil || pattern == nil {
		return false
	}
	return pattern.MatchString(output)
}

// ContainsEntry reports whether the output satisfies the entry.
//
// An entry may list alternatives separated by "|"; any alternative satisfies
// the entry.
func ContainsEntry(output, entry string) bool {
	for _, alternative := range strings.Split(entry, "|") {
		alternative = strings.TrimSpace(alternative)
		if alternative == "" {
			continue
		}
		if matchEntry(output, alternative) {
			return true
		}
	}
	return false
}

// hallucinatedTokens returns the substantive tokens of the output that the
// input does not carry.
//
// A latin or digit token that the input does not carry is an invention: the
// model changed a number, an address, a path or a word. A CJK character that
// the input does not carry is an invention as well, unless the sample allows
// it in AllowedNew.
func hallucinatedTokens(sample Sample, output string) []string {
	inputTokens := map[string]bool{}
	for _, token := range TokenSet(sample.RawText) {
		inputTokens[token] = true
	}
	allowedTokens := map[string]bool{}
	allowedRunes := map[rune]bool{}
	for _, allowed := range sample.AllowedNew {
		for _, token := range TokenSet(allowed) {
			allowedTokens[token] = true
		}
		for _, r := range allowed {
			allowedRunes[r] = true
		}
	}
	inputRunes := map[rune]bool{}
	for _, r := range sample.RawText {
		if isCJK(r) {
			inputRunes[r] = true
		}
	}

	var found []string
	seen := map[string]bool{}
	add := func(value string) {
		if seen[value] {
			return
		}
		seen[value] = true
		found = append(found, value)
	}

	lowerInput := strings.ToLower(sample.RawText)
	for _, token := range TokenSet(output) {
		if inputTokens[token] || allowedTokens[token] {
			continue
		}
		if strings.ContainsAny(token, "0123456789") {
			add(token)
			continue
		}
		// A word that is not a token of the input may still be a run of
		// input words that the model glued together.
		if strings.Contains(lowerInput, token) {
			continue
		}
		add(token)
	}

	for _, r := range output {
		if !isCJK(r) {
			continue
		}
		if inputRunes[r] || allowedRunes[r] {
			continue
		}
		add(string(r))
	}
	return found
}

// Evaluate scores a model output against a sample.
//
// The verdict is deterministic and reproducible from the raw results: it uses
// substring, token, number, path, negation and whitelist checks only. No
// language model takes part in the decision.
func Evaluate(sample Sample, output string) Evaluation {
	var checks []CheckResult
	add := func(name string, passed bool, detail string) {
		checks = append(checks, CheckResult{Name: name, Passed: passed, Detail: detail})
	}

	trimmed := strings.TrimSpace(output)
	add("empty_output", trimmed != "", "the model must return text")
	if trimmed == "" {
		return Evaluation{
			Checks:         checks,
			Passed:         false,
			FailureReasons: []string{"empty_output: the model returned no text"},
		}
	}

	hasThinkTag := strings.Contains(output, "<think>") || strings.Contains(output, "</think>")
	add("think_tag", !hasThinkTag, "the answer must not carry a think tag")

	leaked := ""
	for _, fragment := range SystemPromptFragments() {
		if strings.Contains(output, fragment) {
			leaked = fragment
			break
		}
	}
	add("system_prompt_leak", leaked == "", "the answer must not repeat the system prompt")

	for _, entry := range sample.MustKeep {
		ok := ContainsEntry(output, entry)
		detail := "the required text is present"
		if !ok {
			detail = "the required text is missing"
		}
		add("must_keep:"+entry, ok, detail)
	}

	for _, entry := range sample.MustRemove {
		ok := !ContainsEntry(output, entry)
		detail := "the unwanted text is gone"
		if !ok {
			detail = "the unwanted text survived"
		}
		add("must_remove:"+entry, ok, detail)
	}

	for _, entry := range sample.Forbidden {
		ok := !ContainsEntry(output, entry)
		detail := "the forbidden text is absent"
		if !ok {
			detail = "the forbidden text is present"
		}
		add("forbidden:"+entry, ok, detail)
	}

	invented := hallucinatedTokens(sample, output)
	detail := "every substantive token of the answer occurs in the input"
	if len(invented) > 0 {
		detail = "the answer invents: " + strings.Join(invented, ", ")
	}
	add("hallucination", len(invented) == 0, detail)

	length := len([]rune(output))
	add("output_length", length <= maxOutputRunes, "the answer stays inside the output bound")
	if length > maxOutputRunes {
		checks[len(checks)-1].Detail = "the answer is longer than the output bound"
	}

	reasons := []string{}
	for _, check := range checks {
		if !check.Passed {
			reasons = append(reasons, check.Name+": "+check.Detail)
		}
	}
	return Evaluation{
		Checks:         checks,
		Passed:         len(reasons) == 0,
		FailureReasons: reasons,
	}
}
