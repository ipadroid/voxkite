package observability

import (
	"bytes"
	"strings"
	"testing"
)

// findSample returns the snapshot entry matching name and labels.
func findSample(t *testing.T, r *Registry, name string, labels ...Label) Sample {
	t.Helper()
	want := normalizeLabelsForTest(labels)
	for _, s := range r.Snapshot() {
		if s.Name != name {
			continue
		}
		if sameLabelSet(s.Labels, want) {
			return s
		}
	}
	t.Fatalf("metric %q with labels %v not found in snapshot", name, want)
	return Sample{}
}

// normalizeLabelsForTest sorts labels by key so that lookups do not depend on
// the order in which the caller supplied them.
func normalizeLabelsForTest(labels []Label) []Label {
	out := make([]Label, len(labels))
	copy(out, labels)
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].Key < out[j-1].Key; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

func sameLabelSet(a, b []Label) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func seriesCount(r *Registry, name string) int {
	n := 0
	for _, s := range r.Snapshot() {
		if s.Name == name {
			n++
		}
	}
	return n
}

// lookupSample returns the snapshot entry matching name and labels without
// failing the test when it is absent.
func lookupSample(r *Registry, name string, labels ...Label) (Sample, bool) {
	want := normalizeLabelsForTest(labels)
	for _, s := range r.Snapshot() {
		if s.Name == name && sameLabelSet(s.Labels, want) {
			return s, true
		}
	}
	return Sample{}, false
}

// samplesByName returns every snapshot entry with the given metric name.
func samplesByName(r *Registry, name string) []Sample {
	var out []Sample
	for _, s := range r.Snapshot() {
		if s.Name == name {
			out = append(out, s)
		}
	}
	return out
}

func TestCounterIncAddAndValue(t *testing.T) {
	r := NewRegistry()
	c := r.Counter("voxkite_test_events_total")
	c.Inc()
	c.Inc()
	c.Add(2.5)
	if got := c.Value(); got != 4.5 {
		t.Fatalf("counter value = %v, want 4.5", got)
	}
}

func TestGaugeSetAddAndValue(t *testing.T) {
	r := NewRegistry()
	g := r.Gauge("voxkite_test_queue_depth")
	g.Set(4)
	if got := g.Value(); got != 4 {
		t.Fatalf("gauge value = %v, want 4", got)
	}
	g.Add(-1.5)
	if got := g.Value(); got != 2.5 {
		t.Fatalf("gauge value = %v, want 2.5", got)
	}
	g.Set(0)
	if got := g.Value(); got != 0 {
		t.Fatalf("gauge value = %v, want 0", got)
	}
}

func TestHistogramObserveCountSumAndBuckets(t *testing.T) {
	r := NewRegistry()
	h := r.Histogram("voxkite_test_seconds")
	h.Observe(0.25)
	h.Observe(0.75)
	h.Observe(1.5)

	if got := h.Count(); got != 3 {
		t.Fatalf("count = %d, want 3", got)
	}
	if got := h.Sum(); got != 2.5 {
		t.Fatalf("sum = %v, want 2.5", got)
	}
	buckets := h.Buckets()
	if len(buckets) != len(DefaultLatencyBuckets()) {
		t.Fatalf("bucket count = %d, want %d", len(buckets), len(DefaultLatencyBuckets()))
	}
	for i := 1; i < len(buckets); i++ {
		if buckets[i].UpperBound <= buckets[i-1].UpperBound {
			t.Fatalf("buckets not ascending: %v", buckets)
		}
		if buckets[i].CumulativeCount < buckets[i-1].CumulativeCount {
			t.Fatalf("cumulative counts not monotonic: %v", buckets)
		}
	}
	// 0.25 falls into the 0.25 bucket, 0.75 into the 1 bucket, 1.5 into the 2.5 bucket.
	if got := buckets[5].CumulativeCount; got != 1 {
		t.Fatalf("bucket le=0.25 cumulative = %d, want 1", got)
	}
	if got := buckets[7].CumulativeCount; got != 2 {
		t.Fatalf("bucket le=1 cumulative = %d, want 2", got)
	}
	if got := buckets[8].CumulativeCount; got != 3 {
		t.Fatalf("bucket le=2.5 cumulative = %d, want 3", got)
	}
}

