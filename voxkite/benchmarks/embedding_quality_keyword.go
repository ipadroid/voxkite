package benchmarks

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"unicode"
)

const keywordK1 = 1.2
const keywordB = 0.75

type keywordDocument struct {
	id          string
	length      int
	frequencies map[string]int
}

type keywordIndex struct {
	documents         []keywordDocument
	documentFrequency map[string]int
	averageLength     float64
}

// keywordTokens splits Han and Japanese kana into individual runes, while
// keeping other consecutive letters and digits together with attached marks.
func keywordTokens(text string) []string {
	var tokens []string
	var word strings.Builder
	flush := func() {
		if word.Len() > 0 {
			tokens = append(tokens, word.String())
			word.Reset()
		}
	}
	for _, r := range strings.ToLower(text) {
		if unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana) {
			flush()
			tokens = append(tokens, string(r))
		} else if unicode.IsLetter(r) || unicode.IsDigit(r) {
			word.WriteRune(r)
		} else if unicode.IsMark(r) && word.Len() > 0 {
			word.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return tokens
}

// newKeywordIndex builds independent statistics for the supplied partition.
func newKeywordIndex(docs []qualityDatasetDocument) (*keywordIndex, error) {
	if len(docs) == 0 {
		return nil, fmt.Errorf("empty corpus")
	}
	index := &keywordIndex{documentFrequency: make(map[string]int), documents: make([]keywordDocument, 0, len(docs))}
	seen := make(map[string]bool, len(docs))
	total := 0
	for _, doc := range docs {
		if blank(doc.ID) || seen[doc.ID] {
			return nil, fmt.Errorf("empty or duplicate document ID %q", doc.ID)
		}
		seen[doc.ID] = true
		tokens := keywordTokens(doc.Text)
		entry := keywordDocument{id: doc.ID, length: len(tokens), frequencies: make(map[string]int)}
		for _, token := range tokens {
			entry.frequencies[token]++
		}
		for token := range entry.frequencies {
			index.documentFrequency[token]++
		}
		total += len(tokens)
		index.documents = append(index.documents, entry)
	}
	index.averageLength = float64(total) / float64(len(docs))
	return index, nil
}

func (index *keywordIndex) rank(query qualityDatasetQuery) []scoredDocument {
	tokens := keywordTokens(query.Text)
	unique := make([]string, 0, len(tokens))
	seen := make(map[string]bool, len(tokens))
	for _, token := range tokens {
		if !seen[token] {
			seen[token] = true
			unique = append(unique, token)
		}
	}
	ranked := make([]scoredDocument, 0, len(index.documents))
	for _, doc := range index.documents {
		score := 0.0
		for _, token := range unique {
			tf := doc.frequencies[token]
			if tf == 0 {
				continue
			}
			df := index.documentFrequency[token]
			idf := math.Log1p((float64(len(index.documents)-df) + 0.5) / (float64(df) + 0.5))
			frequency := float64(tf)
			score += idf * frequency * (keywordK1 + 1) / (frequency + keywordK1*(1-keywordB+keywordB*float64(doc.length)/index.averageLength))
		}
		ranked = append(ranked, scoredDocument{id: doc.id, score: score})
	}
	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].score == ranked[j].score {
			return ranked[i].id < ranked[j].id
		}
		return ranked[i].score > ranked[j].score
	})
	return ranked
}
