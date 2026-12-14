package benchmarks

import (
	"math"
	"reflect"
	"testing"
)

func TestEmbeddingRankingAndMetrics(t *testing.T) {
	docs := []qualityDocument{{"b", "s", []float64{1, 0}}, {"a", "s", []float64{1, 0}}, {"c", "s", []float64{0, 1}}}
	original := []qualityDocument{{"b", "s", []float64{1, 0}}, {"a", "s", []float64{1, 0}}, {"c", "s", []float64{0, 1}}}
	ranked, err := rankDocuments("s", []float64{1, 0}, docs)
	if err != nil {
		t.Fatal(err)
	}
	if ranked[0].id != "a" || ranked[1].id != "b" || ranked[2].id != "c" || ranked[0].score != 1 || ranked[2].score != 0 {
		t.Fatalf("ranking: %+v", ranked)
	}
	if !reflect.DeepEqual(docs, original) {
		t.Fatal("input modified")
	}
	got, err := retrievalMetrics(ranked, map[string]int{"a": 1, "c": 2, "b": 0}, 1)
	if err != nil {
		t.Fatal(err)
	}
	wantNDCG := (1 + 3/math.Log2(4)) / (3 + 1/math.Log2(3))
	if got.recall != .5 || got.hit != 1 || got.mrr != 1 || math.Abs(got.ndcg-wantNDCG) > 1e-12 {
		t.Fatalf("metrics: %+v", got)
	}
	got, err = retrievalMetrics(ranked, map[string]int{"c": 1}, 2)
	if err != nil || got.recall != 0 || got.hit != 0 || math.Abs(got.mrr-1.0/3) > 1e-12 {
		t.Fatalf("miss: %+v, %v", got, err)
	}
}

func TestQualityInvalidInputs(t *testing.T) {
	valid := []qualityDocument{{"a", "s", []float64{1, 0}}}
	cases := []struct {
		name, space string
		query       []float64
		docs        []qualityDocument
	}{
		{"empty space", "", []float64{1}, valid}, {"zero", "s", []float64{0, 0}, valid},
		{"dimension", "s", []float64{1}, valid}, {"space", "x", []float64{1, 0}, valid},
		{"nonfinite query", "s", []float64{math.NaN(), 0}, valid},
		{"nonfinite doc", "s", []float64{1, 0}, []qualityDocument{{"a", "s", []float64{math.Inf(1), 0}}}},
		{"duplicate", "s", []float64{1, 0}, append(append([]qualityDocument{}, valid...), valid...)},
		{"empty id", "s", []float64{1, 0}, []qualityDocument{{"", "s", []float64{1, 0}}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := rankDocuments(tc.space, tc.query, tc.docs); err == nil {
				t.Fatal("expected error")
			}
		})
	}
	ranked, err := rankDocuments("s", []float64{1, 0}, valid)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		gold map[string]int
		k    int
	}{{map[string]int{}, 1}, {map[string]int{"a": 0}, 1}, {map[string]int{"missing": 0}, 1}, {map[string]int{"a": 3}, 1}, {map[string]int{"a": 1}, 0}} {
		if _, err := retrievalMetrics(ranked, tc.gold, tc.k); err == nil {
			t.Fatalf("expected error: %+v", tc)
		}
	}
}

func TestTextErrorRates(t *testing.T) {
	for _, tc := range []struct {
		ref, hyp string
		cer, wer float64
	}{{"abc", "adc", 1.0 / 3, 1}, {"你 好!", "你 好?", .25, .5}, {"A  b", "A b", .25, 0}, {"", "", 0, 0}, {"", "x", 1, 1}, {"a", "a b", 2, 1}} {
		cer, wer := textErrorRates(tc.ref, tc.hyp)
		if math.Abs(cer-tc.cer) > 1e-12 || math.Abs(wer-tc.wer) > 1e-12 {
			t.Errorf("%q/%q: %v %v", tc.ref, tc.hyp, cer, wer)
		}
	}
}

func TestQualityNormAndP95(t *testing.T) {
	norm, err := vectorNorm([]float64{3, 4})
	if err != nil || norm != 5 {
		t.Fatalf("norm %v %v", norm, err)
	}
	summary, err := summarizeSamples([]float64{20, 1, 19, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18})
	if err != nil || summary.p95 != 19 {
		t.Fatalf("p95 %+v %v", summary, err)
	}
}

func TestRetrievalCutoffAtTen(t *testing.T) {
	ranked := make([]scoredDocument, 11)
	for i := range ranked {
		ranked[i] = scoredDocument{id: string(rune('a' + i)), score: float64(11 - i)}
	}
	got, err := retrievalMetrics(ranked, map[string]int{"k": 2}, 11)
	if err != nil || got.recall != 1 || got.hit != 1 || got.mrr != 0 || got.ndcg != 0 {
		t.Fatalf("cutoff: %+v, %v", got, err)
	}
}

func TestQualityCosineForSubnormalComponents(t *testing.T) {
	tiny := math.SmallestNonzeroFloat64
	ranked, err := rankDocuments("space", []float64{tiny, tiny}, []qualityDocument{
		{id: "same", space: "space", vector: []float64{tiny, tiny}},
		{id: "axis", space: "space", vector: []float64{tiny, 0}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if ranked[0].id != "same" || math.Abs(ranked[0].score-1) > 1e-12 ||
		math.Abs(ranked[1].score-math.Sqrt(0.5)) > 1e-12 {
		t.Fatalf("cosine for finite subnormal vectors: %+v", ranked)
	}
}
