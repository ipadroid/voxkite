//go:build native

package benchmarks

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	vclock "github.com/ipadroid/voxkite/internal/clock"
	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/internal/observability"
	"github.com/ipadroid/voxkite/pkg/audio"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/sherpa"
	"github.com/ipadroid/voxkite/runtime/embedded"
)

const idleRounds = 6
const idleInterval = 200 * time.Millisecond

func warmIdleFixture(tb testing.TB) sessionFixture {
	tb.Helper()
	fixture := newSessionFixture(tb)
	if _, err := fixture.measure(); err != nil {
		tb.Fatalf("warmup session failed: %s", fixture.safeError(err))
	}
	return fixture
}

func checkIdleModels(tb testing.TB, fixture sessionFixture) {
	tb.Helper()
	for _, id := range []string{sherpa.SenseVoiceModelID, sherpa.SileroVADModelID} {
		status, err := fixture.rt.ModelStatus(context.Background(), id)
		if err != nil {
			tb.Fatalf("model status: %v", err)
		}
		if status.State != model.StateReady || status.RefCount != 0 {
			tb.Fatalf("model %s is not idle: state=%s refs=%d", id, status.State, status.RefCount)
		}
	}
}

func sampleIdleWindow(tb testing.TB, fixture sessionFixture, stats observability.ProcStats) processResources {
	tb.Helper()
	checkIdleModels(tb, fixture)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	result, err := sampleProcessResources(ctx, []observability.ProcStats{stats}, idleRounds, idleInterval, vclock.New())
	cancel()
	if err != nil {
		tb.Fatalf("idle sampling failed: %v", err)
	}
	if result.peakRSSBytes <= 0 || result.steadyRSSBytes <= 0 || result.peakRSSBytes < result.steadyRSSBytes || math.IsNaN(result.cpuPercent) || math.IsInf(result.cpuPercent, 0) || result.cpuPercent < 0 {
		tb.Fatalf("invalid idle resource sample: %+v", result)
	}
	checkIdleModels(tb, fixture)
	return result
}

func TestCollectEmbeddedIdleResources(t *testing.T) {
	if os.Getenv("VOXKITE_BENCH_IDLE_RESOURCES") != "1" {
		t.Skip("set VOXKITE_BENCH_IDLE_RESOURCES=1 to enable idle resource collection")
	}
	report := os.Getenv("VOXKITE_BENCH_WARM_REPORT") == "1"
	if report && !warmReportSupported() {
		t.Skip("warm report requires macOS amd64")
	}
	if _, err := exec.LookPath("ps"); err != nil {
		t.Skip("process sampling unavailable: ps missing")
	}
	fixture := warmIdleFixture(t)
	result := sampleIdleWindow(t, fixture, observability.NewSelfProcStats())
	t.Logf("rounds=%d interval=%s sampled_idle_peak_rss_bytes=%d idle_steady_rss_bytes=%d idle_cpu_pct=%g (100%% = one logical core)", idleRounds, idleInterval, result.peakRSSBytes, result.steadyRSSBytes, result.cpuPercent)
	if report {
		samples := []benchmarkSample{
			{metric: "sampled_idle_peak_rss_bytes", warm: true, value: float64(result.peakRSSBytes)},
			{metric: "idle_steady_rss_bytes", warm: true, value: float64(result.steadyRSSBytes)},
			{metric: "idle_cpu_pct", warm: true, value: result.cpuPercent},
		}
		line, err := warmReport(samples, fixture.duration, sessionASRThreads)
		if err != nil {
			t.Fatalf("warm report: %v", err)
		}
		t.Logf("benchmark_run=%s", line)
	}
}

func BenchmarkEmbeddedIdleResources(b *testing.B) {
	if _, err := exec.LookPath("ps"); err != nil {
		b.Skip("process sampling unavailable: ps missing")
	}
	fixture := warmIdleFixture(b)
	checkIdleModels(b, fixture)
	stats := observability.NewSelfProcStats()
	if _, err := stats.Sample(); err != nil {
		b.Skipf("process sampling unavailable: %v", err)
	}
	var peak int64
	var steady, cpu float64
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		result := sampleIdleWindow(b, fixture, stats)
		if result.peakRSSBytes > peak {
			peak = result.peakRSSBytes
		}
		steady += float64(result.steadyRSSBytes)
		cpu += result.cpuPercent
	}
	b.StopTimer()
	b.ReportMetric(float64(peak), "sampled_idle_peak_rss_bytes")
	b.ReportMetric(steady/float64(b.N), "idle_steady_rss_bytes")
	b.ReportMetric(cpu/float64(b.N), "idle_cpu_pct")
}

