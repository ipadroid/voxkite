package observability

import (
	"bytes"
	"fmt"
	"io"
	"strconv"
)

// WritePrometheus writes every registered series in the Prometheus text
// exposition format.
//
// Each metric name is preceded by a "# HELP" and a "# TYPE" line. Counters and
// gauges are written as a single sample line, histograms as one
// "<name>_bucket" line per bucket plus a "+Inf" bucket, a "<name>_sum" line
// and a "<name>_count" line. Label values escape backslash, double quote and
// newline. Series without labels are written without braces.
//
// The output is sorted by metric name and label set.
func (r *Registry) WritePrometheus(w io.Writer) error {
	if r == nil {
		return nil
	}
	samples := r.Snapshot()

	var buf bytes.Buffer
	for i := 0; i < len(samples); {
		name := samples[i].Name
		j := i
		for j < len(samples) && samples[j].Name == name {
			j++
		}
		fmt.Fprintf(&buf, "# HELP %s Voxkite metric %s.\n", name, name)
		fmt.Fprintf(&buf, "# TYPE %s %s\n", name, samples[i].Type)
		for _, s := range samples[i:j] {
			writeSample(&buf, s)
		}
		i = j
	}

	if _, err := w.Write(buf.Bytes()); err != nil {
		return fmt.Errorf("observability: write prometheus: %w", err)
	}
	return nil
}

// writeSample writes one snapshot entry.
func writeSample(buf *bytes.Buffer, s Sample) {
	if s.Type != "histogram" {
		writeSeries(buf, s.Name, s.Labels, s.Value)
		return
	}
	for _, b := range s.Buckets {
		writeSeries(buf, s.Name+"_bucket", withExtraLabel(s.Labels, "le", formatFloat(b.UpperBound)), float64(b.CumulativeCount))
	}
	writeSeries(buf, s.Name+"_bucket", withExtraLabel(s.Labels, "le", "+Inf"), float64(s.Count))
	writeSeries(buf, s.Name+"_sum", s.Labels, s.Sum)
	writeSeries(buf, s.Name+"_count", s.Labels, float64(s.Count))
}

// writeSeries writes one Prometheus sample line.
func writeSeries(buf *bytes.Buffer, name string, labels []Label, value float64) {
	buf.WriteString(name)
	if len(labels) > 0 {
		buf.WriteByte('{')
		for i, l := range labels {
			if i > 0 {
				buf.WriteByte(',')
			}
			buf.WriteString(l.Key)
			buf.WriteString(`="`)
			writeEscapedLabelValue(buf, l.Value)
			buf.WriteByte('"')
		}
		buf.WriteByte('}')
	}
	buf.WriteByte(' ')
	buf.WriteString(formatFloat(value))
	buf.WriteByte('\n')
}

// writeEscapedLabelValue escapes the characters that the Prometheus text
// format reserves inside a label value.
func writeEscapedLabelValue(buf *bytes.Buffer, value string) {
	for _, r := range value {
		switch r {
		case '\\':
			buf.WriteString(`\\`)
		case '"':
			buf.WriteString(`\"`)
		case '\n':
			buf.WriteString(`\n`)
		default:
			buf.WriteRune(r)
		}
	}
}

// withExtraLabel returns a copy of labels with one extra label appended.
func withExtraLabel(labels []Label, key, value string) []Label {
	out := make([]Label, 0, len(labels)+1)
	out = append(out, labels...)
	out = append(out, Label{Key: key, Value: value})
	return out
}

// formatFloat formats a metric value for the Prometheus text format.
func formatFloat(v float64) string {
	return strconv.FormatFloat(v, 'g', -1, 64)
}
