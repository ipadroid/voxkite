package sherpa

import (
	"context"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func textError(ctx context.Context) error {
	if ctx.Err() != nil {
		return speech.NewError(speech.CodeCanceled, "sherpa: text conversion canceled")
	}
	return speech.NewError(speech.CodeInvalidArgument, "sherpa: text cannot be converted to model tokens")
}

func englishRune(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9'
}

func (l *kokoroLexicon) englishTokens(ctx context.Context, word string) ([]string, bool) {
	for i, r := range word {
		if r == '\'' && (i == 0 || i+1 >= len(word) || !englishRune(rune(word[i-1])) || !englishRune(rune(word[i+1]))) {
			return nil, false
		}
	}
	if v, ok := l.lookup(word); ok {
		return v, true
	}
	// Keep dictionary pronunciations first. For a letter-prefixed version
	// such as V3, pronounce the prefix and each trailing digit independently.
	prefix := strings.TrimRight(word, "0123456789")
	if prefix != "" && len(prefix) < len(word) && !strings.ContainsAny(prefix, "0123456789-'") && l.hasToken(" ") {
		result, ok := l.lookup(prefix)
		if !ok {
			return nil, false
		}
		digits := [...]string{"zero", "one", "two", "three", "four", "five", "six", "seven", "eight", "nine"}
		for _, digit := range word[len(prefix):] {
			if ctx.Err() != nil {
				return nil, false
			}
			phones, ok := l.lookup(digits[digit-'0'])
			if !ok {
				return nil, false
			}
			result = append(result, " ")
			result = append(result, phones...)
		}
		return result, true
	}
	if !strings.Contains(word, "-") {
		return nil, false
	}
	var result []string
	for _, part := range strings.Split(word, "-") {
		if ctx.Err() != nil || part == "" {
			return nil, false
		}
		v, ok := l.lookup(part)
		if !ok {
			return nil, false
		}
		result = append(result, v...)
	}
	return result, true
}

func (l *kokoroLexicon) hanTokens(ctx context.Context, run []rune) ([]string, bool) {
	next := make([]int, len(run)+1)
	for i := range next {
		next[i] = -1
	}
	next[len(run)] = len(run)
	for i := len(run) - 1; i >= 0; i-- {
		if ctx.Err() != nil {
			return nil, false
		}
		limit := l.maxHanRunes
		if limit > len(run)-i {
			limit = len(run) - i
		}
		for n := limit; n > 0; n-- {
			if ctx.Err() != nil {
				return nil, false
			}
			if next[i+n] < 0 {
				continue
			}
			if _, ok := l.lookup(string(run[i : i+n])); ok {
				next[i] = i + n
				break
			}
		}
	}
	if next[0] < 0 {
		return nil, false
	}
	var result []string
	for i := 0; i < len(run); i = next[i] {
		if ctx.Err() != nil {
			return nil, false
		}
		v, ok := l.lookup(string(run[i:next[i]]))
		if !ok {
			return nil, false
		}
		result = append(result, v...)
	}
	return result, true
}

func punctuation(r rune) string {
	switch r {
	case ',', '，', '、', ':', '：':
		return ","
	case ';', '；':
		return ";"
	case '.', '。':
		return "."
	case '!', '！':
		return "!"
	case '?', '？':
		return "?"
	case '…':
		return "..."
	}
	return ""
}

func (l *kokoroLexicon) phonemeTokens(ctx context.Context, text string) ([]string, error) {
	if ctx.Err() != nil || !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
		return nil, textError(ctx)
	}
	// Normalize typographic apostrophes only for pronunciation. The
	// existing word-boundary checks still reject isolated quotes.
	run := []rune(strings.ReplaceAll(text, "’", "'"))
	var result []string
	spoken := false
	pendingSpace := false
	for i := 0; i < len(run); {
		if ctx.Err() != nil {
			return nil, textError(ctx)
		}
		r := run[i]
		if unicode.IsSpace(r) {
			if len(result) > 0 {
				pendingSpace = true
			}
			i++
			continue
		}
		if pendingSpace {
			if !l.hasToken(" ") {
				return nil, textError(ctx)
			}
			result = append(result, " ")
			pendingSpace = false
		}
		var tokens []string
		var ok bool
		switch {
		case englishRune(r):
			j := i + 1
			for j < len(run) && (englishRune(run[j]) || run[j] == '\'' || run[j] == '-') {
				if ctx.Err() != nil {
					return nil, textError(ctx)
				}
				j++
			}
			tokens, ok = l.englishTokens(ctx, string(run[i:j]))
			i = j
			spoken = true
		case unicode.Is(unicode.Han, r):
			j := i + 1
			for j < len(run) && unicode.Is(unicode.Han, run[j]) {
				if ctx.Err() != nil {
					return nil, textError(ctx)
				}
				j++
			}
			tokens, ok = l.hanTokens(ctx, run[i:j])
			i = j
			spoken = true
		default:
			p := punctuation(r)
			i++
			ok = p != ""
			for _, c := range p {
				token := string(c)
				if !l.hasToken(token) {
					ok = false
					break
				}
				tokens = append(tokens, token)
			}
		}
		if !ok {
			return nil, textError(ctx)
		}
		result = append(result, tokens...)
	}
	if ctx.Err() != nil || !spoken {
		return nil, textError(ctx)
	}
	return result, nil
}
