package scheduler

import (
	"sync"
	"time"

	"github.com/ipadroid/voxkite/internal/clock"
	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// The reasons of a state transition. They name the input that triggered the
// transition and never carry any text.
const (
	// adaptiveReasonRTF names the real time factor input.
	adaptiveReasonRTF = "rtf_ewma"
	// adaptiveReasonPendingAudio names the pending audio input.
	adaptiveReasonPendingAudio = "pending_audio"
	// adaptiveReasonQueueAge names the queue age input.
	adaptiveReasonQueueAge = "queue_age"
	// adaptiveReasonBufferUtil names the buffer utilisation input.
	adaptiveReasonBufferUtil = "buffer_util"
	// adaptiveReasonRecovery names a recovery transition.
	adaptiveReasonRecovery = "recovery"
	// adaptiveReasonIdleRecovery names a recovery after the heavy queue drains.
	adaptiveReasonIdleRecovery = "idle_recovery"
)

// AdaptiveState is one state of the adaptive slicing state machine.
type AdaptiveState int

const (
	// StateNormal slices the audio as configured.
	StateNormal AdaptiveState = iota
	// StateDegraded closes the preview and merges the uncommitted segments.
	StateDegraded
	// StateOverloaded rejects new sessions and new audio.
	StateOverloaded
)

// String returns the metric value of the state.
func (s AdaptiveState) String() string {
	switch s {
	case StateNormal:
		return "NORMAL"
	case StateDegraded:
		return "DEGRADED"
	case StateOverloaded:
		return "OVERLOADED"
	default:
		return "UNKNOWN"
	}
}

// AdaptiveThresholds holds the thresholds of the adaptive slicing state
// machine.
//
// The thresholds come from the adaptive section of the configuration, as
// described in docs/SCHEDULER.md. Every comparison is strict: an input that
// equals its threshold does not trigger a state change.
type AdaptiveThresholds struct {
	// Enabled turns the state machine on. A disabled machine stays normal.
	Enabled bool
	// RTFDegraded is the real time factor that degrades the pipeline.
	RTFDegraded float64
	// RTFOverloaded is the real time factor that overloads the pipeline.
	RTFOverloaded float64
	// RTFRecover is the real time factor the pipeline recovers below.
	RTFRecover float64
	// PendingAudioDegraded is the queued audio that degrades the pipeline.
	PendingAudioDegraded time.Duration
	// PendingAudioOverloaded is the queued audio that overloads the pipeline.
	PendingAudioOverloaded time.Duration
	// PendingAudioRecoverNormal is the queued audio level of the normal state.
	PendingAudioRecoverNormal time.Duration
	// PendingAudioRecoverDegraded is the queued audio level of the degraded state.
	PendingAudioRecoverDegraded time.Duration
	// QueueAgeDegraded is the queue age that degrades the pipeline.
	QueueAgeDegraded time.Duration
	// QueueAgeOverloaded is the queue age that overloads the pipeline.
	QueueAgeOverloaded time.Duration
	// QueueAgeRecoverNormal is the queue age level of the normal state.
	QueueAgeRecoverNormal time.Duration
	// QueueAgeRecoverDegraded is the queue age level of the degraded state.
	QueueAgeRecoverDegraded time.Duration
	// BufferUtilDegraded is the buffer utilisation that degrades the pipeline.
	BufferUtilDegraded float64
	// BufferUtilOverloaded is the buffer utilisation that overloads the pipeline.
	BufferUtilOverloaded float64
	// BufferUtilRecoverNormal is the buffer utilisation level of the normal state.
	BufferUtilRecoverNormal float64
	// BufferUtilRecoverDegraded is the buffer utilisation level of the degraded state.
	BufferUtilRecoverDegraded float64
	// RecoverConsecutive is the number of consecutive good observations a
	// recovery needs.
	RecoverConsecutive int
	// MinDwell is the minimum time a state is held before it may recover.
	MinDwell time.Duration
}

// ThresholdsFromConfig validates an adaptive configuration and converts it
// into thresholds.
//
// A valid configuration needs a real time factor order of
// RTFRecover < RTFDegraded < RTFOverloaded with a positive RTFRecover, a
// water level order of recover_normal <= recover_degraded < degraded <
// overloaded for the pending audio, the queue age and the buffer utilisation,
// at least one recovery observation and a positive minimum dwell.
//
// Every violation yields a *speech.Error carrying speech.CodeInvalidArgument.
// A disabled configuration only has to provide a positive minimum dwell.
func ThresholdsFromConfig(c config.AdaptiveConfig) (AdaptiveThresholds, error) {
	thresholds := AdaptiveThresholds{
		Enabled:                     c.Enabled,
		RTFDegraded:                 c.RTFDegraded,
		RTFOverloaded:               c.RTFOverloaded,
		RTFRecover:                  c.RTFRecover,
		PendingAudioDegraded:        c.PendingAudioDegraded.Std(),
		PendingAudioOverloaded:      c.PendingAudioOverloaded.Std(),
		PendingAudioRecoverNormal:   c.PendingAudioRecoverNormal.Std(),
		PendingAudioRecoverDegraded: c.PendingAudioRecoverDegraded.Std(),
		QueueAgeDegraded:            c.QueueAgeDegraded.Std(),
		QueueAgeOverloaded:          c.QueueAgeOverloaded.Std(),
		QueueAgeRecoverNormal:       c.QueueAgeRecoverNormal.Std(),
		QueueAgeRecoverDegraded:     c.QueueAgeRecoverDegraded.Std(),
		BufferUtilDegraded:          c.BufferUtilDegraded,
		BufferUtilOverloaded:        c.BufferUtilOverloaded,
		BufferUtilRecoverNormal:     c.BufferUtilRecoverNormal,
		BufferUtilRecoverDegraded:   c.BufferUtilRecoverDegraded,
		RecoverConsecutive:          c.RecoverConsecutive,
		MinDwell:                    c.MinDwell.Std(),
	}

	if thresholds.MinDwell <= 0 {
		return AdaptiveThresholds{}, speech.NewError(speech.CodeInvalidArgument,
			"scheduler: adaptive: min dwell must be positive, got %s", thresholds.MinDwell)
	}
	if !thresholds.Enabled {
		return thresholds, nil
	}

	switch {
	case thresholds.RTFRecover <= 0:
		return AdaptiveThresholds{}, speech.NewError(speech.CodeInvalidArgument,
			"scheduler: adaptive: rtf recover must be positive, got %v", thresholds.RTFRecover)
	case thresholds.RTFRecover >= thresholds.RTFDegraded:
		return AdaptiveThresholds{}, speech.NewError(speech.CodeInvalidArgument,
			"scheduler: adaptive: rtf recover %v must be below rtf degraded %v",
			thresholds.RTFRecover, thresholds.RTFDegraded)
	case thresholds.RTFDegraded >= thresholds.RTFOverloaded:
		return AdaptiveThresholds{}, speech.NewError(speech.CodeInvalidArgument,
			"scheduler: adaptive: rtf degraded %v must be below rtf overloaded %v",
			thresholds.RTFDegraded, thresholds.RTFOverloaded)
	}

	if thresholds.PendingAudioRecoverNormal > thresholds.PendingAudioRecoverDegraded {
		return AdaptiveThresholds{}, speech.NewError(speech.CodeInvalidArgument,
			"scheduler: adaptive: pending audio recover normal %s must not be above recover degraded %s",
			thresholds.PendingAudioRecoverNormal, thresholds.PendingAudioRecoverDegraded)
	}
	if thresholds.PendingAudioRecoverDegraded >= thresholds.PendingAudioDegraded {
		return AdaptiveThresholds{}, speech.NewError(speech.CodeInvalidArgument,
			"scheduler: adaptive: pending audio recover degraded %s must be below degraded %s",
			thresholds.PendingAudioRecoverDegraded, thresholds.PendingAudioDegraded)
	}
	if thresholds.PendingAudioDegraded >= thresholds.PendingAudioOverloaded {
		return AdaptiveThresholds{}, speech.NewError(speech.CodeInvalidArgument,
			"scheduler: adaptive: pending audio degraded %s must be below overloaded %s",
			thresholds.PendingAudioDegraded, thresholds.PendingAudioOverloaded)
	}

	if thresholds.QueueAgeRecoverNormal > thresholds.QueueAgeRecoverDegraded {
		return AdaptiveThresholds{}, speech.NewError(speech.CodeInvalidArgument,
			"scheduler: adaptive: queue age recover normal %s must not be above recover degraded %s",
			thresholds.QueueAgeRecoverNormal, thresholds.QueueAgeRecoverDegraded)
	}
	if thresholds.QueueAgeRecoverDegraded >= thresholds.QueueAgeDegraded {
		return AdaptiveThresholds{}, speech.NewError(speech.CodeInvalidArgument,
			"scheduler: adaptive: queue age recover degraded %s must be below degraded %s",
			thresholds.QueueAgeRecoverDegraded, thresholds.QueueAgeDegraded)
	}
	if thresholds.QueueAgeDegraded >= thresholds.QueueAgeOverloaded {
		return AdaptiveThresholds{}, speech.NewError(speech.CodeInvalidArgument,
			"scheduler: adaptive: queue age degraded %s must be below overloaded %s",
			thresholds.QueueAgeDegraded, thresholds.QueueAgeOverloaded)
	}

	if thresholds.BufferUtilRecoverNormal > thresholds.BufferUtilRecoverDegraded {
		return AdaptiveThresholds{}, speech.NewError(speech.CodeInvalidArgument,
			"scheduler: adaptive: buffer utilisation recover normal %v must not be above recover degraded %v",
			thresholds.BufferUtilRecoverNormal, thresholds.BufferUtilRecoverDegraded)
	}
	if thresholds.BufferUtilRecoverDegraded >= thresholds.BufferUtilDegraded {
		return AdaptiveThresholds{}, speech.NewError(speech.CodeInvalidArgument,
			"scheduler: adaptive: buffer utilisation recover degraded %v must be below degraded %v",
			thresholds.BufferUtilRecoverDegraded, thresholds.BufferUtilDegraded)
	}
	if thresholds.BufferUtilDegraded >= thresholds.BufferUtilOverloaded {
		return AdaptiveThresholds{}, speech.NewError(speech.CodeInvalidArgument,
			"scheduler: adaptive: buffer utilisation degraded %v must be below overloaded %v",
			thresholds.BufferUtilDegraded, thresholds.BufferUtilOverloaded)
	}

	if thresholds.RecoverConsecutive < 1 {
		return AdaptiveThresholds{}, speech.NewError(speech.CodeInvalidArgument,
			"scheduler: adaptive: recover consecutive must be at least 1, got %d",
			thresholds.RecoverConsecutive)
	}

	return thresholds, nil
}

// AdaptiveInput is one observation of the adaptive slicing state machine.
//
// The inputs are the ones of docs/SCHEDULER.md: the real time factor of the
// recent segments, the queued audio, the age of the oldest queued task and
// the utilisation of the global audio budget.
type AdaptiveInput struct {
	// RTFEWMA is the exponentially weighted real time factor.
	RTFEWMA float64
	// PendingAudio is the queued plus in flight audio.
	PendingAudio time.Duration
	// QueueAge is the age of the oldest pending task.
	QueueAge time.Duration
	// BufferUtil is the utilisation of the global audio budget, between 0 and 1.
	BufferUtil float64
}

// Transition describes one state change of the adaptive slicing state
// machine.
//
// Reason names the input that triggered the change. It never carries any
// text.
type Transition struct {
	// From is the state the machine left.
	From AdaptiveState
	// To is the state the machine entered.
	To AdaptiveState
	// At is the time of the change.
	At time.Time
	// Reason names the input that triggered the change.
	Reason string
}

// Adaptive is the adaptive slicing state machine.
//
// It is safe for concurrent use.
type Adaptive struct {
	mu         sync.Mutex
	thresholds AdaptiveThresholds
	clk        clock.Clock
	state      AdaptiveState
	enteredAt  time.Time
	rtfOver    int
	rtfDegrad  int
	recover    int
	metrics    *adaptiveMetrics
}

// NewAdaptive builds an adaptive slicing state machine.
//
// A nil clock is replaced by the clock of the time package.
func NewAdaptive(t AdaptiveThresholds, clk clock.Clock) *Adaptive {
	if clk == nil {
		clk = clock.New()
	}
	now := clk.Now()
	return &Adaptive{
		thresholds: t,
		clk:        clk,
		state:      StateNormal,
		enteredAt:  now,
	}
}

// Observe feeds one observation to the state machine.
//
// It returns the current state and the transition the observation caused,
// which is empty for most observations. An upgrade happens immediately, even
// during the minimum dwell of the current state. A recovery waits for the
// minimum dwell and for the consecutive good observations, and always walks
// down one single step.
func (a *Adaptive) Observe(in AdaptiveInput) (AdaptiveState, []Transition) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if !a.thresholds.Enabled {
		return a.state, nil
	}

	now := a.clk.Now()
	a.updateRTFCounters(in)

	if target, reason, ok := a.upgrade(in, true); ok {
		transition := a.transition(target, now, reason)
		return a.state, []Transition{transition}
	}

	if a.state == StateNormal {
		a.recover = 0
		return a.state, nil
	}

	if a.recoverySatisfied(in) {
		if a.recover < a.thresholds.RecoverConsecutive {
			a.recover++
		}
	} else {
		a.recover = 0
	}

	if a.recover >= a.thresholds.RecoverConsecutive && now.Sub(a.enteredAt) >= a.thresholds.MinDwell {
		transition := a.transition(a.state-1, now, adaptiveReasonRecovery)
		return a.state, []Transition{transition}
	}

	return a.state, nil
}

