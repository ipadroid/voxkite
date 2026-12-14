package pipeline

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ipadroid/voxkite/pkg/speech"
)

const synthesisSentenceEnd = "。！？.!?"

// SplitSynthesisText splits text by byte limits, preferring paragraphs, sentences,
// whitespace, then adjacent Han characters. Common abbreviations and URLs are
// protected; this is not a general linguistic sentence tokenizer.
func SplitSynthesisText(text string, maxInputBytes, maxChunkBytes int) ([]string, error) {
	invalid := func() ([]string, error) {
		return nil, speech.NewError(speech.CodeInvalidArgument, "invalid synthesis text or limits")
	}
	if maxInputBytes <= 0 || maxChunkBytes <= 0 || maxChunkBytes > maxInputBytes || len(text) > maxInputBytes || !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
		return invalid()
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return invalid()
	}
	var chunks []string
	for len(text) > 0 {
		if len(text) <= maxChunkBytes {
			chunks = append(chunks, text)
			break
		}
		paragraph, sentence, word, han := 0, 0, 0, 0
		tokenStart := 0
		inURL := false
		var prev rune
		for i, r := range text {
			if i > maxChunkBytes {
				break
			}
			end := i + utf8.RuneLen(r)
			if unicode.IsSpace(r) {
				if !unicode.IsSpace(prev) {
					word = i
					if synthesisParagraphBreak(text[i:]) {
						paragraph = i
					}
				}
				tokenStart = end
			} else {
				if i == tokenStart {
					inURL = synthesisURL(text[i:])
				}
				if !inURL {
					if unicode.Is(unicode.Han, prev) && unicode.Is(unicode.Han, r) {
						han = i
					}
					if end <= maxChunkBytes && strings.ContainsRune(synthesisSentenceEnd, r) &&
						synthesisSentenceBoundary(text[tokenStart:end], text[end:], r) {
						sentence = end
					}
				}
			}
			prev = r
		}
		cut := paragraph
		if cut == 0 {
			cut = sentence
		}
		if cut == 0 {
			cut = word
		}
		if cut == 0 {
			cut = han
		}
		if cut == 0 {
			return invalid()
		}
		chunk := strings.TrimSpace(text[:cut])
		if chunk == "" {
			return invalid()
		}
		chunks = append(chunks, chunk)
		text = strings.TrimSpace(text[cut:])
	}
	return chunks, nil
}

func synthesisParagraphBreak(text string) bool {
	newline := false
	for _, r := range text {
		if !unicode.IsSpace(r) {
			return false
		}
		if r == '\n' {
			if newline {
				return true
			}
			newline = true
		}
	}
	return false
}

func synthesisURL(text string) bool {
	const http, https = "http://", "https://"
	return len(text) >= len(http) && strings.EqualFold(text[:len(http)], http) ||
		len(text) >= len(https) && strings.EqualFold(text[:len(https)], https)
}

func synthesisSentenceBoundary(prefix, suffix string, mark rune) bool {
	next, _ := utf8.DecodeRuneInString(suffix)
	if strings.ContainsRune(synthesisSentenceEnd, next) {
		return false
	}
	if mark != '.' {
		return true
	}
	// Keep decimals and dotted words intact, and allow a Latin sentence to end
	// directly before Han text.
	if unicode.IsDigit(next) || unicode.IsLetter(next) && !unicode.Is(unicode.Han, next) {
		return false
	}
	if len(prefix) <= len("prof.") {
		switch strings.ToLower(prefix) {
		case "dr.", "mr.", "mrs.", "ms.", "prof.", "sr.", "jr.", "e.g.", "i.e.", "u.s.", "u.k.", "a.m.", "p.m.":
			return false
		}
	}
	return true
}
