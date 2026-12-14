// Command llmbench runs the G20-3 benchmark of the three candidate models.
//
// It starts one managed llama-server per model and thread configuration,
// sends the frozen sample set to every server and writes the raw results into
// the output directory. The program measures only; it never picks a default
// model.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/ipadroid/voxkite/experiments/llm"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "llmbench:", err)
		os.Exit(1)
	}
}

func run() error {
	var (
		modelsDirFlag = flag.String("models-dir", "", "directory that holds the candidate gguf files")
		runtimeFlag   = flag.String("runtime-dir", "", "directory that holds the llama-server binary")
		outFlag       = flag.String("out", "results", "directory that receives the raw results")
		threadsFlag   = flag.String("threads", "2,4", "comma separated thread counts")
		modelsFlag    = flag.String("models", "", "comma separated model ids, empty for all candidates")
		portBase      = flag.Int("port-base", 18100, "first port of the benchmark")
		timeout       = flag.Duration("timeout", 120*time.Second, "timeout of one request")
		noStream      = flag.Bool("no-stream", false, "skip the streaming pass that measures the time to the first token")
	)
	flag.Parse()

	modelsDir := *modelsDirFlag
	if modelsDir == "" {
		dir, err := llm.DefaultModelsDir()
		if err != nil {
			return err
		}
		modelsDir = dir
	}
	runtimeDir := *runtimeFlag
	if runtimeDir == "" {
		dir, err := llm.DiscoverRuntimeDir()
		if err != nil {
			return err
		}
		runtimeDir = dir
	}
	threads, err := parseThreads(*threadsFlag)
	if err != nil {
		return err
	}
	models, err := selectModels(*modelsFlag)
	if err != nil {
		return err
	}

	config := llm.BenchmarkConfig{
		RuntimeDir:    runtimeDir,
		ModelsDir:     modelsDir,
		OutDir:        *outFlag,
		ThreadCounts:  threads,
		Models:        models,
		PortBase:      *portBase,
		Request:       llm.DefaultRequestOptions(),
		SampleTimeout: *timeout,
		MeasureStream: !*noStream,
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	report, err := llm.RunBenchmark(ctx, config)
	if err != nil {
		return err
	}
	printSummary(report)
	return nil
}

// parseThreads reads the comma separated thread counts.
func parseThreads(value string) ([]int, error) {
	var out []int
	for _, field := range strings.Split(value, ",") {
		field = strings.TrimSpace(field)
		if field == "" {
			continue
		}
		count, err := strconv.Atoi(field)
		if err != nil {
			return nil, fmt.Errorf("read the thread count %q: %w", field, err)
		}
		if count <= 0 {
			return nil, fmt.Errorf("the thread count %d is not positive", count)
		}
		out = append(out, count)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no thread count given")
	}
	return out, nil
}

// selectModels resolves the requested model ids.
func selectModels(value string) ([]llm.ModelSpec, error) {
	all := llm.DefaultModels()
	if strings.TrimSpace(value) == "" {
		return all, nil
	}
	var out []llm.ModelSpec
	for _, id := range strings.Split(value, ",") {
		id = strings.TrimSpace(id)
		found := false
		for _, model := range all {
			if model.ID == id {
				out = append(out, model)
				found = true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("unknown model id %q", id)
		}
	}
	return out, nil
}

// printSummary writes the comparison table to the standard output.
func printSummary(report *llm.BenchmarkReport) {
	fmt.Printf("%-32s %-8s %-10s %-10s %-10s %-10s %-10s %-8s\n",
		"model", "threads", "cold(s)", "ttft(ms)", "prompt/s", "gen/s", "rss(mib)", "pass")
	for _, run := range report.Runs {
		fmt.Printf("%-32s %-8d %-10.2f %-10.1f %-10.2f %-10.2f %-10.1f %-8.3f\n",
			run.ModelID, run.Threads, run.ColdStartSeconds, run.TTFTMedianMS,
			run.PromptTokensPerS, run.GenerationTokensPerS, run.PeakRSSMiB, run.OverallPassRate)
	}
	fmt.Println()
	for _, summary := range report.Summary {
		fmt.Printf("%s: overall %.3f, thinking disabled %v\n",
			summary.ModelID, summary.OverallPassRate, summary.ThinkingDisabled)
		for _, dimension := range summary.Dimensions {
			fmt.Printf("  %-24s %d/%d (%.3f)\n",
				dimension.Dimension, dimension.Passed, dimension.Total, dimension.PassRate)
		}
	}
}
