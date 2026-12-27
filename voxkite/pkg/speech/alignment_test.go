package speech

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"
)

func spoken(words ...string) Transcript {
	tr := Transcript{RawText: strings.Join(words, " "), Mode: ModeRaw}
	for i, w := range words {
		tr.Words = append(tr.Words, Word{Word: w, Start: float64(i), End: float64(i) + 0.6})
	}
	return tr
}

func TestAlignReferenceArticle(t *testing.T) {
	text := "  🌅 “Don't go!”  Dr. Kim paid $3.14.\nWe walked home.  "
	tr := spoken("don't", "go", "Dr.", "Kim", "paid", "3.14", "uh", "we", "drove", "home")
	a, err := AlignReference(context.Background(), text, tr)
	if err != nil {
		t.Fatal(err)
	}
	if a.Text != text || a.RawText != tr.RawText || len(a.Words) != 9 || a.MatchedWords != 8 || a.Coverage != 8.0/9 || len(a.Sentences) != 3 {
		t.Fatalf("%+v", a)
	}
	for _, w := range a.Words {
		if got := string([]rune(text)[w.StartChar:w.EndChar]); got != w.Word {
			t.Errorf("word %q at %q", w.Word, got)
		}
	}
	for i, s := range a.Sentences {
		if got := string([]rune(text)[s.StartChar:s.EndChar]); got != s.Text {
			t.Errorf("sentence %d: %q at %q", i, s.Text, got)
		}
	}
	if a.Sentences[0].Text != "🌅 “Don't go!”" || a.Sentences[1].Text != "Dr. Kim paid $3.14." || a.Sentences[2].MatchedWords != 2 || a.Sentences[2].WordCount != 3 || *a.Sentences[2].Start != 7 || *a.Sentences[2].End != 9.6 {
		t.Fatalf("%+v", a.Sentences)
	}
	if a.Words[7].Start != nil || a.Words[7].End != nil || *a.Words[0].Start != 0 {
		t.Fatal("invented a time or dropped the zero anchor")
	}
}

func TestAlignReferenceRepeatedAndMissing(t *testing.T) {
	for _, tc := range []struct {
		ref  string
		tr   Transcript
		want []int
	}{
		{"Go home. Go back.", spoken("go", "back"), []int{-1, -1, 0, 1}},
		{"Go home. Go back.", spoken("go", "home", "go", "back"), []int{0, 1, 2, 3}},
		{"I can’t go.", spoken("i", "can't", "go."), []int{0, 1, 2}},
		{"We went away.", spoken("well", "they", "left"), []int{-1, -1, -1}},
		{"No voice here.", Transcript{}, []int{-1, -1, -1}},
		{"First. Second.", spoken("second"), []int{-1, 0}},
	} {
		a, err := AlignReference(context.Background(), tc.ref, tc.tr)
		if err != nil || len(a.Words) != len(tc.want) {
			t.Fatalf("ref %q: %+v %v", tc.ref, a, err)
		}
		for i, w := range a.Words {
			n := tc.want[i]
			if n < 0 {
				if w.Start != nil || w.End != nil {
					t.Errorf("unexpected match %q at %d", tc.ref, i)
				}
			} else if w.Start == nil || w.End == nil || *w.Start != tc.tr.Words[n].Start || *w.End != tc.tr.Words[n].End {
				t.Errorf("%q word %d -> %d: %+v", tc.ref, i, n, w)
			}
		}
		if a.Sentences[0].MatchedWords == 0 {
			b, e := json.Marshal(a.Sentences[0])
			if e != nil || !strings.Contains(string(b), `"start":null,"end":null`) {
				t.Errorf("%s %v", b, e)
			}
		}
	}
}

func TestAlignReferenceValidation(t *testing.T) {
	for _, s := range []string{"", "...!", "\xff", "abc\x00", strings.Repeat("a", MaxReferenceBytes+1), strings.Repeat("a ", MaxTimedWords+1)} {
		if err := ValidateReference(s); err == nil {
			t.Fatal("accepted invalid reference")
		}
	}
	invalid := []Transcript{{RawText: "untimed"}, {Words: []Word{{"go", math.NaN(), 1}}}, {Words: []Word{{"go", 1, 1}}}, {Words: []Word{{"a", 1, 2}, {"b", 1.2, 3}}}, {Words: make([]Word, MaxTimedWords+1)}}
	for _, tr := range invalid {
		if _, e := AlignReference(context.Background(), "go", tr); e == nil {
			t.Fatal("bad timeline accepted")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e := AlignReference(ctx, "go", spoken("go")); !errors.Is(e, context.Canceled) {
		t.Fatalf("cancel %v", e)
	}
}

func TestAlignReferenceReadingBoundaries(t *testing.T) {
	tr := spoken("Try", "e.g.", "pears", "or", "apples", "I", "like", "U.S.", "history")
	ref := "Try e.g. pears or apples. I like U.S. history."
	a, err := AlignReference(context.Background(), ref, tr)
	if err != nil || len(a.Sentences) != 2 || a.MatchedWords != len(tr.Words) || a.Sentences[0].Text != "Try e.g. pears or apples." {
		t.Fatalf("sentences %v matches %d err %v", a.Sentences, a.MatchedWords, err)
	}
}

func TestAlignReferenceWordLimit(t *testing.T) {
	words := make([]string, MaxTimedWords)
	for i := range words {
		words[i] = "go"
	}
	tr := spoken(words...)
	a, err := AlignReference(context.Background(), tr.RawText, tr)
	if err != nil || a.Coverage != 1 || len(a.Words) != MaxTimedWords || *a.Words[MaxTimedWords-1].Start != MaxTimedWords-1 {
		t.Fatalf("limit: %d, %v", a.MatchedWords, err)
	}
}
