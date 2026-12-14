package transcript

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// IsCJK reports whether r is a CJK ideograph, kana, Hangul syllable, CJK
// punctuation mark or a fullwidth form.
//
// The covered ranges are: Han (including the extension blocks and the
// compatibility ideographs), Hiragana, Katakana, Hangul syllables and jamo,
// CJK punctuation (U+3000..U+303F) and fullwidth forms (U+FF00..U+FFEF).
func IsCJK(r rune) bool {
	switch {
	case r >= 0x4E00 && r <= 0x9FFF: // Han
		return true
	case r >= 0x3400 && r <= 0x4DBF: // Han Extension A
		return true
	case r >= 0xF900 && r <= 0xFAFF: // Han compatibility ideographs
		return true
	case r >= 0x20000 && r <= 0x2A6DF: // Han Extension B
		return true
	case r >= 0x2A700 && r <= 0x2EBEF: // Han extensions C..F
		return true
	case r >= 0x2F800 && r <= 0x2FA1F: // Han compatibility supplement
		return true
	case r >= 0x3040 && r <= 0x309F: // Hiragana
		return true
	case r >= 0x30A0 && r <= 0x30FF: // Katakana
		return true
	case r >= 0x31F0 && r <= 0x31FF: // Katakana phonetic extensions
		return true
	case r >= 0xAC00 && r <= 0xD7A3: // Hangul syllables
		return true
	case r >= 0x1100 && r <= 0x11FF: // Hangul jamo
		return true
	case r >= 0x3130 && r <= 0x318F: // Hangul compatibility jamo
		return true
	case r >= 0x3000 && r <= 0x303F: // CJK punctuation
		return true
	case r >= 0xFF00 && r <= 0xFFEF: // fullwidth forms
		return true
	}
	return false
}

// isCJKLetter reports whether r is a CJK letter (ideograph, kana or Hangul).
// Unlike IsCJK it does not cover punctuation and fullwidth forms.
func isCJKLetter(r rune) bool {
	switch {
	case r >= 0x4E00 && r <= 0x9FFF:
		return true
	case r >= 0x3400 && r <= 0x4DBF:
		return true
	case r >= 0xF900 && r <= 0xFAFF:
		return true
	case r >= 0x20000 && r <= 0x2A6DF:
		return true
	case r >= 0x3040 && r <= 0x309F:
		return true
	case r >= 0x30A0 && r <= 0x30FF:
		return true
	case r >= 0x31F0 && r <= 0x31FF:
		return true
	case r >= 0xAC00 && r <= 0xD7A3:
		return true
	case r >= 0x1100 && r <= 0x11FF:
		return true
	case r >= 0x3130 && r <= 0x318F:
		return true
	}
	return false
}

// Assemble concatenates the raw text of segments in order and returns the
// complete raw transcript.
//
// The function is deterministic and pure: it never modifies the segment texts
// nor the input slice, and the same input always yields the same output.
//
// The join rules are:
//  1. segments whose text is empty or only whitespace are skipped;
//  2. between two adjacent segments no space is inserted when the last
//     character of the left text or the first character of the right text is
//     CJK; the only exception is a left text ending with an ASCII sentence
//     terminator (".", "!", "?", ":", ";") followed by a right text starting
//     with an ASCII letter or digit, which is joined with one space;
//  3. when neither side is CJK no space is inserted if the left text ends
//     with whitespace or one of "(", "[", "{", "/", "-", "–", "—", "'", or the
//     right text starts with whitespace or one of ",", ".", ";", ":", "!",
//     "?", ")", "]", "}", "%"; otherwise a single space is inserted.
func Assemble(segments []speech.Segment) string {
	var b strings.Builder
	prev := ""
	for _, s := range segments {
		text := s.Text
		if strings.TrimSpace(text) == "" {
			continue
		}
		if prev != "" && needsSpace(prev, text) {
			b.WriteByte(' ')
		}
		b.WriteString(text)
		prev = text
	}
	return b.String()
}

// needsSpace reports whether a space must be inserted between prev and next.
func needsSpace(prev, next string) bool {
	p := lastRune(prev)
	n := firstRune(next)
	if isASCIISentenceEnd(p) && isASCIIAlnum(n) {
		return true
	}
	if IsCJK(p) || IsCJK(n) {
		return false
	}
	if unicode.IsSpace(p) || strings.ContainsRune("([{/-–—'", p) {
		return false
	}
	if unicode.IsSpace(n) || strings.ContainsRune(",.;:!?)]}%", n) {
		return false
	}
	return true
}

// isASCIISentenceEnd reports whether r is an ASCII sentence terminator.
func isASCIISentenceEnd(r rune) bool {
	return r < 0x80 && strings.ContainsRune(".!?:;", r)
}

// isASCIIAlnum reports whether r is an ASCII letter or digit.
func isASCIIAlnum(r rune) bool {
	return r < 0x80 && (('a' <= r && r <= 'z') || ('A' <= r && r <= 'Z') || ('0' <= r && r <= '9'))
}

// lastRune returns the last rune of s, or utf8.RuneError for an empty string.
func lastRune(s string) rune {
	r, _ := utf8.DecodeLastRuneInString(s)
	return r
}

// firstRune returns the first rune of s, or utf8.RuneError for an empty string.
func firstRune(s string) rune {
	r, _ := utf8.DecodeRuneInString(s)
	return r
}