const (
	// idleLongWindows is the number of long idle CPU windows of one run.
	idleLongWindows = 7
	// idleLongWindowDuration is the length of one long idle CPU window.
	idleLongWindowDuration = 30 * time.Second
	// idleLongSampleInterval is the interval of the fork free CPU readings
	// inside a long window.
	idleLongSampleInterval = 200 * time.Millisecond
	// idleCalibrationWindow is the length of one sampler overhead
	// calibration window.
	idleCalibrationWindow = 30 * time.Second
	// idleCPUThresholdPercent is the idle CPU threshold of the benchmark
	// design document. The task only changes the measurement method, the
	// threshold stays as it is.
	idleCPUThresholdPercent = 3.0
	// idleModelIdleTimeout is the idle timeout of the model manager during
	// the measurement. The default of the shipped configuration is 30m,
	// which is already longer than this run, but the measurement must stay
	// independent of the shipped default, so the timeout is pinned above
	// the length of the whole run.
	idleModelIdleTimeout = time.Hour
)

// idleWindowResult is one measured window of the long idle CPU run.
type idleWindowResult struct {
	Index         int     `json:"index"`
	DurationMS    int64   `json:"duration_ms"`
	RawCPUPercent float64 `json:"raw_cpu_percent"`
	NetCPUPercent float64 `json:"net_cpu_percent"`
	PeakRSSBytes  int64   `json:"peak_rss_bytes"`
}

// idleLegacyResult is one window of the legacy "ps" based measurement
// that runs in the same process as the fork free measurement.
type idleLegacyResult struct {
	Index          int     `json:"index"`
	DurationMS     int64   `json:"duration_ms"`
	CPUPercent     float64 `json:"cpu_percent"`
	PeakRSSBytes   int64   `json:"peak_rss_bytes"`
	SteadyRSSBytes int64   `json:"steady_rss_bytes"`
}

// idleSummary is the nearest rank summary of a set of window values.
type idleSummary struct {
	Count int     `json:"count"`
	Min   float64 `json:"min"`
	P50   float64 `json:"p50"`
	P95   float64 `json:"p95"`
	Max   float64 `json:"max"`
}

// idleCalibrationRun is one measurement of the calibration program.
type idleCalibrationRun struct {
	Mode                 string  `json:"mode"`
	WallSeconds          float64 `json:"wall_seconds"`
	SelfCPUPercent       float64 `json:"self_cpu_percent"`
	ChildrenCPUPercent   float64 `json:"children_cpu_percent"`
	PSReportedCPUPercent float64 `json:"ps_reported_cpu_percent"`
	Samples              int     `json:"samples"`
	Failures             int     `json:"failures"`
}

// idleCalibration holds the measured self overhead of the sampling loops.
type idleCalibration struct {
	WindowSeconds            float64 `json:"window_seconds"`
	SampleIntervalMS         int64   `json:"sample_interval_ms"`
	BaselineSelfCPUPercent   float64 `json:"baseline_self_cpu_percent"`
	ForkFreeSelfCPUPercent   float64 `json:"forkfree_self_cpu_percent"`
	ForkFreeOverheadPercent  float64 `json:"forkfree_overhead_percent"`
	LegacySelfCPUPercent     float64 `json:"legacy_self_cpu_percent"`
	LegacyChildrenCPUPercent float64 `json:"legacy_children_cpu_percent"`
	LegacyReportedCPUPercent float64 `json:"legacy_ps_reported_cpu_percent"`
}

