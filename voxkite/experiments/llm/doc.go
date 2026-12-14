// Package llm holds the G20-3 benchmark of the three candidate local models.
//
// The benchmark compares Qwen3-0.6B (Q4_K_M and Q8_0) against
// Qwen2.5-0.5B-Instruct (Q4_K_M) on the same frozen sample set, with the same
// system prompt and with the same request parameters. The package produces raw
// measurements only: it never decides which model becomes the production
// default. That decision belongs to the orchestrator.
//
// The package is split in three layers:
//
//   - the frozen inputs: the sample set (samples.json) and the system prompt;
//   - the deterministic verdict: Evaluate scores a model output against a
//     sample without any language model in the loop, so a third party can
//     recompute every number from the raw results;
//   - the measurement harness: the llama.cpp client, the managed server
//     process and the benchmark driver.
//
// The default build never touches the network, the model cache or the runtime.
// The live benchmark lives behind the "native" build tag: see bench_native_test.go.
//
// The live benchmark is opt-in on two axes:
//
//   - it runs only when VOXKITE_LLM_BENCH holds "1", otherwise it skips
//     itself and a skipped test does not count as a native acceptance;
//   - it writes into a fresh temporary directory outside of the repository,
//     unless VOXKITE_LLM_RESULTS_DIR names an output directory on purpose.
//
// The committed baseline under experiments/llm/results is therefore never
// rewritten by a test run. The command line tool cmd/llmbench keeps its own
// --out flag: an explicit command line is a deliberate run.
package llm