// ObservePressure applies current resource watermarks without counting a completed
// segment or attempting recovery. Upgrades take effect immediately.
func (a *Adaptive) ObservePressure(pendingAudio, queueAge time.Duration, bufferUtil float64) (AdaptiveState, []Transition) {
	a.mu.Lock()
	defer a.mu.Unlock()

	return a.observePressureLocked(AdaptiveInput{PendingAudio: pendingAudio, QueueAge: queueAge, BufferUtil: bufferUtil})
}

// ObserveAdmission applies resource pressure and allows an idle overloaded
// machine to recover one step after its minimum dwell time.
func (a *Adaptive) ObserveAdmission(load AdaptiveLoadSnapshot, bufferUtil float64) (AdaptiveState, []Transition) {
	a.mu.Lock()
	defer a.mu.Unlock()

	state, transitions := a.observePressureLocked(AdaptiveInput{PendingAudio: load.PendingAudio, QueueAge: load.QueueAge, BufferUtil: bufferUtil})
	if !a.thresholds.Enabled || len(transitions) != 0 || state != StateOverloaded ||
		!load.HeavyIdle || load.PendingAudio != 0 || load.QueueAge != 0 ||
		!(bufferUtil >= 0 && bufferUtil <= 1 && bufferUtil < a.thresholds.BufferUtilRecoverDegraded) {
		return state, transitions
	}
	now := a.clk.Now()
	if now.Sub(a.enteredAt) < a.thresholds.MinDwell {
		return state, nil
	}
	a.rtfOver = 0
	a.rtfDegrad = 0
	transition := a.transition(StateDegraded, now, adaptiveReasonIdleRecovery)
	return a.state, []Transition{transition}
}