// idleRunReport is the raw result file of the long idle CPU run.
type idleRunReport struct {
	Task              string             `json:"task"`
	CollectedAt       string             `json:"collected_at"`
	Platform          string             `json:"platform"`
	GoVersion         string             `json:"go_version"`
	LogicalCores      int                `json:"logical_cores"`
	ModelID           string             `json:"model_id"`
	ModelSHA256       string             `json:"model_sha256"`
	VADModelID        string             `json:"vad_model_id"`
	VADModelSHA256    string             `json:"vad_model_sha256"`
	ASRThreads        int                `json:"asr_threads"`
	ModelIdleTimeout  string             `json:"model_idle_timeout"`
	ModelsResident    bool               `json:"models_resident_during_run"`
	Windows           int                `json:"windows"`
	WindowDuration    string             `json:"window_duration"`
	SampleInterval    string             `json:"sample_interval"`
	CPUSamplingMethod string             `json:"cpu_sampling_method"`
	RSSSamplingMethod string             `json:"rss_sampling_method"`
	QuantileMethod    string             `json:"quantile_method"`
	LoadAverageBefore string             `json:"load_average_before"`
	LoadAverageAfter  string             `json:"load_average_after"`
	Calibration       idleCalibration    `json:"sampler_overhead_calibration"`
	WindowResults     []idleWindowResult `json:"window_results"`
	LegacyWindows     []idleLegacyResult `json:"legacy_ps_window_results"`
	RawSummary        idleSummary        `json:"idle_cpu_pct_raw_summary"`
	NetSummary        idleSummary        `json:"idle_cpu_pct_net_summary"`
	LegacySummary     idleSummary        `json:"legacy_ps_cpu_pct_summary"`
	LegacyChargeP50   float64            `json:"legacy_ps_minus_forkfree_p50"`
	ThresholdPercent  float64            `json:"threshold_percent"`
	MeetsThreshold    bool               `json:"meets_threshold"`
}

// idleSummaryOf converts a sample summary into its report form.
func idleSummaryOf(summary sampleSummary) idleSummary {
	return idleSummary{
		Count: summary.count,
		Min:   summary.min,
		P50:   summary.p50,
		P95:   summary.p95,
		Max:   summary.max,
	}
}

// idleModelCache returns the root of the read-only model cache.
func idleModelCache(tb testing.TB) string {
	tb.Helper()
	root := os.Getenv("VOXKITE_MODEL_CACHE")
	if root == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			tb.Skip("model cache unavailable; set VOXKITE_MODEL_CACHE")
			return ""
		}
		root = filepath.Join(home, "Library/Caches/voxkite/models")
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		tb.Skip("model cache unavailable at " + root)
		return ""
	}
	return root
}

// idleCatalogPath returns the path of the model catalog of the repository.
func idleCatalogPath(tb testing.TB) string {
	tb.Helper()
	for _, candidate := range []string{filepath.Join("..", "models", "catalog.json"), filepath.Join("models", "catalog.json")} {
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
			return candidate
		}
	}
	tb.Fatalf("model catalog not found relative to %s", idleWorkingDir(tb))
	return ""
}

// idleWorkingDir returns the working directory of the test.
func idleWorkingDir(tb testing.TB) string {
	tb.Helper()
	dir, err := os.Getwd()
	if err != nil {
		tb.Fatalf("cannot read the working directory: %v", err)
		return ""
	}
	return dir
}

// importIdleModels imports the frozen models from the read-only model cache
// into a temporary store outside the repository and returns the directories of
// the imported versions.
//
// The model cache and the default store stay untouched: the import copies the
// verified files into the temporary directory.
func importIdleModels(tb testing.TB) (string, string) {
	tb.Helper()
	cache := idleModelCache(tb)
	catalog, err := model.Load(idleCatalogPath(tb))
	if err != nil {
		tb.Fatalf("cannot load the model catalog: %v", err)
		return "", ""
	}
	store, err := model.NewStore(model.StoreOptions{Root: tb.TempDir()})
	if err != nil {
		tb.Fatalf("cannot create the temporary model store: %v", err)
		return "", ""
	}
	importOne := func(id, version string, sources []string) string {
		entry, ok := catalog.Find(id, version)
		if !ok {
			tb.Skipf("model %s@%s missing from the catalog", id, version)
			return ""
		}
		for _, source := range sources {
			if info, err := os.Stat(source); err != nil || !info.IsDir() {
				continue
			}
			if err := store.Import(context.Background(), entry, source); err != nil {
				tb.Fatalf("cannot import %s@%s from %s: %v", id, version, source, err)
				return ""
			}
			return store.Dir(entry.ID, entry.Version)
		}
		tb.Skipf("model %s@%s missing from the model cache", id, version)
		return ""
	}
	asrDir := importOne("sensevoice-int8", "2024-07-17", []string{
		filepath.Join(cache, "sensevoice-int8-2024-07-17"),
		filepath.Join(cache, "sensevoice-int8"),
	})
	vadDir := importOne("silero-vad", "v4", []string{filepath.Join(cache, "silero-vad")})
	return asrDir, vadDir
}

