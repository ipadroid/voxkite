package benchmarks

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"
)

type benchmarkRun struct {
	runID, platform, cpu, os, goVersion, modelID, modelSHA256 string
	ramBytes                                                  int64
	threads                                                   int
	audioMS                                                   float64
	samples                                                   []benchmarkSample
}

type reportSample struct {
	Metric string  `json:"metric"`
	Warm   bool    `json:"warm"`
	Value  float64 `json:"value"`
}
type reportSummary struct {
	Metric string  `json:"metric"`
	Warm   bool    `json:"warm"`
	Count  int     `json:"count"`
	Min    float64 `json:"min"`
	P50    float64 `json:"p50"`
	P95    float64 `json:"p95"`
	Max    float64 `json:"max"`
}

func writeBenchmarkRun(w io.Writer, run benchmarkRun) error {
	if w == nil {
		return errors.New("write benchmark run: nil writer")
	}
	for _, field := range []struct{ name, value string }{
		{"run_id", run.runID},
		{"platform", run.platform},
		{"cpu", run.cpu},
		{"os", run.os},
		{"go_version", run.goVersion},
		{"model_id", run.modelID},
		{"model_sha256", run.modelSHA256},
	} {
		if strings.TrimSpace(field.value) == "" {
			return fmt.Errorf("write benchmark run: blank %s", field.name)
		}
	}
	if len(run.modelSHA256) != 64 {
		return errors.New("write benchmark run: invalid model_sha256")
	}
	if _, err := hex.DecodeString(run.modelSHA256); err != nil {
		return fmt.Errorf("write benchmark run: invalid model_sha256: %w", err)
	}
	if run.ramBytes <= 0 || run.threads <= 0 || run.audioMS <= 0 || math.IsNaN(run.audioMS) || math.IsInf(run.audioMS, 0) {
		return errors.New("write benchmark run: invalid numeric metadata")
	}
	summaries, err := summarizeMetrics(run.samples)
	if err != nil {
		return fmt.Errorf("write benchmark run: %w", err)
	}
	samples := make([]reportSample, 0, len(run.samples))
	for _, s := range run.samples {
		samples = append(samples, reportSample{s.metric, s.warm, s.value})
	}
	reports := make([]reportSummary, 0, len(summaries))
	for _, s := range summaries {
		reports = append(reports, reportSummary{s.metric, s.warm, s.count, s.min, s.p50, s.p95, s.max})
	}
	report := struct {
		RunID       string          `json:"run_id"`
		Platform    string          `json:"platform"`
		CPU         string          `json:"cpu"`
		RAM         int64           `json:"ram"`
		OS          string          `json:"os"`
		GoVersion   string          `json:"go_version"`
		ModelID     string          `json:"model_id"`
		ModelSHA256 string          `json:"model_sha256"`
		Threads     int             `json:"threads"`
		AudioMS     float64         `json:"audio_ms"`
		Samples     []reportSample  `json:"samples"`
		Summaries   []reportSummary `json:"summaries"`
	}{
		RunID:       run.runID,
		Platform:    run.platform,
		CPU:         run.cpu,
		RAM:         run.ramBytes,
		OS:          run.os,
		GoVersion:   run.goVersion,
		ModelID:     run.modelID,
		ModelSHA256: run.modelSHA256,
		Threads:     run.threads,
		AudioMS:     run.audioMS,
		Samples:     samples,
		Summaries:   reports,
	}
	return json.NewEncoder(w).Encode(report)
}
