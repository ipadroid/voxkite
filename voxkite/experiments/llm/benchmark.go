package llm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// ModelSpec describes one candidate model of the benchmark.
type ModelSpec struct {
	ID        string `json:"id"`
	File      string `json:"file"`
	SHA256    string `json:"sha256"`
	SizeBytes int64  `json:"size_bytes"`
}

// DefaultModels returns the three candidates of G20-3 with their frozen
// digest and size. The values come from evidence/G20-0.md.
func DefaultModels() []ModelSpec {
	return []ModelSpec{
		{
			ID:        "qwen3-0.6b-q4-k-m",
			File:      "Qwen3-0.6B-Q4_K_M.gguf",
			SHA256:    "ac2d97712095a558e31573f62f466a3f9d93990898b0ec79d7c974c1780d524a",
			SizeBytes: 396705472,
		},
		{
			ID:        "qwen2.5-0.5b-instruct-q4-k-m",
			File:      "qwen2.5-0.5b-instruct-q4_k_m.gguf",
			SHA256:    "74a4da8c9fdbcd15bd1f6d01d621410d31c6fc00986f5eb687824e7b93d7a9db",
			SizeBytes: 491400032,
		},
		{
			ID:        "qwen3-0.6b-q8_0",
			File:      "Qwen3-0.6B-Q8_0.gguf",
			SHA256:    "9465e63a22add5354d9bb4b99e90117043c7124007664907259bd16d043bb031",
			SizeBytes: 639446688,
		},
	}
}

// BenchmarkConfig holds the parameters of a benchmark pass.
type BenchmarkConfig struct {
	RuntimeDir    string
	ModelsDir     string
	OutDir        string
	ThreadCounts  []int
	Models        []ModelSpec
	PortBase      int
	Request       RequestOptions
	SampleTimeout time.Duration
	MeasureStream bool
}

// RuntimeInfo records the runtime that produced the measurements.
type RuntimeInfo struct {
	BinaryPath    string `json:"binary_path"`
	VersionOutput string `json:"version_output"`
}

// ModelRun holds every measurement of one model and one thread configuration.
type ModelRun struct {
	ModelID                      string          `json:"model_id"`
	ModelFile                    string          `json:"model_file"`
	ModelSHA256                  string          `json:"model_sha256"`
	ModelSizeBytes               int64           `json:"model_size_bytes"`
	Threads                      int             `json:"threads"`
	Port                         int             `json:"port"`
	Runtime                      RuntimeInfo     `json:"runtime"`
	ColdStartSeconds             float64         `json:"cold_start_seconds"`
	Props                        Props           `json:"props"`
	PeakRSSKB                    int64           `json:"peak_rss_kb"`
	PeakRSSMiB                   float64         `json:"peak_rss_mib"`
	DurationSeconds              float64         `json:"duration_seconds"`
	ThinkingDisabled             bool            `json:"thinking_disabled"`
	ThinkingFailures             []string        `json:"thinking_failures"`
	OverallPassRate              float64         `json:"overall_pass_rate"`
	PassRateWithoutHallucination float64         `json:"pass_rate_without_hallucination"`
	Dimensions                   []DimensionStat `json:"dimensions"`
	TTFTMedianMS                 float64         `json:"ttft_median_ms"`
	PromptTokensPerS             float64         `json:"prompt_tokens_per_second_median"`
	GenerationTokensPerS         float64         `json:"generation_tokens_per_second_median"`
	ResponseMedianMS             float64         `json:"response_duration_median_ms"`
	Samples                      []SampleResult  `json:"samples"`
	LogPath                      string          `json:"log_path"`
	LogTail                      []string        `json:"log_tail"`
}

