package scheduler

import (
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/observability"
	"github.com/ipadroid/voxkite/providers/mock"
)

func assertAdaptiveMetrics(t *testing.T, reg *observability.Registry, state AdaptiveState, counts map[string]float64) {
	t.Helper()
	got := map[string]float64{}
	gauges := 0
	for _, s := range reg.Snapshot() {
		switch s.Name {
		case "voxkite_adaptive_state":
			gauges++
			if s.Type != "gauge" || len(s.Labels) != 0 || s.Value != float64(state) {
				t.Fatalf("state sample = %+v, want %v", s, state)
			}
		case "voxkite_adaptive_state_changes_total":
			if s.Type != "counter" || len(s.Labels) != 1 || s.Labels[0].Key != "reason" {
				t.Fatalf("counter sample = %+v", s)
			}
			got[s.Labels[0].Value] = s.Value
		}
	}
	if gauges != 1 || !reflect.DeepEqual(got, counts) {
		t.Fatalf("gauges = %d, counts = %v, want 1, %v", gauges, got, counts)
	}
}

func zeroAdaptiveCounts() map[string]float64 {
	return map[string]float64{"rtf_ewma": 0, "pending_audio": 0, "queue_age": 0, "buffer_util": 0, "recovery": 0, "idle_recovery": 0}
}

func TestAdaptiveMetricsTransitions(t *testing.T) {
	thresholds := adaptiveEcoThresholds(t)
	clk := mock.NewFakeClock(adaptiveStart)
	reg := observability.NewRegistry()
	a := NewAdaptiveWithMetrics(thresholds, clk, reg)
	counts := zeroAdaptiveCounts()
	assertAdaptiveMetrics(t, reg, StateNormal, counts)
	state, tr := a.ObservePressure(16*time.Second, 0, 0)
	if state != StateDegraded || len(tr) != 1 || tr[0].Reason != "pending_audio" {
		t.Fatalf("pressure = %v %v", state, tr)
	}
	counts["pending_audio"]++
	assertAdaptiveMetrics(t, reg, StateDegraded, counts)
	a.Observe(AdaptiveInput{RTFEWMA: 1.2})
	assertAdaptiveMetrics(t, reg, StateDegraded, counts)
	state, tr = a.Observe(AdaptiveInput{RTFEWMA: 1.2})
	if state != StateOverloaded || len(tr) != 1 || tr[0].Reason != "rtf_ewma" {
		t.Fatalf("rtf = %v %v", state, tr)
	}
	counts["rtf_ewma"]++
	a.ObservePressure(time.Minute, 0, 0)
	assertAdaptiveMetrics(t, reg, StateOverloaded, counts)
	for i := 0; i < thresholds.RecoverConsecutive; i++ {
		a.Observe(adaptiveGoodInput())
	}
	assertAdaptiveMetrics(t, reg, StateOverloaded, counts)
	clk.Advance(thresholds.MinDwell)
	state, tr = a.Observe(adaptiveGoodInput())
	if state != StateDegraded || len(tr) != 1 || tr[0].Reason != "recovery" {
		t.Fatalf("first recovery = %v %v", state, tr)
	}
	counts["recovery"]++
	assertAdaptiveMetrics(t, reg, StateDegraded, counts)
	clk.Advance(thresholds.MinDwell)
	for i := 0; i < thresholds.RecoverConsecutive; i++ {
		state, tr = a.Observe(adaptiveGoodInput())
	}
	if state != StateNormal || len(tr) != 1 || tr[0].Reason != "recovery" {
		t.Fatalf("second recovery = %v %v", state, tr)
	}
	counts["recovery"]++
	a.Observe(adaptiveGoodInput())
	assertAdaptiveMetrics(t, reg, StateNormal, counts)
	var output strings.Builder
	if err := reg.WritePrometheus(&output); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "\nvoxkite_adaptive_state 0\n") ||
		!strings.Contains(output.String(), "\nvoxkite_adaptive_state_changes_total{reason=\"recovery\"} 2\n") {
		t.Fatalf("adaptive metrics exposition:\n%s", output.String())
	}
}

func TestAdaptiveMetricsPressureReasons(t *testing.T) {
	for _, tc := range []struct {
		name         string
		pending, age time.Duration
		buffer       float64
	}{
		{"pending_audio", 16 * time.Second, 0, 0}, {"queue_age", 0, 4 * time.Second, 0}, {"buffer_util", 0, 0, 0.7},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reg := observability.NewRegistry()
			a := NewAdaptiveWithMetrics(adaptiveEcoThresholds(t), nil, reg)
			state, tr := a.ObservePressure(tc.pending, tc.age, tc.buffer)
			if state != StateDegraded || len(tr) != 1 || tr[0].Reason != tc.name {
				t.Fatalf("transition = %v %v", state, tr)
			}
			counts := zeroAdaptiveCounts()
			counts[tc.name] = 1
			assertAdaptiveMetrics(t, reg, StateDegraded, counts)
		})
	}
}

func TestAdaptiveMetricsDisabledAndOptional(t *testing.T) {
	thresholds := adaptiveEcoThresholds(t)
	thresholds.Enabled = false
	reg := observability.NewRegistry()
	a := NewAdaptiveWithMetrics(thresholds, nil, reg)
	for i := 0; i < 3; i++ {
		a.Observe(AdaptiveInput{RTFEWMA: 2})
		a.ObservePressure(time.Minute, time.Minute, 1)
	}
	assertAdaptiveMetrics(t, reg, StateNormal, zeroAdaptiveCounts())
	thresholds.Enabled = true
	for _, machine := range []*Adaptive{NewAdaptiveWithMetrics(thresholds, nil, nil), NewAdaptive(thresholds, nil)} {
		state, tr := machine.ObservePressure(16*time.Second, 0, 0)
		if state != StateDegraded || len(tr) != 1 {
			t.Fatalf("optional metrics transition = %v %v", state, tr)
		}
	}
	assertAdaptiveMetrics(t, reg, StateNormal, zeroAdaptiveCounts())
}

func TestAdaptiveMetricsConcurrentUpgrade(t *testing.T) {
	reg := observability.NewRegistry()
	a := NewAdaptiveWithMetrics(adaptiveEcoThresholds(t), mock.NewFakeClock(adaptiveStart), reg)
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				a.ObservePressure(16*time.Second, 0, 0)
			}
		}()
	}
	wg.Wait()
	counts := zeroAdaptiveCounts()
	counts["pending_audio"] = 1
	if a.State() != StateDegraded {
		t.Fatalf("state = %v", a.State())
	}
	assertAdaptiveMetrics(t, reg, a.State(), counts)
}
