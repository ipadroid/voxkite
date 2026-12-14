package transcript

import (
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ipadroid/voxkite/pkg/speech"
)

const (
	// MaxVocabularyEntries is the maximum number of entries a Vocabulary
	// accepts. Larger dictionaries are rejected with an INVALID_ARGUMENT
	// error.
	MaxVocabularyEntries = 10000
	// MaxTermLength is the maximum length of a vocabulary source or target,
	// counted in runes.
	MaxTermLength = 64
	// GlobalScope is the scope name of the terms that are visible in every
	// scope.
	GlobalScope = "global"
)

// Term is one vocabulary entry.
type Term struct {
	// Source is the spelling that appears in the transcript.
	Source string
	// Target is the replacement text.
	Target string
	// Scope limits the term to one scope. An empty scope means GlobalScope.
	Scope string
	// CaseSensitive makes the match case-sensitive. A case-insensitive term
	// is replaced by Target verbatim.
	CaseSensitive bool
}

// Conflict describes a duplicate source inside one scope. The first entry of
// the scope is kept; the later ones are reported.
type Conflict struct {
	// Source is the duplicated source spelling.
	Source string
	// Scopes lists the scopes in which the duplication happened.
	Scopes []string
	// Reason explains the conflict.
	Reason string
}

// Vocabulary is an immutable, ready-to-use dictionary. It is safe for
// concurrent use.
type Vocabulary struct {
	entries []vocabEntry
	groups  map[string]*vocabGroup
}

// vocabEntry is one stored term.
type vocabEntry struct {
	term    Term
	lower   string
	runeLen int
}

// vocabGroup holds the entries of one scope, sorted by descending length and
// then by ascending source, so that the first match is the longest match and
// ties are broken lexicographically.
type vocabGroup struct {
	entries []*vocabEntry
	starts  map[byte]bool
}

// NewVocabulary validates and builds a dictionary from terms.
//
// The mandated signature has no error slot, so an invalid dictionary is
// reported by returning a nil Vocabulary and a nil Conflict slice; use
// NewVocabularyChecked to obtain the *speech.Error itself.
//
// A source or target that is empty, longer than MaxTermLength runes, or a
// term list longer than MaxVocabularyEntries makes the whole dictionary
// invalid. Duplicated sources inside the same scope are not fatal: they are
// reported as conflicts and the first occurrence is kept.
func NewVocabulary(terms []Term) (*Vocabulary, []Conflict) {
	v, conflicts, err := NewVocabularyChecked(terms)
	if err != nil {
		return nil, nil
	}
	return v, conflicts
}

// NewVocabularyChecked validates and builds a dictionary from terms and
// returns the validation error.
//
// The rules are the ones of NewVocabulary: invalid input yields a
// *speech.Error with CodeInvalidArgument, duplicated sources inside one scope
// yield conflicts while the dictionary stays usable.
func NewVocabularyChecked(terms []Term) (*Vocabulary, []Conflict, error) {
	if len(terms) > MaxVocabularyEntries {
		return nil, nil, speech.NewError(speech.CodeInvalidArgument,
			"vocabulary has %d entries, the limit is %d", len(terms), MaxVocabularyEntries)
	}
	v := &Vocabulary{groups: make(map[string]*vocabGroup)}
	seen := make(map[string]bool, len(terms))
	var conflicts []Conflict
	for _, t := range terms {
		if t.Source == "" {
			return nil, nil, speech.NewError(speech.CodeInvalidArgument, "vocabulary term has an empty source")
		}
		if t.Target == "" {
			return nil, nil, speech.NewError(speech.CodeInvalidArgument,
				"vocabulary term %q has an empty target", t.Source)
		}
		if n := utf8.RuneCountInString(t.Source); n > MaxTermLength {
			return nil, nil, speech.NewError(speech.CodeInvalidArgument,
				"vocabulary source %q has %d runes, the limit is %d", t.Source, n, MaxTermLength)
		}
		if n := utf8.RuneCountInString(t.Target); n > MaxTermLength {
			return nil, nil, speech.NewError(speech.CodeInvalidArgument,
				"vocabulary target of %q has %d runes, the limit is %d", t.Source, n, MaxTermLength)
		}
		scope := t.Scope
		if scope == "" {
			scope = GlobalScope
		}
		key := scope + "\x00" + dedupeKey(t)
		if seen[key] {
			conflicts = append(conflicts, Conflict{
				Source: t.Source,
				Scopes: []string{scope},
				Reason: "duplicate source in the same scope, the first entry is kept",
			})
			continue
		}
		seen[key] = true
		v.entries = append(v.entries, vocabEntry{
			term: Term{
				Source:        t.Source,
				Target:        t.Target,
				Scope:         scope,
				CaseSensitive: t.CaseSensitive,
			},
			lower:   strings.ToLower(t.Source),
			runeLen: utf8.RuneCountInString(t.Source),
		})
	}
	for i := range v.entries {
		v.add(&v.entries[i])
	}
	for _, g := range v.groups {
		sortEntries(g)
	}
	return v, conflicts, nil
}

