//go:build native

package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/llmruntime"
	"github.com/ipadroid/voxkite/internal/scheduler"
	"github.com/ipadroid/voxkite/internal/transcript"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/llamacpp"
	"github.com/ipadroid/voxkite/providers/mock"
)

// The paths of the real runtime and of the real model.
const (
	nativeRuntimeDir = "Library/Caches/voxkite/runtime/llama.cpp/b13051/llama-b13051"
	nativeModelFile  = "Library/Caches/voxkite/models/llm/Qwen3-0.6B-Q4_K_M.gguf"
)

// nativeText is the transcript the native tests hand to the model.
const nativeText = "今天 天气 很 好 我们 去 公园 吧"

// nativePaths returns the runtime directory and the model file of this
// machine.
//
// A machine without the runtime or without the model makes the native test
// skip: it never fails and it never downloads anything.
func nativePaths(t *testing.T) (string, string) {
	t.Helper()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skipf("the home directory is not available: %v", err)
	}
	runtimeDir := filepath.Join(home, nativeRuntimeDir)
	modelPath := filepath.Join(home, nativeModelFile)
	if _, err := os.Stat(filepath.Join(runtimeDir, llmruntime.ServerEntrypoint)); err != nil {
		t.Skipf("the llama.cpp runtime is not installed: %v", err)
	}
	if _, err := os.Stat(modelPath); err != nil {
		t.Skipf("the model is not installed: %v", err)
	}
	return runtimeDir, modelPath
}

// nativeSupervisor builds the supervisor of the managed llama-server.
//
// The supervisor starts the server itself and unloads it again after the
// idle period, so that the test observes the real lifecycle of the runtime.
func nativeSupervisor(t *testing.T, idleUnload time.Duration) *llmruntime.Supervisor {
	t.Helper()
	runtimeDir, modelPath := nativePaths(t)
	sup, err := llmruntime.NewSupervisor(llmruntime.SupervisorOptions{
		InstallDir: runtimeDir,
		ModelPath:  modelPath,
		Threads:    4,
		IdleUnload: idleUnload,
	})
	if err != nil {
		t.Fatalf("new supervisor: %v", err)
	}
	t.Cleanup(func() {
		if err := sup.Close(); err != nil {
			t.Errorf("close the supervisor: %v", err)
		}
	})
	return sup
}

// nativeServer adapts the supervisor of the runtime to the server interface
// of the llama.cpp provider.
type nativeServer struct {
	sup *llmruntime.Supervisor
}

// Acquire starts the server when it is not running.
func (s *nativeServer) Acquire(ctx context.Context) (llamacpp.Endpoint, error) {
	endpoint, err := s.sup.Acquire(ctx)
	if err != nil {
		return llamacpp.Endpoint{}, err
	}
	return llamacpp.Endpoint{BaseURL: endpoint.BaseURL, APIKey: endpoint.APIKey}, nil
}

// Release marks the request as finished.
func (s *nativeServer) Release() error { return s.sup.Release() }

// Close stops the server.
func (s *nativeServer) Close() error { return s.sup.Close() }

// nativeProcessor builds the text processor of the native tests.
func nativeProcessor(t *testing.T, server llamacpp.Server) *transcript.Processor {
	t.Helper()
	runtimeDir, modelPath := nativePaths(t)
	rewriter, err := llamacpp.New(llamacpp.Options{
		Mode:       llamacpp.ModeManaged,
		Model:      "qwen3-0.6b-q4-k-m",
		ModelPath:  modelPath,
		RuntimeDir: runtimeDir,
		Timeout:    180 * time.Second,
		// The greedy sampling keeps the answer of the model stable: the
		// test asserts the contract of the rewrite, not the luck of the
		// sampler.
		Temperature: 0,
		Threads:     4,
		CtxSize:     2048,
		IdleUnload:  10 * time.Second,
		Server:      server,
	})
	if err != nil {
		t.Fatalf("new rewriter: %v", err)
	}
	t.Cleanup(func() {
		if err := rewriter.Close(); err != nil {
			t.Errorf("close the rewriter: %v", err)
		}
	})
	normalizer, err := transcript.NewNormalizer(transcript.NormalizeOptions{CollapseWhitespace: true})
	if err != nil {
		t.Fatalf("new normalizer: %v", err)
	}
	return transcript.NewProcessor(normalizer, rewriter)
}

