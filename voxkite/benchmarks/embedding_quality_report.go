package benchmarks

import (
	"encoding/json"
	"fmt"
	"sort"
)

type keywordQualityAggregate struct {
	Count     int     `json:"count"`
	RecallAt5 float64 `json:"recall_at_5"`
	HitAt5    float64 `json:"hit_at_5"`
	MRRAt10   float64 `json:"mrr_at_10"`
	NDCGAt10  float64 `json:"ndcg_at_10"`
}
type keywordQualityGroup struct {
	Label string `json:"label"`
	keywordQualityAggregate
}
type keywordQualityPartition struct {
	DocumentCount int                     `json:"document_count"`
	Overall       keywordQualityAggregate `json:"overall"`
	Domain        []keywordQualityGroup   `json:"domain"`
	Language      []keywordQualityGroup   `json:"language"`
}
type keywordQualityReport struct {
	BaselineID      string                  `json:"baseline_id"`
	ManifestVersion string                  `json:"manifest_version"`
	SHA256          map[string]string       `json:"sha256"`
	Dev             keywordQualityPartition `json:"dev"`
	Holdout         keywordQualityPartition `json:"holdout"`
}

func (a *keywordQualityAggregate) add(m qualityMetrics) {
	a.Count++
	a.RecallAt5 += m.recall
	a.HitAt5 += m.hit
	a.MRRAt10 += m.mrr
	a.NDCGAt10 += m.ndcg
}
func (a *keywordQualityAggregate) average() {
	n := float64(a.Count)
	a.RecallAt5 /= n
	a.HitAt5 /= n
	a.MRRAt10 /= n
	a.NDCGAt10 /= n
}
func keywordQualityGroups(groups map[string]*keywordQualityAggregate) []keywordQualityGroup {
	labels := make([]string, 0, len(groups))
	for label := range groups {
		labels = append(labels, label)
	}
	sort.Strings(labels)
	result := make([]keywordQualityGroup, 0, len(labels))
	for _, label := range labels {
		aggregate := *groups[label]
		aggregate.average()
		result = append(result, keywordQualityGroup{Label: label, keywordQualityAggregate: aggregate})
	}
	return result
}
func keywordQualityPartitionReport(part qualityDatasetPartition) (keywordQualityPartition, error) {
	result := keywordQualityPartition{DocumentCount: len(part.Documents)}
	index, err := newKeywordIndex(part.Documents)
	if err != nil {
		return result, err
	}
	domains, languages := map[string]*keywordQualityAggregate{}, map[string]*keywordQualityAggregate{}
	for _, q := range part.Queries {
		metrics, err := retrievalMetrics(index.rank(q), q.Relevance, 5)
		if err != nil {
			return result, err
		}
		result.Overall.add(metrics)
		for _, pair := range []struct {
			groups map[string]*keywordQualityAggregate
			label  string
		}{{domains, q.Domain}, {languages, q.Language}} {
			if pair.groups[pair.label] == nil {
				pair.groups[pair.label] = &keywordQualityAggregate{}
			}
			pair.groups[pair.label].add(metrics)
		}
	}
	if result.Overall.Count == 0 {
		return result, fmt.Errorf("empty query partition")
	}
	result.Overall.average()
	result.Domain = keywordQualityGroups(domains)
	result.Language = keywordQualityGroups(languages)
	return result, nil
}
func keywordQualityReportJSON(dataset qualityDataset) ([]byte, error) {
	dev, err := keywordQualityPartitionReport(dataset.Dev)
	if err != nil {
		return nil, err
	}
	holdout, err := keywordQualityPartitionReport(dataset.Holdout)
	if err != nil {
		return nil, err
	}
	return json.Marshal(keywordQualityReport{BaselineID: "bm25-v1", ManifestVersion: dataset.Manifest.Version, SHA256: dataset.Manifest.Files, Dev: dev, Holdout: holdout})
}
func keywordQualityConfig(dir string, explicit bool, strict string) (bool, bool, error) {
	if strict != "" && strict != "0" && strict != "1" {
		return false, false, fmt.Errorf("invalid strict mode")
	}
	isStrict := strict == "1"
	if explicit && dir == "" {
		return isStrict, false, fmt.Errorf("empty dataset directory")
	}
	if !explicit {
		if isStrict {
			return isStrict, false, fmt.Errorf("dataset directory not configured")
		}
		return isStrict, true, nil
	}
	return isStrict, false, nil
}
