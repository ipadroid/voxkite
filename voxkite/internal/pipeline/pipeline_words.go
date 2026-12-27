package pipeline

import (
	"math"
	"strings"

	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// maxAggregatedWordBytes bounds the word timeline retained by one session.
// It mirrors the logical transcript limit enforced by the session actor.
const maxAggregatedWordBytes = 8 << 20

// appendWordsLocked appends one committed segment's words to the session
// timeline. The caller holds e.mu. An overflow is recorded and fails the
// session at finalization instead of silently dropping words.
func (e *engine) appendWordsLocked(words []speech.Word) {
	if !e.cfg.WordTimestamps || e.wordOverflow || len(words) == 0 {
		return
	}
	if len(words) > speech.MaxTimedWords-len(e.committedWords) {
		e.wordOverflow = true
		return
	}
	bytes := 0
	for _, word := range words {
		bytes += len(word.Word) + 16
	}
	if bytes > maxAggregatedWordBytes-e.committedWordBytes {
		e.wordOverflow = true
		return
	}
	e.committedWords = append(e.committedWords, words...)
	e.committedWordBytes += bytes
}

// validateWordRequest rejects modes that cannot carry the offline raw English
// word timeline. The model capability is checked by the runtime that owns the
// provider.
func validateWordRequest(cfg speech.SessionConfig) error {
	if !cfg.WordTimestamps {
		return nil
	}
	mode := cfg.Mode
	if mode == "" {
		mode = speech.ModeRaw
	}
	purpose := cfg.Purpose
	if purpose == "" {
		purpose = speech.PurposeGeneral
	}
	if mode != speech.ModeRaw || purpose != speech.PurposeGeneral {
		return speech.NewError(speech.CodeUnsupported,
			"pipeline: word timestamps require mode=raw and purpose=general")
	}
	if cfg.Streaming == speech.StreamingTrue {
		return speech.NewError(speech.CodeUnsupported,
			"pipeline: word timestamps require offline decoding")
	}
	return nil
}

// validateWordSequence checks that the words of one segment are well formed,
// have a strictly positive duration, stay ordered and do not overlap the
// preceding word end. hasPrev reports whether prevEnd is the end of a word
// committed before this segment.
func validateWordSequence(prevEnd float64, hasPrev bool, words []speech.Word) error {
	for _, word := range words {
		if word.Word == "" ||
			math.IsNaN(word.Start) || math.IsInf(word.Start, 0) ||
			math.IsNaN(word.End) || math.IsInf(word.End, 0) {
			return speech.NewError(speech.CodeUnsupported,
				"pipeline: the word timestamps are invalid")
		}
		if word.Start < 0 || word.End <= word.Start {
			return speech.NewError(speech.CodeUnsupported,
				"pipeline: the word timestamps are invalid")
		}
		if hasPrev && word.Start < prevEnd {
			return speech.NewError(speech.CodeUnsupported,
				"pipeline: the word timestamps overlap")
		}
		prevEnd = word.End
		hasPrev = true
	}
	return nil
}

// validateNextWordsLocked checks a segment's words against the last word
// already committed. The caller holds e.mu.
func (e *engine) validateNextWordsLocked(words []speech.Word) error {
	if !e.cfg.WordTimestamps {
		return nil
	}
	hasPrev := len(e.committedWords) > 0
	prevEnd := math.Inf(-1)
	if hasPrev {
		prevEnd = e.committedWords[len(e.committedWords)-1].End
	}
	return validateWordSequence(prevEnd, hasPrev, words)
}

// validateDecodedWords checks the word timeline of one decoded segment. A
// requested timeline that is absent, malformed or inconsistent with the
// segment is refused instead of being filled with derived times.
func validateDecodedWords(buf speech.AudioBuffer, res asr.SegmentResult) error {
	hasText := strings.TrimSpace(res.Text) != ""
	if res.Words == nil {
		if !hasText {
			return nil
		}
		return speech.NewError(speech.CodeUnsupported,
			"pipeline: the model returned no word timestamps")
	}
	words := res.Words.Words
	if len(words) == 0 {
		if !hasText {
			return nil
		}
		return speech.NewError(speech.CodeUnsupported,
			"pipeline: the model returned no word timestamps")
	}
	if len(words) > speech.MaxTimedWords {
		return speech.NewError(speech.CodeResourceExhausted,
			"pipeline: ASR result limit exceeded")
	}
	rate := float64(buf.Format.SampleRate)
	if rate <= 0 {
		return speech.NewError(speech.CodeUnsupported,
			"pipeline: the audio sample rate is missing")
	}
	if err := validateWordSequence(math.Inf(-1), false, words); err != nil {
		return err
	}
	segStart := float64(buf.StartSample) / rate
	segEnd := float64(buf.StartSample+int64(len(buf.Samples))) / rate
	const epsilon = 1e-6
	for _, word := range words {
		if word.Start < segStart-epsilon || word.End > segEnd+epsilon {
			return speech.NewError(speech.CodeUnsupported,
				"pipeline: the word timestamps are outside the segment")
		}
	}
	return nil
}
