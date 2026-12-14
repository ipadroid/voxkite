package benchmarks

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestKeywordQualityReport(t *testing.T) {
	dir := datasetFixture(t)
	rewriteFixture(t, dir, "dev.documents.jsonl", "{\"id\":\"a\",\"text\":\"apple\",\"domain\":\"x\"}\n{\"id\":\"b\",\"text\":\"banana\",\"domain\":\"x\"}\n")
	rewriteFixture(t, dir, "dev.queries.jsonl", "{\"id\":\"q1\",\"text\":\"apple\",\"domain\":\"z\",\"language\":\"zh\",\"relevance\":{\"a\":2}}\n{\"id\":\"q2\",\"text\":\"apple\",\"domain\":\"a\",\"language\":\"en\",\"relevance\":{\"b\":1}}\n")
	dataset, _, err := loadQualityDataset(dir, true, true)
	if err != nil {
		t.Fatal(err)
	}
	a, err := keywordQualityReportJSON(dataset)
	if err != nil {
		t.Fatal(err)
	}
	b, err := keywordQualityReportJSON(dataset)
	if err != nil || string(a) != string(b) {
		t.Fatalf("report not deterministic: %v", err)
	}
	var report keywordQualityReport
	if err := json.Unmarshal(a, &report); err != nil {
		t.Fatal(err)
	}
	if report.BaselineID != "bm25-v1" || report.ManifestVersion != "1" || len(report.SHA256) != 6 {
		t.Fatalf("metadata: %+v", report)
	}
	if report.Dev.DocumentCount != 2 || report.Dev.Overall.Count != 2 || report.Dev.Overall.MRRAt10 != .75 || report.Dev.Overall.RecallAt5 != 1 {
		t.Fatalf("dev: %+v", report.Dev)
	}
	if len(report.Dev.Domain) != 2 || report.Dev.Domain[0].Label != "a" || report.Dev.Domain[1].Label != "z" || report.Dev.Domain[0].MRRAt10 != .5 {
		t.Fatalf("domains: %+v", report.Dev.Domain)
	}
	if len(report.Dev.Language) != 2 || report.Dev.Language[0].Label != "en" || report.Holdout.Overall.Count != 1 {
		t.Fatalf("partition grouping: %+v", report)
	}
	for _, forbidden := range []string{"apple", "banana", "q1", "q2", dir, "synthetic", "relevance"} {
		if strings.Contains(string(a), forbidden) {
			t.Fatalf("report leaks %q: %s", forbidden, a)
		}
	}
}

func TestKeywordQualityConfig(t *testing.T) {
	for _, tc := range []struct {
		dir      string
		explicit bool
		strict   string
		ok, skip bool
	}{
		{"", false, "", true, true}, {"", false, "0", true, true}, {"", false, "1", false, false}, {"", true, "0", false, false}, {"x", true, "yes", false, false}, {"x", true, "", true, false},
	} {
		_, skip, err := keywordQualityConfig(tc.dir, tc.explicit, tc.strict)
		if (err == nil) != tc.ok || skip != tc.skip {
			t.Errorf("%+v: skip=%v err=%v", tc, skip, err)
		}
	}
}

func TestCollectEmbeddingKeywordQuality(t *testing.T) {
	dir, explicit := os.LookupEnv("VOXKITE_EMBED_QUALITY_DATASET")
	strict, strictSet := os.LookupEnv("VOXKITE_EMBED_QUALITY_STRICT")
	if strictSet && strict == "" {
		t.Fatal("VOXKITE_EMBED_QUALITY_STRICT must be 0 or 1")
	}
	isStrict, skip, err := keywordQualityConfig(dir, explicit, strict)
	if err != nil {
		t.Fatalf("invalid quality report configuration: %v", err)
	}
	if skip {
		t.Skip("quality dataset directory not configured")
	}
	dataset, skip, err := loadQualityDataset(dir, explicit, isStrict)
	if err != nil || skip {
		t.Fatal("quality dataset missing or invalid")
	}
	report, err := keywordQualityReportJSON(dataset)
	if err != nil {
		t.Fatal("quality report calculation failed")
	}
	fmt.Printf("embedding_keyword_report=%s\n", report)
}
