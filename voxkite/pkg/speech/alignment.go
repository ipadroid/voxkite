package speech

import (
	"context"
	"math"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ValidateReference checks an English article before any audio is decoded.
func ValidateReference(text string) error {
	_, err := parseReference(text)
	return err
}

func wordChar(c rune) bool { return unicode.IsLetter(c) || unicode.IsDigit(c) }

func internalJoiner(r []rune, i int) bool {
	if i == 0 || i+1 >= len(r) || !wordChar(r[i-1]) || !wordChar(r[i+1]) {
		return false
	}
	switch r[i] {
	case '\'', '’', '-', '‐', '‑':
		return true
	case '.':
		// Treat the internal dots of initials such as U.S. and e.g. as
		// part of the word, leaving the final dot for sentence detection.
		if unicode.IsLetter(r[i-1]) && unicode.IsLetter(r[i+1]) &&
			(i < 2 || !wordChar(r[i-2])) && (i+2 == len(r) || !wordChar(r[i+2])) {
			return true
		}
		fallthrough
	case ',':
		return unicode.IsDigit(r[i-1]) && unicode.IsDigit(r[i+1])
	}
	return false
}

func parseReference(text string) (Alignment, error) {
	if len(text) > MaxReferenceBytes || !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
		return Alignment{}, NewError(CodeInvalidArgument, "invalid article text or size")
	}
	a := Alignment{Text: text}
	r := []rune(text)
	latin := false
	for i := 0; i < len(r); {
		if !wordChar(r[i]) {
			i++
			continue
		}
		start := i
		for i < len(r) && (wordChar(r[i]) || unicode.IsMark(r[i]) || internalJoiner(r, i)) {
			latin = latin || unicode.In(r[i], unicode.Latin)
			i++
		}
		if len(a.Words) >= MaxTimedWords {
			return Alignment{}, NewError(CodeInvalidArgument, "article exceeds word limit")
		}
		a.Words = append(a.Words, AlignedWord{ReferenceSpan: ReferenceSpan{StartChar: start, EndChar: i}, Word: string(r[start:i])})
	}
	if !latin {
		return Alignment{}, NewError(CodeInvalidArgument, "an English reference is required")
	}
	return a, nil
}

// Keep numeric punctuation and normalize common typographic variants without
// changing the text or offsets presented to the reader.
func matchKey(word string) string {
	word = strings.TrimFunc(word, func(r rune) bool { return !wordChar(r) && !unicode.IsMark(r) })
	return strings.Map(func(r rune) rune {
		switch r {
		case '’':
			return '\''
		case '‐', '‑':
			return '-'
		}
		return unicode.ToLower(r)
	}, word)
}

// AlignReference maps a fixed article to the ordered acoustic word evidence.
// It never extrapolates through omissions or rewrites the reference.
func AlignReference(ctx context.Context, text string, tr Transcript) (Alignment, error) {
	if err := ctx.Err(); err != nil {
		return Alignment{}, err
	}
	a, err := parseReference(text)
	if err != nil {
		return Alignment{}, err
	}
	if len(tr.Words) > MaxTimedWords {
		return Alignment{}, NewError(CodeResourceExhausted, "too many timed words")
	}
	if len(tr.Words) == 0 && strings.TrimSpace(tr.RawText) != "" {
		return Alignment{}, NewError(CodeUnsupported, "recognition supplied no word timestamps")
	}
	a.RawText = tr.RawText
	// Intern keys so a long repeated word doesn't inflate each matrix comparison.
	keys := make(map[string]int, len(a.Words))
	ref := make([]int, len(a.Words))
	for i, w := range a.Words {
		key := matchKey(w.Word)
		if keys[key] == 0 {
			keys[key] = len(keys) + 1
		}
		ref[i] = keys[key]
	}
	heard := make([]int, len(tr.Words))
	var prev float64
	for i, w := range tr.Words {
		if !(w.Start >= prev && w.End > w.Start && w.End < math.Inf(1)) || !utf8.ValidString(w.Word) || strings.TrimSpace(w.Word) == "" {
			return Alignment{}, NewError(CodeUnsupported, "unusable word timestamps")
		}
		heard[i] = keys[matchKey(w.Word)]
		prev = w.End
	}
	if err = matchInOrder(ctx, ref, heard, func(i, j int) {
		w := tr.Words[j]
		a.Words[i].Start = &w.Start
		a.Words[i].End = &w.End
		a.MatchedWords++
	}); err != nil {
		return Alignment{}, err
	}
	a.Coverage = float64(a.MatchedWords) / float64(len(a.Words))
	a.buildSentences()
	return a, nil
}

