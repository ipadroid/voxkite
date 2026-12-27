package client

import (
	"context"
	"encoding/json"
	"math"
	"strings"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// Align maps a fixed English article to the timeline of one transcription.
// The article is sent to the local alignment endpoint and never becomes a
// model prompt. The request is rejected unless it uses raw mode and the
// general purpose.
func (c *Client) Align(ctx context.Context, in speech.TranscribeRequest, text string) (speech.Alignment, error) {
	var zero speech.Alignment
	ctx, cancel := c.requestContext(ctx)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	if in.Audio == nil || strings.TrimSpace(in.Model) == "" || len(in.Model) > 4096 || len(in.Language) > 4096 {
		return zero, speech.NewError(speech.CodeInvalidArgument, "invalid alignment request")
	}
	mode := in.Mode
	if mode == "" {
		mode = speech.ModeRaw
	}
	purpose := in.Purpose
	if purpose == "" {
		purpose = speech.PurposeGeneral
	}
	if mode != speech.ModeRaw || purpose != speech.PurposeGeneral {
		return zero, speech.NewError(speech.CodeInvalidArgument, "alignment requires raw mode and general purpose")
	}
	language := strings.TrimSpace(in.Language)
	if language != "" && language != "auto" && language != "en" {
		return zero, speech.NewError(speech.CodeInvalidArgument, "alignment requires language en or auto")
	}
	if err := speech.ValidateReference(text); err != nil {
		return zero, err
	}
	fields := [][2]string{{"model", in.Model}, {"text", text}}
	if language != "" {
		fields = append(fields, [2]string{"language", language})
	}
	resp, body, err := c.sendAudioUpload(ctx, "v1/audio/alignments", fields, in.Audio)
	if err != nil {
		return zero, err
	}
	raw, fieldsJSON, err := c.readAudioResponse(ctx, resp, body)
	if err != nil {
		return zero, err
	}
	for _, key := range []string{"text", "raw_text", "words", "sentences", "matched_words", "coverage"} {
		if missingJSONField(fieldsJSON, key) {
			return zero, speech.NewError(speech.CodeInternal, "invalid response")
		}
	}
	var result speech.Alignment
	if json.Unmarshal(raw, &result) != nil || !validAlignment(text, result) {
		return zero, speech.NewError(speech.CodeInternal, "invalid response")
	}
	return result, nil
}

func validAlignment(text string, alignment speech.Alignment) bool {
	if alignment.Text != text || alignment.Words == nil || alignment.Sentences == nil {
		return false
	}
	// A validated reference always contains at least one word and sentence.
	if len(alignment.Words) == 0 || len(alignment.Sentences) == 0 {
		return false
	}
	runes := []rune(text)
	if alignment.MatchedWords < 0 || alignment.MatchedWords > len(alignment.Words) {
		return false
	}
	if math.IsNaN(alignment.Coverage) || math.IsInf(alignment.Coverage, 0) || alignment.Coverage < 0 || alignment.Coverage > 1 {
		return false
	}
	matched := 0
	previousEndChar := -1
	previousEndTime := 0.0
	haveMatchedTime := false
	for _, word := range alignment.Words {
		if word.Word == "" || word.StartChar < 0 || word.StartChar >= word.EndChar || word.EndChar > len(runes) {
			return false
		}
		if string(runes[word.StartChar:word.EndChar]) != word.Word {
			return false
		}
		if previousEndChar >= 0 && word.StartChar < previousEndChar {
			return false
		}
		if (word.Start == nil) != (word.End == nil) {
			return false
		}
		if word.Start != nil {
			if invalidTime(*word.Start, *word.End, false) {
				return false
			}
			if haveMatchedTime && *word.Start < previousEndTime {
				return false
			}
			previousEndTime = *word.End
			haveMatchedTime = true
			matched++
		}
		previousEndChar = word.EndChar
	}
	if matched != alignment.MatchedWords {
		return false
	}
	expectedCoverage := float64(matched) / float64(len(alignment.Words))
	if math.Abs(alignment.Coverage-expectedCoverage) > 1e-9 {
		return false
	}
	sentenceWords, sentenceMatched := 0, 0
	offset := 0
	previousSentenceEnd := -1
	previousSentenceTime := 0.0
	haveSentenceTime := false
	for _, sentence := range alignment.Sentences {
		if sentence.WordCount <= 0 || sentence.MatchedWords < 0 || sentence.MatchedWords > sentence.WordCount {
			return false
		}
		if sentence.StartChar < 0 || sentence.StartChar >= sentence.EndChar || sentence.EndChar > len(runes) {
			return false
		}
		if string(runes[sentence.StartChar:sentence.EndChar]) != sentence.Text {
			return false
		}
		if previousSentenceEnd >= 0 && sentence.StartChar < previousSentenceEnd {
			return false
		}
		if offset > len(alignment.Words) || sentence.WordCount > len(alignment.Words)-offset {
			return false
		}
		wordEnd := offset + sentence.WordCount
		wantMatched := 0
		var firstStart, lastEnd *float64
		for _, word := range alignment.Words[offset:wordEnd] {
			if word.StartChar < sentence.StartChar || word.EndChar > sentence.EndChar {
				return false
			}
			if word.Start != nil {
				wantMatched++
				if firstStart == nil {
					firstStart = word.Start
				}
				lastEnd = word.End
			}
		}
		if sentence.MatchedWords != wantMatched {
			return false
		}
		if firstStart == nil {
			if sentence.Start != nil || sentence.End != nil {
				return false
			}
		} else {
			if sentence.Start == nil || sentence.End == nil {
				return false
			}
			if *sentence.Start != *firstStart || *sentence.End != *lastEnd {
				return false
			}
			if haveSentenceTime && *sentence.Start < previousSentenceTime {
				return false
			}
			previousSentenceTime = *sentence.End
			haveSentenceTime = true
		}
		previousSentenceEnd = sentence.EndChar
		offset = wordEnd
		sentenceWords += sentence.WordCount
		sentenceMatched += sentence.MatchedWords
	}
	return offset == len(alignment.Words) &&
		sentenceWords == len(alignment.Words) &&
		sentenceMatched == matched
}

func invalidTime(start, end float64, allowEqual bool) bool {
	if math.IsNaN(start) || math.IsInf(start, 0) || math.IsNaN(end) || math.IsInf(end, 0) || start < 0 {
		return true
	}
	if allowEqual {
		return end < start
	}
	return end <= start
}