// ModelSummary aggregates a model over its thread configurations.
type ModelSummary struct {
	ModelID                      string          `json:"model_id"`
	ModelFile                    string          `json:"model_file"`
	Threads                      []int           `json:"threads"`
	OverallPassRate              float64         `json:"overall_pass_rate"`
	PassRateWithoutHallucination float64         `json:"pass_rate_without_hallucination"`
	Dimensions                   []DimensionStat `json:"dimensions"`
	TTFTMedianMS                 float64         `json:"ttft_median_ms"`
	PromptTokensPerS             float64         `json:"prompt_tokens_per_second_median"`
	GenerationTokensPerS         float64         `json:"generation_tokens_per_second_median"`
	ResponseMedianMS             float64         `json:"response_duration_median_ms"`
	PeakRSSMiB                   float64         `json:"peak_rss_mib"`
	ColdStartSeconds             []float64       `json:"cold_start_seconds"`
	ThinkingDisabled             bool            `json:"thinking_disabled"`
}

// BenchmarkReport is the raw result of a benchmark pass.
type BenchmarkReport struct {
	SchemaVersion int               `json:"schema_version"`
	TaskID        string            `json:"task_id"`
	GeneratedAt   string            `json:"generated_at"`
	Environment   map[string]string `json:"environment"`
	Request       RequestOptions    `json:"request"`
	SampleCount   int               `json:"sample_count"`
	Dimensions    []string          `json:"dimensions"`
	Runs          []ModelRun        `json:"runs"`
	Summary       []ModelSummary    `json:"summary"`
}

// VerifyModel checks the size and the digest of a model file.
func VerifyModel(path string, spec ModelSpec) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("stat model %q: %w", path, err)
	}
	if info.Size() != spec.SizeBytes {
		return fmt.Errorf("model %q has size %d, want %d", path, info.Size(), spec.SizeBytes)
	}
	file, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open model %q: %w", path, err)
	}
	defer file.Close()
	digest := sha256.New()
	if _, err := io.Copy(digest, file); err != nil {
		return fmt.Errorf("read model %q: %w", path, err)
	}
	got := hex.EncodeToString(digest.Sum(nil))
	if !strings.EqualFold(got, spec.SHA256) {
		return fmt.Errorf("model %q has sha256 %s, want %s", path, got, spec.SHA256)
	}
	return nil
}

// RunBenchmark runs the whole matrix and writes the raw results.
func RunBenchmark(ctx context.Context, cfg BenchmarkConfig) (*BenchmarkReport, error) {
	if len(cfg.Models) == 0 {
		return nil, fmt.Errorf("no model to benchmark")
	}
	if len(cfg.ThreadCounts) == 0 {
		return nil, fmt.Errorf("no thread configuration to benchmark")
	}
	if cfg.RuntimeDir == "" || cfg.ModelsDir == "" || cfg.OutDir == "" {
		return nil, fmt.Errorf("the runtime, model and output directories are required")
	}
	if cfg.SampleTimeout <= 0 {
		cfg.SampleTimeout = 120 * time.Second
	}

	samples, err := EmbeddedSampleSet()
	if err != nil {
		return nil, fmt.Errorf("load the sample set: %w", err)
	}
	if err := os.MkdirAll(cfg.OutDir, 0o755); err != nil {
		return nil, fmt.Errorf("create the output directory: %w", err)
	}
	logDir := filepath.Join(cfg.OutDir, "logs")
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		return nil, fmt.Errorf("create the log directory: %w", err)
	}

	binary := filepath.Join(cfg.RuntimeDir, "llama-server")
	version, err := exec.Command(binary, "--version").CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("read the runtime version: %w", err)
	}
	runtimeInfo := RuntimeInfo{BinaryPath: binary, VersionOutput: strings.TrimSpace(string(version))}

	for _, model := range cfg.Models {
		path := filepath.Join(cfg.ModelsDir, model.File)
		if err := VerifyModel(path, model); err != nil {
			return nil, err
		}
	}

	report := &BenchmarkReport{
		SchemaVersion: 1,
		TaskID:        "G20-3",
		GeneratedAt:   time.Now().Format(time.RFC3339),
		Environment:   captureEnvironment(),
		Request:       cfg.Request,
		SampleCount:   len(samples.Samples),
		Dimensions:    samples.Dimensions(),
	}

	port := cfg.PortBase
	for _, model := range cfg.Models {
		for _, threads := range cfg.ThreadCounts {
			port++
			run, err := runOnce(ctx, cfg, runtimeInfo, model, threads, port, samples)
			if err != nil {
				return nil, err
			}
			report.Runs = append(report.Runs, *run)
			if err := writeJSON(filepath.Join(cfg.OutDir, fmt.Sprintf("%s-t%d.json", model.ID, threads)), run); err != nil {
				return nil, err
			}
		}
	}
	report.Summary = summarize(report.Runs)
	if err := writeJSON(filepath.Join(cfg.OutDir, "summary.json"), report); err != nil {
		return nil, err
	}
	return report, nil
}

