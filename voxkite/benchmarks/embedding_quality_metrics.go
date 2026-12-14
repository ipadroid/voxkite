package benchmarks

import (
	"fmt"
	"math"
	"sort"
	"strings"
)

type qualityDocument struct {
	id, space string
	vector    []float64
}
type scoredDocument struct {
	id    string
	score float64
}
type qualityMetrics struct{ recall, hit, mrr, ndcg float64 }

// scaledVectorNorm returns the absolute scale and the L2 norm after scaling.
func scaledVectorNorm(vector []float64) (scale, norm float64, err error) {
	for _, v := range vector {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, 0, fmt.Errorf("non-finite vector component")
		}
		scale = max(scale, math.Abs(v))
	}
	if scale == 0 {
		return 0, 0, fmt.Errorf("invalid vector norm")
	}
	for _, v := range vector {
		ratio := v / scale
		norm += ratio * ratio
	}
	return scale, math.Sqrt(norm), nil
}

func vectorNorm(vector []float64) (float64, error) {
	scale, norm, err := scaledVectorNorm(vector)
	if err != nil {
		return 0, err
	}
	result := scale * norm
	if math.IsInf(result, 0) {
		return 0, fmt.Errorf("invalid vector norm")
	}
	return result, nil
}

func rankDocuments(space string, query []float64, docs []qualityDocument) ([]scoredDocument, error) {
	if space == "" {
		return nil, fmt.Errorf("empty space ID")
	}
	qscale, qnorm, err := scaledVectorNorm(query)
	if err != nil {
		return nil, fmt.Errorf("query: %w", err)
	}
	ranked := make([]scoredDocument, 0, len(docs))
	seen := make(map[string]bool, len(docs))
	for _, doc := range docs {
		if doc.id == "" || seen[doc.id] {
			return nil, fmt.Errorf("empty or duplicate document ID %q", doc.id)
		}
		seen[doc.id] = true
		if doc.space != space || len(doc.vector) != len(query) {
			return nil, fmt.Errorf("document %q: incompatible space or dimension", doc.id)
		}
		scale, norm, err := scaledVectorNorm(doc.vector)
		if err != nil {
			return nil, fmt.Errorf("document %q: %w", doc.id, err)
		}
		score := 0.0
		for i, v := range query {
			score += (v / qscale / qnorm) * (doc.vector[i] / scale / norm)
		}
		ranked = append(ranked, scoredDocument{doc.id, score})
	}
	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].score == ranked[j].score {
			return ranked[i].id < ranked[j].id
		}
		return ranked[i].score > ranked[j].score
	})
	return ranked, nil
}

func retrievalMetrics(ranked []scoredDocument, gold map[string]int, k int) (qualityMetrics, error) {
	if k <= 0 {
		return qualityMetrics{}, fmt.Errorf("K must be positive")
	}
	ids := make(map[string]bool, len(ranked))
	for _, d := range ranked {
		if d.id == "" || ids[d.id] || math.IsNaN(d.score) || math.IsInf(d.score, 0) {
			return qualityMetrics{}, fmt.Errorf("invalid ranked document")
		}
		ids[d.id] = true
	}
	grades := make([]int, 0, len(gold))
	relevant := 0
	for id, grade := range gold {
		if !ids[id] {
			return qualityMetrics{}, fmt.Errorf("unknown gold ID %q", id)
		}
		if grade < 0 || grade > 2 {
			return qualityMetrics{}, fmt.Errorf("invalid relevance grade")
		}
		if grade > 0 {
			relevant++
			grades = append(grades, grade)
		}
	}
	if relevant == 0 {
		return qualityMetrics{}, fmt.Errorf("no positive gold documents")
	}
	result := qualityMetrics{}
	dcg := 0.0
	for i, doc := range ranked {
		grade := gold[doc.id]
		if grade > 0 && i < k {
			result.recall++
			result.hit = 1
		}
		if grade > 0 && i < 10 && result.mrr == 0 {
			result.mrr = 1 / float64(i+1)
		}
		if i < 10 {
			dcg += (math.Exp2(float64(grade)) - 1) / math.Log2(float64(i+2))
		}
	}
	result.recall /= float64(relevant)
	sort.Sort(sort.Reverse(sort.IntSlice(grades)))
	ideal := 0.0
	for i, grade := range grades {
		if i == 10 {
			break
		}
		ideal += (math.Exp2(float64(grade)) - 1) / math.Log2(float64(i+2))
	}
	result.ndcg = dcg / ideal
	return result, nil
}

// textErrorRates uses Levenshtein distance over Unicode code points for CER and
// Unicode whitespace-separated tokens for WER. Text is otherwise unchanged.
// An empty reference uses denominator one, so empty/empty is zero and each
// insertion contributes one error; rates can exceed one.
func textErrorRates(reference, hypothesis string) (float64, float64) {
	r, h := []rune(reference), []rune(hypothesis)
	rt, ht := strings.Fields(reference), strings.Fields(hypothesis)
	return errorRate(r, h), errorRate(rt, ht)
}

func errorRate[T comparable](reference, hypothesis []T) float64 {
	previous := make([]int, len(hypothesis)+1)
	for j := range previous {
		previous[j] = j
	}
	for i, a := range reference {
		current := make([]int, len(hypothesis)+1)
		current[0] = i + 1
		for j, b := range hypothesis {
			cost := 0
			if a != b {
				cost = 1
			}
			current[j+1] = min(current[j]+1, previous[j+1]+1, previous[j]+cost)
		}
		previous = current
	}
	denominator := len(reference)
	if denominator == 0 {
		denominator = 1
	}
	return float64(previous[len(hypothesis)]) / float64(denominator)
}
