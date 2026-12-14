package workerhost

import (
	"github.com/ipadroid/voxkite/internal/observability"
)

// AdaptiveStateMetric is the name of the gauge that holds the state of the
// adaptive slicing state machine.
//
// The name is the one of the embedded mode, so the parent process exposes
// the series of the worker under the same name and with the same labels.
// The name is frozen by the wire contract and by the scheduler; keep it in
// sync with the scheduler.
const AdaptiveStateMetric = "voxkite_adaptive_state"

// AdaptiveStateOf returns the state of the adaptive slicing state machine
// that a registry holds.
//
// The second value is false when the registry holds no series of the state
// machine: the worker has no state machine then, and the answer of the
// runtime metrics command omits the field.
//
// The encoding of the state is the one of the gauge of the embedded mode:
// 0 normal, 1 degraded, 2 overloaded.
func AdaptiveStateOf(reg *observability.Registry) (int, bool) {
	if reg == nil {
		return 0, false
	}
	for _, sample := range reg.Snapshot() {
		if sample.Name != AdaptiveStateMetric {
			continue
		}
		if sample.Type != "gauge" || len(sample.Labels) != 0 {
			continue
		}
		return int(sample.Value), true
	}
	return 0, false
}
