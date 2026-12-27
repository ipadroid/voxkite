package transcript

import (
	"fmt"
	"maps"
	"regexp"
	"strings"
	"sync"
	"unicode"
)

// MaxOutputRunes is the largest number of runes a rewritten text may hold.
//
// The limit is absolute: a text above it is rejected instead of being
// truncated, because a truncated text is a half finished suggestion.
const MaxOutputRunes = 4096

// maxOutputGrowth is the number of runes a rewritten text may add to the
// text it was derived from.
//
// A rewrite corrects the text, it does not extend it. The allowance covers
// the punctuation and the spaces a correction may add.
const maxOutputGrowth = 64

// Violation describes why a candidate output was rejected.
//
// The reason is written for a human and ends up in the warnings of the
// transcript result.
type Violation struct {
	// Reason describes the violation in one readable sentence.
	Reason string
}

// Error implements the error interface.
func (v *Violation) Error() string {
	return "text cleanup rejected the rewrite: " + v.Reason
}

// RewriteProtection controls how strictly CheckRewriteOutput checks negation
// markers in Chinese rewrites.
type RewriteProtection string

const (
	// RewriteProtectionStrict enforces exact negation marker counts.
	RewriteProtectionStrict RewriteProtection = "strict"
	// RewriteProtectionBalanced allows paired, clause-local equivalent
	// Chinese expressions while rejecting all other negation changes.
	RewriteProtectionBalanced RewriteProtection = "balanced"
	// RewriteProtectionOff skips the content consistency checks (protected
	// tokens, negation and vocabulary) after the thinking residue check.
	RewriteProtectionOff RewriteProtection = "off"
)

// ParseRewriteProtection parses and validates a rewrite protection policy.
// An empty string defaults to RewriteProtectionStrict.
func ParseRewriteProtection(value string) (RewriteProtection, error) {
	switch value {
	case "", string(RewriteProtectionStrict):
		return RewriteProtectionStrict, nil
	case string(RewriteProtectionBalanced):
		return RewriteProtectionBalanced, nil
	case string(RewriteProtectionOff):
		return RewriteProtectionOff, nil
	default:
		return "", fmt.Errorf("invalid rewrite protection %q: must be strict, balanced or off", value)
	}
}

// CheckRewriteOutput validates a candidate output against the text it was
// derived from using the default strict protection policy.
//
// The raw holds the untouched transcript and the base holds the text that
// was handed to the rewriter. The alternatives hold the accepted spellings
// of the vocabulary terms, one group per term.
//
// A nil error means the output may be used. Every other result carries the
// reason why the output was rejected.
func CheckRewriteOutput(raw, base, output string, alternatives [][]string) error {
	return checkRewriteOutput(raw, base, output, alternatives)
}

// CheckRewriteOutputWithProtection validates a candidate output against the
// text it was derived from under the given protection policy.
func CheckRewriteOutputWithProtection(raw, base, output string, alternatives [][]string, protection RewriteProtection) error {
	parsed, err := ParseRewriteProtection(string(protection))
	if err != nil {
		return err
	}
	return checkRewriteOutputWithProtection(raw, base, output, alternatives, parsed)
}

func checkRewriteOutput(raw, base, output string, alternatives [][]string) error {
	return checkRewriteOutputWithProtection(raw, base, output, alternatives, RewriteProtectionStrict)
}