// idleLongFixture imports the frozen models into a temporary store and returns
// a runtime that loads them from there.
func idleLongFixture(tb testing.TB) sessionFixture {
	tb.Helper()
	asrDir, vadDir := importIdleModels(tb)
	buf := readSenseVoiceWAV(tb, filepath.Join(asrDir, "test_wavs", "en.wav"))
	pcm, err := audio.Float32ToPCM16(buf.Samples, nil)
	if err != nil {
		tb.Fatalf("cannot convert the fixture to PCM16: %v", err)
		return sessionFixture{}
	}
	format := speech.AudioFormat{Encoding: speech.EncodingPCM16, SampleRate: buf.Format.SampleRate, Channels: 1}
	var frames []speech.AudioFrame
	chunk := format.SampleRate / 10
	for start := 0; start < len(buf.Samples); start += chunk {
		end := start + chunk
		if end > len(buf.Samples) {
			end = len(buf.Samples)
		}
		frames = append(frames, speech.AudioFrame{Format: format, Data: pcm[2*start : 2*end], StartSample: int64(start)})
	}
	observer := &sessionDecodeObserver{now: time.Now}
	runtimeConfig := config.Default()
	runtimeConfig.Resources.ModelIdleTimeout = config.Duration(idleModelIdleTimeout)
	rt, err := embedded.New(embedded.Options{
		Config: &runtimeConfig,
		ASR:    sherpa.NewProvider(sherpa.Options{NumThreads: sessionASRThreads, Device: "cpu", CopyFactorObserver: observer}),
		VAD:    sherpa.NewVADProvider(sherpa.VADOptions{NumThreads: 1, Device: "cpu"}),
		Resolver: embedded.StaticResolver{Specs: map[string]speech.ModelSpec{
			sherpa.SenseVoiceModelID: {ID: sherpa.SenseVoiceModelID, Version: "2024-07-17", Path: asrDir},
			sherpa.SileroVADModelID:  {ID: sherpa.SileroVADModelID, Version: "v4", Path: vadDir},
		}},
	})
	if err != nil {
		tb.Fatalf("cannot create the embedded runtime: %v", err)
		return sessionFixture{}
	}
	if err := rt.Start(context.Background()); err != nil {
		tb.Fatalf("cannot start the embedded runtime: %v", err)
		return sessionFixture{}
	}
	tb.Cleanup(func() {
		if err := rt.Close(); err != nil {
			tb.Error("cannot close the embedded runtime")
		}
	})
	cfg := speech.SessionConfig{Model: sherpa.SenseVoiceModelID, Mode: speech.ModeRaw, Format: format, Segmentation: speech.SegmentationNative}
	measure := func() (time.Duration, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		return MeasureSessionFinish(ctx, rt, cfg, frames)
	}
	safeError := func(err error) string {
		message := strings.ReplaceAll(err.Error(), asrDir, "[ASR model]")
		return strings.ReplaceAll(message, vadDir, "[VAD model]")
	}
	return sessionFixture{rt: rt, cfg: cfg, frames: frames, observer: observer, duration: buf.Duration(), measure: measure, safeError: safeError}
}

// uptime reads the load average of the machine.
func uptime(tb testing.TB) string {
	tb.Helper()
	out, err := exec.Command("uptime").Output()
	if err != nil {
		tb.Logf("cannot read the load average: %v", err)
		return "unknown"
	}
	return strings.TrimSpace(string(out))
}

func TestIdleResultsDirDefaultUsesTempDir(t *testing.T) {
	t.Setenv("VOXKITE_BENCH_RESULTS_DIR", "")
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	workspace := t.TempDir()
	if err := os.Chdir(workspace); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(cwd); err != nil {
			t.Errorf("restore working directory: %v", err)
		}
	})
	dir := idleResultsDir(t)
	if !filepath.IsAbs(dir) {
		t.Errorf("default results directory must be absolute: %q", dir)
	}
	if _, err := os.Stat(filepath.Join(workspace, "results")); !os.IsNotExist(err) {
		t.Errorf("unexpected working-directory results: %v", err)
	}
}

func TestIdleResultsDirExplicitAndWrite(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested", "results")
	t.Setenv("VOXKITE_BENCH_RESULTS_DIR", dir)
	if got := idleResultsDir(t); got != dir {
		t.Fatalf("results directory = %q, want %q", got, dir)
	}
	path, digest := writeIdleResult(t, dir, "sample.json", map[string]int{"value": 1})
	if path != filepath.Join(dir, "sample.json") {
		t.Fatalf("result path = %q", path)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "{\n  \"value\": 1\n}\n" {
		t.Errorf("result content = %q", content)
	}
	sum := sha256.Sum256(content)
	if digest != hex.EncodeToString(sum[:]) {
		t.Errorf("digest = %q, want %x", digest, sum)
	}
}

// idleResultsDir returns the directory of the raw result files.
func idleResultsDir(tb testing.TB) string {
	tb.Helper()
	dir := os.Getenv("VOXKITE_BENCH_RESULTS_DIR")
	if dir == "" {
		dir = tb.TempDir()
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		tb.Fatalf("cannot create the results directory %s: %v", dir, err)
		return ""
	}
	return dir
}

// writeIdleResult writes a raw result file and returns its path and the
// SHA-256 digest of its content.
func writeIdleResult(tb testing.TB, dir, name string, payload any) (string, string) {
	tb.Helper()
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		tb.Fatalf("cannot encode %s: %v", name, err)
		return "", ""
	}
	content := append(data, '\n')
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, content, 0o600); err != nil {
		tb.Fatalf("cannot write %s: %v", path, err)
		return "", ""
	}
	digest := sha256.Sum256(content)
	return path, hex.EncodeToString(digest[:])
}

