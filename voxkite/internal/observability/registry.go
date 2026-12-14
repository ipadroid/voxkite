package observability

import (
	"fmt"
	"hash/fnv"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
)

// Names of the built-in counters. They are exported like any other metric and
// report how many metric requests the registry rejected.
const (
	// NameInvalidTotal counts rejected metric names, label keys and values.
	NameInvalidTotal = "voxkite_metrics_invalid_total"
	// NameForbiddenLabelTotal counts label keys that are forbidden because
	// they are high-cardinality or sensitive.
	NameForbiddenLabelTotal = "voxkite_metrics_forbidden_label_total"
	// NameSeriesOverflowTotal counts label combinations that had to be
	// folded into the overflow series of a metric name.
	NameSeriesOverflowTotal = "voxkite_metrics_series_overflow_total"
)

const (
	// maxSeriesPerName is the maximum number of distinct label combinations
	// kept for one metric name.
	maxSeriesPerName = 256
	// maxLabelValueBytes is the maximum length of a label value before it is
	// truncated and hashed.
	maxLabelValueBytes = 64
	// overflowLabelKey is the label key of the series that collects the label
	// combinations that exceed maxSeriesPerName.
	overflowLabelKey = "overflow"
	// overflowLabelValue is the label value of the overflow series.
	overflowLabelValue = "true"
)

var (
	// metricNameRE matches the accepted metric names.
	metricNameRE = regexp.MustCompile(`^voxkite_[a-z][a-z0-9_]*$`)
	// labelKeyRE matches the accepted label keys.
	labelKeyRE = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
)

// forbiddenLabelKeys lists the label keys that are rejected because they
// carry high-cardinality or sensitive information.
var forbiddenLabelKeys = map[string]struct{}{
	"session_id": {},
	"request_id": {},
	"user":       {},
	"text":       {},
	"transcript": {},
	"ticket":     {},
	"token":      {},
	"ip":         {},
	"path":       {},
}

// Label is a key/value pair attached to a metric series.
type Label struct {
	// Key is the label name. It must match ^[a-z][a-z0-9_]*$ and must not be
	// one of the forbidden keys.
	Key string
	// Value is the label value. Values longer than 64 bytes are truncated
	// and suffixed with a hash so that distinct values stay distinct.
	Value string
}

// Bucket is one bucket of a histogram.
type Bucket struct {
	// UpperBound is the inclusive upper bound of the bucket.
	UpperBound float64
	// CumulativeCount is the number of observations less than or equal to
	// UpperBound.
	CumulativeCount uint64
}

// Sample is a snapshot of one metric series.
type Sample struct {
	// Name is the metric name.
	Name string
	// Labels are the series labels, sorted by key.
	Labels []Label
	// Type is the metric type: "counter", "gauge" or "histogram".
	Type string
	// Value is the counter or gauge value. It is 0 for histograms.
	Value float64
	// Count is the number of observations. It is only set for histograms.
	Count uint64
	// Sum is the sum of the observations. It is only set for histograms.
	Sum float64
	// Buckets are the cumulative histogram buckets, sorted by upper bound.
	// It is only set for histograms.
	Buckets []Bucket
}

// Registry holds the metric series of one process.
//
// A Registry is safe for concurrent use. Metric names must match
// ^[a-z][a-z0-9_]*$ after the "voxkite_" prefix; label keys must match
// ^[a-z][a-z0-9_]*$ and must not be one of the forbidden keys. Requests that
// break these rules return a shared no-op metric and increment
// voxkite_metrics_invalid_total or voxkite_metrics_forbidden_label_total.
type Registry struct {
	mu         sync.Mutex
	counters   map[string]*Counter
	gauges     map[string]*Gauge
	histograms map[string]*Histogram
	labelSets  map[string]map[string]struct{}
	overflowC  map[string]*Counter
	overflowG  map[string]*Gauge
	overflowH  map[string]*Histogram

	invalid       *Counter
	forbidden     *Counter
	overflowTotal *Counter
}

