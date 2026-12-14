package scheduler

import (
	"math"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/observability"
	"github.com/ipadroid/voxkite/providers/mock"
)

func TestAdmissionIdleRecovery(t *testing.T) {
	for _, source := range []string{"pressure", "rtf"} {
		t.Run(source, func(t *testing.T) {
			th := adaptiveEcoThresholds(t)
			clk := mock.NewFakeClock(adaptiveStart)
			reg := observability.NewRegistry()
			a := NewAdaptiveWithMetrics(th, clk, reg)
			if source == "pressure" {
				a.ObservePressure(th.PendingAudioOverloaded+1, 0, 0)
			} else {
				a.Observe(AdaptiveInput{RTFEWMA: th.RTFOverloaded + 1})
				a.Observe(AdaptiveInput{RTFEWMA: th.RTFOverloaded + 1})
			}
			if a.State() != StateOverloaded {
				t.Fatal("expected overload")
			}
			idle := AdaptiveLoadSnapshot{HeavyIdle: true}
			clk.Advance(th.MinDwell - time.Nanosecond)
			if s, tr := a.ObserveAdmission(idle, 0); s != StateOverloaded || len(tr) != 0 {
				t.Fatalf("early: %v %v", s, tr)
			}
			clk.Advance(time.Nanosecond)
			if s, tr := a.ObservePressure(0, 0, 0); s != StateOverloaded || len(tr) != 0 {
				t.Fatalf("pressure-only poll recovered: %v %v", s, tr)
			}
			for _, tc := range []struct {
				name string
				load AdaptiveLoadSnapshot
				util float64
			}{
				{"busy", AdaptiveLoadSnapshot{}, 0},
				{"pending", AdaptiveLoadSnapshot{HeavyIdle: true, PendingAudio: 1}, 0},
				{"age", AdaptiveLoadSnapshot{HeavyIdle: true, QueueAge: 1}, 0},
				{"negative pending", AdaptiveLoadSnapshot{HeavyIdle: true, PendingAudio: -1}, 0},
				{"negative age", AdaptiveLoadSnapshot{HeavyIdle: true, QueueAge: -1}, 0},
				{"equal", idle, th.BufferUtilRecoverDegraded},
				{"negative", idle, -0.1},
				{"above one", idle, 1.1},
				{"nan", idle, math.NaN()},
				{"inf", idle, math.Inf(1)},
			} {
				t.Run(tc.name, func(t *testing.T) {
					if s, tr := a.ObserveAdmission(tc.load, tc.util); s != StateOverloaded || len(tr) != 0 {
						t.Fatalf("got %v %v", s, tr)
					}
				})
			}
			s, tr := a.ObserveAdmission(idle, 0)
			if s != StateDegraded || len(tr) != 1 || tr[0].From != StateOverloaded || tr[0].To != StateDegraded || tr[0].Reason != "idle_recovery" || !tr[0].At.Equal(adaptiveStart.Add(th.MinDwell)) {
				t.Fatalf("recovery: %v %v", s, tr)
			}
			if a.rtfOver != 0 || a.rtfDegrad != 0 {
				t.Fatalf("RTF counters not cleared: %d %d", a.rtfOver, a.rtfDegrad)
			}
			counts := zeroAdaptiveCounts()
			counts["idle_recovery"] = 1
			if source == "pressure" {
				counts["pending_audio"] = 1
			} else {
				counts["rtf_ewma"] = 1
			}
			assertAdaptiveMetrics(t, reg, StateDegraded, counts)
			clk.Advance(th.MinDwell)
			if s, tr = a.ObserveAdmission(idle, 0); s != StateDegraded || len(tr) != 0 {
				t.Fatalf("repeated: %v %v", s, tr)
			}
			// A single old high RTF streak must not immediately overload again.
			if s, tr = a.Observe(AdaptiveInput{RTFEWMA: th.RTFOverloaded + 1}); s != StateDegraded || len(tr) != 0 {
				t.Fatalf("stale streak: %v %v", s, tr)
			}
			s, tr = a.ObserveAdmission(AdaptiveLoadSnapshot{PendingAudio: th.PendingAudioOverloaded + 1}, 0)
			if s != StateOverloaded || len(tr) != 1 || tr[0].Reason != "pending_audio" {
				t.Fatalf("immediate pressure: %v %v", s, tr)
			}
			clk.Advance(th.MinDwell)
			for i := 0; i < th.RecoverConsecutive; i++ {
				s, tr = a.Observe(adaptiveGoodInput())
			}
			if s != StateDegraded || len(tr) != 1 || tr[0].Reason != "recovery" {
				t.Fatalf("completed recovery: %v %v", s, tr)
			}
			clk.Advance(th.MinDwell)
			for i := 0; i < th.RecoverConsecutive; i++ {
				s, tr = a.Observe(adaptiveGoodInput())
			}
			if s != StateNormal || len(tr) != 1 || tr[0].Reason != "recovery" {
				t.Fatalf("normal recovery: %v %v", s, tr)
			}
		})
	}
}

func TestAdmissionConcurrentAndDisabled(t *testing.T) {
	th := adaptiveEcoThresholds(t)
	clk := mock.NewFakeClock(adaptiveStart)
	reg := observability.NewRegistry()
	a := NewAdaptiveWithMetrics(th, clk, reg)
	a.ObservePressure(th.PendingAudioOverloaded+1, 0, 0)
	clk.Advance(th.MinDwell)
	var wg sync.WaitGroup
	results := make(chan []Transition, 64)
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, tr := a.ObserveAdmission(AdaptiveLoadSnapshot{HeavyIdle: true}, 0)
			results <- tr
		}()
	}
	wg.Wait()
	close(results)
	transitions := 0
	for tr := range results {
		transitions += len(tr)
	}
	if transitions != 1 {
		t.Fatalf("transitions = %d", transitions)
	}
	counts := zeroAdaptiveCounts()
	counts["pending_audio"] = 1
	counts["idle_recovery"] = 1
	assertAdaptiveMetrics(t, reg, StateDegraded, counts)
	th.Enabled = false
	a = NewAdaptive(th, clk)
	if s, tr := a.ObserveAdmission(AdaptiveLoadSnapshot{PendingAudio: time.Hour}, 1); s != StateNormal || len(tr) != 0 {
		t.Fatalf("disabled: %v %v", s, tr)
	}
}

func TestAdmissionPressureTakesPrecedence(t *testing.T) {
	th := adaptiveEcoThresholds(t)
	a := NewAdaptive(th, mock.NewFakeClock(adaptiveStart))
	state, tr := a.ObserveAdmission(AdaptiveLoadSnapshot{HeavyIdle: true, PendingAudio: th.PendingAudioOverloaded + 1}, 0)
	if state != StateOverloaded || len(tr) != 1 || tr[0].Reason != "pending_audio" {
		t.Fatalf("admission pressure = %v %v", state, tr)
	}
}
