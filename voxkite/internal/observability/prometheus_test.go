package observability

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

const goldenPath = "testdata/prometheus.golden.txt"

// goldenRegistry builds the registry used by the golden test.
func goldenRegistry() *Registry {
	r := NewRegistry()
	r.Counter("voxkite_requests_total", Label{"code", "200"}).Inc()
	r.Counter("voxkite_requests_total", Label{"code", "500"}).Inc()
	r.Counter("voxkite_requests_total", Label{"code", "500"}).Inc()
	r.Gauge("voxkite_queue_depth").Set(3)
	r.Counter("voxkite_escaped_total", Label{"note", "a\"b\\c\nd"}).Inc()
	h := r.Histogram("voxkite_inference_seconds", Label{"model", "tiny"})
	h.Observe(0.25)
	h.Observe(0.75)
	return r
}

func TestWritePrometheusMatchesGolden(t *testing.T) {
	want, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("read golden file: %v", err)
	}
	var got bytes.Buffer
	if err := goldenRegistry().WritePrometheus(&got); err != nil {
		t.Fatalf("WritePrometheus: %v", err)
	}
	if got.String() != string(want) {
		t.Fatalf("prometheus output mismatch\n--- got ---\n%s\n--- want ---\n%s", got.String(), want)
	}
}

func TestWritePrometheusOmitsEmptyBraces(t *testing.T) {
	r := NewRegistry()
	r.Gauge("voxkite_queue_depth").Set(1)
	var buf bytes.Buffer
	if err := r.WritePrometheus(&buf); err != nil {
		t.Fatalf("WritePrometheus: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "voxkite_queue_depth 1\n") {
		t.Fatalf("expected a label-less sample line, got:\n%s", out)
	}
	if strings.Contains(out, "voxkite_queue_depth{}") {
		t.Fatalf("expected no empty braces, got:\n%s", out)
	}
}

func TestWritePrometheusEscapesLabelValues(t *testing.T) {
	r := NewRegistry()
	r.Counter("voxkite_escaped_total", Label{"note", "a\"b\\c\nd"}).Inc()
	var buf bytes.Buffer
	if err := r.WritePrometheus(&buf); err != nil {
		t.Fatalf("WritePrometheus: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, `voxkite_escaped_total{note="a\"b\\c\nd"} 1`) {
		t.Fatalf("label value was not escaped, got:\n%s", out)
	}
}

func TestWritePrometheusHistogramBuckets(t *testing.T) {
	r := NewRegistry()
	h := r.Histogram("voxkite_inference_seconds")
	h.Observe(0.25)
	h.Observe(0.75)
	var buf bytes.Buffer
	if err := r.WritePrometheus(&buf); err != nil {
		t.Fatalf("WritePrometheus: %v", err)
	}
	out := buf.String()
	for _, want := range []string{
		`voxkite_inference_seconds_bucket{le="0.005"} 0`,
		`voxkite_inference_seconds_bucket{le="0.25"} 1`,
		`voxkite_inference_seconds_bucket{le="0.5"} 1`,
		`voxkite_inference_seconds_bucket{le="1"} 2`,
		`voxkite_inference_seconds_bucket{le="+Inf"} 2`,
		`voxkite_inference_seconds_sum 1`,
		`voxkite_inference_seconds_count 2`,
	} {
		if !strings.Contains(out, want+"\n") {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}
}

func TestWritePrometheusEmitsHelpAndTypeOncePerName(t *testing.T) {
	r := NewRegistry()
	r.Counter("voxkite_requests_total", Label{"code", "200"}).Inc()
	r.Counter("voxkite_requests_total", Label{"code", "500"}).Inc()
	var buf bytes.Buffer
	if err := r.WritePrometheus(&buf); err != nil {
		t.Fatalf("WritePrometheus: %v", err)
	}
	out := buf.String()
	if n := strings.Count(out, "# HELP voxkite_requests_total "); n != 1 {
		t.Fatalf("HELP lines = %d, want 1\n%s", n, out)
	}
	if n := strings.Count(out, "# TYPE voxkite_requests_total counter"); n != 1 {
		t.Fatalf("TYPE lines = %d, want 1\n%s", n, out)
	}
}

func TestWritePrometheusReportsWriteError(t *testing.T) {
	r := NewRegistry()
	r.Gauge("voxkite_queue_depth").Set(1)
	if err := r.WritePrometheus(failingWriter{}); err == nil {
		t.Fatal("expected an error from the writer")
	}
}

type failingWriter struct{}

func (failingWriter) Write(p []byte) (int, error) {
	return 0, errWriteFailed
}

var errWriteFailed = &writeError{}

type writeError struct{}

func (*writeError) Error() string { return "write failed" }