// observePressureLocked applies the shared resource upgrade rules under a.mu.
func (a *Adaptive) observePressureLocked(in AdaptiveInput) (AdaptiveState, []Transition) {
	if !a.thresholds.Enabled {
		return a.state, nil
	}
	if target, reason, ok := a.upgrade(in, false); ok {
		transition := a.transition(target, a.clk.Now(), reason)
		return a.state, []Transition{transition}
	}
	return a.state, nil
}

// State returns the current state of the state machine.
func (a *Adaptive) State() AdaptiveState {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.state
}

// Thresholds returns the thresholds of the state machine.
func (a *Adaptive) Thresholds() AdaptiveThresholds {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.thresholds
}

// updateRTFCounters counts the consecutive observations that exceed the real
// time factor thresholds. A counter is cleared as soon as the real time
// factor falls back to its threshold.
func (a *Adaptive) updateRTFCounters(in AdaptiveInput) {
	if in.RTFEWMA > a.thresholds.RTFOverloaded {
		a.rtfOver++
	} else {
		a.rtfOver = 0
	}
	if in.RTFEWMA > a.thresholds.RTFDegraded {
		a.rtfDegrad++
	} else {
		a.rtfDegrad = 0
	}
}

// upgrade returns the worse state the observation asks for, if any.
func (a *Adaptive) upgrade(in AdaptiveInput, includeRTF bool) (AdaptiveState, string, bool) {
	t := a.thresholds

	if a.state < StateOverloaded &&
		((includeRTF && a.rtfOver >= 2) ||
			in.PendingAudio > t.PendingAudioOverloaded ||
			in.QueueAge > t.QueueAgeOverloaded ||
			in.BufferUtil > t.BufferUtilOverloaded) {
		switch {
		case (includeRTF && a.rtfOver >= 2):
			return StateOverloaded, adaptiveReasonRTF, true
		case in.PendingAudio > t.PendingAudioOverloaded:
			return StateOverloaded, adaptiveReasonPendingAudio, true
		case in.QueueAge > t.QueueAgeOverloaded:
			return StateOverloaded, adaptiveReasonQueueAge, true
		case in.BufferUtil > t.BufferUtilOverloaded:
			return StateOverloaded, adaptiveReasonBufferUtil, true
		}
	}

	if a.state < StateDegraded &&
		((includeRTF && a.rtfDegrad >= 2) ||
			in.PendingAudio > t.PendingAudioDegraded ||
			in.QueueAge > t.QueueAgeDegraded ||
			in.BufferUtil > t.BufferUtilDegraded) {
		switch {
		case (includeRTF && a.rtfDegrad >= 2):
			return StateDegraded, adaptiveReasonRTF, true
		case in.PendingAudio > t.PendingAudioDegraded:
			return StateDegraded, adaptiveReasonPendingAudio, true
		case in.QueueAge > t.QueueAgeDegraded:
			return StateDegraded, adaptiveReasonQueueAge, true
		case in.BufferUtil > t.BufferUtilDegraded:
			return StateDegraded, adaptiveReasonBufferUtil, true
		}
	}

	return a.state, "", false
}

// recoverySatisfied reports whether the observation is below every recovery
// watermark of the current state.
func (a *Adaptive) recoverySatisfied(in AdaptiveInput) bool {
	t := a.thresholds
	switch a.state {
	case StateOverloaded:
		return in.RTFEWMA < t.RTFRecover &&
			in.PendingAudio < t.PendingAudioRecoverDegraded &&
			in.QueueAge < t.QueueAgeRecoverDegraded &&
			in.BufferUtil < t.BufferUtilRecoverDegraded
	case StateDegraded:
		return in.RTFEWMA < t.RTFRecover &&
			in.PendingAudio < t.PendingAudioRecoverNormal &&
			in.QueueAge < t.QueueAgeRecoverNormal &&
			in.BufferUtil < t.BufferUtilRecoverNormal
	default:
		return false
	}
}

// transition moves the state machine to the given state and records the
// transition.
func (a *Adaptive) transition(to AdaptiveState, at time.Time, reason string) Transition {
	transition := Transition{From: a.state, To: to, At: at, Reason: reason}
	a.state = to
	a.enteredAt = at
	a.recover = 0
	if a.metrics != nil {
		a.metrics.record(to, reason)
	}
	return transition
}
