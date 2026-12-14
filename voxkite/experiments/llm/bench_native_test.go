//go:build native

package llm

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestBenchmarkMatrix runs the live benchmark of the three candidate models.
//
// The test needs the real llama.cpp runtime and the real gguf files of the
// machine. It skips itself with a clear message when they are absent. A
// skipped test does not count as a native acceptance.
//
// The test is opt-in: it runs only when VOXKITE_LLM_BENCH holds "1". Every
// other value, including an unset variable, skips the test, so that a plain
// "go test -tags native" never starts a llama.cpp server.
//
// The run writes its raw results into a fresh temporary directory outside of
// the repository. It writes into the repository only when the operator points
// VOXKITE_LLM_RESULTS_DIR at a directory on purpose, for instance at
// experiments/llm/results when the committed baseline has to be regenerated.
func TestBenchmarkMatrix(t *testing.T) {
	if !benchEnabled(os.Getenv) {
		t.Skipf("the live benchmark is opt-in: set %s=1 to run it. A skipped test does not count as a native acceptance",
			BenchOptInEnv)
	}
	resultsDir, temporary, err := resolveResultsDir(os.Getenv, "")
	if err != nil {
		t.Fatalf("resolveResultsDir: %v", err)
	}
	if temporary {
		defer func() {
			if err := os.RemoveAll(resultsDir); err != nil {
				t.Errorf("remove the temporary results directory %q: %v", resultsDir, err)
			}
		}()
	}
	runtimeDir := os.Getenv("VOXKITE_LLM_RUNTIME_DIR")
	if runtimeDir == "" {
		discovered, err := DiscoverRuntimeDir()
		if err != nil {
			t.Skipf("no llama.cpp runtime on this machine: %v", err)
		}
		runtimeDir = discovered
	}
	modelsDir := os.Getenv("VOXKITE_LLM_MODELS_DIR")
	if modelsDir == "" {
		discovered, err := DefaultModelsDir()
		if err != nil {
			t.Skipf("no model cache on this machine: %v", err)
		}
		modelsDir = discovered
	}
	binary := filepath.Join(runtimeDir, "llama-server")
	if _, err := os.Stat(binary); err != nil {
		t.Skipf("the runtime binary %q is missing: %v", binary, err)
	}

	models := DefaultModels()
	for _, model := range models {
		path := filepath.Join(modelsDir, model.File)
		if _, err := os.Stat(path); err != nil {
			t.Skipf("the model %q is missing: %v", path, err)
		}
	}

	samples, err := EmbeddedSampleSet()
	if err != nil {
		t.Fatalf("EmbeddedSampleSet: %v", err)
	}

	config := BenchmarkConfig{
		RuntimeDir:    runtimeDir,
		ModelsDir:     modelsDir,
		OutDir:        resultsDir,
		ThreadCounts:  []int{2, 4},
		Models:        models,
		PortBase:      18100,
		Request:       DefaultRequestOptions(),
		SampleTimeout: 120 * time.Second,
		MeasureStream: true,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Minute)
	defer cancel()

	report, err := RunBenchmark(ctx, config)
	if err != nil {
		t.Fatalf("RunBenchmark: %v", err)
	}

	wantRuns := len(config.Models) * len(config.ThreadCounts)
	if len(report.Runs) != wantRuns {
		t.Fatalf("runs = %d, want %d", len(report.Runs), wantRuns)
	}
	for _, run := range report.Runs {
		if len(run.Samples) != len(samples.Samples) {
			t.Errorf("%s with %d threads: samples = %d, want %d",
				run.ModelID, run.Threads, len(run.Samples), len(samples.Samples))
		}
		if run.ColdStartSeconds <= 0 {
			t.Errorf("%s with %d threads: the cold start was not measured", run.ModelID, run.Threads)
		}
		if run.PeakRSSKB <= 0 {
			t.Errorf("%s with %d threads: the peak rss was not measured", run.ModelID, run.Threads)
		}
		if run.Props.BuildInfo == "" {
			t.Errorf("%s with %d threads: the properties of the server were not read", run.ModelID, run.Threads)
		}
		for _, sample := range run.Samples {
			if sample.Output == "" {
				t.Errorf("%s with %d threads: sample %q has no output",
					run.ModelID, run.Threads, sample.SampleID)
			}
			if len(sample.Evaluation.Checks) == 0 {
				t.Errorf("%s with %d threads: sample %q has no verdict",
					run.ModelID, run.Threads, sample.SampleID)
			}
			if !sample.Thinking.Disabled {
				t.Errorf("%s with %d threads: sample %q did not disable the thinking: %s",
					run.ModelID, run.Threads, sample.SampleID, sample.Thinking.ReasoningContent)
			}
			if sample.Stream == nil {
				t.Errorf("%s with %d threads: sample %q has no time to the first token",
					run.ModelID, run.Threads, sample.SampleID)
				continue
			}
			if sample.Stream.TTFTMS <= 0 {
				t.Errorf("%s with %d threads: sample %q has a time to the first token of %v",
					run.ModelID, run.Threads, sample.SampleID, sample.Stream.TTFTMS)
			}
		}
	}
}
