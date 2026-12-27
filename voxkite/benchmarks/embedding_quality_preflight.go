package benchmarks

import (
	"fmt"
	"strings"
)

const (
	preflightMinHoldoutCleanup   = 120
	preflightMinHoldoutQueries   = 120
	preflightMinHoldoutDocuments = 400
	preflightMinQualifyingDomain = 4
	preflightMinQueriesPerDomain = 30
)

// qualityPreflightReport 仅记录固定状态与数量统计，不包含文本、路径、ID、标签或来源信息。
type qualityPreflightReport struct {
	Status                   string `json:"status"`
	DevCleanupCount          int    `json:"dev_cleanup_count"`
	DevDocumentCount         int    `json:"dev_document_count"`
	DevQueryCount            int    `json:"dev_query_count"`
	HoldoutCleanupCount      int    `json:"holdout_cleanup_count"`
	HoldoutDocumentCount     int    `json:"holdout_document_count"`
	HoldoutQueryCount        int    `json:"holdout_query_count"`
	HoldoutQualifyingDomains int    `json:"holdout_qualifying_domains"`
}

// runQualityPreflightFromLookup 根据环境变量查找结果执行评测集预检。
// 未显式设置环境变量时返回 skip=true；显式设置空值、缺失或非法目录时返回脱敏错误。
func runQualityPreflightFromLookup(dir string, explicit bool) (qualityPreflightReport, bool, error) {
	if !explicit {
		return qualityPreflightReport{}, true, nil
	}
	if strings.TrimSpace(dir) == "" {
		return qualityPreflightReport{}, false, fmt.Errorf("dataset_path_empty")
	}
	dataset, skip, err := loadQualityDataset(dir, true, true)
	if err != nil || skip {
		// 不透传底层 loader 错误，避免泄漏路径、文件名、原始 ID 或内容片段。
		return qualityPreflightReport{}, false, fmt.Errorf("dataset_load_failed")
	}
	report, err := validateQualityDatasetPreflight(dataset)
	if err != nil {
		return qualityPreflightReport{}, false, err
	}
	return report, false, nil
}

// validateQualityDatasetPreflight 校验 holdout 规模、域分布及跨分区/保留集内部文本重复。
func validateQualityDatasetPreflight(dataset qualityDataset) (qualityPreflightReport, error) {
	var issues []string

	if len(dataset.Holdout.Cleanup) < preflightMinHoldoutCleanup {
		issues = append(issues, fmt.Sprintf("holdout_cleanup_below_min(count=%d,min=%d)", len(dataset.Holdout.Cleanup), preflightMinHoldoutCleanup))
	}
	if len(dataset.Holdout.Queries) < preflightMinHoldoutQueries {
		issues = append(issues, fmt.Sprintf("holdout_queries_below_min(count=%d,min=%d)", len(dataset.Holdout.Queries), preflightMinHoldoutQueries))
	}
	if len(dataset.Holdout.Documents) < preflightMinHoldoutDocuments {
		issues = append(issues, fmt.Sprintf("holdout_documents_below_min(count=%d,min=%d)", len(dataset.Holdout.Documents), preflightMinHoldoutDocuments))
	}

	qualifyingDomains := countQualifyingHoldoutDomains(dataset.Holdout.Queries)
	if qualifyingDomains < preflightMinQualifyingDomain {
		issues = append(issues, fmt.Sprintf("holdout_domains_below_min(count=%d,min=%d,min_queries_per_domain=%d)", qualifyingDomains, preflightMinQualifyingDomain, preflightMinQueriesPerDomain))
	}

	issues = append(issues, checkTextDuplicates("cleanup",
		extractCleanupRaw(dataset.Dev.Cleanup),
		extractCleanupRaw(dataset.Holdout.Cleanup),
	)...)
	issues = append(issues, checkTextDuplicates("query",
		extractQueryText(dataset.Dev.Queries),
		extractQueryText(dataset.Holdout.Queries),
	)...)
	issues = append(issues, checkTextDuplicates("document",
		extractDocumentText(dataset.Dev.Documents),
		extractDocumentText(dataset.Holdout.Documents),
	)...)

	if len(issues) > 0 {
		return qualityPreflightReport{}, fmt.Errorf("%s", strings.Join(issues, "; "))
	}

	return qualityPreflightReport{
		Status:                   "ok",
		DevCleanupCount:          len(dataset.Dev.Cleanup),
		DevDocumentCount:         len(dataset.Dev.Documents),
		DevQueryCount:            len(dataset.Dev.Queries),
		HoldoutCleanupCount:      len(dataset.Holdout.Cleanup),
		HoldoutDocumentCount:     len(dataset.Holdout.Documents),
		HoldoutQueryCount:        len(dataset.Holdout.Queries),
		HoldoutQualifyingDomains: qualifyingDomains,
	}, nil
}

func countQualifyingHoldoutDomains(queries []qualityDatasetQuery) int {
	counts := make(map[string]int)
	for _, q := range queries {
		domain := normalizePreflightText(q.Domain)
		counts[domain]++
	}
	qualifying := 0
	for _, n := range counts {
		if n >= preflightMinQueriesPerDomain {
			qualifying++
		}
	}
	return qualifying
}

func checkTextDuplicates(kind string, devTexts, holdoutTexts []string) []string {
	devSeen := make(map[string]struct{}, len(devTexts))
	for _, raw := range devTexts {
		devSeen[normalizePreflightText(raw)] = struct{}{}
	}
	holdoutSeen := make(map[string]struct{}, len(holdoutTexts))
	var crossDup, holdoutDup int
	for _, raw := range holdoutTexts {
		norm := normalizePreflightText(raw)
		if _, exists := devSeen[norm]; exists {
			crossDup++
		}
		if _, exists := holdoutSeen[norm]; exists {
			holdoutDup++
		}
		holdoutSeen[norm] = struct{}{}
	}
	var issues []string
	if crossDup > 0 {
		issues = append(issues, fmt.Sprintf("cross_partition_duplicate_%s(count=%d)", kind, crossDup))
	}
	if holdoutDup > 0 {
		issues = append(issues, fmt.Sprintf("holdout_duplicate_%s(count=%d)", kind, holdoutDup))
	}
	return issues
}

func normalizePreflightText(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func extractCleanupRaw(items []qualityCleanup) []string {
	out := make([]string, len(items))
	for i, item := range items {
		out[i] = item.Raw
	}
	return out
}

func extractQueryText(items []qualityDatasetQuery) []string {
	out := make([]string, len(items))
	for i, item := range items {
		out[i] = item.Text
	}
	return out
}

func extractDocumentText(items []qualityDatasetDocument) []string {
	out := make([]string, len(items))
	for i, item := range items {
		out[i] = item.Text
	}
	return out
}
