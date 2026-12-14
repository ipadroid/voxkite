package llm

import (
	"os"
	"reflect"
	"testing"
)

func TestServerSpecArgsMatchTheFrozenStartup(t *testing.T) {
	spec := ServerSpec{
		BinaryPath:   "/opt/llama-server",
		ModelPath:    "/models/Qwen3-0.6B-Q4_K_M.gguf",
		Alias:        "qwen3-0.6b-q4-k-m",
		Threads:      2,
		Port:         18101,
		ContextSize:  2048,
		Parallel:     1,
		GPULayers:    0,
		ReasoningOff: true,
	}
	want := []string{
		"-m", "/models/Qwen3-0.6B-Q4_K_M.gguf",
		"--alias", "qwen3-0.6b-q4-k-m",
		"-c", "2048",
		"-t", "2",
		"-np", "1",
		"-ngl", "0",
		"--host", "127.0.0.1",
		"--port", "18101",
		"--reasoning", "off",
	}
	got := spec.Args()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("args = %v, want %v", got, want)
	}
}

func TestServerSpecArgsVaryOnlyThreads(t *testing.T) {
	base := ServerSpec{
		BinaryPath:   "b",
		ModelPath:    "m",
		Alias:        "a",
		Threads:      2,
		Port:         18000,
		ContextSize:  2048,
		Parallel:     1,
		GPULayers:    0,
		ReasoningOff: true,
	}
	four := base
	four.Threads = 4
	baseArgs, fourArgs := base.Args(), four.Args()
	if len(baseArgs) != len(fourArgs) {
		t.Fatalf("arg counts differ: %d vs %d", len(baseArgs), len(fourArgs))
	}
	diff := 0
	for i := range baseArgs {
		if baseArgs[i] != fourArgs[i] {
			diff++
		}
	}
	if diff != 1 {
		t.Errorf("%d arguments differ between the thread configurations, want exactly 1", diff)
	}
}

func TestSampleRSSReportsAValueForTheCurrentProcess(t *testing.T) {
	rss, err := SampleRSS(os.Getpid())
	if err != nil {
		t.Fatalf("SampleRSS: %v", err)
	}
	if rss <= 0 {
		t.Errorf("rss = %d, want a positive value", rss)
	}
}

func TestSampleRSSFailsForAnUnknownProcess(t *testing.T) {
	if _, err := SampleRSS(999999); err == nil {
		t.Fatal("SampleRSS accepted an unknown pid")
	}
}