// legacyIdleWindows measures the idle CPU usage with the legacy "ps"
// sampler in the same process and with the same models as the fork free
// measurement.
//
// The difference to the fork free measurement is the CPU time that the
// legacy collector charged to the measured process, because the "ps" child
// process runs on the account of its parent.
func legacyIdleWindows(ctx context.Context, windows int, window time.Duration, interval time.Duration, clk vclock.Clock) ([]idleLegacyResult, error) {
	rounds := int(window/interval) + 1
	results := make([]idleLegacyResult, 0, windows)
	for index := 0; index < windows; index++ {
		sampled, err := sampleProcessResources(ctx, []observability.ProcStats{observability.NewSelfProcStats()}, rounds, interval, clk)
		if err != nil {
			return nil, fmt.Errorf("legacy idle window %d: %w", index, err)
		}
		if math.IsNaN(sampled.cpuPercent) || math.IsInf(sampled.cpuPercent, 0) || sampled.cpuPercent < 0 {
			return nil, fmt.Errorf("legacy idle window %d has an invalid cpu percentage", index)
		}
		results = append(results, idleLegacyResult{
			Index:          index,
			DurationMS:     window.Milliseconds(),
			CPUPercent:     sampled.cpuPercent,
			PeakRSSBytes:   sampled.peakRSSBytes,
			SteadyRSSBytes: sampled.steadyRSSBytes,
		})
	}
	return results, nil
}

