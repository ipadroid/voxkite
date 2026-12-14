package benchmarks

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"
)

func validRun() benchmarkRun {
	return benchmarkRun{runID: "run", platform: "mac", cpu: "cpu", os: "os", goVersion: "go", modelID: "model", modelSHA256: strings.Repeat("A", 64), ramBytes: 16000000000, threads: 2, audioMS: 5000, samples: []benchmarkSample{{"rtf_decode", true, 0.8}, {"decode_ms", false, 300}, {"decode_ms", false, 100}, {"rtf_decode", true, 0.4}}}
}
func TestWriteBenchmarkRun(t *testing.T) {
	r := validRun()
	original := append([]benchmarkSample(nil), r.samples...)
	var b bytes.Buffer
	if err := writeBenchmarkRun(&b, r); err != nil {
		t.Fatal(err)
	}
	var got struct {
		RunID     string  `json:"run_id"`
		Platform  string  `json:"platform"`
		CPU       string  `json:"cpu"`
		RAM       int64   `json:"ram"`
		OS        string  `json:"os"`
		GoVersion string  `json:"go_version"`
		ModelID   string  `json:"model_id"`
		SHA       string  `json:"model_sha256"`
		Threads   int     `json:"threads"`
		Audio     float64 `json:"audio_ms"`
		Samples   []struct {
			Metric string  `json:"metric"`
			Warm   bool    `json:"warm"`
			Value  float64 `json:"value"`
		} `json:"samples"`
		Summaries []struct {
			Metric string  `json:"metric"`
			Warm   bool    `json:"warm"`
			Count  int     `json:"count"`
			Min    float64 `json:"min"`
			P50    float64 `json:"p50"`
			P95    float64 `json:"p95"`
			Max    float64 `json:"max"`
		} `json:"summaries"`
	}
	if err := json.Unmarshal(b.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.RunID != r.runID || got.Platform != r.platform || got.CPU != r.cpu || got.RAM != r.ramBytes || got.OS != r.os || got.GoVersion != r.goVersion || got.ModelID != r.modelID || got.SHA != r.modelSHA256 || got.Threads != r.threads || got.Audio != r.audioMS {
		t.Fatalf("metadata: %+v", got)
	}
	if len(got.Samples) != len(original) {
		t.Fatal(got.Samples)
	}
	for i, s := range original {
		if got.Samples[i].Metric != s.metric || got.Samples[i].Warm != s.warm || got.Samples[i].Value != s.value {
			t.Fatalf("sample %d: %+v", i, got.Samples[i])
		}
	}
	if !reflect.DeepEqual(r.samples, original) {
		t.Fatal("input changed")
	}
	if len(got.Summaries) != 2 {
		t.Fatal(got.Summaries)
	}
	a, z := got.Summaries[0], got.Summaries[1]
	if a.Metric != "decode_ms" || a.Warm || a.Count != 2 || a.Min != 100 || a.P50 != 100 || a.P95 != 300 || a.Max != 300 || z.Metric != "rtf_decode" || !z.Warm || z.Count != 2 || z.Min != 0.4 || z.P50 != 0.4 || z.P95 != 0.8 || z.Max != 0.8 {
		t.Fatalf("summaries: %+v", got.Summaries)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(b.Bytes(), &fields); err != nil {
		t.Fatal(err)
	}
	if len(fields) != 12 {
		t.Fatalf("fields: %v", fields)
	}
}
func TestWriteBenchmarkRunRejectsBeforeWriting(t *testing.T) {
	cases := map[string]func(*benchmarkRun){"run": func(r *benchmarkRun) { r.runID = " " }, "platform": func(r *benchmarkRun) { r.platform = " " }, "cpu": func(r *benchmarkRun) { r.cpu = " " }, "os": func(r *benchmarkRun) { r.os = " " }, "go": func(r *benchmarkRun) { r.goVersion = " " }, "model": func(r *benchmarkRun) { r.modelID = " " }, "sha length": func(r *benchmarkRun) { r.modelSHA256 = "a" }, "sha hex": func(r *benchmarkRun) { r.modelSHA256 = strings.Repeat("z", 64) }, "ram": func(r *benchmarkRun) { r.ramBytes = 0 }, "threads": func(r *benchmarkRun) { r.threads = -1 }, "audio zero": func(r *benchmarkRun) { r.audioMS = 0 }, "audio nan": func(r *benchmarkRun) { r.audioMS = math.NaN() }, "audio inf": func(r *benchmarkRun) { r.audioMS = math.Inf(1) }, "empty": func(r *benchmarkRun) { r.samples = nil }, "name": func(r *benchmarkRun) { r.samples[0].metric = " " }, "value": func(r *benchmarkRun) { r.samples[0].value = math.NaN() }, "negative": func(r *benchmarkRun) { r.samples[0].value = -1 }}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			r := validRun()
			mutate(&r)
			var b bytes.Buffer
			if err := writeBenchmarkRun(&b, r); err == nil || b.Len() != 0 {
				t.Fatalf("error %v, bytes %q", err, b.String())
			}
		})
	}
	if err := writeBenchmarkRun(nil, validRun()); err == nil {
		t.Fatal("nil writer accepted")
	}
}

type failingWriter struct{ err error }

func (w failingWriter) Write([]byte) (int, error) { return 0, w.err }
func TestWriteBenchmarkRunWriterError(t *testing.T) {
	want := errors.New("write failed")
	if err := writeBenchmarkRun(failingWriter{want}, validRun()); !errors.Is(err, want) {
		t.Fatalf("got %v", err)
	}
}