func TestHistogramQuantile(t *testing.T) {
	r := NewRegistry()
	h := r.Histogram("voxkite_test_seconds")
	// One observation per bucket: 0.005, 0.01, ... 300
	for _, b := range DefaultLatencyBuckets() {
		h.Observe(b)
	}

	if got := h.Quantile(0); got != 0 {
		t.Fatalf("quantile(0) = %v, want 0", got)
	}
	// The median of 14 observations lies between the 7th and the 8th value.
	q50 := h.Quantile(0.5)
	if q50 < 0.25 || q50 > 1 {
		t.Fatalf("quantile(0.5) = %v, want within [0.25,1]", q50)
	}
	// The 0.9 quantile lies between the 12th and the 13th value.
	q90 := h.Quantile(0.9)
	if q90 < 30 || q90 > 60 {
		t.Fatalf("quantile(0.9) = %v, want within [30,60]", q90)
	}
	if got := h.Quantile(1); got != 300 {
		t.Fatalf("quantile(1) = %v, want 300", got)
	}
	if got := h.Quantile(-0.1); got != 0 {
		t.Fatalf("quantile(-0.1) = %v, want 0", got)
	}
	if got := h.Quantile(1.1); got != 0 {
		t.Fatalf("quantile(1.1) = %v, want 0", got)
	}
}

func TestHistogramQuantileInterpolation(t *testing.T) {
	r := NewRegistry()
	h := r.Histogram("voxkite_test_seconds")
	h.Observe(0)
	h.Observe(2)

	// Half of the observations are <= 0 and half are <= 2, so the median
	// interpolates inside the [0,1] bucket.
	got := h.Quantile(0.5)
	if got < 0 || got > 1 {
		t.Fatalf("quantile(0.5) = %v, want within [0,1]", got)
	}
}

func TestHistogramQuantileEmpty(t *testing.T) {
	r := NewRegistry()
	h := r.Histogram("voxkite_test_seconds")
	if got := h.Quantile(0.5); got != 0 {
		t.Fatalf("quantile of empty histogram = %v, want 0", got)
	}
}

func TestDefaultLatencyBuckets(t *testing.T) {
	b := DefaultLatencyBuckets()
	want := []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 300}
	if len(b) != len(want) {
		t.Fatalf("bucket count = %d, want %d", len(b), len(want))
	}
	for i := range want {
		if b[i] != want[i] {
			t.Fatalf("bucket[%d] = %v, want %v", i, b[i], want[i])
		}
	}
	// The returned slice must be a copy: mutating it must not affect later calls.
	b[0] = 999
	if again := DefaultLatencyBuckets(); again[0] != 0.005 {
		t.Fatalf("DefaultLatencyBuckets returned a shared slice")
	}
}

func TestRegistryReturnsSameInstanceForSameNameAndLabels(t *testing.T) {
	r := NewRegistry()
	a := r.Counter("voxkite_test_events_total", Label{"kind", "x"})
	b := r.Counter("voxkite_test_events_total", Label{"kind", "x"})
	if a != b {
		t.Fatal("expected the same counter instance for identical name and labels")
	}
	c := r.Counter("voxkite_test_events_total", Label{"kind", "y"})
	if a == c {
		t.Fatal("expected distinct counters for distinct label values")
	}
	d := r.Gauge("voxkite_test_queue_depth")
	e := r.Gauge("voxkite_test_queue_depth")
	if d != e {
		t.Fatal("expected the same gauge instance for identical name and labels")
	}
	f := r.Histogram("voxkite_test_seconds")
	g := r.Histogram("voxkite_test_seconds")
	if f != g {
		t.Fatal("expected the same histogram instance for identical name and labels")
	}
}