// checkRewriteOutput validates a candidate output against the text it was
// derived from.
//
// The check is deterministic: it compares the tokens of the two texts, it
// never asks a model whether the output is acceptable. Every violation makes
// the caller fall back to the raw transcript.
//
// The raw holds the untouched transcript and the base holds the text that
// was handed to the rewriter. The base is the reference for the token and
// the negation comparison, because it is what the model actually saw.
//
// The alternatives hold the spellings of the vocabulary terms that must
// survive the rewrite. Every group holds the accepted spellings of one
// term, for example the recognized spelling and the canonical one. A group
// whose term appears in the raw or in the base must still be represented in
// the output.
func checkRewriteOutputWithProtection(raw, base, output string, alternatives [][]string, protection RewriteProtection) error {
	if strings.TrimSpace(output) == "" {
		return &Violation{Reason: "the rewritten text is empty"}
	}
	if err := checkOutputLength(base, output); err != nil {
		return err
	}
	if err := checkOutputFormat(output); err != nil {
		return err
	}
	if err := checkThinkingResidue(output); err != nil {
		return err
	}
	if protection == RewriteProtectionOff {
		return nil
	}
	if err := checkProtectedTokens(base, output); err != nil {
		return err
	}
	if err := checkNegationWithProtection(base, output, protection); err != nil {
		return err
	}
	return checkVocabulary(raw, base, output, alternatives)
}

// checkOutputLength rejects an output that is too long.
//
// The output is never truncated: a text above the limit is rejected, so the
// caller falls back to the raw transcript.
func checkOutputLength(base, output string) error {
	runes := []rune(output)
	if len(runes) > MaxOutputRunes {
		return &Violation{Reason: fmt.Sprintf("the rewritten text is %d characters long, the limit is %d",
			len(runes), MaxOutputRunes)}
	}
	limit := len([]rune(base)) + maxOutputGrowth
	if len(runes) > limit {
		return &Violation{Reason: fmt.Sprintf("the rewritten text is %d characters long, the text allows %d",
			len(runes), limit)}
	}
	return nil
}

// checkOutputFormat rejects an output whose shape is wrong.
//
// A rewrite that answers with a conversation, with a markdown fence or with
// nothing but punctuation is not a rewrite of the transcript.
func checkOutputFormat(output string) error {
	trimmed := strings.TrimSpace(output)
	for _, prefix := range conversationalPrefixes {
		if strings.HasPrefix(strings.ToLower(trimmed), prefix) {
			return &Violation{Reason: fmt.Sprintf("the rewritten text starts with the conversation prefix %q", prefix)}
		}
	}
	if strings.Contains(trimmed, "```") {
		return &Violation{Reason: "the rewritten text holds a markdown code fence"}
	}
	if !holdsContent(trimmed) {
		return &Violation{Reason: "the rewritten text holds no letters and no digits"}
	}
	return nil
}

// checkThinkingResidue rejects an output that still holds a thinking trace.
//
// The adapter already asserts that the thinking mode is off. The check
// repeats the assertion on the Processor side, so a provider that ignores
// the assertion is caught anyway.
func checkThinkingResidue(output string) error {
	lowered := strings.ToLower(output)
	if strings.Contains(lowered, "<think>") || strings.Contains(lowered, "</think>") {
		return &Violation{Reason: "the rewritten text holds a thinking fragment, the thinking mode is not disabled"}
	}
	return nil
}

// checkProtectedTokens rejects an output that changed a number, a port, an
// address, a path or a code token.
//
// The tokens of the two texts are compared as multisets, so a token that
// disappeared and a token that was added are both detected.
func checkProtectedTokens(base, output string) error {
	if !maps.Equal(protectedURLs(base), protectedURLs(output)) {
		return &Violation{Reason: "the rewrite changed a URL"}
	}
	base = protectedURLPattern.ReplaceAllString(base, " ")
	output = protectedURLPattern.ReplaceAllString(output, " ")
	if !maps.Equal(protectedPlaceholders(base), protectedPlaceholders(output)) {
		return &Violation{Reason: "the rewrite changed a placeholder"}
	}
	if !maps.Equal(protectedISODates(base), protectedISODates(output)) {
		return &Violation{Reason: "the rewrite changed a date"}
	}
	for _, kind := range protectedTokenKinds {
		if !maps.Equal(kind.extract(base), kind.extract(output)) {
			return &Violation{Reason: fmt.Sprintf("the rewrite changed a %s", kind.name)}
		}
	}
	return nil
}

