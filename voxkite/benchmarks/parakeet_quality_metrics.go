package benchmarks

import (
	"fmt"
	"sort"
	"strings"
	"unicode"
)

type parakeetQualitySample struct{ language, lengthGroup, reference, recognition string }
type parakeetQualityGroup struct {
	language, lengthGroup                                        string
	count                                                        int
	strictWER, strictCER, normalizedWER, normalizedCER           float64
	wordHits, wordDeletions, wordSubstitutions, wordExtraOutputs int
}

func parakeetWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r)
}

func normalizeParakeetText(text string) string {
	runes := []rune(text)
	var b strings.Builder
	separated := true
	for i, r := range runes {
		if parakeetWordRune(r) {
			b.WriteRune(unicode.ToLower(r))
			separated = false
			continue
		}
		if (r == '\'' || r == '’') && i > 0 && i+1 < len(runes) && parakeetWordRune(runes[i-1]) && parakeetWordRune(runes[i+1]) {
			b.WriteByte('\'')
			separated = false
			continue
		}
		if !separated {
			b.WriteByte(' ')
			separated = true
		}
	}
	return strings.TrimSpace(b.String())
}

func scoreParakeetQuality(samples []parakeetQualitySample) ([]parakeetQualityGroup, error) {
	type key struct{ language, group string }
	groups := make(map[key]*parakeetQualityGroup)
	for i, s := range samples {
		if strings.TrimSpace(s.language) == "" {
			return nil, fmt.Errorf("sample %d: missing language", i)
		}
		if s.lengthGroup != "word" && s.lengthGroup != "short" && s.lengthGroup != "long" {
			return nil, fmt.Errorf("sample %d: invalid length group", i)
		}
		ref, hyp := normalizeParakeetText(s.reference), normalizeParakeetText(s.recognition)
		if ref == "" {
			return nil, fmt.Errorf("sample %d: empty reference", i)
		}
		if s.lengthGroup == "word" && len(strings.Fields(ref)) != 1 {
			return nil, fmt.Errorf("sample %d: word reference must contain one word", i)
		}
		k := key{s.language, s.lengthGroup}
		g := groups[k]
		if g == nil {
			g = &parakeetQualityGroup{language: s.language, lengthGroup: s.lengthGroup}
			groups[k] = g
		}
		g.count++
		cer, wer := textErrorRates(s.reference, s.recognition)
		g.strictCER += cer
		g.strictWER += wer
		cer, wer = textErrorRates(ref, hyp)
		g.normalizedCER += cer
		g.normalizedWER += wer
		if s.lengthGroup == "word" {
			words := strings.Fields(hyp)
			if len(words) == 0 {
				g.wordDeletions++
			} else if len(words) == 1 && words[0] == ref {
				g.wordHits++
			} else {
				found := false
				for _, word := range words {
					if word == ref {
						found = true
						break
					}
				}
				if !found {
					g.wordSubstitutions++
				}
				g.wordExtraOutputs += len(words) - 1
			}
		}
	}
	result := make([]parakeetQualityGroup, 0, len(groups))
	for _, g := range groups {
		n := float64(g.count)
		g.strictCER /= n
		g.strictWER /= n
		g.normalizedCER /= n
		g.normalizedWER /= n
		result = append(result, *g)
	}
	order := map[string]int{"word": 0, "short": 1, "long": 2}
	sort.Slice(result, func(i, j int) bool {
		if result[i].language != result[j].language {
			return result[i].language < result[j].language
		}
		return order[result[i].lengthGroup] < order[result[j].lengthGroup]
	})
	return result, nil
}