func TestRegistryRejectsInvalidMetricNames(t *testing.T) {
	r := NewRegistry()
	names := []string{
		"metrics_events_total",
		"Voxkite_events_total",
		"voxkite_events.total",
		"voxkite_events-total",
		"voxkite_",
		"voxkite_1events",
		"",
	}
	for _, name := range names {
		c := r.Counter(name)
		c.Inc()
		if got := c.Value(); got != 0 {
			t.Fatalf("counter %q must be a no-op, value = %v", name, got)
		}
		g := r.Gauge(name)
		g.Set(7)
		if got := g.Value(); got != 0 {
			t.Fatalf("gauge %q must be a no-op, value = %v", name, got)
		}
		h := r.Histogram(name)
		h.Observe(7)
		if got := h.Count(); got != 0 {
			t.Fatalf("histogram %q must be a no-op, count = %d", name, got)
		}
	}
	// The no-op instances are shared.
	if r.Counter("bad") != r.Counter("also_bad") {
		t.Fatal("expected a shared no-op counter instance")
	}
	if r.Gauge("bad") != r.Gauge("also_bad") {
		t.Fatal("expected a shared no-op gauge instance")
	}
	if r.Histogram("bad") != r.Histogram("also_bad") {
		t.Fatal("expected a shared no-op histogram instance")
	}
	// 7 names x 3 metric types, plus the 6 no-op identity checks below.
	if got := findSample(t, r, "voxkite_metrics_invalid_total").Value; got != float64(len(names)*3+6) {
		t.Fatalf("invalid_total = %v, want %d", got, len(names)*3+6)
	}
}

func TestRegistryRejectsInvalidLabelKeys(t *testing.T) {
	r := NewRegistry()
	keys := []string{"Kind", "1kind", "kind-key", "kind key", "", "kind.key"}
	for _, key := range keys {
		c := r.Counter("voxkite_test_events_total", Label{key, "x"})
		c.Inc()
		if got := c.Value(); got != 0 {
			t.Fatalf("counter with label key %q must be a no-op, value = %v", key, got)
		}
	}
	// A duplicated key is invalid as well.
	c := r.Counter("voxkite_test_events_total", Label{"kind", "a"}, Label{"kind", "b"})
	c.Inc()
	if got := c.Value(); got != 0 {
		t.Fatalf("counter with duplicate label key must be a no-op, value = %v", got)
	}
	if got := findSample(t, r, "voxkite_metrics_invalid_total").Value; got != float64(len(keys)+1) {
		t.Fatalf("invalid_total = %v, want %d", got, len(keys)+1)
	}
	if n := seriesCount(r, "voxkite_test_events_total"); n != 0 {
		t.Fatalf("expected no series for rejected label keys, got %d", n)
	}
}

func TestRegistryRejectsForbiddenLabelKeys(t *testing.T) {
	r := NewRegistry()
	forbidden := []string{"session_id", "request_id", "user", "text", "transcript", "ticket", "token", "ip", "path"}
	for _, key := range forbidden {
		c := r.Counter("voxkite_test_events_total", Label{key, "x"})
		c.Inc()
		if got := c.Value(); got != 0 {
			t.Fatalf("counter with forbidden label %q must be a no-op, value = %v", key, got)
		}
		g := r.Gauge("voxkite_test_queue_depth", Label{key, "x"})
		g.Set(1)
		if got := g.Value(); got != 0 {
			t.Fatalf("gauge with forbidden label %q must be a no-op, value = %v", key, got)
		}
		h := r.Histogram("voxkite_test_seconds", Label{key, "x"})
		h.Observe(1)
		if got := h.Count(); got != 0 {
			t.Fatalf("histogram with forbidden label %q must be a no-op, count = %d", key, got)
		}
	}
	if got := findSample(t, r, "voxkite_metrics_forbidden_label_total").Value; got != float64(len(forbidden)*3) {
		t.Fatalf("forbidden_label_total = %v, want %d", got, len(forbidden)*3)
	}
	if got := findSample(t, r, "voxkite_metrics_invalid_total").Value; got != 0 {
		t.Fatalf("invalid_total = %v, want 0", got)
	}
}