// TestCollectEmbeddedIdleCPULongWindow measures the idle CPU usage of the
// embedded runtime in long windows.
//
// The CPU time comes from the resource usage interface of the operating
// system, so the sampler never forks and never charges its own overhead to the
// measured process. The resident set size is read once per window boundary.
//
// The run reports the raw value of every window and the net value that
// subtracts the calibrated self overhead of the sampling loop.
func TestCollectEmbeddedIdleCPULongWindow(t *testing.T) {
	if os.Getenv("VOXKITE_BENCH_IDLE_CPU_LONG") != "1" {
		t.Skip("set VOXKITE_BENCH_IDLE_CPU_LONG=1 to enable the long-window idle CPU collection")
	}
	if _, err := exec.LookPath("ps"); err != nil {
		t.Skip("process sampling unavailable: ps missing")
	}
	loadBefore := uptime(t)
	calibration := calibrateSamplerOverhead(t)
	fixture := idleLongFixture(t)
	if _, err := fixture.measure(); err != nil {
		t.Fatalf("warmup session failed: %s", fixture.safeError(err))
	}
	checkIdleModels(t, fixture)
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(idleLongWindows)*idleLongWindowDuration+10*time.Minute)
	defer cancel()
	windows, err := measureIdleCPUWindows(ctx, observability.NewSelfCPUTimeStats(), observability.NewSelfProcStats(),
		idleLongWindows, idleLongWindowDuration, idleLongSampleInterval, calibration.ForkFreeOverheadPercent, vclock.New())
	if err != nil {
		t.Fatalf("idle CPU measurement failed: %v", err)
	}
	if len(windows) != idleLongWindows {
		t.Fatalf("got %d windows, want %d", len(windows), idleLongWindows)
	}
	results := make([]idleWindowResult, 0, len(windows))
	raw := make([]float64, 0, len(windows))
	net := make([]float64, 0, len(windows))
	for _, w := range windows {
		if w.Duration < idleLongWindowDuration {
			t.Fatalf("window %d covered %v, want at least %v", w.Index, w.Duration, idleLongWindowDuration)
		}
		// The models must stay resident for the whole run, otherwise the
		// window would not measure the idle runtime of a loaded product.
		checkIdleModels(t, fixture)
		results = append(results, idleWindowResult{
			Index:         w.Index,
			DurationMS:    w.Duration.Milliseconds(),
			RawCPUPercent: w.RawCPUPercent,
			NetCPUPercent: w.NetCPUPercent,
			PeakRSSBytes:  w.PeakRSSBytes,
		})
		raw = append(raw, w.RawCPUPercent)
		net = append(net, w.NetCPUPercent)
	}
	legacy, err := legacyIdleWindows(ctx, idleLongWindows, idleLongWindowDuration, idleLongSampleInterval, vclock.New())
	if err != nil {
		t.Fatalf("legacy idle measurement failed: %v", err)
	}
	checkIdleModels(t, fixture)
	legacyValues := make([]float64, 0, len(legacy))
	for _, w := range legacy {
		legacyValues = append(legacyValues, w.CPUPercent)
	}
	legacySummary, err := summarizeSamples(legacyValues)
	if err != nil {
		t.Fatalf("cannot summarize the legacy idle CPU values: %v", err)
	}
	checkIdleModels(t, fixture)
	rawSummary, err := summarizeSamples(raw)
	if err != nil {
		t.Fatalf("cannot summarize the raw idle CPU values: %v", err)
	}
	netSummary, err := summarizeSamples(net)
	if err != nil {
		t.Fatalf("cannot summarize the net idle CPU values: %v", err)
	}
	report := idleRunReport{
		Task:              "G00B-2J",
		CollectedAt:       time.Now().Format(time.RFC3339),
		Platform:          runtime.GOOS + "/" + runtime.GOARCH,
		GoVersion:         runtime.Version(),
		LogicalCores:      runtime.NumCPU(),
		ModelID:           sherpa.SenseVoiceModelID,
		ModelSHA256:       senseVoiceModelSHA256,
		VADModelID:        sherpa.SileroVADModelID,
		VADModelSHA256:    "9e2449e1087496d8d4caba907f23e0bd3f78d91fa552479bb9c23ac09cbb1fd6",
		ASRThreads:        sessionASRThreads,
		ModelIdleTimeout:  idleModelIdleTimeout.String(),
		ModelsResident:    true,
		Windows:           len(windows),
		WindowDuration:    idleLongWindowDuration.String(),
		SampleInterval:    idleLongSampleInterval.String(),
		CPUSamplingMethod: "getrusage(RUSAGE_SELF) of the measured process, no fork, no exec",
		RSSSamplingMethod: "ps -o rss= at the window boundaries",
		QuantileMethod:    "nearest rank, rank ceil(n*q)",
		LoadAverageBefore: loadBefore,
		LoadAverageAfter:  uptime(t),
		Calibration:       calibration,
		WindowResults:     results,
		LegacyWindows:     legacy,
		RawSummary:        idleSummaryOf(rawSummary),
		NetSummary:        idleSummaryOf(netSummary),
		LegacySummary:     idleSummaryOf(legacySummary),
		LegacyChargeP50:   legacySummary.p50 - rawSummary.p50,
		ThresholdPercent:  idleCPUThresholdPercent,
		MeetsThreshold:    netSummary.p95 < idleCPUThresholdPercent,
	}
	dir := idleResultsDir(t)
	runPath, runDigest := writeIdleResult(t, dir, "G00B-2J_idle_cpu_long_window.json", report)
	calibrationPath, calibrationDigest := writeIdleResult(t, dir, "G00B-2J_sampler_overhead_calibration.json", calibration)
	for _, w := range results {
		t.Logf("window=%d duration_ms=%d raw_cpu_pct=%g net_cpu_pct=%g peak_rss_bytes=%d", w.Index, w.DurationMS, w.RawCPUPercent, w.NetCPUPercent, w.PeakRSSBytes)
	}
	t.Logf("raw_cpu_pct count=%d min=%g p50=%g p95=%g max=%g", report.RawSummary.Count, report.RawSummary.Min, report.RawSummary.P50, report.RawSummary.P95, report.RawSummary.Max)
	t.Logf("net_cpu_pct count=%d min=%g p50=%g p95=%g max=%g", report.NetSummary.Count, report.NetSummary.Min, report.NetSummary.P50, report.NetSummary.P95, report.NetSummary.Max)
	t.Logf("sampler_overhead forkfree_overhead_pct=%g legacy_ps_reported_pct=%g", calibration.ForkFreeOverheadPercent, calibration.LegacyReportedCPUPercent)
	for _, w := range legacy {
		t.Logf("legacy_window=%d duration_ms=%d ps_cpu_pct=%g peak_rss_bytes=%d", w.Index, w.DurationMS, w.CPUPercent, w.PeakRSSBytes)
	}
	t.Logf("legacy_ps_cpu_pct count=%d min=%g p50=%g p95=%g max=%g", report.LegacySummary.Count, report.LegacySummary.Min, report.LegacySummary.P50, report.LegacySummary.P95, report.LegacySummary.Max)
	t.Logf("legacy_ps_minus_forkfree_p50=%g", report.LegacyChargeP50)
	t.Logf("threshold_pct=%g net_p95=%g meets_threshold=%t", idleCPUThresholdPercent, report.NetSummary.P95, report.MeetsThreshold)
	t.Logf("result_file=%s sha256=%s", runPath, runDigest)
	t.Logf("result_file=%s sha256=%s", calibrationPath, calibrationDigest)
}

