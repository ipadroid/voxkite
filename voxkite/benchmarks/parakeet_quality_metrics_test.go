package benchmarks

import (
	"math"
	"testing"
)

func TestParakeetNormalization(t *testing.T) {
	cases := map[string]string{"  HELLO—World!  ": "hello world", "‘Don’t’ rock'n'roll": "don't rock'n'roll", "A\u0301 + 42": "a\u0301 42", "a''b": "a b", "a’b": "a'b"}
	for input, want := range cases {
		if got := normalizeParakeetText(input); got != want {
			t.Errorf("normalize %q = %q, want %q", input, got, want)
		}
	}
}

func TestParakeetQualityAggregation(t *testing.T) {
	samples := []parakeetQualitySample{
		{"fr", "short", "Bonjour monde", "bonjour monde!"},
		{"en", "word", "Cat", "cat"}, {"en", "word", "cat", ""},
		{"en", "word", "cat", "dog"}, {"en", "word", "cat", "the cat cat"},
		{"en", "word", "cat", "a dog"}, {"en", "long", "one two", "one"},
	}
	got, err := scoreParakeetQuality(samples)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].language != "en" || got[0].lengthGroup != "word" || got[1].lengthGroup != "long" || got[2].language != "fr" {
		t.Fatalf("order/groups: %+v", got)
	}
	w := got[0]
	if w.count != 5 || w.wordHits != 1 || w.wordDeletions != 1 || w.wordSubstitutions != 2 || w.wordExtraOutputs != 3 {
		t.Fatalf("word counts: %+v", w)
	}
	var sc, sw, nc, nw float64
	for _, s := range samples[1:6] {
		c, w := textErrorRates(s.reference, s.recognition)
		sc += c
		sw += w
		c, w = textErrorRates(normalizeParakeetText(s.reference), normalizeParakeetText(s.recognition))
		nc += c
		nw += w
	}
	if math.Abs(w.strictCER-sc/5) > 1e-12 || math.Abs(w.strictWER-sw/5) > 1e-12 || math.Abs(w.normalizedCER-nc/5) > 1e-12 || math.Abs(w.normalizedWER-nw/5) > 1e-12 {
		t.Fatalf("macro metrics: %+v", w)
	}
	if got[2].normalizedWER != 0 || got[2].strictWER == 0 {
		t.Fatalf("strict/normalized: %+v", got[2])
	}
}

func TestParakeetQualityValidation(t *testing.T) {
	for _, s := range []parakeetQualitySample{{"", "word", "cat", ""}, {"  ", "word", "cat", ""}, {"en", "other", "cat", ""}, {"en", "short", "!", ""}, {"en", "word", "two words", ""}} {
		if _, err := scoreParakeetQuality([]parakeetQualitySample{s}); err == nil {
			t.Errorf("accepted invalid sample: %+v", s)
		}
	}
	if got, err := scoreParakeetQuality(nil); err != nil || len(got) != 0 {
		t.Fatalf("empty input: %v %v", got, err)
	}
}
