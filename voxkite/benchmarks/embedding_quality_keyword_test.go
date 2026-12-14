package benchmarks

import (
	"math"
	"reflect"
	"testing"
)

func TestKeywordTokens(t *testing.T) {
	got := keywordTokens("HELLO café e\u0301 中文かなカナ, A42!\u0301")
	want := []string{"hello", "café", "e\u0301", "中", "文", "か", "な", "カ", "ナ", "a42"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("tokens = %q, want %q", got, want)
	}
}

func TestKeywordRankingAndMetrics(t *testing.T) {
	docs := []qualityDatasetDocument{{ID: "b", Text: "cat cat dog"}, {ID: "a", Text: "cat dog"}, {ID: "c", Text: "中文"}, {ID: "empty", Text: "!!!"}}
	index, err := newKeywordIndex(docs)
	if err != nil {
		t.Fatal(err)
	}
	q := qualityDatasetQuery{Text: "CAT cat", Relevance: map[string]int{"b": 2, "a": 1}}
	ranked := index.rank(q)
	if len(ranked) != 4 || ranked[0].id != "b" || ranked[1].id != "a" || ranked[2].id != "c" || ranked[3].id != "empty" {
		t.Fatalf("ranking: %+v", ranked)
	}
	// N=4, df=2, average length=7/4, b has tf=2 and length=3.
	want := math.Log1p(2.5/2.5) * (2 * 2.2) / (2 + 1.2*(1-0.75+0.75*3/(7.0/4)))
	if math.Abs(ranked[0].score-want) > 1e-12 {
		t.Fatalf("score = %v, want %v", ranked[0].score, want)
	}
	metrics, err := retrievalMetrics(ranked, q.Relevance, 5)
	if err != nil {
		t.Fatal(err)
	}
	if metrics.recall != 1 || metrics.hit != 1 || metrics.mrr != 1 || metrics.ndcg != 1 {
		t.Fatalf("metrics: %+v", metrics)
	}
	for i := 0; i < 100; i++ {
		if !reflect.DeepEqual(ranked, index.rank(q)) {
			t.Fatal("nondeterministic ranking")
		}
	}
	chinese := index.rank(qualityDatasetQuery{Text: "中文"})
	if chinese[0].id != "c" || chinese[0].score <= 0 {
		t.Fatalf("Chinese: %+v", chinese)
	}
	zero := index.rank(qualityDatasetQuery{Text: "!?"})
	for i, d := range zero {
		if d.score != 0 || d.id != []string{"a", "b", "c", "empty"}[i] {
			t.Fatalf("zero ranking: %+v", zero)
		}
	}
}

func TestKeywordIndexValidationAndPartition(t *testing.T) {
	for _, docs := range [][]qualityDatasetDocument{nil, {{ID: ""}}, {{ID: "x"}, {ID: "x"}}} {
		if _, err := newKeywordIndex(docs); err == nil {
			t.Fatalf("accepted: %+v", docs)
		}
	}
	first, err := newKeywordIndex([]qualityDatasetDocument{{ID: "a", Text: "word"}})
	if err != nil {
		t.Fatal(err)
	}
	second, err := newKeywordIndex([]qualityDatasetDocument{{ID: "a", Text: "word"}, {ID: "b", Text: "other"}})
	if err != nil {
		t.Fatal(err)
	}
	if first.rank(qualityDatasetQuery{Text: "word"})[0].score == second.rank(qualityDatasetQuery{Text: "word"})[0].score {
		t.Fatal("partition statistics shared")
	}
	empty, err := newKeywordIndex([]qualityDatasetDocument{{ID: "b", Text: "!"}, {ID: "a", Text: "?"}})
	if err != nil {
		t.Fatal(err)
	}
	got := empty.rank(qualityDatasetQuery{Text: "word"})
	if got[0].id != "a" || got[0].score != 0 || got[1].score != 0 {
		t.Fatalf("empty token corpus: %+v", got)
	}
}