// dedupeKey returns the key used to detect duplicated sources inside a scope.
func dedupeKey(t Term) string {
	if t.CaseSensitive {
		return t.Source
	}
	return strings.ToLower(t.Source)
}

// add inserts an entry into the group of its scope.
func (v *Vocabulary) add(e *vocabEntry) {
	g := v.groups[e.term.Scope]
	if g == nil {
		g = &vocabGroup{starts: make(map[byte]bool)}
		v.groups[e.term.Scope] = g
	}
	g.entries = append(g.entries, e)
	g.markStart(e)
}

// markStart records the bytes a source may start with. It is a cheap filter
// that avoids scanning the whole group at every position.
func (g *vocabGroup) markStart(e *vocabEntry) {
	src := e.term.Source
	if src == "" {
		return
	}
	g.starts[src[0]] = true
	r, _ := utf8.DecodeRuneInString(src)
	if !e.term.CaseSensitive {
		if r < utf8.RuneSelf {
			if r >= 'a' && r <= 'z' {
				g.starts[byte(r-'a'+'A')] = true
			} else if r >= 'A' && r <= 'Z' {
				g.starts[byte(r-'A'+'a')] = true
			}
			return
		}
		lr := unicode.ToLower(r)
		if utf8.RuneLen(lr) == utf8.RuneLen(r) {
			g.starts[string(lr)[0]] = true
		}
	}
}

// sortEntries orders a group by descending source length and then by
// ascending source, which implements longest match with a lexicographic
// tie-break.
func sortEntries(g *vocabGroup) {
	sort.SliceStable(g.entries, func(i, j int) bool {
		if g.entries[i].runeLen != g.entries[j].runeLen {
			return g.entries[i].runeLen > g.entries[j].runeLen
		}
		return g.entries[i].term.Source < g.entries[j].term.Source
	})
}

// Terms returns the terms visible in scope: the terms of that scope plus the
// global terms, sorted by source.
func (v *Vocabulary) Terms(scope string) []Term {
	if v == nil {
		return nil
	}
	sc := scope
	if sc == "" {
		sc = GlobalScope
	}
	out := make([]Term, 0, len(v.entries))
	for i := range v.entries {
		e := &v.entries[i]
		if e.term.Scope == sc || e.term.Scope == GlobalScope {
			out = append(out, e.term)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Source != out[j].Source {
			return out[i].Source < out[j].Source
		}
		if out[i].Scope != out[j].Scope {
			return out[i].Scope < out[j].Scope
		}
		return out[i].Target < out[j].Target
	})
	return out
}

// Apply replaces the vocabulary terms found in text and returns the new text
// together with the changes in order of appearance.
//
// The terms of scope take precedence over the global terms. Inside one
// priority the longest match wins, ties are broken by the smallest source.
// The scan runs once from left to right and never revisits the text it has
// already produced, so replacements never cascade. The Start and End offsets
// of a change are UTF-8 byte offsets into text.
func (v *Vocabulary) Apply(text string, scope string) (string, []Change) {
	if v == nil || text == "" {
		return text, nil
	}
	sc := scope
	if sc == "" {
		sc = GlobalScope
	}
	scoped := v.groups[sc]
	global := v.groups[GlobalScope]
	var b strings.Builder
	b.Grow(len(text))
	var changes []Change
	i := 0
	for i < len(text) {
		e, n := scoped.match(text, i)
		if e == nil {
			e, n = global.match(text, i)
		}
		if e == nil {
			_, size := utf8.DecodeRuneInString(text[i:])
			if size <= 0 {
				size = 1
			}
			b.WriteString(text[i : i+size])
			i += size
			continue
		}
		b.WriteString(e.term.Target)
		changes = append(changes, Change{
			Rule:   "vocab:" + e.term.Source,
			Start:  i,
			End:    i + n,
			Before: text[i : i+n],
			After:  e.term.Target,
		})
		i += n
	}
	return b.String(), changes
}

// match returns the best entry matching text at pos and the number of bytes
// it covers.
func (g *vocabGroup) match(text string, pos int) (*vocabEntry, int) {
	if g == nil || len(g.entries) == 0 || pos >= len(text) {
		return nil, 0
	}
	if !g.starts[text[pos]] {
		return nil, 0
	}
	for _, e := range g.entries {
		if n, ok := matchAt(text, pos, e); ok {
			return e, n
		}
	}
	return nil, 0
}

// matchAt reports whether e matches text at pos and how many bytes of text
// the match covers.
func matchAt(text string, pos int, e *vocabEntry) (int, bool) {
	if e.term.CaseSensitive {
		if strings.HasPrefix(text[pos:], e.term.Source) {
			return len(e.term.Source), true
		}
		return 0, false
	}
	ti, li := pos, 0
	for li < len(e.lower) {
		tr, ts := utf8.DecodeRuneInString(text[ti:])
		lr, ls := utf8.DecodeRuneInString(e.lower[li:])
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
