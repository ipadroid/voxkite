package scheduler

import (
	"github.com/ipadroid/voxkite/internal/clock"
	"github.com/ipadroid/voxkite/internal/observability"
)

type adaptiveMetrics struct {
	state   *observability.Gauge
	changes map[string]*observability.Counter
}

// NewAdaptiveWithMetrics builds an adaptive state machine with optional metrics.
// A registry's adaptive metric series must be owned by one state machine;
// that machine may be shared across sessions. A nil registry disables metrics.
func NewAdaptiveWithMetrics(t AdaptiveThresholds, clk clock.Clock, reg *observability.Registry) *Adaptive {
	a := NewAdaptive(t, clk)
	if reg == nil {
		return a
	}
	m := &adaptiveMetrics{state: reg.Gauge("voxkite_adaptive_state"), changes: make(map[string]*observability.Counter, 6)}
	for _, reason := range []string{adaptiveReasonRTF, adaptiveReasonPendingAudio, adaptiveReasonQueueAge, adaptiveReasonBufferUtil, adaptiveReasonRecovery, adaptiveReasonIdleRecovery} {
		m.changes[reason] = reg.Counter("voxkite_adaptive_state_changes_total", observability.Label{Key: "reason", Value: reason})
	}
	m.state.Set(float64(StateNormal))
	a.metrics = m
	return a
}

// record is called with the state machine lock held.
func (m *adaptiveMetrics) record(state AdaptiveState, reason string) {
	m.state.Set(float64(state))
	m.changes[reason].Inc()
}
