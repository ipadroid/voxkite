package embedded

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/observability"
	"github.com/ipadroid/voxkite/internal/resource"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/mock"
)

func telemetryMetrics(t *testing.T, reg *observability.Registry) string {
	t.Helper()
	var b bytes.Buffer
	if err := reg.WritePrometheus(&b); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func telemetryLogs(t *testing.T, b *bytes.Buffer) []map[string]any {
	t.Helper()
	var logs []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(b.String()), "\n") {
		if line == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatal(err)
		}
		logs = append(logs, record)
	}
	return logs
}

func assertTelemetry(t *testing.T, reg *observability.Registry, logs *bytes.Buffer, reason, state, from, to string) {
	t.Helper()
	metrics := telemetryMetrics(t, reg)
	for _, want := range []string{"voxkite_adaptive_state " + state + "\n", "voxkite_adaptive_state_changes_total{reason=\"" + reason + "\"} 1\n"} {
		if !strings.Contains(metrics, want) {
			t.Fatalf("missing %q in %s", want, metrics)
		}
	}
	records := telemetryLogs(t, logs)
	found := 0
	for _, record := range records {
		if record["reason"] == reason {
			found++
			if record["msg"] != "adaptive state changed" || record["level"] != "INFO" || record["from"] != from || record["to"] != to || len(record) != 6 {
				t.Fatalf("record: %v", record)
			}
		}
	}
	if found != 1 {
		t.Fatalf("%s logs: %v", reason, records)
	}
}

func TestAdaptiveTelemetryAdmission(t *testing.T) {
	reg := observability.NewRegistry()
	var logs bytes.Buffer
	clk := mock.NewFakeClock(time.Unix(0, 0))
	rt := newTestRuntime(t, func(o *Options) {
		o.Config.Adaptive.Enabled = true
		o.Clock = clk
		o.AdaptiveMetrics = reg
		o.AdaptiveLogger = slog.New(slog.NewJSONHandler(&logs, nil))
	})
	if !strings.Contains(telemetryMetrics(t, reg), "voxkite_adaptive_state 0\n") {
		t.Fatal("initial state missing")
	}
	lease, err := rt.budget.Reserve(rt.opts.Budget.TotalBytes*9/10, resource.CategoryRing)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()
	for i := 0; i < 2; i++ {
		if _, err := rt.NewSession(context.Background(), speech.SessionConfig{}); speech.CodeOf(err) != speech.CodeBackpressure {
			t.Fatalf("admission: %v", err)
		}
	}
	assertTelemetry(t, reg, &logs, "buffer_util", "2", "NORMAL", "OVERLOADED")
	if err := rt.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	assertTelemetry(t, reg, &logs, "buffer_util", "2", "NORMAL", "OVERLOADED")
	lease.Release()
	clk.Advance(rt.cfg.Adaptive.MinDwell.Std())
	s, err := rt.NewSession(context.Background(), speech.SessionConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	assertTelemetry(t, reg, &logs, "idle_recovery", "1", "OVERLOADED", "DEGRADED")
	s, err = rt.NewSession(context.Background(), speech.SessionConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	assertTelemetry(t, reg, &logs, "idle_recovery", "1", "OVERLOADED", "DEGRADED")
}

func TestAdaptiveTelemetryFeed(t *testing.T) {
	reg := observability.NewRegistry()
	var logs bytes.Buffer
	rt := newTestRuntime(t, func(o *Options) {
		o.Config.Adaptive.Enabled = true
		o.AdaptiveMetrics = reg
		o.AdaptiveLogger = slog.New(slog.NewJSONHandler(&logs, nil))
	})
	s, err := rt.NewSession(context.Background(), speech.SessionConfig{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	}()
	lease, err := rt.budget.Reserve(rt.opts.Budget.TotalBytes*9/10, resource.CategoryRing)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()
	if err = s.Feed(context.Background(), speech.AudioFrame{Format: speech.FormatPCM16Mono16k, Data: make([]byte, 1024)}); speech.CodeOf(err) != speech.CodeBackpressure {
		t.Fatalf("feed: %v", err)
	}
	if _, err = rt.NewSession(context.Background(), speech.SessionConfig{}); speech.CodeOf(err) != speech.CodeBackpressure {
		t.Fatalf("admission: %v", err)
	}
	assertTelemetry(t, reg, &logs, "buffer_util", "2", "NORMAL", "OVERLOADED")
}

func TestAdaptiveTelemetryDisabledAndFailedStart(t *testing.T) {
	reg := observability.NewRegistry()
	var logs bytes.Buffer
	rt := newTestRuntime(t, func(o *Options) {
		o.AdaptiveMetrics = reg
		o.AdaptiveLogger = slog.New(slog.NewJSONHandler(&logs, nil))
		o.Config.Adaptive.Enabled = false
	})
	s, err := rt.NewSession(context.Background(), speech.SessionConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(telemetryMetrics(t, reg), "voxkite_adaptive_") || logs.Len() != 0 || rt.adaptive != nil {
		t.Fatal("disabled telemetry registered")
	}
	rt2, err := New(Options{Config: testConfig(), ASR: mock.NewASRProvider(mock.ASROptions{}), VAD: mock.NewVADProvider(mock.VADOptions{}), Resolver: testResolver(), AdaptiveMetrics: reg})
	if err != nil {
		t.Fatal(err)
	}
	rt2.cfg.Adaptive.Enabled = true
	rt2.opts.Budget = &resource.Options{}
	if err = rt2.Start(context.Background()); err == nil {
		t.Fatal("expected start failure")
	}
	if strings.Contains(telemetryMetrics(t, reg), "voxkite_adaptive_") {
		t.Fatal("failed start registered metrics")
	}
	rt2.opts.Budget = rt.opts.Budget
	if err = rt2.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err = rt2.Close(); err != nil {
		t.Fatal(err)
	}
}