// NewRegistry returns an empty registry that already holds the built-in
// self-observability counters.
func NewRegistry() *Registry {
	r := &Registry{
		counters:   make(map[string]*Counter),
		gauges:     make(map[string]*Gauge),
		histograms: make(map[string]*Histogram),
		labelSets:  make(map[string]map[string]struct{}),
		overflowC:  make(map[string]*Counter),
		overflowG:  make(map[string]*Gauge),
		overflowH:  make(map[string]*Histogram),
	}
	r.invalid = &Counter{name: NameInvalidTotal}
	r.invalid.invalid = r.invalid
	r.counters[seriesKey(NameInvalidTotal, nil)] = r.invalid
	r.labelSets[NameInvalidTotal] = map[string]struct{}{comboKey(nil): {}}

	r.forbidden = &Counter{name: NameForbiddenLabelTotal, invalid: r.invalid}
	r.counters[seriesKey(NameForbiddenLabelTotal, nil)] = r.forbidden
	r.labelSets[NameForbiddenLabelTotal] = map[string]struct{}{comboKey(nil): {}}

	r.overflowTotal = &Counter{name: NameSeriesOverflowTotal, invalid: r.invalid}
	r.counters[seriesKey(NameSeriesOverflowTotal, nil)] = r.overflowTotal
	r.labelSets[NameSeriesOverflowTotal] = map[string]struct{}{comboKey(nil): {}}

	return r
}