// samplerCalibrationSource is an independent program that reproduces the
// call pattern of the collector and reports the CPU usage of the sampling
// loop itself.
const samplerCalibrationSource = `package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func cpuTime(who int) (time.Duration, error) {
	var usage syscall.Rusage
	if err := syscall.Getrusage(who, &usage); err != nil {
		return 0, err
	}
	return time.Duration(usage.Utime.Sec)*time.Second + time.Duration(usage.Utime.Usec)*time.Microsecond +
		time.Duration(usage.Stime.Sec)*time.Second + time.Duration(usage.Stime.Usec)*time.Microsecond, nil
}

func parsePSTime(value string) (float64, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, errors.New("empty cpu time")
	}
	days := 0.0
	if index := strings.Index(value, "-"); index >= 0 {
		parsed, err := strconv.ParseFloat(value[:index], 64)
		if err != nil {
			return 0, err
		}
		days = parsed
		value = value[index+1:]
	}
	parts := strings.Split(value, ":")
	switch len(parts) {
	case 2:
		minutes, err := strconv.ParseFloat(parts[0], 64)
		if err != nil {
			return 0, err
		}
		seconds, err := strconv.ParseFloat(parts[1], 64)
		if err != nil {
			return 0, err
		}
		return days*86400 + minutes*60 + seconds, nil
	case 3:
		hours, err := strconv.ParseFloat(parts[0], 64)
		if err != nil {
			return 0, err
		}
		minutes, err := strconv.ParseFloat(parts[1], 64)
		if err != nil {
			return 0, err
		}
		seconds, err := strconv.ParseFloat(parts[2], 64)
		if err != nil {
			return 0, err
		}
		return days*86400 + hours*3600 + minutes*60 + seconds, nil
	default:
		return 0, errors.New("unsupported cpu time format")
	}
}

func psTime(pid int) (float64, error) {
	out, err := exec.Command("ps", "-o", "time=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return 0, err
	}
	return parsePSTime(string(out))
}

func main() {
	if len(os.Args) != 4 {
		fmt.Fprintln(os.Stderr, "usage: calibrate <mode> <seconds> <intervalMillis>")
		os.Exit(2)
	}
	mode := os.Args[1]
	seconds, err := strconv.ParseFloat(os.Args[2], 64)
	if err != nil || seconds <= 0 {
		fmt.Fprintln(os.Stderr, "invalid duration")
		os.Exit(2)
	}
	intervalMillis, err := strconv.Atoi(os.Args[3])
	if err != nil || intervalMillis <= 0 {
		fmt.Fprintln(os.Stderr, "invalid interval")
		os.Exit(2)
	}
	pid := os.Getpid()
	selfStart, err := cpuTime(syscall.RUSAGE_SELF)
	if err != nil {
		fmt.Fprintln(os.Stderr, "cannot read the self cpu time")
		os.Exit(1)
	}
	childrenStart, err := cpuTime(syscall.RUSAGE_CHILDREN)
	if err != nil {
		fmt.Fprintln(os.Stderr, "cannot read the children cpu time")
		os.Exit(1)
	}
	reportedStart, err := psTime(pid)
	if err != nil {
		fmt.Fprintln(os.Stderr, "cannot read the reported cpu time")
		os.Exit(1)
	}
	start := time.Now()
	deadline := start.Add(time.Duration(seconds * float64(time.Second)))
	samples := 0
	failures := 0
	for time.Now().Before(deadline) {
		switch mode {
		case "baseline":
		case "forkfree":
			if _, err := cpuTime(syscall.RUSAGE_SELF); err != nil {
				failures++
			}
		case "ps":
			if _, err := exec.Command("ps", "-o", "rss=,time=", "-p", strconv.Itoa(pid)).Output(); err != nil {
				failures++
			}
		default:
			fmt.Fprintln(os.Stderr, "unknown mode")
			os.Exit(2)
		}
		samples++
		time.Sleep(time.Duration(intervalMillis) * time.Millisecond)
	}
	elapsed := time.Since(start)
	selfEnd, err := cpuTime(syscall.RUSAGE_SELF)
	if err != nil {
		fmt.Fprintln(os.Stderr, "cannot read the self cpu time")
		os.Exit(1)
	}
	childrenEnd, err := cpuTime(syscall.RUSAGE_CHILDREN)
	if err != nil {
		fmt.Fprintln(os.Stderr, "cannot read the children cpu time")
		os.Exit(1)
	}
	reportedEnd, err := psTime(pid)
	if err != nil {
		fmt.Fprintln(os.Stderr, "cannot read the reported cpu time")
		os.Exit(1)
	}
	result, err := json.Marshal(map[string]any{
		"mode":                    mode,
		"wall_seconds":            elapsed.Seconds(),
		"self_cpu_percent":        (selfEnd - selfStart).Seconds() / elapsed.Seconds() * 100,
		"children_cpu_percent":    (childrenEnd - childrenStart).Seconds() / elapsed.Seconds() * 100,
		"ps_reported_cpu_percent": (reportedEnd - reportedStart) / elapsed.Seconds() * 100,
		"samples":                 samples,
		"failures":                failures,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "cannot encode the result")
		os.Exit(1)
	}
	fmt.Println(string(result))
}`

