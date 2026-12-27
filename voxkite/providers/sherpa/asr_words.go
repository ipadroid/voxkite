package sherpa

import (
	"math"
	"strings"
	"unicode"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// maxWordBoundaryOverlapSamples is the one-sample boundary tolerance accepted
// when two independently rounded word boundaries overlap. Larger overlaps are
// significant timestamp errors and refuse the result.
const maxWordBoundaryOverlapSamples = 1

type wordSpan struct {
	text        string
	startSample int64
	endSample   int64
}

// buildParakeetWords groups sentence-piece tokens into words on the original
// audio timeline. Token timestamps are relative to the decoded segment; every
// word start and end is rounded to the nearest sample of the original audio,
// clamped to the segment bounds and required to have a positive duration
// without significant overlap.
func buildParakeetWords(tokens []string, timestamps, durations []float32, startSample, endSample int64, sampleRate int) ([]speech.Word, error) {
	if sampleRate <= 0 || startSample < 0 || endSample < startSample {
		return nil, speech.NewError(speech.CodeUnsupported,
			"sherpa: the word timestamps have invalid segment bounds")
	}
	if len(tokens) != len(timestamps) || len(tokens) != len(durations) {
		return nil, speech.NewError(speech.CodeUnsupported,
			"sherpa: the word timestamps have inconsistent arrays")
	}
	for i := range tokens {
		ts := float64(timestamps[i])
		dur := float64(durations[i])
		if math.IsNaN(ts) || math.IsInf(ts, 0) || ts < 0 {
			return nil, speech.NewError(speech.CodeUnsupported,
				"sherpa: the token timestamps are invalid")
		}
		if math.IsNaN(dur) || math.IsInf(dur, 0) || dur < 0 {
			return nil, speech.NewError(speech.CodeUnsupported,
				"sherpa: the token durations are invalid")
		}
		if i > 0 && ts < float64(timestamps[i-1]) {
			return nil, speech.NewError(speech.CodeUnsupported,
				"sherpa: the token timestamps are out of order")
		}
	}

	rate := float64(sampleRate)
	spans := make([]wordSpan, 0, len(tokens))
	var (
		current       strings.Builder
		curStart      float64
		curEnd        float64
		active        bool
		lastEndSample int64
		hasLast       bool
	)
	flush := func() error {
		if !active {
			return nil
		}
		text := trimWordPunctuation(current.String())
		startRel, endRel := curStart, curEnd
		current.Reset()
		active = false
		if text == "" {
			return nil
		}
		start := startSample + int64(math.Round(startRel*rate))
		end := startSample + int64(math.Round(endRel*rate))
		if start < startSample {
			start = startSample
		}
		if end > endSample {
			end = endSample
		}
		if start > endSample {
			start = endSample
		}
		if end < startSample {
			end = startSample
		}
		if end <= start {
			return speech.NewError(speech.CodeUnsupported,
				"sherpa: the word timestamps have a non-positive duration")
		}
		if hasLast && start < lastEndSample {
			overlap := lastEndSample - start
			if overlap > maxWordBoundaryOverlapSamples {
				return speech.NewError(speech.CodeUnsupported,
					"sherpa: the word timestamps overlap")
			}
			prev := &spans[len(spans)-1]
			if start <= prev.startSample {
				return speech.NewError(speech.CodeUnsupported,
					"sherpa: the word timestamps have a non-positive duration")
			}
			prev.endSample = start
			lastEndSample = start
		}
		if len(spans) >= speech.MaxTimedWords {
			return speech.NewError(speech.CodeResourceExhausted,
				"sherpa: the word timestamp limit was exceeded")
		}
		spans = append(spans, wordSpan{text: text, startSample: start, endSample: end})
		lastEndSample = end
		hasLast = true
		return nil
	}

	for i, token := range tokens {
		content, leading := splitTokenSpace(token)
		if content == "" {
			// A standalone whitespace token is a word boundary too.
			if leading {
				if err := flush(); err != nil {
					return nil, err
				}
			}
			continue
		}
		ts := float64(timestamps[i])
		end := ts + float64(durations[i])
		if !containsWordRune(content) {
			if leading {
				if err := flush(); err != nil {
					return nil, err
				}
				continue
			}
			if active && isConnectorToken(content) {
				current.WriteString(content)
				curEnd = end
			}
			continue
		}
		if leading || !active {
			if err := flush(); err != nil {
				return nil, err
			}
			current.Reset()
			current.WriteString(content)
			curStart, curEnd, active = ts, end, true
			continue
		}
		current.WriteString(content)
		curEnd = end
	}
	if err := flush(); err != nil {
		return nil, err
	}
	words := make([]speech.Word, len(spans))
	for i, span := range spans {
		words[i] = speech.Word{
			Word:  span.text,
			Start: float64(span.startSample) / rate,
			End:   float64(span.endSample) / rate,
		}
	}
	return words, nil
}

// splitTokenSpace removes the token whitespace and reports whether the token
// began with a space, which marks a word boundary in the sentence-piece
// output of Parakeet.
func splitTokenSpace(token string) (content string, leading bool) {
	trimmedLeft := strings.TrimLeftFunc(token, unicode.IsSpace)
	leading = len(trimmedLeft) != len(token)
	return strings.TrimFunc(token, unicode.IsSpace), leading
}

// containsWordRune reports whether the token carries a letter or digit.
func containsWordRune(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

// isConnectorToken reports whether a punctuation-only token joins pieces of
// one word, such as the apostrophe between "Don" and "t".
func isConnectorToken(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		switch r {
		case '\'', '’', '\u2010', '\u2011', '-':
		default:
			return false
		}
	}
	return true
}

// trimWordPunctuation strips surrounding punctuation while preserving the
// punctuation inside a word such as an apostrophe or hyphen.
func trimWordPunctuation(s string) string {
	return strings.TrimFunc(s, func(r rune) bool {
		return unicode.IsPunct(r) || unicode.IsSymbol(r) || unicode.IsSpace(r)
	})
}