func TestRegistryTruncatesLongLabelValues(t *testing.T) {
	r := NewRegistry()
	long := strings.Repeat("a", 100)
	c := r.Counter("voxkite_test_events_total", Label{"kind", long})
	c.Inc()

	series := samplesByName(r, "voxkite_test_events_total")
	if len(series) != 1 {
		t.Fatalf("expected one series, got %d", len(series))
	}
	s := series[0]
	if len(s.Labels) != 1 {
		t.Fatalf("expected one label, got %v", s.Labels)
	}
	got := s.Labels[0].Value
	if len(got) != 64+1+8 {
		t.Fatalf("truncated value length = %d, want %d", len(got), 64+1+8)
	}
	if !strings.HasPrefix(got, strings.Repeat("a", 64)) {
		t.Fatalf("truncated value lost its prefix: %q", got)
	}
	if got[64] != '~' {
		t.Fatalf("truncated value missing the separator: %q", got)
	}
	for _, c := range got[65:] {
		if !strings.ContainsRune("0123456789abcdef", c) {
			t.Fatalf("hash part is not lowercase hex: %q", got)
		}
	}
}

func TestRegistryKeepsDistinctLongLabelValuesApart(t *testing.T) {
	r := NewRegistry()
	v1 := strings.Repeat("a", 100)
	v2 := strings.Repeat("b", 100)
	r.Counter("voxkite_test_events_total", Label{"kind", v1}).Inc()
	r.Counter("voxkite_test_events_total", Label{"kind", v2}).Inc()

	if n := seriesCount(r, "voxkite_test_events_total"); n != 2 {
		t.Fatalf("series count = %d, want 2", n)
	}
}

func TestRegistryTruncatesOnUTF8Boundary(t *testing.T) {
	r := NewRegistry()
	// 40 three-byte runes = 120 bytes; the cut at byte 64 falls inside a rune.
	value := strings.Repeat("中", 40)
	c := r.Counter("voxkite_test_events_total", Label{"kind", value})
	c.Inc()

	series := samplesByName(r, "voxkite_test_events_total")
	if len(series) != 1 {
		t.Fatalf("expected one series, got %d", len(series))
	}
	got := series[0].Labels[0].Value
	sep := strings.Index(got, "~")
	if sep < 0 {
		t.Fatalf("truncated value has no separator: %q", got)
	}
	prefix := got[:sep]
	if !isValidUTF8(prefix) {
		t.Fatalf("truncated prefix is not valid UTF-8: %q", prefix)
	}
	if len(prefix) != 63 {
		t.Fatalf("truncated prefix length = %d, want 63", len(prefix))
	}
}

func isValidUTF8(s string) bool {
	for _, r := range s {
		if r == '�' {
			return false
		}
	}
	return true
}

func TestRegistryBoundsSeriesPerName(t *testing.T) {
	r := NewRegistry()
	for i := 0; i < 300; i++ {
		r.Counter("voxkite_test_events_total", Label{"kind", strings.Repeat("x", i+1)}).Inc()
	}
	if n := seriesCount(r, "voxkite_test_events_total"); n != 257 {
		t.Fatalf("series count = %d, want 257 (256 normal + 1 overflow)", n)
	}
	overflow := 0
	for _, s := range r.Snapshot() {
		if s.Name != "voxkite_test_events_total" {
			continue
		}
		if len(s.Labels) == 1 && s.Labels[0].Key == "overflow" && s.Labels[0].Value == "true" {
			overflow++
		}
	}
	if overflow != 1 {
		t.Fatalf("overflow series count = %d, want 1", overflow)
	}
	if got := findSample(t, r, "voxkite_metrics_series_overflow_total").Value; got != 44 {
		t.Fatalf("series_overflow_total = %v, want 44", got)
	}
}

func TestRegistryIgnoresInvalidMetricValues(t *testing.T) {
	r := NewRegistry()
	c := r.Counter("voxkite_test_events_total")
	c.Add(-1)
	c.Add(nan())
	c.Add(posInf())
	if got := c.Value(); got != 0 {
		t.Fatalf("counter value = %v, want 0", got)
	}

	g := r.Gauge("voxkite_test_queue_depth")
	g.Set(nan())
	g.Set(posInf())
	g.Set(negInf())
	g.Add(posInf())
	if got := g.Value(); got != 0 {
		t.Fatalf("gauge value = %v, want 0", got)
	}

	h := r.Histogram("voxkite_test_seconds")
	h.Observe(nan())
	h.Observe(posInf())
	h.Observe(negInf())
	if got := h.Count(); got != 0 {
		t.Fatalf("histogram count = %d, want 0", got)
	}
	if got := h.Sum(); got != 0 {
		t.Fatalf("histogram sum = %v, want 0", got)
	}

	if got := findSample(t, r, "voxkite_metrics_invalid_total").Value; got != 10 {
		t.Fatalf("invalid_total = %v, want 10", got)
	}
}