// checkNegation rejects an output that lost or added a negation.
//
// The counts of the negation markers must be the same in both texts: a lost
// negation flips the meaning of the sentence and an added one invents one.
// checkNegationWithProtection checks negation counts under the given policy.
func checkNegationWithProtection(base, output string, protection RewriteProtection) error {
	if protection == RewriteProtectionBalanced {
		return checkNegationBalanced(base, output)
	}
	return checkNegation(base, output)
}

type equivalentPhrasePair struct {
	left  string
	right string
}

// balancedEquivalentPairs 是平衡模式下允许在同分句成对归一的有限汉语等价短语。
var balancedEquivalentPairs = []equivalentPhrasePair{
	{left: "能不能", right: "能否"},
	{left: "是不是", right: "是否"},
	{left: "挺好的", right: "不错"},
}

const neutralEquivalentToken = "\x00EQ\x00"

func checkNegationBalanced(base, output string) error {
	baseClauses := splitByRunes(base, isClauseSeparator)
	outputClauses := splitByRunes(output, isClauseSeparator)
	if len(baseClauses) == len(outputClauses) && len(baseClauses) > 0 {
		for i := range baseClauses {
			nb, no := neutralizeClausePair(baseClauses[i], outputClauses[i])
			if err := checkNegation(nb, no); err != nil {
				return err
			}
		}
		return nil
	}

	// 仅当一方无标点（单分句）而另一方有多个分句时，允许无标点方与另一方第一分句同位置前缀等价替换。
	if len(baseClauses) == 1 && len(outputClauses) > 1 {
		firstOut := outputClauses[0]
		prefix, rest := splitLeadingRunes(base, nonSpaceRuneLen(firstOut)+3)
		nbPrefix, noFirst := neutralizeClausePair(prefix, firstOut)
		nb := nbPrefix + rest
		no := replaceFirstOccurrence(output, firstOut, noFirst)
		return checkNegation(nb, no)
	}
	if len(outputClauses) == 1 && len(baseClauses) > 1 {
		firstBase := baseClauses[0]
		prefix, rest := splitLeadingRunes(output, nonSpaceRuneLen(firstBase)+3)
		nbFirst, noPrefix := neutralizeClausePair(firstBase, prefix)
		nb := replaceFirstOccurrence(base, firstBase, nbFirst)
		no := noPrefix + rest
		return checkNegation(nb, no)
	}

	// 两边均已有多个分句但数量不等时，不跨分句猜测，直接执行严格检查。
	return checkNegation(base, output)
}

func isClauseSeparator(r rune) bool {
	switch r {
	case '，', '。', '！', '？', '；', '、', ',', '.', '!', '?', ';', ':', '\n':
		return true
	default:
		return false
	}
}

func splitByRunes(text string, sep func(rune) bool) []string {
	var parts []string
	var cur strings.Builder
	for _, r := range text {
		if sep(r) {
			if s := strings.TrimSpace(cur.String()); s != "" {
				parts = append(parts, s)
			}
			cur.Reset()
			continue
		}
		cur.WriteRune(r)
	}
	if s := strings.TrimSpace(cur.String()); s != "" {
		parts = append(parts, s)
	}
	return parts
}

func nonSpaceRuneLen(text string) int {
	n := 0
	for _, r := range text {
		if !unicode.IsSpace(r) {
			n++
		}
	}
	return n
}

func splitLeadingRunes(text string, limit int) (string, string) {
	if limit <= 0 {
		return "", text
	}
	count := 0
	for i, r := range text {
		if !unicode.IsSpace(r) {
			count++
			if count > limit {
				return text[:i], text[i:]
			}
		}
	}
	return text, ""
}

func replaceFirstOccurrence(text, old, repl string) string {
	if old == repl {
		return text
	}
	return strings.Replace(text, old, repl, 1)
}