// TestNativeRewriteRunsOnTheHeavyLane runs one real rewrite on the heavy
// lane of the scheduler.
//
// The test records the input, the output of the model, the selected text and
// the corrected event. It asserts that the thinking mode of the model is
// really off.
func TestNativeRewriteRunsOnTheHeavyLane(t *testing.T) {
	recorder := &rewriteRecorder{}
	sup := nativeSupervisor(t, 10*time.Second)
	processor := nativeProcessor(t, &nativeServer{sup: sup})
	rig := newRewriteRig(t, rigOptions{
		vad:       mock.VADOptions{Mode: mock.VADFrameProbability, Script: speechScript(10, 20)},
		asr:       mock.ASROptions{TextFunc: func(buf speech.AudioBuffer, call int) string { return nativeText }},
		cfg:       speech.SessionConfig{Mode: speech.ModeSmart},
		processor: processor,
		onEvent:   recorder.record,
	})

	ctx := context.Background()
	if err := rig.engine.Audio(ctx, rewriteChunk(30*windowSamples)); err != nil {
		t.Fatalf("audio: %v", err)
	}
	if err := rig.engine.Flush(ctx); err != nil {
		t.Fatalf("flush: %v", err)
	}
	rewriteWaitFor(t, "the transcript", func() bool {
		return len(rig.sink.transcripts()) == 1
	})
	got := rig.sink.transcripts()[0]

	t.Logf("raw text:      %q", got.RawText)
	t.Logf("normalized:    %q", got.NormalizedText)
	t.Logf("rewritten:     %q", got.RewrittenText)
	t.Logf("selected:      %q", got.SelectedText)
	t.Logf("warnings:      %v", got.Warnings)

	if got.RawText != nativeText {
		t.Fatalf("raw text = %q, want %q", got.RawText, nativeText)
	}
	if strings.Contains(strings.ToLower(got.RewrittenText), "<think>") {
		t.Error("the answer of the model holds a thinking fragment")
	}
	switch {
	case got.RewrittenText != "":
		// The answer of the model passed the deterministic check: the
		// selected text is the answer and the session reports one
		// corrected text.
		if len(got.Warnings) != 0 {
			t.Fatalf("the warnings are %v, want none", got.Warnings)
		}
		if got.SelectedText != got.RewrittenText {
			t.Fatalf("selected text = %q, want the rewritten text %q", got.SelectedText, got.RewrittenText)
		}
		if len(rig.sink.corrections) != 1 {
			t.Fatalf("corrected events = %d, want 1", len(rig.sink.corrections))
		}
		t.Log("the answer of the model was accepted")
	case strings.Contains(strings.Join(got.Warnings, ";"), "rewriter output rejected"):
		// The deterministic check rejected the answer of the model: the
		// session keeps the raw text and reports no corrected text.
		if got.SelectedText != got.RawText {
			t.Fatalf("selected text = %q, want the raw text %q", got.SelectedText, got.RawText)
		}
		if len(rig.sink.corrections) != 0 {
			t.Fatalf("corrected events = %d, want 0", len(rig.sink.corrections))
		}
		t.Log("the answer of the model was rejected by the deterministic check")
	default:
		t.Fatalf("the transcript is %+v, want a rewrite or a rejected answer", got)
	}
	tasks := recorder.rewriteTasks()
	if len(tasks) != 1 {
		t.Fatalf("the heavy lane ran %d post-processing tasks, want 1", len(tasks))
	}
	if tasks[0].Lane != scheduler.LaneHeavy {
		t.Fatalf("the lane of the post-processing is %q, want %q", tasks[0].Lane, scheduler.LaneHeavy)
	}
	if tasks[0].Priority >= 0 {
		t.Fatalf("the priority of the post-processing is %d, want a priority below the decodes", tasks[0].Priority)
	}
	rewriteWaitFor(t, "the heavy slot to be free", func() bool {
		return rig.scheduler.Stats().HeavyRunning == 0
	})
}