func TestRegistryNoOpDoesNotAffectOtherSeries(t *testing.T) {
	r := NewRegistry()
	good := r.Counter("voxkite_test_events_total", Label{"kind", "ok"})
	good.Inc()

	bad := r.Counter("not_a_voxkite_name")
	bad.Inc()
	bad.Add(5)

	if got := good.Value(); got != 1 {
		t.Fatalf("valid counter value = %v, want 1", got)
	}
	if n := seriesCount(r, "voxkite_test_events_total"); n != 1 {
		t.Fatalf("series count = %d, want 1", n)
	}
	if n := seriesCount(r, "not_a_voxkite_name"); n != 0 {
		t.Fatalf("rejected metric created %d series", n)
	}
}

func TestRegistryExportsOverflowSeries(t *testing.T) {
	r := NewRegistry()
	for i := 0; i < 300; i++ {
		r.Counter("voxkite_test_events_total", Label{"kind", strings.Repeat("x", i+1)}).Inc()
	}
	var buf bytes.Buffer
	if err := r.WritePrometheus(&buf); err != nil {
		t.Fatalf("WritePrometheus: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, `voxkite_test_events_total{overflow="true"} 44`) {
		t.Fatalf("overflow series missing from the prometheus output:\n%s", out)
	}
}

func TestRegistryBuiltInCountersAreExported(t *testing.T) {
	r := NewRegistry()
	for _, name := range []string{
		"voxkite_metrics_invalid_total",
		"voxkite_metrics_forbidden_label_total",
		"voxkite_metrics_series_overflow_total",
	} {
		s := findSample(t, r, name)
		if s.Type != "counter" {
			t.Fatalf("%s type = %q, want counter", name, s.Type)
		}
		if len(s.Labels) != 0 {
			t.Fatalf("%s must not carry labels, got %v", name, s.Labels)
		}
	}
}

func TestRegistrySnapshotIsSortedAndCopied(t *testing.T) {
	r := NewRegistry()
	r.Counter("voxkite_b_events_total").Inc()
	r.Counter("voxkite_a_events_total", Label{"k", "2"}).Inc()
	r.Counter("voxkite_a_events_total", Label{"k", "1"}).Inc()
	r.Gauge("voxkite_c_queue_depth").Set(1)

	snap := r.Snapshot()
	for i := 1; i < len(snap); i++ {
		prev, cur := snap[i-1], snap[i]
		if prev.Name > cur.Name {
			t.Fatalf("snapshot not sorted by name: %q before %q", prev.Name, cur.Name)
		}
		if prev.Name == cur.Name && compareLabels(prev.Labels, cur.Labels) > 0 {
			t.Fatalf("snapshot not sorted by labels: %v before %v", prev.Labels, cur.Labels)
		}
	}
	// The returned labels must be copies: mutating them must not affect the registry.
	for i := range snap {
		if len(snap[i].Labels) > 0 {
			snap[i].Labels[0].Value = "mutated"
		}
	}
	again := r.Snapshot()
	for _, s := range again {
		for _, l := range s.Labels {
			if l.Value == "mutated" {
				t.Fatal("snapshot labels are not copies")
			}
		}
	}
}

func TestZeroValueRegistryIsUsable(t *testing.T) {
	var r Registry
	c := r.Counter("voxkite_test_events_total")
	c.Inc()
	if got := c.Value(); got != 1 {
		t.Fatalf("counter value = %v, want 1", got)
	}
	if n := seriesCount(&r, "voxkite_test_events_total"); n != 1 {
		t.Fatalf("series count = %d, want 1", n)
	}
}