// runOnce benchmarks one model with one thread configuration.
func runOnce(ctx context.Context, cfg BenchmarkConfig, runtimeInfo RuntimeInfo, model ModelSpec, threads, port int, samples SampleSet) (*ModelRun, error) {
	spec := ServerSpec{
		BinaryPath:   runtimeInfo.BinaryPath,
		ModelPath:    filepath.Join(cfg.ModelsDir, model.File),
		Alias:        model.ID,
		Threads:      threads,
		Port:         port,
		ContextSize:  2048,
		Parallel:     1,
		GPULayers:    0,
		ReasoningOff: true,
	}
	logPath := filepath.Join(cfg.OutDir, "logs", fmt.Sprintf("%s-t%d.log", model.ID, threads))

	server, err := StartServer(ctx, spec, logPath)
	if err != nil {
		return nil, fmt.Errorf("start the server for %s with %d threads: %w", model.ID, threads, err)
	}
	stopped := false
	defer func() {
		if !stopped {
			_ = server.Stop()
		}
	}()

	client := NewClient(server.BaseURL, cfg.SampleTimeout)
	started := time.Now()
	results, err := RunSamples(ctx, RunOptions{
		Client:        client,
		Model:         model.ID,
		Samples:       samples.Samples,
		Request:       cfg.Request,
		MeasureStream: cfg.MeasureStream,
	})
	if err != nil {
		return nil, fmt.Errorf("run the samples of %s with %d threads: %w", model.ID, threads, err)
	}
	duration := time.Since(started)

	if err := server.Stop(); err != nil {
		return nil, fmt.Errorf("stop the server of %s: %w", model.ID, err)
	}
	stopped = true

	run := &ModelRun{
		ModelID:          model.ID,
		ModelFile:        model.File,
		ModelSHA256:      model.SHA256,
		ModelSizeBytes:   model.SizeBytes,
		Threads:          threads,
		Port:             port,
		Runtime:          runtimeInfo,
		ColdStartSeconds: server.ColdStart.Seconds(),
		Props:            server.Props,
		PeakRSSKB:        server.PeakRSSKB,
		PeakRSSMiB:       float64(server.PeakRSSKB) / 1024,
		DurationSeconds:  duration.Seconds(),
		Samples:          results,
		Dimensions:       Aggregate(results),
		LogPath:          logPath,
		LogTail:          logTail(logPath, 40),
	}

	passed := 0
	var ttft, promptRate, generationRate, responseMS []float64
	for _, result := range results {
		if result.Passed {
			passed++
		}
		if !result.Thinking.Disabled {
			run.ThinkingFailures = append(run.ThinkingFailures, result.SampleID)
		}
		if result.Stream != nil {
			ttft = append(ttft, result.Stream.TTFTMS)
		}
		promptRate = append(promptRate, result.Chat.Timings.PromptPerSecond)
		generationRate = append(generationRate, result.Chat.Timings.PredictedPerSecond)
		responseMS = append(responseMS, result.Chat.DurationMS)
	}
	if len(results) > 0 {
		run.OverallPassRate = float64(passed) / float64(len(results))
	}
	run.PassRateWithoutHallucination = PassRateExcluding(results, "hallucination")
	run.ThinkingDisabled = len(run.ThinkingFailures) == 0
	run.TTFTMedianMS = Median(ttft)
	run.PromptTokensPerS = Median(promptRate)
	run.GenerationTokensPerS = Median(generationRate)
	run.ResponseMedianMS = Median(responseMS)
	return run, nil
}