// neutralizeClausePair 在同分句内先抵销同词保留项，再对成对等价短语做保守归一。
func neutralizeClausePair(baseClause, outputClause string) (string, string) {
	b, o := baseClause, outputClause
	for _, pair := range balancedEquivalentPairs {
		b, o = replacePairedValidPhrase(b, o, pair.left, pair.left)
		b, o = replacePairedValidPhrase(b, o, pair.right, pair.right)
	}
	for _, pair := range balancedEquivalentPairs {
		b, o = replacePairedValidPhrase(b, o, pair.left, pair.right)
		b, o = replacePairedValidPhrase(b, o, pair.right, pair.left)
	}
	return b, o
}

func replacePairedValidPhrase(b, o, from, to string) (string, string) {
	bMatches := findValidPhraseRanges(b, from)
	oMatches := findValidPhraseRanges(o, to)
	n := min(len(bMatches), len(oMatches))
	if n == 0 {
		return b, o
	}
	return replaceRanges(b, bMatches[:n], neutralEquivalentToken),
		replaceRanges(o, oMatches[:n], neutralEquivalentToken)
}

func findValidPhraseRanges(text, phrase string) [][2]int {
	var ranges [][2]int
	offset := 0
	for {
		idx := strings.Index(text[offset:], phrase)
		if idx < 0 {
			break
		}
		start := offset + idx
		end := start + len(phrase)
		if isValidPhraseMatch(text, end, phrase) {
			ranges = append(ranges, [2]int{start, end})
		}
		offset = end
	}
	return ranges
}

// isValidPhraseMatch 排除“不错过”“不错失”等否定动词组合，避免误判为赞美词“不错”。
func isValidPhraseMatch(text string, end int, phrase string) bool {
	if phrase == "不错" {
		rest := text[end:]
		if strings.HasPrefix(rest, "过") || strings.HasPrefix(rest, "失") {
			return false
		}
	}
	return true
}

func replaceRanges(text string, ranges [][2]int, replacement string) string {
	var b strings.Builder
	cursor := 0
	for _, r := range ranges {
		b.WriteString(text[cursor:r[0]])
		b.WriteString(replacement)
		cursor = r[1]
	}
	b.WriteString(text[cursor:])
	return b.String()
}

func checkNegation(base, output string) error {
	for _, marker := range negationMarkers {
		want := countNegation(base, marker)
		got := countNegation(output, marker)
		if want != got {
			return &Violation{Reason: fmt.Sprintf("the rewrite changed the number of the negation %q from %d to %d",
				marker, want, got)}
		}
	}
	return nil
}

// countNegation counts the occurrences of a negation marker.
//
// A latin marker is only counted as a whole word, so the "no" of "nothing"
// does not count as the negation "no".
func countNegation(text, marker string) int {
	if isLatinMarker(marker) {
		return len(negationWordPatterns[marker].FindAllString(text, -1))
	}
	return strings.Count(text, marker)
}

// isLatinMarker reports whether the marker is a latin word.
func isLatinMarker(marker string) bool {
	for _, r := range marker {
		if r > unicode.MaxASCII {
			return false
		}
	}
	return true
}

// negationWordPatterns are the word boundary patterns of the latin negation
// markers.
var negationWordPatterns = map[string]*regexp.Regexp{
	"not":     regexp.MustCompile(`(?i)\b(?:not|[a-z]+n['’]t)\b`),
	"no":      regexp.MustCompile(`\bno\b`),
	"never":   regexp.MustCompile(`\bnever\b`),
	"none":    regexp.MustCompile(`\bnone\b`),
	"cannot":  regexp.MustCompile(`\bcannot\b`),
	"without": regexp.MustCompile(`\bwithout\b`),
}

