package transcript

import (
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// Change records one deterministic modification of a text. It is the audit
// trail of the fast rules.
type Change struct {
	// Rule identifies the rule that produced the change, for example
	// "vocab:Redis", "filler:um", "space:collapse" or "space:trim".
	Rule string
	// Start and End are UTF-8 byte offsets into the text the rule was
	// applied to.
	Start int
	End   int
	// Before is the replaced text, After the text that took its place.
	Before string
	After  string
}

// NormalizeOptions configures a Normalizer.
type NormalizeOptions struct {
	// Vocabulary is the dictionary applied in the last step. A nil
	// vocabulary disables the dictionary step.
	Vocabulary *Vocabulary
	// Scope selects the vocabulary scope.
	Scope string
	// CollapseWhitespace collapses runs of whitespace into a single ASCII
	// space and removes the leading and trailing whitespace.
	CollapseWhitespace bool
	// RemoveFillers enables the filler removal step. It is disabled by
	// default because removing fillers can lose meaning.
	RemoveFillers bool
	// Fillers replaces the built-in filler list when RemoveFillers is
	// enabled and this field is not empty.
	Fillers []string
}

// Normalizer applies the deterministic fast rules to a transcript. It holds
// no mutable state and is safe for concurrent use.
type Normalizer struct {
	vocabulary         *Vocabulary
	scope              string
	collapseWhitespace bool
	removeFillers      bool
	fillers            []string
}

// defaultFillers is the built-in filler list: the Chinese fillers 嗯, 呃, 额
// and 啊 and the English fillers um, uh and er.
var defaultFillers = []string{"嗯", "呃", "额", "啊", "um", "uh", "er"}

// NewNormalizer validates the options and builds a Normalizer.
//
// A filler that is empty or longer than MaxTermLength runes makes the
// options invalid and yields a *speech.Error with CodeInvalidArgument.
func NewNormalizer(opts NormalizeOptions) (*Normalizer, error) {
	for _, f := range opts.Fillers {
		if f == "" {
			return nil, speech.NewError(speech.CodeInvalidArgument, "filler must not be empty")
		}
		if n := utf8.RuneCountInString(f); n > MaxTermLength {
			return nil, speech.NewError(speech.CodeInvalidArgument,
				"filler has %d runes, the limit is %d", n, MaxTermLength)
		}
	}
	fillers := append([]string(nil), opts.Fillers...)
	if opts.RemoveFillers && len(fillers) == 0 {
		fillers = append([]string(nil), defaultFillers...)
	}
	sort.SliceStable(fillers, func(i, j int) bool {
		ni := utf8.RuneCountInString(fillers[i])
		nj := utf8.RuneCountInString(fillers[j])
		if ni != nj {
			return ni > nj
		}
		return fillers[i] < fillers[j]
	})
	return &Normalizer{
		vocabulary:         opts.Vocabulary,
		scope:              opts.Scope,
		collapseWhitespace: opts.CollapseWhitespace,
		removeFillers:      opts.RemoveFillers,
		fillers:            fillers,
	}, nil
}

// Normalize applies the fast rules to text and returns the new text together
// with the audit trail.
//
// The mandated signature has no error slot: an input that is not valid UTF-8
// yields an empty text and no changes. Use NormalizeChecked to obtain the
// *speech.Error itself.
func (n *Normalizer) Normalize(text string) (string, []Change) {
	out, changes, err := n.NormalizeChecked(text)
	if err != nil {
		return "", nil
	}
	return out, changes
}

// NormalizeChecked applies the fast rules to text and returns the new text,
// the audit trail and the validation error.
//
// The three steps run in a fixed order and each one only sees the output of
// the previous one, so the rules never cascade:
//
//  1. whitespace normalization, when CollapseWhitespace is enabled;
//  2. filler removal, when RemoveFillers is enabled;
//  3. vocabulary replacement, when a vocabulary is set.
//
// Apart from whitespace and the configured rules nothing is rewritten:
// numbers, negations, code and URLs are preserved.
func (n *Normalizer) NormalizeChecked(text string) (string, []Change, error) {
	if !utf8.ValidString(text) {
		return "", nil, speech.NewError(speech.CodeInvalidArgument, "input is not valid UTF-8")
	}
	if text == "" {
		return "", nil, nil
	}
	var changes []Change
	cur := text
	if n.collapseWhitespace {
		next, step := collapseWhitespace(cur)
		changes = append(changes, step...)
		cur = next
	}
	if n.removeFillers {
		next, step := n.removeFillerWords(cur)
		changes = append(changes, step...)
		cur = next
	}
	if n.vocabulary != nil {
		next, step := n.vocabulary.Apply(cur, n.scope)
		changes = append(changes, step...)
		cur = next
	}
	return cur, changes, nil
}

// isCollapsibleSpace reports whether r is a whitespace character that the
// collapse step folds into a single ASCII space.
func isCollapsibleSpace(r rune) bool {
	switch r {
	case ' ', '\t', '\n', '\r', '\v', '\f', '　':
		return true
	}
	return false
}

// collapseWhitespace folds every run of whitespace into a single ASCII space
// and removes the leading and the trailing whitespace. The offsets of the
// changes refer to the input of this step.
func collapseWhitespace(text string) (string, []Change) {
	if text == "" {
		return "", nil
	}
	var changes []Change
	lead := 0
	for lead < len(text) {
		r, size := utf8.DecodeRuneInString(text[lead:])
		if !isCollapsibleSpace(r) {
			break
		}
		lead += size
	}
	if lead == len(text) {
		changes = append(changes, Change{
			Rule:   "space:trim",
			Start:  0,
			End:    len(text),
			Before: text,
			After:  "",
		})
		return "", changes
	}
	trail := len(text)
	for trail > lead {
		r, size := utf8.DecodeLastRuneInString(text[:trail])
		if !isCollapsibleSpace(r) {
			break
		}
		trail -= size
	}
	if lead > 0 {
		changes = append(changes, Change{
			Rule:   "space:trim",
			Start:  0,
			End:    lead,
			Before: text[:lead],
			After:  "",
		})
	}
	var b strings.Builder
	b.Grow(trail - lead)
	i := lead
	for i < trail {
		r, size := utf8.DecodeRuneInString(text[i:])
		if !isCollapsibleSpace(r) {
			b.WriteString(text[i : i+size])
			i += size
			continue
		}
		runStart := i
		for i < trail {
			r, size := utf8.DecodeRuneInString(text[i:])
			if !isCollapsibleSpace(r) {
				break
			}
			i += size
		}
		b.WriteByte(' ')
		changes = append(changes, Change{
			Rule:   "space:collapse",
			Start:  runStart,
			End:    i,
			Before: text[runStart:i],
			After:  " ",
		})
	}
	if trail < len(text) {
		changes = append(changes, Change{
			Rule:   "space:trim",
			Start:  trail,
			End:    len(text),
			Before: text[trail:],
			After:  "",
		})
	}
	return b.String(), changes
}

// removeFillerWords removes the filler words from text. The offsets of the
// changes refer to the input of this step.
func (n *Normalizer) removeFillerWords(text string) (string, []Change) {
	if len(n.fillers) == 0 || text == "" {
		return text, nil
	}
	var b strings.Builder
	b.Grow(len(text))
	var changes []Change
	i := 0
	for i < len(text) {
		matched := false
		for _, f := range n.fillers {
			n2, ok := matchFiller(text, i, f)
			if !ok {
				continue
			}
			if !fillerBoundaryOK(text, i, i+n2, f) {
				continue
			}
			changes = append(changes, Change{
				Rule:   "filler:" + f,
				Start:  i,
				End:    i + n2,
				Before: text[i : i+n2],
				After:  "",
			})
			i += n2
			matched = true
			break
		}
		if matched {
			continue
		}
		_, size := utf8.DecodeRuneInString(text[i:])
		if size <= 0 {
			size = 1
		}
		b.WriteString(text[i : i+size])
		i += size
	}
	return b.String(), changes
}

// matchFiller reports whether the filler matches text at pos and how many
// bytes of text it covers. ASCII fillers match case-insensitively, other
// fillers match exactly.
func matchFiller(text string, pos int, filler string) (int, bool) {
	if isASCIIOnly(filler) {
		return foldPrefixLen(text, pos, strings.ToLower(filler))
	}
	if strings.HasPrefix(text[pos:], filler) {
		return len(filler), true
	}
	return 0, false
}

// fillerBoundaryOK reports whether a filler occurrence may be removed.
//
// An ASCII filler is only removed when it is not part of a longer word, that
// is when neither neighbour is an ASCII letter or digit. A non-ASCII filler is
// only removed when neither neighbour is a CJK letter, so that "好啊" keeps
// its 啊.
func fillerBoundaryOK(text string, start, end int, filler string) bool {
	prev, hasPrev := runeBefore(text, start)
	next, hasNext := runeAt(text, end)
	if isASCIIOnly(filler) {
		if hasPrev && isASCIIAlnum(prev) {
			return false
		}
		if hasNext && isASCIIAlnum(next) {
			return false
		}
		return true
	}
	if hasPrev && isCJKLetter(prev) {
		return false
	}
	if hasNext && isCJKLetter(next) {
		return false
	}
	return true
}

// isASCIIOnly reports whether s contains only ASCII bytes.
func isASCIIOnly(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// foldPrefixLen reports whether the lowercase form lower matches text at pos
// ignoring case and how many bytes of text it covers.
func foldPrefixLen(text string, pos int, lower string) (int, bool) {
	ti, li := pos, 0
	for li < len(lower) {
		tr, ts := utf8.DecodeRuneInString(text[ti:])
		lr, ls := utf8.DecodeRuneInString(lower[li:])
		if tr == utf8.RuneError && ts <= 1 {
			return 0, false
		}
		if lr == utf8.RuneError && ls <= 1 {
			return 0, false
		}
		if unicode.ToLower(tr) != unicode.ToLower(lr) {
			return 0, false
		}
		ti += ts
		li += ls
	}
	return ti - pos, true
}

// runeBefore returns the rune just before pos.
func runeBefore(text string, pos int) (rune, bool) {
	if pos <= 0 {
		return 0, false
	}
	r, _ := utf8.DecodeLastRuneInString(text[:pos])
	return r, true
}

// runeAt returns the rune at pos.
func runeAt(text string, pos int) (rune, bool) {
	if pos >= len(text) {
		return 0, false
	}
	r, _ := utf8.DecodeRuneInString(text[pos:])
	return r, true
}
