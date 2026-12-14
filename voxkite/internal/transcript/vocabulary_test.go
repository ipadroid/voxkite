package transcript

import (
	"errors"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestNewVocabularyRejectsInvalidInput(t *testing.T) {
	cases := []struct {
		name  string
		terms []Term
	}{
		{"too many entries", makeTerms(MaxVocabularyEntries + 1)},
		{"empty source", []Term{{Source: "", Target: "x"}}},
		{"empty target", []Term{{Source: "x", Target: ""}}},
		{"source too long", []Term{{Source: strings.Repeat("a", MaxTermLength+1), Target: "x"}}},
		{"target too long", []Term{{Source: "x", Target: strings.Repeat("b", MaxTermLength+1)}}},
		{"source too long in runes", []Term{{Source: strings.Repeat("中", MaxTermLength+1), Target: "x"}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v, conflicts, err := NewVocabularyChecked(c.terms)
			if err == nil {
				t.Fatalf("expected an error, got vocabulary=%v conflicts=%v", v, conflicts)
			}
			var se *speech.Error
			if !errors.As(err, &se) {
				t.Fatalf("expected *speech.Error, got %T", err)
			}
			if se.Code != speech.CodeInvalidArgument {
				t.Fatalf("code = %q, want %q", se.Code, speech.CodeInvalidArgument)
			}
			if !errors.Is(err, speech.ErrInvalidArgument) {
				t.Fatalf("errors.Is(err, speech.ErrInvalidArgument) = false")
			}
			if v != nil {
				t.Fatalf("expected a nil vocabulary on invalid input")
			}
			// The mandated two-value constructor must not panic on invalid input.
			if got, gotConflicts := NewVocabulary(c.terms); got != nil || gotConflicts != nil {
				t.Fatalf("NewVocabulary = (%v, %v), want (nil, nil)", got, gotConflicts)
			}
		})
	}
}

func makeTerms(n int) []Term {
	terms := make([]Term, 0, n)
	for i := 0; i < n; i++ {
		terms = append(terms, Term{Source: "s" + itoa(i), Target: "t" + itoa(i)})
	}
	return terms
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b []byte
	for i > 0 {
		b = append([]byte{byte('0' + i%10)}, b...)
		i /= 10
	}
	return string(b)
}

func TestNewVocabularyAtLimit(t *testing.T) {
	terms := makeTerms(MaxVocabularyEntries)
	v, conflicts, err := NewVocabularyChecked(terms)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if v == nil {
		t.Fatal("expected a vocabulary")
	}
	if len(conflicts) != 0 {
		t.Fatalf("conflicts = %v, want none", conflicts)
	}
	if got := len(v.Terms(GlobalScope)); got != MaxVocabularyEntries {
		t.Fatalf("terms = %d, want %d", got, MaxVocabularyEntries)
	}
}

func TestNewVocabularyConflictDetection(t *testing.T) {
	v, conflicts, err := NewVocabularyChecked([]Term{
		{Source: "Redis", Target: "A", Scope: "app"},
		{Source: "Redis", Target: "B", Scope: "app"},
		{Source: "Redis", Target: "C", Scope: "other"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if v == nil {
		t.Fatal("expected a usable vocabulary even with conflicts")
	}
	if len(conflicts) != 1 {
		t.Fatalf("conflicts = %+v, want exactly one", conflicts)
	}
	c := conflicts[0]
	if c.Source != "Redis" {
		t.Errorf("conflict source = %q, want %q", c.Source, "Redis")
	}
	if len(c.Scopes) != 1 || c.Scopes[0] != "app" {
		t.Errorf("conflict scopes = %v, want [app]", c.Scopes)
	}
	if c.Reason == "" {
		t.Error("conflict reason must not be empty")
	}
	// The first occurrence wins.
	if got, _ := v.Apply("Redis", "app"); got != "A" {
		t.Errorf("Apply = %q, want %q (first occurrence kept)", got, "A")
	}
}

func TestNewVocabularyConflictCaseInsensitive(t *testing.T) {
	_, conflicts, err := NewVocabularyChecked([]Term{
		{Source: "Redis", Target: "A"},
		{Source: "redis", Target: "B"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(conflicts) != 1 {
		t.Fatalf("conflicts = %+v, want exactly one (case-insensitive duplicate)", conflicts)
	}
}

func TestNewVocabularyNoConflictAcrossScopes(t *testing.T) {
	_, conflicts, err := NewVocabularyChecked([]Term{
		{Source: "Redis", Target: "A", Scope: "app"},
		{Source: "Redis", Target: "B", Scope: "other"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(conflicts) != 0 {
		t.Fatalf("conflicts = %+v, want none across scopes", conflicts)
	}
}

func TestVocabularyTerms(t *testing.T) {
	v, _, err := NewVocabularyChecked([]Term{
		{Source: "Redis", Target: "A", Scope: "app"},
		{Source: "Apple", Target: "B", Scope: "app"},
		{Source: "Zebra", Target: "C"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	terms := v.Terms("app")
	if len(terms) != 3 {
		t.Fatalf("terms = %+v, want 3 (2 scoped + 1 global)", terms)
	}
	if terms[0].Source != "Apple" || terms[1].Source != "Redis" || terms[2].Source != "Zebra" {
		t.Fatalf("terms are not sorted by source: %+v", terms)
	}
	if terms[2].Scope != GlobalScope {
		t.Fatalf("empty scope must be reported as %q, got %q", GlobalScope, terms[2].Scope)
	}
	// Another scope only sees the global term.
	if other := v.Terms("other"); len(other) != 1 || other[0].Source != "Zebra" {
		t.Fatalf("terms(other) = %+v, want only the global term", other)
	}
}

func TestVocabularyApplyScopePriority(t *testing.T) {
	v, _, err := NewVocabularyChecked([]Term{
		{Source: "Redis", Target: "RedisDB", Scope: GlobalScope},
		{Source: "Redis", Target: "Redis Cluster", Scope: "app"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got, _ := v.Apply("Redis", "app"); got != "Redis Cluster" {
		t.Errorf("scope term must win: got %q", got)
	}
	if got, _ := v.Apply("Redis", "other"); got != "RedisDB" {
		t.Errorf("global term must apply in other scopes: got %q", got)
	}
}

func TestVocabularyApplyLongestMatch(t *testing.T) {
	v, _, err := NewVocabularyChecked([]Term{
		{Source: "Redis", Target: "R"},
		{Source: "Redis Cluster", Target: "RC"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	got, changes := v.Apply("a Redis Cluster b", GlobalScope)
	if got != "a RC b" {
		t.Errorf("Apply = %q, want %q", got, "a RC b")
	}
	if len(changes) != 1 {
		t.Fatalf("changes = %+v, want one", changes)
	}
	if changes[0].Before != "Redis Cluster" || changes[0].After != "RC" {
		t.Errorf("change = %+v", changes[0])
	}
}

func TestVocabularyApplyScopeBeatsLongerGlobal(t *testing.T) {
	v, _, err := NewVocabularyChecked([]Term{
		{Source: "Redis", Target: "S", Scope: "app"},
		{Source: "Redis Cluster", Target: "G", Scope: GlobalScope},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got, _ := v.Apply("Redis Cluster", "app"); got != "S Cluster" {
		t.Errorf("Apply = %q, want %q (scope priority beats length)", got, "S Cluster")
	}
}

func TestVocabularyApplyTieBreakLexicographic(t *testing.T) {
	v, _, err := NewVocabularyChecked([]Term{
		{Source: "bb", Target: "second"},
		{Source: "aa", Target: "first"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got, _ := v.Apply("aa", GlobalScope); got != "first" {
		t.Errorf("Apply = %q, want %q (smallest source wins)", got, "first")
	}
}

func TestVocabularyApplyCaseSensitivity(t *testing.T) {
	insensitive, _, err := NewVocabularyChecked([]Term{
		{Source: "Redis", Target: "redis", CaseSensitive: false},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got, _ := insensitive.Apply("REDIS", GlobalScope); got != "redis" {
		t.Errorf("case-insensitive Apply = %q, want %q", got, "redis")
	}
	if got, _ := insensitive.Apply("ReDiS", GlobalScope); got != "redis" {
		t.Errorf("case-insensitive Apply = %q, want %q", got, "redis")
	}

	sensitive, _, err := NewVocabularyChecked([]Term{
		{Source: "Redis", Target: "redis", CaseSensitive: true},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got, _ := sensitive.Apply("REDIS", GlobalScope); got != "REDIS" {
		t.Errorf("case-sensitive Apply = %q, want %q", got, "REDIS")
	}
	if got, _ := sensitive.Apply("Redis", GlobalScope); got != "redis" {
		t.Errorf("case-sensitive Apply = %q, want %q", got, "redis")
	}
}

func TestVocabularyApplyNoCascade(t *testing.T) {
	v, _, err := NewVocabularyChecked([]Term{
		{Source: "A", Target: "B"},
		{Source: "B", Target: "C"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got, _ := v.Apply("A", GlobalScope); got != "B" {
		t.Errorf("Apply = %q, want %q (no cascade)", got, "B")
	}
	if got, _ := v.Apply("AB", GlobalScope); got != "BC" {
		t.Errorf("Apply = %q, want %q (no cascade)", got, "BC")
	}
}

func TestVocabularyApplyNoOverlap(t *testing.T) {
	v, _, err := NewVocabularyChecked([]Term{
		{Source: "ab", Target: "X"},
		{Source: "bc", Target: "Y"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	got, changes := v.Apply("abc", GlobalScope)
	if got != "Xc" {
		t.Errorf("Apply = %q, want %q (no overlapping replacement)", got, "Xc")
	}
	if len(changes) != 1 {
		t.Fatalf("changes = %+v, want one", changes)
	}
}

func TestVocabularyApplyChangeOffsets(t *testing.T) {
	v, _, err := NewVocabularyChecked([]Term{
		{Source: "Redis", Target: "RedisDB"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	text := "你好Redis🙂"
	got, changes := v.Apply(text, GlobalScope)
	if got != "你好RedisDB🙂" {
		t.Fatalf("Apply = %q", got)
	}
	if len(changes) != 1 {
		t.Fatalf("changes = %+v, want one", changes)
	}
	ch := changes[0]
	if ch.Start != len("你好") {
		t.Errorf("Start = %d, want %d", ch.Start, len("你好"))
	}
	if ch.End != len("你好Redis") {
		t.Errorf("End = %d, want %d", ch.End, len("你好Redis"))
	}
	if ch.Before != "Redis" || ch.After != "RedisDB" {
		t.Errorf("change = %+v", changes[0])
	}
	if ch.Rule != "vocab:Redis" {
		t.Errorf("rule = %q, want %q", ch.Rule, "vocab:Redis")
	}
}

func TestVocabularyApplyEmptyAndUnchanged(t *testing.T) {
	v, _, err := NewVocabularyChecked([]Term{{Source: "a", Target: "b"}})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got, changes := v.Apply("", GlobalScope); got != "" || len(changes) != 0 {
		t.Errorf("Apply(\"\") = (%q, %v)", got, changes)
	}
	if got, changes := v.Apply("xyz", GlobalScope); got != "xyz" || len(changes) != 0 {
		t.Errorf("Apply = (%q, %v)", got, changes)
	}
}

func TestVocabularyApplyDoesNotMutateText(t *testing.T) {
	v, _, err := NewVocabularyChecked([]Term{{Source: "Redis", Target: "RedisDB"}})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	text := "Redis and Redis"
	before := text
	if _, _ = v.Apply(text, GlobalScope); text != before {
		t.Fatalf("input text mutated: %q -> %q", before, text)
	}
}