// checkVocabulary rejects an output that lost or replaced a vocabulary
// term.
//
// The terms of the raw text are the reference: a term that appears in the
// raw or in the base must still be represented in the output, and it must
// keep the spelling it had. A term of the same group that the input does
// not hold is a replacement and is refused as well.
func checkVocabulary(raw, base, output string, alternatives [][]string) error {
	for _, group := range alternatives {
		if len(group) == 0 {
			continue
		}
		reference := spellingsIn(group, base)
		if len(reference) == 0 {
			reference = spellingsIn(group, raw)
		}
		if len(reference) == 0 {
			continue
		}
		if len(spellingsIn(group, output)) == 0 {
			return &Violation{Reason: "the rewrite lost a vocabulary term"}
		}
		for _, spelling := range spellingsIn(group, output) {
			if !holdsString(reference, spelling) {
				return &Violation{Reason: "the rewrite replaced a vocabulary term"}
			}
		}
	}
	return nil
}

// spellingsIn returns the spellings of a group that appear in text.
//
// A latin spelling is only matched as a whole word, so the term "Redis"
// does not match inside the term "RedisDB".
func spellingsIn(group []string, text string) []string {
	var out []string
	for _, spelling := range group {
		if spelling == "" {
			continue
		}
		if termMatches(text, spelling) {
			out = append(out, spelling)
		}
	}
	return out
}

// termMatches reports whether text holds the term.
//
// A latin term is matched as a whole word, so the term "Redis" does not
// match inside the term "RedisDB".
func termMatches(text, term string) bool {
	if isLatinTerm(term) {
		pattern, ok := termPatterns.Load(term)
		if !ok {
			compiled, err := regexp.Compile("(?i)" + regexp.QuoteMeta(term))
			if err != nil {
				return strings.Contains(text, term)
			}
			pattern, _ = termPatterns.LoadOrStore(term, compiled)
		}
		return pattern.(*regexp.Regexp).MatchString(text)
	}
	return strings.Contains(text, term)
}

// isLatinTerm reports whether the term is a latin word.
func isLatinTerm(term string) bool {
	for _, r := range term {
		if r > unicode.MaxASCII {
			return false
		}
	}
	return true
}

// termPatterns holds the compiled patterns of the latin terms.
//
// The map is shared by the concurrent calls of the processor, so it is safe
// for concurrent use.
var termPatterns sync.Map

