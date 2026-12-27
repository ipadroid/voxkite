package benchmarks

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestQualityDatasetPreflight(t *testing.T) {
	dir, explicit := os.LookupEnv("VOXKITE_EMBED_QUALITY_DATASET")
	report, skip, err := runQualityPreflightFromLookup(dir, explicit)
	if skip {
		t.Skip("quality dataset directory not configured")
	}
	if err != nil {
		t.Fatalf("quality dataset preflight failed: %v", err)
	}
	out, err := json.Marshal(report)
	if err != nil {
		t.Fatal("quality preflight report encoding failed")
	}
	fmt.Printf("quality_preflight_report=%s\n", out)
}

type preflightFixtureSpec struct {
	devCleanup      int
	devDocuments    int
	devQueries      int
	holdoutCleanup  int
	holdoutDocs     int
	holdoutQueries  []int // 每个域的 query 数量
	extraDirSuffix  string
	devCleanupRaw0  string
	devDocText0     string
	devQueryText0   string
	holdCleanupRaw1 string
	holdDocText1    string
	holdQueryText1  string
}

func buildPreflightFixture(t *testing.T, spec preflightFixtureSpec) string {
	t.Helper()
	base := t.TempDir()
	dir := base
	if spec.extraDirSuffix != "" {
		dir = filepath.Join(base, spec.extraDirSuffix)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{}

	writePartition := func(prefix string, nCleanup, nDocs int, queryCounts []int, isHoldout bool) {
		var cleanupBuf, docBuf, queryBuf strings.Builder
		for i := 0; i < nCleanup; i++ {
			raw := fmt.Sprintf("raw-%s-SENTINEL_RAW-%d", prefix, i)
			if !isHoldout && i == 0 && spec.devCleanupRaw0 != "" {
				raw = spec.devCleanupRaw0
			}
			if isHoldout && i == 1 && spec.holdCleanupRaw1 != "" {
				raw = spec.holdCleanupRaw1
			}
			line, err := json.Marshal(qualityCleanup{
				ID:              fmt.Sprintf("c-%s-SENTINEL_CID-%d", prefix, i),
				Language:        "zh",
				Raw:             raw,
				Gold:            fmt.Sprintf("gold-%s-SENTINEL_GOLD-%d", prefix, i),
				AllowedVariants: []string{},
				ProtectedValues: []string{},
				Tags:            []string{"SENTINEL_TAG"},
				Source:          "SENTINEL_SOURCE_SECRET",
				License:         "SENTINEL_LICENSE",
			})
			if err != nil {
				t.Fatal(err)
			}
			cleanupBuf.Write(line)
			cleanupBuf.WriteByte('\n')
		}

		for i := 0; i < nDocs; i++ {
			text := fmt.Sprintf("doc-%s-SENTINEL_DOC-%d", prefix, i)
			if !isHoldout && i == 0 && spec.devDocText0 != "" {
				text = spec.devDocText0
			}
			if isHoldout && i == 1 && spec.holdDocText1 != "" {
				text = spec.holdDocText1
			}
			line, err := json.Marshal(qualityDatasetDocument{
				ID:     fmt.Sprintf("d-%s-SENTINEL_DID-%d", prefix, i),
				Text:   text,
				Domain: "SENTINEL_DOMAIN_DOC",
			})
			if err != nil {
				t.Fatal(err)
			}
			docBuf.Write(line)
			docBuf.WriteByte('\n')
		}

		qIdx := 0
		for dIdx, count := range queryCounts {
			domain := fmt.Sprintf("SENTINEL_DOMAIN_%d", dIdx)
			for j := 0; j < count; j++ {
				text := fmt.Sprintf("query-%s-SENTINEL_Q-%d", prefix, qIdx)
				if !isHoldout && qIdx == 0 && spec.devQueryText0 != "" {
					text = spec.devQueryText0
				}
				if isHoldout && qIdx == 1 && spec.holdQueryText1 != "" {
					text = spec.holdQueryText1
				}
				docID := fmt.Sprintf("d-%s-SENTINEL_DID-%d", prefix, qIdx%nDocs)
				line, err := json.Marshal(qualityDatasetQuery{
					ID:        fmt.Sprintf("q-%s-SENTINEL_QID-%d", prefix, qIdx),
					Text:      text,
					Domain:    domain,
					Language:  "zh",
					Relevance: map[string]int{docID: 2},
				})
				if err != nil {
					t.Fatal(err)
				}
				queryBuf.Write(line)
				queryBuf.WriteByte('\n')
				qIdx++
			}
		}

		writeDatasetFile(t, dir, prefix+".cleanup.jsonl", cleanupBuf.String(), files)
		writeDatasetFile(t, dir, prefix+".documents.jsonl", docBuf.String(), files)
		writeDatasetFile(t, dir, prefix+".queries.jsonl", queryBuf.String(), files)
	}

	writePartition("dev", spec.devCleanup, spec.devDocuments, []int{spec.devQueries}, false)
	writePartition("holdout", spec.holdoutCleanup, spec.holdoutDocs, spec.holdoutQueries, true)

	manifest, err := json.Marshal(qualityDatasetManifest{
		Version: "1",
		Source:  "SENTINEL_MANIFEST_SOURCE_CREDENTIAL",
		License: "SENTINEL_MANIFEST_LICENSE",
		Files:   files,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), manifest, 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func validPreflightSpec() preflightFixtureSpec {
	return preflightFixtureSpec{
		devCleanup:     1,
		devDocuments:   1,
		devQueries:     1,
		holdoutCleanup: 120,
		holdoutDocs:    400,
		holdoutQueries: []int{30, 30, 30, 30},
		extraDirSuffix: "SENTINEL_DIR_PATH",
	}
}

func assertSanitized(t *testing.T, s, dir string) {
	t.Helper()
	forbidden := []string{
		dir,
		"SENTINEL_",
		"dev.cleanup.jsonl",
		"holdout.cleanup.jsonl",
		"dev.documents.jsonl",
		"holdout.documents.jsonl",
		"dev.queries.jsonl",
		"holdout.queries.jsonl",
		"manifest.json",
	}
	for _, token := range forbidden {
		if token != "" && strings.Contains(s, token) {
			t.Fatalf("output leaks %q: %s", token, s)
		}
	}
}

func TestQualityPreflightValidBoundary(t *testing.T) {
	dir := buildPreflightFixture(t, validPreflightSpec())
	report, skip, err := runQualityPreflightFromLookup(dir, true)
	if skip || err != nil {
		t.Fatalf("expected pass, got skip=%v err=%v", skip, err)
	}
	if report.Status != "ok" ||
		report.DevCleanupCount != 1 ||
		report.DevDocumentCount != 1 ||
		report.DevQueryCount != 1 ||
		report.HoldoutCleanupCount != 120 ||
		report.HoldoutDocumentCount != 400 ||
		report.HoldoutQueryCount != 120 ||
		report.HoldoutQualifyingDomains != 4 {
		t.Fatalf("unexpected report: %+v", report)
	}
	b, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	assertSanitized(t, string(b), dir)
}

func TestQualityPreflightThresholdBoundaries(t *testing.T) {
	cases := []struct {
		name     string
		mutate   func(*preflightFixtureSpec)
		wantCode string
	}{
		{
			name:     "cleanup 119",
			mutate:   func(s *preflightFixtureSpec) { s.holdoutCleanup = 119 },
			wantCode: "holdout_cleanup_below_min",
		},
		{
			name:     "queries 119",
			mutate:   func(s *preflightFixtureSpec) { s.holdoutQueries = []int{30, 30, 30, 29} },
			wantCode: "holdout_queries_below_min",
		},
		{
			name:     "documents 399",
			mutate:   func(s *preflightFixtureSpec) { s.holdoutDocs = 399 },
			wantCode: "holdout_documents_below_min",
		},
		{
			name:     "only 3 domains meet 30",
			mutate:   func(s *preflightFixtureSpec) { s.holdoutQueries = []int{35, 35, 30, 20} },
			wantCode: "holdout_domains_below_min",
		},
		{
			name:     "only 3 domains total",
			mutate:   func(s *preflightFixtureSpec) { s.holdoutQueries = []int{40, 40, 40} },
			wantCode: "holdout_domains_below_min",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spec := validPreflightSpec()
			tc.mutate(&spec)
			dir := buildPreflightFixture(t, spec)
			_, skip, err := runQualityPreflightFromLookup(dir, true)
			if skip || err == nil {
				t.Fatalf("expected failure, got skip=%v err=%v", skip, err)
			}
			if !strings.Contains(err.Error(), tc.wantCode) {
				t.Fatalf("expected error containing %q, got %q", tc.wantCode, err.Error())
			}
			assertSanitized(t, err.Error(), dir)
		})
	}
}

func TestQualityPreflightDuplicates(t *testing.T) {
	cases := []struct {
		name     string
		mutate   func(*preflightFixtureSpec)
		wantCode string
	}{
		{
			name: "cross dev-holdout cleanup",
			mutate: func(s *preflightFixtureSpec) {
				s.devCleanupRaw0 = "  SENTINEL_SHARED_CLEANUP\t\n"
				s.holdCleanupRaw1 = "SENTINEL_SHARED_CLEANUP"
			},
			wantCode: "cross_partition_duplicate_cleanup",
		},
		{
			name: "cross dev-holdout query",
			mutate: func(s *preflightFixtureSpec) {
				s.devQueryText0 = "SENTINEL_SHARED_QUERY   two"
				s.holdQueryText1 = "\tSENTINEL_SHARED_QUERY two\n"
			},
			wantCode: "cross_partition_duplicate_query",
		},
		{
			name: "cross dev-holdout document",
			mutate: func(s *preflightFixtureSpec) {
				s.devDocText0 = "SENTINEL_SHARED_DOC\nline"
				s.holdDocText1 = "  SENTINEL_SHARED_DOC   line  "
			},
			wantCode: "cross_partition_duplicate_document",
		},
		{
			name: "holdout internal cleanup",
			mutate: func(s *preflightFixtureSpec) {
				s.holdCleanupRaw1 = "  raw-holdout-SENTINEL_RAW-0 \t"
			},
			wantCode: "holdout_duplicate_cleanup",
		},
		{
			name: "holdout internal query",
			mutate: func(s *preflightFixtureSpec) {
				s.holdQueryText1 = "\nquery-holdout-SENTINEL_Q-0  "
			},
			wantCode: "holdout_duplicate_query",
		},
		{
			name: "holdout internal document",
			mutate: func(s *preflightFixtureSpec) {
				s.holdDocText1 = "  doc-holdout-SENTINEL_DOC-0\t"
			},
			wantCode: "holdout_duplicate_document",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spec := validPreflightSpec()
			tc.mutate(&spec)
			dir := buildPreflightFixture(t, spec)
			_, skip, err := runQualityPreflightFromLookup(dir, true)
			if skip || err == nil {
				t.Fatalf("expected failure, got skip=%v err=%v", skip, err)
			}
			if !strings.Contains(err.Error(), tc.wantCode) {
				t.Fatalf("expected error containing %q, got %q", tc.wantCode, err.Error())
			}
			assertSanitized(t, err.Error(), dir)
		})
	}
}

func TestQualityPreflightEnvAndLoaderErrors(t *testing.T) {
	t.Run("unset skips", func(t *testing.T) {
		_, skip, err := runQualityPreflightFromLookup("", false)
		if !skip || err != nil {
			t.Fatalf("expected skip, got skip=%v err=%v", skip, err)
		}
	})
	t.Run("explicit empty fails", func(t *testing.T) {
		for _, val := range []string{"", "   "} {
			_, skip, err := runQualityPreflightFromLookup(val, true)
			if skip || err == nil || !strings.Contains(err.Error(), "dataset_path_empty") {
				t.Fatalf("val=%q: skip=%v err=%v", val, skip, err)
			}
		}
	})
	t.Run("missing dir fails", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "SENTINEL_MISSING_DIR")
		_, skip, err := runQualityPreflightFromLookup(missing, true)
		if skip || err == nil || !strings.Contains(err.Error(), "dataset_load_failed") {
			t.Fatalf("expected dataset_load_failed, got skip=%v err=%v", skip, err)
		}
		assertSanitized(t, err.Error(), missing)
	})
	t.Run("empty dir fails", func(t *testing.T) {
		emptyDir := filepath.Join(t.TempDir(), "SENTINEL_EMPTY_DIR")
		if err := os.MkdirAll(emptyDir, 0o700); err != nil {
			t.Fatal(err)
		}
		_, skip, err := runQualityPreflightFromLookup(emptyDir, true)
		if skip || err == nil || !strings.Contains(err.Error(), "dataset_load_failed") {
			t.Fatalf("expected dataset_load_failed, got skip=%v err=%v", skip, err)
		}
		assertSanitized(t, err.Error(), emptyDir)
	})
	t.Run("hash mismatch fails", func(t *testing.T) {
		dir := buildPreflightFixture(t, validPreflightSpec())
		if err := os.WriteFile(filepath.Join(dir, "holdout.documents.jsonl"), []byte("SENTINEL_TAMPERED\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, skip, err := runQualityPreflightFromLookup(dir, true)
		if skip || err == nil || !strings.Contains(err.Error(), "dataset_load_failed") {
			t.Fatalf("expected dataset_load_failed, got skip=%v err=%v", skip, err)
		}
		assertSanitized(t, err.Error(), dir)
	})
}