// summarize aggregates the runs of every model.
func summarize(runs []ModelRun) []ModelSummary {
	var order []string
	byModel := map[string][]ModelRun{}
	for _, run := range runs {
		if _, ok := byModel[run.ModelID]; !ok {
			order = append(order, run.ModelID)
		}
		byModel[run.ModelID] = append(byModel[run.ModelID], run)
	}
	out := make([]ModelSummary, 0, len(order))
	for _, modelID := range order {
		modelRuns := byModel[modelID]
		summary := ModelSummary{ModelID: modelID, ModelFile: modelRuns[0].ModelFile, ThinkingDisabled: true}
		var results []SampleResult
		var ttft, promptRate, generationRate, responseMS []float64
		for _, run := range modelRuns {
			summary.Threads = append(summary.Threads, run.Threads)
			summary.ColdStartSeconds = append(summary.ColdStartSeconds, run.ColdStartSeconds)
			results = append(results, run.Samples...)
			for _, result := range run.Samples {
				if result.Stream != nil {
					ttft = append(ttft, result.Stream.TTFTMS)
				}
				promptRate = append(promptRate, result.Chat.Timings.PromptPerSecond)
				generationRate = append(generationRate, result.Chat.Timings.PredictedPerSecond)
				responseMS = append(responseMS, result.Chat.DurationMS)
			}
			if !run.ThinkingDisabled {
				summary.ThinkingDisabled = false
			}
			if run.PeakRSSMiB > summary.PeakRSSMiB {
				summary.PeakRSSMiB = run.PeakRSSMiB
			}
		}
		summary.Dimensions = Aggregate(results)
		passed := 0
		for _, result := range results {
			if result.Passed {
				passed++
			}
		}
		if len(results) > 0 {
			summary.OverallPassRate = float64(passed) / float64(len(results))
		}
		summary.PassRateWithoutHallucination = PassRateExcluding(results, "hallucination")
		summary.TTFTMedianMS = Median(ttft)
		summary.PromptTokensPerS = Median(promptRate)
		summary.GenerationTokensPerS = Median(generationRate)
		summary.ResponseMedianMS = Median(responseMS)
		out = append(out, summary)
	}
	return out
}

// captureEnvironment records the state of the machine around the benchmark.
func captureEnvironment() map[string]string {
	environment := map[string]string{
		"uptime":         runCommand("uptime"),
		"cpu":            runCommand("sysctl", "-n", "machdep.cpu.brand_string"),
		"ncpu":           runCommand("sysctl", "-n", "hw.ncpu"),
		"os_version":     runCommand("sw_vers", "-productVersion"),
		"kernel":         runCommand("uname", "-a"),
		"go_version":     runCommand("go", "version"),
		"git_commit":     runCommand("git", "rev-parse", "HEAD"),
		"busy_processes": runCommand("sh", "-c", "ps -Ao pcpu,pmem,comm -r | head -n 12"),
	}
	return environment
}

// runCommand runs a command and returns its output.
func runCommand(name string, args ...string) string {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return fmt.Sprintf("unavailable: %v", err)
	}
	return strings.TrimSpace(string(out))
}

// logTail returns the last lines of the server log.
func logTail(path string, lines int) []string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	all := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(all) > lines {
		all = all[len(all)-lines:]
	}
	return all
}

// writeJSON writes a value as an indented JSON file.
func writeJSON(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return fmt.Errorf("encode %q: %w", path, err)
	}
	data = append(data, '\n')
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("write %q: %w", path, err)
	}
	return nil
}