// Find the longest common subsequence. Prefer consecutive matches on ties,
// so "go back" aligns with the second "go" in "go home. go back." Two score
// rows and a two-bit direction per cell use at most ~4 MiB at the word cap.
func matchInOrder(ctx context.Context, ref, heard []int, match func(int, int)) error {
	const (
		skipRef   = 1
		skipHeard = 2
		take      = 3
	)
	n, m := len(ref), len(heard)
	if m == 0 {
		return ctx.Err()
	}
	// Identical readings need no dynamic programming or traceback storage.
	if slices.Equal(ref, heard) {
		for i := range ref {
			match(i, i)
		}
		return ctx.Err()
	}
	path := make([]byte, (n*m+3)/4)
	move := func(k int) byte { return path[k/4] >> uint((k%4)*2) & 3 }
	row, next := make([]int, m+1), make([]int, m+1)
	for i := n - 1; i >= 0; i-- {
		if err := ctx.Err(); err != nil {
			return err
		}
		for j := m - 1; j >= 0; j-- {
			k := i*m + j
			score, dir := next[j], byte(skipRef)
			if row[j+1] > score {
				score, dir = row[j+1], skipHeard
			}
			if ref[i] == heard[j] {
				candidate := next[j+1] + MaxTimedWords + 1
				if i+1 < n && j+1 < m && move(k+m+1) == take {
					candidate++
				}
				if candidate >= score {
					score, dir = candidate, take
				}
			}
			row[j] = score
			path[k/4] |= dir << uint((k%4)*2)
		}
		next, row = row, next
	}
	for i, j := 0, 0; i < n && j < m; {
		switch move(i*m + j) {
		case take:
			match(i, j)
			i++
			j++
		case skipRef:
			i++
		case skipHeard:
			j++
		}
	}
	return ctx.Err()
}

func sentenceBreak(previous string, gap []rune) (int, bool) {
	for j, c := range gap {
		switch c {
		case '\n', '\r':
			return j, true
		case '.', '!', '?', '。', '！', '？':
			if c == '.' {
				switch strings.ToLower(previous) {
				case "mr", "mrs", "ms", "dr", "prof", "jr", "sr", "st", "vs", "e.g", "i.e", "u.s", "u.k":
					continue
				}
				if len(previous) == 1 && previous[0] >= 'A' && previous[0] <= 'Z' {
					continue
				}
			}
			end := j + 1
			for end < len(gap) && strings.ContainsRune(".!?。！？’”'\"）)]", gap[end]) {
				end++
			}
			return end, true
		}
	}
	return 0, false
}

func (a *Alignment) buildSentences() {
	r := []rune(a.Text)
	first, start := 0, 0
	for i, w := range a.Words {
		end := len(r)
		if i+1 < len(a.Words) {
			offset, ok := sentenceBreak(w.Word, r[w.EndChar:a.Words[i+1].StartChar])
			if !ok {
				continue
			}
			end = w.EndChar + offset
		}
		next := end
		for start < end && unicode.IsSpace(r[start]) {
			start++
		}
		for end > start && unicode.IsSpace(r[end-1]) {
			end--
		}
		s := AlignedSentence{ReferenceSpan: ReferenceSpan{StartChar: start, EndChar: end}, Text: string(r[start:end]), WordCount: i - first + 1}
		for _, v := range a.Words[first : i+1] {
			if v.Start != nil {
				if s.Start == nil {
					s.Start = v.Start
				}
				s.End = v.End
				s.MatchedWords++
			}
		}
		a.Sentences = append(a.Sentences, s)
		first, start = i+1, next
	}
}