// TestNativeRewriteFallsBackToRawWhenTheHeavySlotIsBusy runs the real
// pipeline while the heavy lane is busy.
//
// The post-processing never gets the heavy slot: the model is never called
// and the transcript keeps the raw text with a warning.
func TestNativeRewriteFallsBackToRawWhenTheHeavySlotIsBusy(t *testing.T) {
	sup := nativeSupervisor(t, 10*time.Second)
	processor := nativeProcessor(t, &nativeServer{sup: sup})
	decoder := newBlockingASR(nativeText)
	rig := newRewriteRig(t, rigOptions{
		vad:       mock.VADOptions{Mode: mock.VADFrameProbability, Script: speechScript(10, 20)},
		cfg:       speech.SessionConfig{Mode: speech.ModeSmart},
		processor: processor,
		tweak:     func(o *Options) { o.ASR = decoder },
	})
	blocker := newHeavyBlocker()
	defer blocker.releaseTask()

	ctx := context.Background()
	if err := rig.engine.Audio(ctx, rewriteChunk(30*windowSamples)); err != nil {
		t.Fatalf("audio: %v", err)
	}
	if err := rig.engine.Flush(ctx); err != nil {
		t.Fatalf("flush: %v", err)
	}
	decoder.enter(t)
	submitBlocker(t, rig.scheduler, "blocker", blocker)
	decoder.releaseDecode()

	rewriteWaitFor(t, "the transcript", func() bool {
		return len(rig.sink.transcripts()) == 1
	})
	got := rig.sink.transcripts()[0]

	t.Logf("raw text:      %q", got.RawText)
	t.Logf("selected:      %q", got.SelectedText)
	t.Logf("warnings:      %v", got.Warnings)

	if got.SelectedText != got.RawText {
		t.Fatalf("selected text = %q, want the raw text %q", got.SelectedText, got.RawText)
	}
	if got.RewrittenText != "" {
		t.Fatalf("rewritten text = %q, want an empty text", got.RewrittenText)
	}
	if !strings.Contains(strings.Join(got.Warnings, ";"), "rewrite skipped") {
		t.Fatalf("the warnings are %v, want a warning about the skipped post-processing", got.Warnings)
	}
	if sup.Running() {
		t.Fatal("the runtime runs although the model was never called")
	}
}

// TestNativeTheRuntimeIsUnloadedAfterTheIdlePeriod runs one real rewrite and
// waits for the idle period.
//
// The runtime unloads the server again: the supervisor holds no process
// anymore.
func TestNativeTheRuntimeIsUnloadedAfterTheIdlePeriod(t *testing.T) {
	sup := nativeSupervisor(t, 5*time.Second)
	processor := nativeProcessor(t, &nativeServer{sup: sup})
	rig := newRewriteRig(t, rigOptions{
		vad:       mock.VADOptions{Mode: mock.VADFrameProbability, Script: speechScript(10, 20)},
		asr:       mock.ASROptions{TextFunc: func(buf speech.AudioBuffer, call int) string { return nativeText }},
		cfg:       speech.SessionConfig{Mode: speech.ModeSmart},
		processor: processor,
	})

	ctx := context.Background()
	if err := rig.engine.Audio(ctx, rewriteChunk(30*windowSamples)); err != nil {
		t.Fatalf("audio: %v", err)
	}
	if err := rig.engine.Flush(ctx); err != nil {
		t.Fatalf("flush: %v", err)
	}
	rewriteWaitFor(t, "the transcript", func() bool {
		return len(rig.sink.transcripts()) == 1
	})
	if !sup.Running() {
		t.Fatal("the runtime does not run after the post-processing")
	}
	t.Logf("the runtime runs, the idle period is 5s")

	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		if !sup.Running() {
			t.Logf("the runtime was unloaded after the idle period")
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("the runtime still runs after the idle period")
}