// calibrateSamplerOverhead measures the self overhead of the sampling loops.
//
// The baseline mode only sleeps, the forkfree mode samples the CPU time with
// the resource usage interface and the ps mode samples the process with the
// "ps" command. The difference between the baseline and the fork free mode
// is the self overhead of the fork free sampler. The ps mode reproduces the
// overhead that the legacy collector charged to the measured process.
func calibrateSamplerOverhead(tb testing.TB) idleCalibration {
	tb.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		tb.Skip("go toolchain unavailable for the sampler overhead calibration")
	}
	dir := tb.TempDir()
	module := "module voxkite-sampler-calibration\n\ngo 1.21\n"
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(module), 0o600); err != nil {
		tb.Fatalf("cannot write the calibration module: %v", err)
		return idleCalibration{}
	}
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(samplerCalibrationSource), 0o600); err != nil {
		tb.Fatalf("cannot write the calibration program: %v", err)
		return idleCalibration{}
	}
	run := func(mode string) idleCalibrationRun {
		tb.Helper()
		cmd := exec.Command("go", "run", ".", mode,
			strconv.FormatFloat(idleCalibrationWindow.Seconds(), 'f', -1, 64),
			strconv.FormatInt(int64(idleLongSampleInterval/time.Millisecond), 10))
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			tb.Fatalf("sampler calibration mode %s failed: %v: %s", mode, err, out)
			return idleCalibrationRun{}
		}
		fields := strings.Fields(string(out))
		if len(fields) == 0 {
			tb.Fatalf("sampler calibration mode %s produced no output: %s", mode, out)
			return idleCalibrationRun{}
		}
		var result idleCalibrationRun
		if err := json.Unmarshal([]byte(fields[len(fields)-1]), &result); err != nil {
			tb.Fatalf("cannot parse the sampler calibration output %q: %v", fields[len(fields)-1], err)
			return idleCalibrationRun{}
		}
		if result.Mode != mode || result.Failures > 0 {
			tb.Fatalf("sampler calibration mode %s reported mode %s and %d failures", mode, result.Mode, result.Failures)
			return idleCalibrationRun{}
		}
		return result
	}
	baseline := run("baseline")
	forkFree := run("forkfree")
	legacy := run("ps")
	overhead := forkFree.SelfCPUPercent - baseline.SelfCPUPercent
	if overhead < 0 {
		overhead = 0
	}
	return idleCalibration{
		WindowSeconds:            idleCalibrationWindow.Seconds(),
		SampleIntervalMS:         int64(idleLongSampleInterval / time.Millisecond),
		BaselineSelfCPUPercent:   baseline.SelfCPUPercent,
		ForkFreeSelfCPUPercent:   forkFree.SelfCPUPercent,
		ForkFreeOverheadPercent:  overhead,
		LegacySelfCPUPercent:     legacy.SelfCPUPercent,
		LegacyChildrenCPUPercent: legacy.ChildrenCPUPercent,
		LegacyReportedCPUPercent: legacy.PSReportedCPUPercent,
	}
}