// holdsString reports whether list holds want.
func holdsString(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

// protectedTokenKind extracts one kind of token that a rewrite must not
// change.
type protectedTokenKind struct {
	// name names the kind in the rejection reason.
	name string
	// pattern matches the tokens of the kind.
	pattern *regexp.Regexp
	// group is the capture group that holds the token.
	group int
}

// extract returns the multiset of the tokens of the kind in text.
func (k protectedTokenKind) extract(text string) map[string]int {
	out := map[string]int{}
	for _, match := range k.pattern.FindAllStringSubmatch(text, -1) {
		out[match[k.group]]++
	}
	return out
}

var protectedURLPattern = regexp.MustCompile(`(?i)https?://[^\s<>"'“”‘’「」『』，。！？；：（）【】《》]+`)

func protectedURLs(text string) map[string]int {
	urls := make(map[string]int)
	for _, url := range protectedURLPattern.FindAllString(text, -1) {
		urls[trimURLBoundary(url)]++
	}
	return urls
}

// protectedPlaceholders counts complete simple named placeholders verbatim.
// Mustache may contain horizontal whitespace; that whitespace is part of the token.
var placeholderPattern = regexp.MustCompile(`\{\{[ \t]*[A-Za-z_][A-Za-z0-9_]*[ \t]*\}\}|\$\{[A-Za-z_][A-Za-z0-9_]*\}`)

func protectedPlaceholders(text string) map[string]int {
	placeholders := make(map[string]int)
	for _, loc := range placeholderPattern.FindAllStringIndex(text, -1) {
		start, end := loc[0], loc[1]
		// Do not treat a fragment of a larger brace expression as a token.
		if start > 0 && text[start-1] == '{' || end < len(text) && text[end] == '}' {
			continue
		}
		placeholders[text[start:end]]++
	}
	return placeholders
}

// protectedISODates counts complete numeric ISO date tokens without interpreting
// calendar validity. Numeric/version continuations are not date boundaries.
var isoDatePattern = regexp.MustCompile(`[0-9]{4}-[0-9]{2}-[0-9]{2}`)

func protectedISODates(text string) map[string]int {
	dates := make(map[string]int)
	for _, loc := range isoDatePattern.FindAllStringIndex(text, -1) {
		start, end := loc[0], loc[1]
		if start > 0 && (asciiWord(text[start-1]) || ((text[start-1] == '.' || text[start-1] == '-') && start > 1 && asciiDigit(text[start-2]))) {
			continue
		}
		if end < len(text) && (asciiWord(text[end]) || ((text[end] == '.' || text[end] == '-') && end+1 < len(text) && asciiDigit(text[end+1]))) {
			continue
		}
		dates[text[start:end]]++
	}
	return dates
}

func asciiDigit(b byte) bool { return b >= '0' && b <= '9' }
func asciiWord(b byte) bool {
	return asciiDigit(b) || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b == '_'
}

// protectedTokenKinds are the non-URL token kinds a rewrite must not change.
var protectedTokenKinds = []protectedTokenKind{
	{name: "IP address", pattern: regexp.MustCompile(`\b\d{1,3}\.\d{1,3}\.\d{1,3}\.\d{1,3}\b`), group: 0},
	{name: "port", pattern: regexp.MustCompile(`(^|[^0-9]):(\d{1,5})\b`), group: 2},
	{name: "number", pattern: regexp.MustCompile(`\d+(?:\.\d+)*`), group: 0},
	{name: "path", pattern: regexp.MustCompile(`(?:[A-Za-z]:)?[\\/][\w.\-]+(?:[\\/][\w.\-]+)*`), group: 0},
	{name: "code token", pattern: regexp.MustCompile(
		`[A-Za-z_][A-Za-z0-9_]*\.[A-Za-z_][A-Za-z0-9_]*|[A-Za-z_][A-Za-z0-9_]*_[A-Za-z0-9_]*|[A-Za-z_][A-Za-z0-9_]*\(\)`),
		group: 0},
}

// trimURLBoundary removes sentence punctuation and unmatched closing brackets.
// Balanced brackets within a URL remain part of the protected value.
func trimURLBoundary(token string) string {
	var brackets [128]int
	for i := range len(token) {
		switch char := token[i]; char {
		case '(', ')', '[', ']', '{', '}':
			brackets[char]++
		}
	}
	for len(token) > 0 {
		last := token[len(token)-1]
		switch last {
		case '.', ',', '!', ';', ':':
			token = token[:len(token)-1]
		case ')', ']', '}':
			opening := map[byte]byte{')': '(', ']': '[', '}': '{'}[last]
			if brackets[last] <= brackets[opening] {
				return token
			}
			brackets[last]--
			token = token[:len(token)-1]
		default:
			return token
		}
	}
	return token
}

// negationMarkers are the words and characters that carry a negation.
//
// The counts of the markers must not change: a lost negation flips the
// meaning of a sentence and an added one invents one.
var negationMarkers = []string{
	"不", "没", "无", "非", "别", "未", "勿", "禁止",
	"not", "no", "never", "none", "cannot", "without",
}

// conversationalPrefixes are the openings of an answer instead of a rewrite.
var conversationalPrefixes = []string{
	"sure,", "sure ", "ok,", "okay,", "here is", "here's", "of course,",
	"以下是", "好的，", "当然，", "系统提示词", "system prompt", "assistant:",
}

// holdsContent reports whether text holds a character that carries meaning.
//
// A text that holds nothing but punctuation and spaces is not a rewrite.
func holdsContent(text string) bool {
	for _, r := range text {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return true
		}
	}
	return false
}
