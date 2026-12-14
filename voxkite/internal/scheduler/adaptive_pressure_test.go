package scheduler

import (
	"math"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/providers/mock"
)

func TestObservePressureUpgradesAndPriority(t *testing.T) {
	th := adaptiveEcoThresholds(t)
	cases := []struct {
		name         string
		pending, age time.Duration
		buffer       float64
		want         AdaptiveState
		reason       string
	}{
		{"pending degraded", th.PendingAudioDegraded + 1, 0, 0, StateDegraded, adaptiveReasonPendingAudio},
		{"queue degraded", 0, th.QueueAgeDegraded + 1, 0, StateDegraded, adaptiveReasonQueueAge},
		{"buffer degraded", 0, 0, math.Nextafter(th.BufferUtilDegraded, 1), StateDegraded, adaptiveReasonBufferUtil},
		{"pending priority", th.PendingAudioOverloaded + 1, th.QueueAgeOverloaded + 1, 1, StateOverloaded, adaptiveReasonPendingAudio},
		{"queue priority", 0, th.QueueAgeOverloaded + 1, 1, StateOverloaded, adaptiveReasonQueueAge},
		{"buffer overload", 0, 0, math.Nextafter(th.BufferUtilOverloaded, 1), StateOverloaded, adaptiveReasonBufferUtil},
		{"higher level wins", th.PendingAudioDegraded + 1, th.QueueAgeOverloaded + 1, 0, StateOverloaded, adaptiveReasonQueueAge},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clk := mock.NewFakeClock(adaptiveStart)
			a := NewAdaptive(th, clk)
			clk.Advance(time.Second)
			state, tr := a.ObservePressure(tc.pending, tc.age, tc.buffer)
			if state != tc.want || len(tr) != 1 || tr[0] != (Transition{From: StateNormal, To: tc.want, At: adaptiveStart.Add(time.Second), Reason: tc.reason}) {
				t.Fatalf("state %v transitions %+v", state, tr)
			}
			state, tr = a.ObservePressure(tc.pending, tc.age, tc.buffer)
			if state != tc.want || tr != nil {
				t.Fatalf("repeat: state %v transitions %+v", state, tr)
			}
		})
	}
}

func TestObservePressureStrictBoundariesAndDisabled(t *testing.T) {
	th := adaptiveEcoThresholds(t)
	for _, in := range []AdaptiveInput{{PendingAudio: th.PendingAudioDegraded}, {QueueAge: th.QueueAgeDegraded}, {BufferUtil: th.BufferUtilDegraded}} {
		a := NewAdaptive(th, mock.NewFakeClock(adaptiveStart))
		s, tr := a.ObservePressure(in.PendingAudio, in.QueueAge, in.BufferUtil)
		if s != StateNormal || tr != nil {
			t.Fatalf("degraded boundary: %v %+v", s, tr)
		}
	}
	for _, in := range []AdaptiveInput{{PendingAudio: th.PendingAudioOverloaded}, {QueueAge: th.QueueAgeOverloaded}, {BufferUtil: th.BufferUtilOverloaded}} {
		a := NewAdaptive(th, mock.NewFakeClock(adaptiveStart))
		s, tr := a.ObservePressure(in.PendingAudio, in.QueueAge, in.BufferUtil)
		if s != StateDegraded || len(tr) != 1 {
			t.Fatalf("overloaded boundary: %v %+v", s, tr)
		}
	}
	th.Enabled = false
	a := NewAdaptive(th, mock.NewFakeClock(adaptiveStart))
	if s, tr := a.ObservePressure(th.PendingAudioOverloaded+1, th.QueueAgeOverloaded+1, 1); s != StateNormal || tr != nil {
		t.Fatalf("disabled: %v %+v", s, tr)
	}
}

