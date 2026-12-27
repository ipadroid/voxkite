package rewrite

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// URLs can contain non-Latin text, and inline code can include spaces.
var captionLiteral = regexp.MustCompile("(?i)https?://[^\\s<>，。！？；、]+|`[^`\n]*`")

// ProjectPunctuation inserts sentence marks from a model suggestion into the
// original caption. No source bytes are rewritten. Any content mismatch rejects
// the whole suggestion, so an insertion cannot drift to a different word.
func ProjectPunctuation(source, suggestion string) (string, bool) {
	if !utf8.ValidString(source) || !utf8.ValidString(suggestion) ||
		utf8.RuneCountInString(source) > speech.MaxPunctuationRunes || len(suggestion) > 16*speech.MaxPunctuationRunes {
		return source, false
	}
	const marks = "，。？！、；：,.?!;:"
	src := []rune(source)
	positions := make([]int, 0, len(src))
	hasWord := false
	for i, c := range src {
		hasWord = hasWord || captionWord(c)
		if !unicode.IsSpace(c) && !strings.ContainsRune(marks, c) {
			positions = append(positions, i)
		}
	}
	if !hasWord {
		return source, false
	}
	// Marks belong to gaps between aligned content runes. A gap in the
	// proposal may include spaces inserted by the tokenizer or duplicate marks.
	additions := make([]rune, len(positions))
	matched := 0
	for _, c := range suggestion {
		if unicode.IsSpace(c) {
			continue
		}
		if strings.ContainsRune(marks, c) {
			if matched > 0 && additions[matched-1] == 0 {
				additions[matched-1] = c
			}
			continue
		}
		if matched >= len(positions) || src[positions[matched]] != c {
			return source, false
		}
		matched++
	}
	if matched != len(positions) {
		return source, false
	}
	// Translate byte ranges once and exclude interior gaps. A sentence
	// boundary after a URL can still take a mark.
	protected := make([]bool, len(src))
	cursor, runes := 0, 0
	for _, span := range captionLiteral.FindAllStringIndex(source, -1) {
		a := runes + utf8.RuneCountInString(source[cursor:span[0]])
		b := a + utf8.RuneCountInString(source[span[0]:span[1]])
		for j := a; j+1 < b; j++ {
			protected[j] = true
		}
		cursor, runes = span[1], b
	}
	var out strings.Builder
	from := 0
	for i, at := range positions {
		if additions[i] == 0 || protected[at] || !captionWord(src[at]) {
			continue
		}
		end := len(src)
		if i+1 < len(positions) {
			end = positions[i+1]
			// Preserve paths, identifiers, decimal numbers and English words.
			insideASCII := src[at] < utf8.RuneSelf && src[end] < utf8.RuneSelf
			insideNumber := unicode.IsDigit(src[at]) && unicode.IsDigit(src[end])
			if !captionWord(src[end]) || (at+1 == end && (insideASCII || insideNumber)) {
				continue
			}
		}
		// Existing punctuation always wins, even if the model chose a different mark.
		if strings.TrimSpace(string(src[at+1:end])) != "" {
			continue
		}
		out.WriteString(string(src[from : at+1]))
		out.WriteRune(additions[i])
		from = at + 1
	}
	if from == 0 {
		return source, true
	}
	out.WriteString(string(src[from:]))
	return out.String(), true
}

func captionWord(c rune) bool { return unicode.IsLetter(c) || unicode.IsNumber(c) }