// Counter returns the counter series identified by name and labels.
//
// Repeated calls with the same name and labels return the same instance. An
// invalid name or label set returns the shared no-op counter and increments
// voxkite_metrics_invalid_total or voxkite_metrics_forbidden_label_total.
func (r *Registry) Counter(name string, labels ...Label) *Counter {
	if r == nil {
		return noopCounter
	}
	if !metricNameRE.MatchString(name) {
		r.invalid.Inc()
		return noopCounter
	}
	norm, ok := r.normalizeLabels(labels)
	if !ok {
		return noopCounter
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureLocked()
	key := seriesKey(name, norm)
	if c, ok := r.counters[key]; ok {
		return c
	}
	if !r.reserveLocked(name, norm) {
		r.overflowTotal.Inc()
		return r.overflowCounterLocked(name)
	}
	c := &Counter{name: name, labels: norm, invalid: r.invalid}
	r.counters[key] = c
	return c
}

// Gauge returns the gauge series identified by name and labels.
//
// Repeated calls with the same name and labels return the same instance. An
// invalid name or label set returns the shared no-op gauge and increments
// voxkite_metrics_invalid_total or voxkite_metrics_forbidden_label_total.
func (r *Registry) Gauge(name string, labels ...Label) *Gauge {
	if r == nil {
		return noopGauge
	}
	if !metricNameRE.MatchString(name) {
		r.invalid.Inc()
		return noopGauge
	}
	norm, ok := r.normalizeLabels(labels)
	if !ok {
		return noopGauge
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureLocked()
	key := seriesKey(name, norm)
	if g, ok := r.gauges[key]; ok {
		return g
	}
	if !r.reserveLocked(name, norm) {
		r.overflowTotal.Inc()
		return r.overflowGaugeLocked(name)
	}
	g := &Gauge{name: name, labels: norm, invalid: r.invalid}
	r.gauges[key] = g
	return g
}

// Histogram returns the histogram series identified by name and labels.
//
// Repeated calls with the same name and labels return the same instance. The
// histogram uses the default latency buckets, see DefaultLatencyBuckets. An
// invalid name or label set returns the shared no-op histogram and increments
// voxkite_metrics_invalid_total or voxkite_metrics_forbidden_label_total.
func (r *Registry) Histogram(name string, labels ...Label) *Histogram {
	if r == nil {
		return noopHistogram
	}
	if !metricNameRE.MatchString(name) {
		r.invalid.Inc()
		return noopHistogram
	}
	norm, ok := r.normalizeLabels(labels)
	if !ok {
		return noopHistogram
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureLocked()
	key := seriesKey(name, norm)
	if h, ok := r.histograms[key]; ok {
		return h
	}
	if !r.reserveLocked(name, norm) {
		r.overflowTotal.Inc()
		return r.overflowHistogramLocked(name)
	}
	bounds := DefaultLatencyBuckets()
	h := &Histogram{
		name:    name,
		labels:  norm,
		invalid: r.invalid,
		bounds:  bounds,
		counts:  make([]uint64, len(bounds)),
	}
	r.histograms[key] = h
	return h
}

// Snapshot returns a copy of every registered series, sorted by metric name
// and label set.
func (r *Registry) Snapshot() []Sample {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	out := make([]Sample, 0, len(r.counters)+len(r.gauges)+len(r.histograms))
	for _, c := range r.counters {
		out = append(out, Sample{
			Name:   c.name,
			Labels: copyLabels(c.labels),
			Type:   "counter",
			Value:  c.Value(),
		})
	}
	for _, c := range r.overflowC {
		out = append(out, Sample{
			Name:   c.name,
			Labels: copyLabels(c.labels),
			Type:   "counter",
			Value:  c.Value(),
		})
	}
	for _, g := range r.gauges {
		out = append(out, Sample{
			Name:   g.name,
			Labels: copyLabels(g.labels),
			Type:   "gauge",
			Value:  g.Value(),
		})
	}
	for _, g := range r.overflowG {
		out = append(out, Sample{
			Name:   g.name,
			Labels: copyLabels(g.labels),
			Type:   "gauge",
			Value:  g.Value(),
		})
	}
	for _, h := range r.histograms {
		out = append(out, Sample{
			Name:    h.name,
			Labels:  copyLabels(h.labels),
			Type:    "histogram",
			Count:   h.Count(),
			Sum:     h.Sum(),
			Buckets: h.Buckets(),
		})
	}
	for _, h := range r.overflowH {
		out = append(out, Sample{
			Name:    h.name,
			Labels:  copyLabels(h.labels),
			Type:    "histogram",
			Count:   h.Count(),
			Sum:     h.Sum(),
			Buckets: h.Buckets(),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return compareLabels(out[i].Labels, out[j].Labels) < 0
	})
	return out
}

// ensureLocked initialises the maps of a registry that was not created with
// NewRegistry, so that the zero value stays usable instead of panicking.
func (r *Registry) ensureLocked() {
	if r.counters == nil {
		r.counters = make(map[string]*Counter)
	}
	if r.gauges == nil {
		r.gauges = make(map[string]*Gauge)
	}
	if r.histograms == nil {
		r.histograms = make(map[string]*Histogram)
	}
	if r.labelSets == nil {
		r.labelSets = make(map[string]map[string]struct{})
	}
	if r.overflowC == nil {
		r.overflowC = make(map[string]*Counter)
	}
	if r.overflowG == nil {
		r.overflowG = make(map[string]*Gauge)
	}
	if r.overflowH == nil {
		r.overflowH = make(map[string]*Histogram)
	}
}

// normalizeLabels validates the label set and returns its canonical form:
// sorted by key with truncated values. It increments the matching built-in
// counter and reports false when the label set is rejected.
func (r *Registry) normalizeLabels(labels []Label) ([]Label, bool) {
	for _, l := range labels {
		if _, forbidden := forbiddenLabelKeys[l.Key]; forbidden {
			r.forbidden.Inc()
			return nil, false
		}
	}
	seen := make(map[string]struct{}, len(labels))
	for _, l := range labels {
		if !labelKeyRE.MatchString(l.Key) {
			r.invalid.Inc()
			return nil, false
		}
		if _, dup := seen[l.Key]; dup {
			r.invalid.Inc()
			return nil, false
		}
		seen[l.Key] = struct{}{}
	}
	out := make([]Label, len(labels))
	copy(out, labels)
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	for i := range out {
		out[i].Value = truncateLabelValue(out[i].Value)
	}
	return out, true
}

// reserveLocked records a label combination for a metric name. It reports
// false when the name already reached maxSeriesPerName distinct combinations,
// in which case the caller must use the overflow series.
func (r *Registry) reserveLocked(name string, labels []Label) bool {
	set, ok := r.labelSets[name]
	if !ok {
		set = make(map[string]struct{})
		r.labelSets[name] = set
	}
	combo := comboKey(labels)
	if _, exists := set[combo]; exists {
		return true
	}
	// The overflow label set always belongs to the overflow series, so that a
	// name never carries two series with the same labels.
	if combo == comboKey(overflowLabels()) {
		return false
	}
	if len(set) >= maxSeriesPerName {
		return false
	}
	set[combo] = struct{}{}
	return true
}

func (r *Registry) overflowCounterLocked(name string) *Counter {
	if c, ok := r.overflowC[name]; ok {
		return c
	}
	c := &Counter{name: name, labels: overflowLabels(), invalid: r.invalid}
	r.overflowC[name] = c
	return c
}

func (r *Registry) overflowGaugeLocked(name string) *Gauge {
	if g, ok := r.overflowG[name]; ok {
		return g
	}
	g := &Gauge{name: name, labels: overflowLabels(), invalid: r.invalid}
	r.overflowG[name] = g
	return g
}

func (r *Registry) overflowHistogramLocked(name string) *Histogram {
	if h, ok := r.overflowH[name]; ok {
		return h
	}
	bounds := DefaultLatencyBuckets()
	h := &Histogram{
		name:    name,
		labels:  overflowLabels(),
		invalid: r.invalid,
		bounds:  bounds,
		counts:  make([]uint64, len(bounds)),
	}
	r.overflowH[name] = h
	return h
}

func overflowLabels() []Label {
	return []Label{{Key: overflowLabelKey, Value: overflowLabelValue}}
}

// truncateLabelValue shortens a label value that is longer than
// maxLabelValueBytes. The result keeps the first 64 bytes, cut at a UTF-8
// character boundary, followed by "~" and the FNV-1a 32 bit hash of the
// original value in 8 lower-case hex digits. Distinct values therefore stay
// distinct instead of collapsing into one series.
func truncateLabelValue(v string) string {
	if len(v) <= maxLabelValueBytes {
		return v
	}
	cut := v[:maxLabelValueBytes]
	if !utf8.ValidString(cut) {
		for len(cut) > 0 && !utf8.ValidString(cut) {
			cut = cut[:len(cut)-1]
		}
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(v))
	return cut + "~" + fmt.Sprintf("%08x", h.Sum32())
}

// comboKey returns the identity of a label set.
func comboKey(labels []Label) string {
	return seriesKey("", labels)
}

// seriesKey returns the identity of a metric name and label set.
func seriesKey(name string, labels []Label) string {
	var b strings.Builder
	b.WriteString(name)
	for _, l := range labels {
		b.WriteByte(';')
		b.WriteString(strconv.Quote(l.Key))
		b.WriteByte('=')
		b.WriteString(strconv.Quote(l.Value))
	}
	return b.String()
}

// copyLabels returns a copy of a label set.
func copyLabels(labels []Label) []Label {
	if labels == nil {
		return nil
	}
	out := make([]Label, len(labels))
	copy(out, labels)
	return out
}

// compareLabels compares two label sets by key and value.
func compareLabels(a, b []Label) int {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i].Key != b[i].Key {
			if a[i].Key < b[i].Key {
				return -1
			}
			return 1
		}
		if a[i].Value != b[i].Value {
			if a[i].Value < b[i].Value {
				return -1
			}
			return 1
		}
	}
	switch {
	case len(a) < len(b):
		return -1
	case len(a) > len(b):
		return 1
	}
	return 0
}

// The shared no-op metrics returned for rejected requests.
var (
	noopCounter   = &Counter{noop: true}
	noopGauge     = &Gauge{noop: true}
	noopHistogram = &Histogram{noop: true}
)