func TestObservePressurePreservesRTFAndRecovery(t *testing.T) {
	th := adaptiveEcoThresholds(t)
	clk := mock.NewFakeClock(adaptiveStart)
	a := NewAdaptive(th, clk)
	high := AdaptiveInput{RTFEWMA: th.RTFOverloaded + 1}
	a.Observe(high)
	for i := 0; i < 5; i++ {
		if s, tr := a.ObservePressure(0, 0, 0); s != StateNormal || tr != nil {
			t.Fatalf("poll %d: %v %+v", i, s, tr)
		}
	}
	if s, tr := a.Observe(high); s != StateOverloaded || len(tr) != 1 || tr[0].Reason != adaptiveReasonRTF {
		t.Fatalf("second completed segment: %v %+v", s, tr)
	}
	// Existing RTF counters must not trigger a pressure-only upgrade after recovery.
	clk.Advance(th.MinDwell)
	for i := 0; i < th.RecoverConsecutive; i++ {
		a.Observe(adaptiveGoodInput())
	}
	if a.State() != StateDegraded {
		t.Fatal("expected degraded after recovery")
	}
	// Preserve a completed recovery segment through repeated pressure polling.
	clk.Advance(th.MinDwell)
	a.Observe(adaptiveGoodInput())
	for i := 0; i < th.RecoverConsecutive+2; i++ {
		if s, tr := a.ObservePressure(0, 0, 0); s != StateDegraded || tr != nil {
			t.Fatalf("recovery poll %d: %v %+v", i, s, tr)
		}
	}
	for i := 1; i < th.RecoverConsecutive; i++ {
		s, tr := a.Observe(adaptiveGoodInput())
		if i < th.RecoverConsecutive-1 && (s != StateDegraded || tr != nil) {
			t.Fatalf("early recovery: %v %+v", s, tr)
		}
		if i == th.RecoverConsecutive-1 && (s != StateNormal || len(tr) != 1) {
			t.Fatalf("recovery: %v %+v", s, tr)
		}
	}
}

func TestObservePressureIgnoresExistingRTFOnUpgradeAndResetsRecovery(t *testing.T) {
	th := adaptiveEcoThresholds(t)
	clk := mock.NewFakeClock(adaptiveStart)
	a := NewAdaptive(th, clk)
	// A completed high RTF segment enters degraded through pressure, then another
	// high segment builds an overload counter while already degraded.
	a.Observe(AdaptiveInput{RTFEWMA: th.RTFOverloaded + 1, PendingAudio: th.PendingAudioDegraded + 1})
	a.Observe(AdaptiveInput{RTFEWMA: th.RTFOverloaded + 1})
	// Return to degraded with a retained high counter to exercise pressure-only selection.
	a.state = StateDegraded
	if s, tr := a.ObservePressure(0, 0, 0); s != StateDegraded || tr != nil {
		t.Fatalf("RTF-only poll: %v %+v", s, tr)
	}
	clk.Advance(time.Second)
	if s, tr := a.ObservePressure(0, th.QueueAgeOverloaded+1, 0); s != StateOverloaded || len(tr) != 1 || tr[0].Reason != adaptiveReasonQueueAge || !tr[0].At.Equal(adaptiveStart.Add(time.Second)) {
		t.Fatalf("pressure upgrade: %v %+v", s, tr)
	}
	clk.Advance(th.MinDwell)
	for i := 0; i < th.RecoverConsecutive; i++ {
		s, tr := a.Observe(adaptiveGoodInput())
		if i < th.RecoverConsecutive-1 && (s != StateOverloaded || tr != nil) {
			t.Fatalf("early: %v %+v", s, tr)
		}
		if i == th.RecoverConsecutive-1 && (s != StateDegraded || len(tr) != 1 || tr[0].Reason != adaptiveReasonRecovery) {
			t.Fatalf("recovery: %v %+v", s, tr)
		}
	}
}

func TestObservePressureUpgradeResetsRecovery(t *testing.T) {
	th := adaptiveEcoThresholds(t)
	clk := mock.NewFakeClock(adaptiveStart)
	a := NewAdaptive(th, clk)
	a.ObservePressure(th.PendingAudioDegraded+1, 0, 0)
	a.Observe(adaptiveGoodInput())
	if a.recover != 1 {
		t.Fatalf("recovery count = %d, want 1", a.recover)
	}
	s, tr := a.ObservePressure(th.PendingAudioOverloaded+1, 0, 0)
	if s != StateOverloaded || len(tr) != 1 || a.recover != 0 {
		t.Fatalf("upgrade: state %v transitions %+v recovery %d", s, tr, a.recover)
	}
	clk.Advance(th.MinDwell)
	for i := 0; i < th.RecoverConsecutive; i++ {
		s, tr = a.Observe(adaptiveGoodInput())
		if i < th.RecoverConsecutive-1 && (s != StateOverloaded || tr != nil) {
			t.Fatalf("early recovery: %v %+v", s, tr)
		}
		if i == th.RecoverConsecutive-1 && (s != StateDegraded || len(tr) != 1) {
			t.Fatalf("recovery: %v %+v", s, tr)
		}
	}
}
