package scheduler

import (
	"errors"
	"math/rand"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/mock"
)

// adaptiveStart is the fixed start time of the fake clocks of the tests.
var adaptiveStart = time.Date(2026, time.December, 5, 12, 0, 0, 0, time.UTC)

// adaptiveEcoThresholds returns the thresholds of the eco profile.
func adaptiveEcoThresholds(t *testing.T) AdaptiveThresholds {
	t.Helper()
	thresholds, err := ThresholdsFromConfig(config.Default().Adaptive)
	if err != nil {
		t.Fatalf("ThresholdsFromConfig(config.Default().Adaptive) error = %v; want nil", err)
	}
	return thresholds
}

// adaptiveGoodInput is an observation below every recovery watermark.
func adaptiveGoodInput() AdaptiveInput {
	return AdaptiveInput{
		RTFEWMA:      0.1,
		PendingAudio: time.Second,
		QueueAge:     100 * time.Millisecond,
		BufferUtil:   0.1,
	}
}

// adaptiveMildInput is an observation below the degraded recovery watermarks
// but above the normal ones.
func adaptiveMildInput() AdaptiveInput {
	return AdaptiveInput{
		RTFEWMA:      0.1,
		PendingAudio: 6 * time.Second,
		QueueAge:     1500 * time.Millisecond,
		BufferUtil:   0.45,
	}
}

// TestAdaptiveThresholdsFromConfigAcceptsDefault checks that the eco
// thresholds convert without error and keep their values.
func TestAdaptiveThresholdsFromConfigAcceptsDefault(t *testing.T) {
	cfg := config.Default().Adaptive
	got, err := ThresholdsFromConfig(cfg)
	if err != nil {
		t.Fatalf("ThresholdsFromConfig error = %v; want nil", err)
	}
	if !got.Enabled {
		t.Fatal("Enabled = false, want true")
	}
	if got.RTFDegraded != cfg.RTFDegraded || got.RTFOverloaded != cfg.RTFOverloaded ||
		got.RTFRecover != cfg.RTFRecover {
		t.Fatalf("RTF thresholds = %v/%v/%v, want %v/%v/%v",
			got.RTFRecover, got.RTFDegraded, got.RTFOverloaded,
			cfg.RTFRecover, cfg.RTFDegraded, cfg.RTFOverloaded)
	}
	if got.PendingAudioDegraded != cfg.PendingAudioDegraded.Std() ||
		got.PendingAudioOverloaded != cfg.PendingAudioOverloaded.Std() ||
		got.PendingAudioRecoverNormal != cfg.PendingAudioRecoverNormal.Std() ||
		got.PendingAudioRecoverDegraded != cfg.PendingAudioRecoverDegraded.Std() {
		t.Fatal("pending audio thresholds do not match the configuration")
	}
	if got.QueueAgeDegraded != cfg.QueueAgeDegraded.Std() ||
		got.QueueAgeOverloaded != cfg.QueueAgeOverloaded.Std() ||
		got.QueueAgeRecoverNormal != cfg.QueueAgeRecoverNormal.Std() ||
		got.QueueAgeRecoverDegraded != cfg.QueueAgeRecoverDegraded.Std() {
		t.Fatal("queue age thresholds do not match the configuration")
	}
	if got.BufferUtilDegraded != cfg.BufferUtilDegraded ||
		got.BufferUtilOverloaded != cfg.BufferUtilOverloaded ||
		got.BufferUtilRecoverNormal != cfg.BufferUtilRecoverNormal ||
		got.BufferUtilRecoverDegraded != cfg.BufferUtilRecoverDegraded {
		t.Fatal("buffer utilisation thresholds do not match the configuration")
	}
	if got.RecoverConsecutive != cfg.RecoverConsecutive {
		t.Fatalf("RecoverConsecutive = %d, want %d", got.RecoverConsecutive, cfg.RecoverConsecutive)
	}
	if got.MinDwell != cfg.MinDwell.Std() {
		t.Fatalf("MinDwell = %v, want %v", got.MinDwell, cfg.MinDwell.Std())
	}
}

// TestAdaptiveThresholdsFromConfigRejectsInvalidOrder checks every invalid
// threshold order.
func TestAdaptiveThresholdsFromConfigRejectsInvalidOrder(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*config.AdaptiveConfig)
	}{
		{name: "rtf recover is zero", mutate: func(c *config.AdaptiveConfig) { c.RTFRecover = 0 }},
		{name: "rtf recover above degraded", mutate: func(c *config.AdaptiveConfig) { c.RTFRecover = 0.9 }},
		{name: "rtf degraded above overloaded", mutate: func(c *config.AdaptiveConfig) { c.RTFDegraded = 1.2 }},
		{name: "pending normal above pending degraded", mutate: func(c *config.AdaptiveConfig) {
			c.PendingAudioRecoverNormal = config.Duration(11 * time.Second)
		}},
		{name: "pending degraded above pending degraded threshold", mutate: func(c *config.AdaptiveConfig) {
			c.PendingAudioRecoverDegraded = config.Duration(15 * time.Second)
		}},
		{name: "pending degraded above pending overloaded", mutate: func(c *config.AdaptiveConfig) {
			c.PendingAudioDegraded = config.Duration(31 * time.Second)
		}},
		{name: "queue normal above queue degraded", mutate: func(c *config.AdaptiveConfig) {
			c.QueueAgeRecoverNormal = config.Duration(3 * time.Second)
		}},
		{name: "queue degraded above queue degraded threshold", mutate: func(c *config.AdaptiveConfig) {
			c.QueueAgeRecoverDegraded = config.Duration(3 * time.Second)
		}},
		{name: "queue degraded above queue overloaded", mutate: func(c *config.AdaptiveConfig) {
			c.QueueAgeDegraded = config.Duration(9 * time.Second)
		}},
		{name: "buffer normal above buffer degraded", mutate: func(c *config.AdaptiveConfig) {
			c.BufferUtilRecoverNormal = 0.6
		}},
		{name: "buffer degraded above buffer degraded threshold", mutate: func(c *config.AdaptiveConfig) {
			c.BufferUtilRecoverDegraded = 0.6
		}},
		{name: "buffer degraded above buffer overloaded", mutate: func(c *config.AdaptiveConfig) {
			c.BufferUtilDegraded = 0.9
		}},
		{name: "recover consecutive is zero", mutate: func(c *config.AdaptiveConfig) { c.RecoverConsecutive = 0 }},
		{name: "recover consecutive is negative", mutate: func(c *config.AdaptiveConfig) { c.RecoverConsecutive = -1 }},
		{name: "min dwell is zero", mutate: func(c *config.AdaptiveConfig) { c.MinDwell = 0 }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config.Default().Adaptive
			tc.mutate(&cfg)
			got, err := ThresholdsFromConfig(cfg)
			if err == nil {
				t.Fatalf("ThresholdsFromConfig error = nil, want error (thresholds %+v)", got)
			}
			var se *speech.Error
			if !errors.As(err, &se) {
				t.Fatalf("error type = %T, want *speech.Error", err)
			}
			if se.Code != speech.CodeInvalidArgument {
				t.Fatalf("error code = %q, want %q", se.Code, speech.CodeInvalidArgument)
			}
			if !errors.Is(err, speech.ErrInvalidArgument) {
				t.Fatal("errors.Is(err, speech.ErrInvalidArgument) = false, want true")
			}
		})
	}
}

// TestAdaptiveThresholdsFromConfigDisabledOnlyChecksMinDwell checks that a
// disabled state machine only validates the minimum dwell.
func TestAdaptiveThresholdsFromConfigDisabledOnlyChecksMinDwell(t *testing.T) {
	cfg := config.Default().Adaptive
	cfg.Enabled = false
	cfg.RTFRecover = 0
	cfg.RTFDegraded = 0
	cfg.RTFOverloaded = 0
	cfg.RecoverConsecutive = 0
	if _, err := ThresholdsFromConfig(cfg); err != nil {
		t.Fatalf("ThresholdsFromConfig(disabled) error = %v; want nil", err)
	}

	cfg.MinDwell = 0
	if _, err := ThresholdsFromConfig(cfg); err == nil {
		t.Fatal("ThresholdsFromConfig(disabled, min dwell 0) error = nil, want error")
	}
}

// TestAdaptiveStateString checks the metric values of the states.
func TestAdaptiveStateString(t *testing.T) {
	cases := []struct {
		state AdaptiveState
		want  string
	}{
		{state: StateNormal, want: "NORMAL"},
		{state: StateDegraded, want: "DEGRADED"},
		{state: StateOverloaded, want: "OVERLOADED"},
	}
	for _, tc := range cases {
		t.Run(tc.want, func(t *testing.T) {
			if got := tc.state.String(); got != tc.want {
				t.Fatalf("State(%d).String() = %q, want %q", tc.state, got, tc.want)
			}
		})
	}
}

// TestAdaptiveDisabledStaysNormal checks that a disabled state machine never
// leaves the normal state.
func TestAdaptiveDisabledStaysNormal(t *testing.T) {
	thresholds := adaptiveEcoThresholds(t)
	thresholds.Enabled = false
	machine := NewAdaptive(thresholds, mock.NewFakeClock(adaptiveStart))

	for i := 0; i < 10; i++ {
		state, transitions := machine.Observe(AdaptiveInput{
			RTFEWMA:      2,
			PendingAudio: time.Minute,
			QueueAge:     time.Minute,
			BufferUtil:   1,
		})
		if state != StateNormal {
			t.Fatalf("Observe state = %v, want NORMAL", state)
		}
		if len(transitions) != 0 {
			t.Fatalf("Observe transitions = %+v, want none", transitions)
		}
	}
	if machine.State() != StateNormal {
		t.Fatalf("State() = %v, want NORMAL", machine.State())
	}
}

// TestAdaptiveUpgradeFromNormal checks every single input that degrades or
// overloads the pipeline.
func TestAdaptiveUpgradeFromNormal(t *testing.T) {
	cases := []struct {
		name   string
		input  AdaptiveInput
		repeat int
		want   AdaptiveState
		reason string
	}{
		{
			name:   "rtf degrades",
			input:  AdaptiveInput{RTFEWMA: 0.9},
			repeat: 2,
			want:   StateDegraded,
			reason: "rtf_ewma",
		},
		{
			name:   "pending audio degrades",
			input:  AdaptiveInput{PendingAudio: 16 * time.Second},
			repeat: 1,
			want:   StateDegraded,
			reason: "pending_audio",
		},
		{
			name:   "queue age degrades",
			input:  AdaptiveInput{QueueAge: 4 * time.Second},
			repeat: 1,
			want:   StateDegraded,
			reason: "queue_age",
		},
		{
			name:   "buffer utilisation degrades",
			input:  AdaptiveInput{BufferUtil: 0.7},
			repeat: 1,
			want:   StateDegraded,
			reason: "buffer_util",
		},
		{
			name:   "rtf overloads",
			input:  AdaptiveInput{RTFEWMA: 1.1},
			repeat: 2,
			want:   StateOverloaded,
			reason: "rtf_ewma",
		},
		{
			name:   "pending audio overloads",
			input:  AdaptiveInput{PendingAudio: 31 * time.Second},
			repeat: 1,
			want:   StateOverloaded,
			reason: "pending_audio",
		},
		{
			name:   "queue age overloads",
			input:  AdaptiveInput{QueueAge: 9 * time.Second},
			repeat: 1,
			want:   StateOverloaded,
			reason: "queue_age",
		},
		{
			name:   "buffer utilisation overloads",
			input:  AdaptiveInput{BufferUtil: 0.9},
			repeat: 1,
			want:   StateOverloaded,
			reason: "buffer_util",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			machine := NewAdaptive(adaptiveEcoThresholds(t), mock.NewFakeClock(adaptiveStart))
			var transitions []Transition
			state := StateNormal
			for i := 0; i < tc.repeat; i++ {
				state, transitions = machine.Observe(tc.input)
			}
			if state != tc.want {
				t.Fatalf("state = %v, want %v", state, tc.want)
			}
			if len(transitions) != 1 {
				t.Fatalf("transitions = %+v, want exactly one", transitions)
			}
			tr := transitions[0]
			if tr.From != StateNormal || tr.To != tc.want {
				t.Fatalf("transition = %v -> %v, want NORMAL -> %v", tr.From, tr.To, tc.want)
			}
			if tr.Reason != tc.reason {
				t.Fatalf("reason = %q, want %q", tr.Reason, tc.reason)
			}
			if tr.At.IsZero() {
				t.Fatal("transition time is zero, want the clock time")
			}
		})
	}
}

// TestAdaptiveUpgradeIgnoresMinDwell checks that an upgrade is immediate.
func TestAdaptiveUpgradeIgnoresMinDwell(t *testing.T) {
	clk := mock.NewFakeClock(adaptiveStart)
	machine := NewAdaptive(adaptiveEcoThresholds(t), clk)

	state, transitions := machine.Observe(AdaptiveInput{PendingAudio: 16 * time.Second})
	if state != StateDegraded {
		t.Fatalf("state = %v, want DEGRADED", state)
	}
	if len(transitions) != 1 {
		t.Fatalf("transitions = %+v, want exactly one", transitions)
	}

	// The dwell is far from over, the upgrade must still happen.
	state, transitions = machine.Observe(AdaptiveInput{PendingAudio: 31 * time.Second})
	if state != StateOverloaded {
		t.Fatalf("state = %v, want OVERLOADED", state)
	}
	if len(transitions) != 1 {
		t.Fatalf("transitions = %+v, want exactly one", transitions)
	}
	if transitions[0].Reason != "pending_audio" {
		t.Fatalf("reason = %q, want %q", transitions[0].Reason, "pending_audio")
	}
}

// TestAdaptiveRTFSpikeDoesNotTrigger checks that a single RTF spike is
// ignored and that the counter resets when the RTF falls back.
func TestAdaptiveRTFSpikeDoesNotTrigger(t *testing.T) {
	machine := NewAdaptive(adaptiveEcoThresholds(t), mock.NewFakeClock(adaptiveStart))

	state, transitions := machine.Observe(AdaptiveInput{RTFEWMA: 1.2})
	if state != StateNormal {
		t.Fatalf("state after one spike = %v, want NORMAL", state)
	}
	if len(transitions) != 0 {
		t.Fatalf("transitions = %+v, want none", transitions)
	}

	// A single good observation resets the counter.
	state, _ = machine.Observe(AdaptiveInput{RTFEWMA: 0.5})
	if state != StateNormal {
		t.Fatalf("state after the reset = %v, want NORMAL", state)
	}

	state, _ = machine.Observe(AdaptiveInput{RTFEWMA: 1.2})
	if state != StateNormal {
		t.Fatalf("state after one more spike = %v, want NORMAL", state)
	}

	state, transitions = machine.Observe(AdaptiveInput{RTFEWMA: 1.2})
	if state != StateOverloaded {
		t.Fatalf("state after two consecutive spikes = %v, want OVERLOADED", state)
	}
	if len(transitions) != 1 || transitions[0].Reason != "rtf_ewma" {
		t.Fatalf("transitions = %+v, want one rtf_ewma transition", transitions)
	}
}

// TestAdaptiveDowngradeOverloadedToDegraded checks the recovery of an
// overloaded pipeline.
func TestAdaptiveDowngradeOverloadedToDegraded(t *testing.T) {
	clk := mock.NewFakeClock(adaptiveStart)
	machine := NewAdaptive(adaptiveEcoThresholds(t), clk)

	state, _ := machine.Observe(AdaptiveInput{PendingAudio: 31 * time.Second})
	if state != StateOverloaded {
		t.Fatalf("state = %v, want OVERLOADED", state)
	}

	clk.Advance(5 * time.Second)
	for i := 0; i < 2; i++ {
		state, transitions := machine.Observe(adaptiveMildInput())
		if state != StateOverloaded {
			t.Fatalf("state after %d recovery observations = %v, want OVERLOADED", i+1, state)
		}
		if len(transitions) != 0 {
			t.Fatalf("transitions = %+v, want none", transitions)
		}
	}

	state, transitions := machine.Observe(adaptiveMildInput())
	if state != StateDegraded {
		t.Fatalf("state after the third recovery observation = %v, want DEGRADED", state)
	}
	if len(transitions) != 1 {
		t.Fatalf("transitions = %+v, want exactly one", transitions)
	}
	if transitions[0].Reason != "recovery" {
		t.Fatalf("reason = %q, want %q", transitions[0].Reason, "recovery")
	}
	if transitions[0].From != StateOverloaded || transitions[0].To != StateDegraded {
		t.Fatalf("transition = %v -> %v, want OVERLOADED -> DEGRADED",
			transitions[0].From, transitions[0].To)
	}
}

// TestAdaptiveDowngradeDegradedToNormal checks the recovery of a degraded
// pipeline.
func TestAdaptiveDowngradeDegradedToNormal(t *testing.T) {
	clk := mock.NewFakeClock(adaptiveStart)
	machine := NewAdaptive(adaptiveEcoThresholds(t), clk)

	state, _ := machine.Observe(AdaptiveInput{PendingAudio: 16 * time.Second})
	if state != StateDegraded {
		t.Fatalf("state = %v, want DEGRADED", state)
	}

	clk.Advance(5 * time.Second)
	for i := 0; i < 2; i++ {
		state, transitions := machine.Observe(adaptiveGoodInput())
		if state != StateDegraded {
			t.Fatalf("state after %d recovery observations = %v, want DEGRADED", i+1, state)
		}
		if len(transitions) != 0 {
			t.Fatalf("transitions = %+v, want none", transitions)
		}
	}

	state, transitions := machine.Observe(adaptiveGoodInput())
	if state != StateNormal {
		t.Fatalf("state after the third recovery observation = %v, want NORMAL", state)
	}
	if len(transitions) != 1 || transitions[0].Reason != "recovery" {
		t.Fatalf("transitions = %+v, want one recovery transition", transitions)
	}
}

// TestAdaptiveOverloadedToNormalNeedsTwoSteps checks that the recovery walks
// down one step at a time.
func TestAdaptiveOverloadedToNormalNeedsTwoSteps(t *testing.T) {
	clk := mock.NewFakeClock(adaptiveStart)
	machine := NewAdaptive(adaptiveEcoThresholds(t), clk)

	state, _ := machine.Observe(AdaptiveInput{PendingAudio: 31 * time.Second})
	if state != StateOverloaded {
		t.Fatalf("state = %v, want OVERLOADED", state)
	}

	clk.Advance(5 * time.Second)
	for i := 0; i < 3; i++ {
		state, _ = machine.Observe(adaptiveGoodInput())
	}
	if state != StateDegraded {
		t.Fatalf("state = %v, want DEGRADED", state)
	}

	// The degraded state must hold its own dwell and its own counter.
	clk.Advance(5 * time.Second)
	for i := 0; i < 2; i++ {
		state, transitions := machine.Observe(adaptiveGoodInput())
		if state != StateDegraded {
			t.Fatalf("state after %d recovery observations = %v, want DEGRADED", i+1, state)
		}
		if len(transitions) != 0 {
			t.Fatalf("transitions = %+v, want none", transitions)
		}
	}

	state, transitions := machine.Observe(adaptiveGoodInput())
	if state != StateNormal {
		t.Fatalf("state = %v, want NORMAL", state)
	}
	if len(transitions) != 1 || transitions[0].From != StateDegraded || transitions[0].To != StateNormal {
		t.Fatalf("transitions = %+v, want one DEGRADED -> NORMAL transition", transitions)
	}
}

// TestAdaptiveMinDwellBlocksRecovery checks that the recovery waits for the
// minimum dwell.
func TestAdaptiveMinDwellBlocksRecovery(t *testing.T) {
	clk := mock.NewFakeClock(adaptiveStart)
	machine := NewAdaptive(adaptiveEcoThresholds(t), clk)

	state, _ := machine.Observe(AdaptiveInput{PendingAudio: 16 * time.Second})
	if state != StateDegraded {
		t.Fatalf("state = %v, want DEGRADED", state)
	}

	for i := 0; i < 3; i++ {
		state, transitions := machine.Observe(adaptiveGoodInput())
		if state != StateDegraded {
			t.Fatalf("state after %d recovery observations = %v, want DEGRADED", i+1, state)
		}
		if len(transitions) != 0 {
			t.Fatalf("transitions = %+v, want none", transitions)
		}
	}

	clk.Advance(5 * time.Second)
	state, transitions := machine.Observe(adaptiveGoodInput())
	if state != StateNormal {
		t.Fatalf("state after the dwell elapsed = %v, want NORMAL", state)
	}
	if len(transitions) != 1 {
		t.Fatalf("transitions = %+v, want exactly one", transitions)
	}
}

// TestAdaptiveRecoverConsecutiveResets checks that one bad observation resets
// the recovery counter.
func TestAdaptiveRecoverConsecutiveResets(t *testing.T) {
	clk := mock.NewFakeClock(adaptiveStart)
	machine := NewAdaptive(adaptiveEcoThresholds(t), clk)

	state, _ := machine.Observe(AdaptiveInput{PendingAudio: 16 * time.Second})
	if state != StateDegraded {
		t.Fatalf("state = %v, want DEGRADED", state)
	}
	clk.Advance(5 * time.Second)

	// Two good observations.
	for i := 0; i < 2; i++ {
		if state, _ = machine.Observe(adaptiveGoodInput()); state != StateDegraded {
			t.Fatalf("state after %d good observations = %v, want DEGRADED", i+1, state)
		}
	}

	// One bad observation resets the counter.
	state, transitions := machine.Observe(adaptiveMildInput())
	if state != StateDegraded {
		t.Fatalf("state after the bad observation = %v, want DEGRADED", state)
	}
	if len(transitions) != 0 {
		t.Fatalf("transitions = %+v, want none", transitions)
	}

	// The counter starts again, three good observations are needed.
	for i := 0; i < 2; i++ {
		if state, _ = machine.Observe(adaptiveGoodInput()); state != StateDegraded {
			t.Fatalf("state after %d good observations = %v, want DEGRADED", i+1, state)
		}
	}
	state, transitions = machine.Observe(adaptiveGoodInput())
	if state != StateNormal {
		t.Fatalf("state = %v, want NORMAL", state)
	}
	if len(transitions) != 1 {
		t.Fatalf("transitions = %+v, want exactly one", transitions)
	}
}

// TestAdaptiveThresholdComparisonIsStrict checks that an observation that
// equals its threshold does not trigger a state change, and that a recovery
// watermark has to be strictly below.
func TestAdaptiveThresholdComparisonIsStrict(t *testing.T) {
	thresholds := adaptiveEcoThresholds(t)
	machine := NewAdaptive(thresholds, mock.NewFakeClock(adaptiveStart))

	boundary := []AdaptiveInput{
		{RTFEWMA: thresholds.RTFDegraded},
		{PendingAudio: thresholds.PendingAudioDegraded},
		{QueueAge: thresholds.QueueAgeDegraded},
		{BufferUtil: thresholds.BufferUtilDegraded},
	}
	for i, input := range boundary {
		for repeat := 0; repeat < 3; repeat++ {
			state, transitions := machine.Observe(input)
			if state != StateNormal {
				t.Fatalf("boundary observation %d repeat %d: state = %v, want NORMAL", i, repeat, state)
			}
			if len(transitions) != 0 {
				t.Fatalf("boundary observation %d repeat %d: transitions = %+v, want none", i, repeat, transitions)
			}
		}
	}

	// An observation exactly on an overloaded threshold never overloads the
	// pipeline. It may degrade it, because the degraded threshold is lower.
	overloadBoundary := []AdaptiveInput{
		{RTFEWMA: thresholds.RTFOverloaded},
		{PendingAudio: thresholds.PendingAudioOverloaded},
		{QueueAge: thresholds.QueueAgeOverloaded},
		{BufferUtil: thresholds.BufferUtilOverloaded},
	}
	for i, input := range overloadBoundary {
		for repeat := 0; repeat < 3; repeat++ {
			state, transitions := machine.Observe(input)
			if state == StateOverloaded {
				t.Fatalf("boundary observation %d repeat %d: state = %v, want != OVERLOADED", i, repeat, state)
			}
			for _, tr := range transitions {
				if tr.To == StateOverloaded {
					t.Fatalf("boundary observation %d repeat %d: transition to OVERLOADED, want none", i, repeat)
				}
			}
		}
	}

	// The recovery watermark has to be strictly below as well.
	clk := mock.NewFakeClock(adaptiveStart)
	machine = NewAdaptive(thresholds, clk)
	state, _ := machine.Observe(AdaptiveInput{PendingAudio: thresholds.PendingAudioDegraded + time.Nanosecond})
	if state != StateDegraded {
		t.Fatalf("state = %v, want DEGRADED", state)
	}
	clk.Advance(thresholds.MinDwell)
	for i := 0; i < 5; i++ {
		state, transitions := machine.Observe(AdaptiveInput{
			RTFEWMA:      thresholds.RTFRecover,
			PendingAudio: thresholds.PendingAudioRecoverNormal,
			QueueAge:     thresholds.QueueAgeRecoverNormal,
			BufferUtil:   thresholds.BufferUtilRecoverNormal,
		})
		if state != StateDegraded {
			t.Fatalf("state after %d observations on the recovery watermark = %v, want DEGRADED", i+1, state)
		}
		if len(transitions) != 0 {
			t.Fatalf("transitions = %+v, want none", transitions)
		}
	}
}

// TestAdaptiveHysteresisKeepsState checks that an observation between the
// recovery watermark and the entry threshold does not change the state.
func TestAdaptiveHysteresisKeepsState(t *testing.T) {
	clk := mock.NewFakeClock(adaptiveStart)
	machine := NewAdaptive(adaptiveEcoThresholds(t), clk)

	state, _ := machine.Observe(AdaptiveInput{PendingAudio: 16 * time.Second})
	if state != StateDegraded {
		t.Fatalf("state = %v, want DEGRADED", state)
	}
	clk.Advance(5 * time.Second)

	// Every observation sits between the recovery watermark and the entry
	// threshold.
	hysteresis := []AdaptiveInput{
		{RTFEWMA: 0.1, PendingAudio: 6 * time.Second, QueueAge: 1500 * time.Millisecond, BufferUtil: 0.45},
		{RTFEWMA: 0.75, PendingAudio: time.Second, QueueAge: 100 * time.Millisecond, BufferUtil: 0.1},
		{RTFEWMA: 0.1, PendingAudio: time.Second, QueueAge: 2500 * time.Millisecond, BufferUtil: 0.1},
		{RTFEWMA: 0.1, PendingAudio: time.Second, QueueAge: 100 * time.Millisecond, BufferUtil: 0.5},
	}
	for i, input := range hysteresis {
		state, transitions := machine.Observe(input)
		if state != StateDegraded {
			t.Fatalf("state after the hysteresis observation %d = %v, want DEGRADED", i, state)
		}
		if len(transitions) != 0 {
			t.Fatalf("transitions = %+v, want none", transitions)
		}
	}
}

// TestAdaptiveFlappingIsBounded checks that an alternating input does not
// produce an unbounded number of transitions.
func TestAdaptiveFlappingIsBounded(t *testing.T) {
	clk := mock.NewFakeClock(adaptiveStart)
	machine := NewAdaptive(adaptiveEcoThresholds(t), clk)

	inputs := []AdaptiveInput{
		{RTFEWMA: 0.1, PendingAudio: 16 * time.Second},
		adaptiveGoodInput(),
	}

	count := 0
	var times []time.Time
	for i := 0; i < 100; i++ {
		clk.Advance(100 * time.Millisecond)
		_, transitions := machine.Observe(inputs[i%2])
		for _, tr := range transitions {
			count++
			times = append(times, tr.At)
		}
	}
	if count > 50 {
		t.Fatalf("transitions = %d, want at most 50", count)
	}
	for i := 1; i < len(times); i++ {
		if gap := times[i].Sub(times[i-1]); gap < time.Second {
			t.Fatalf("gap between the transitions %d and %d = %v, want >= 1s", i-1, i, gap)
		}
	}
	if machine.State() != StateDegraded {
		t.Fatalf("state = %v, want DEGRADED", machine.State())
	}
}

// TestAdaptiveRandomSequenceKeepsInvariants feeds a random sequence and checks
// the invariants of the state machine.
func TestAdaptiveRandomSequenceKeepsInvariants(t *testing.T) {
	thresholds := adaptiveEcoThresholds(t)
	clk := mock.NewFakeClock(adaptiveStart)
	machine := NewAdaptive(thresholds, clk)
	rng := rand.New(rand.NewSource(20261205))

	previous := adaptiveStart
	state := StateNormal
	for i := 0; i < 10000; i++ {
		clk.Advance(10 * time.Millisecond)
		input := AdaptiveInput{
			RTFEWMA:      rng.Float64() * 1.2,
			PendingAudio: time.Duration(rng.Float64() * 60 * float64(time.Second)),
			QueueAge:     time.Duration(rng.Float64() * 20 * float64(time.Second)),
			BufferUtil:   rng.Float64(),
		}
		newState, transitions := machine.Observe(input)
		if len(transitions) > 1 {
			t.Fatalf("observation %d produced %d transitions, want at most one", i, len(transitions))
		}
		for _, tr := range transitions {
			switch {
			case tr.To < tr.From:
				if tr.From-tr.To != 1 {
					t.Fatalf("observation %d: downgrade %v -> %v, want one step", i, tr.From, tr.To)
				}
				if tr.At.Sub(previous) < thresholds.MinDwell {
					t.Fatalf("observation %d: downgrade %v -> %v after %v, want >= %v",
						i, tr.From, tr.To, tr.At.Sub(previous), thresholds.MinDwell)
				}
			case tr.To > tr.From:
				if tr.To-tr.From > 2 {
					t.Fatalf("observation %d: upgrade %v -> %v, want at most two steps",
						i, tr.From, tr.To)
				}
			default:
				t.Fatalf("observation %d: transition %v -> %v does not change the state", i, tr.From, tr.To)
			}
			previous = tr.At
			state = tr.To
		}
		if newState != state {
			t.Fatalf("observation %d: state = %v, want %v", i, newState, state)
		}
	}
	if machine.State() != state {
		t.Fatalf("State() = %v, want %v", machine.State(), state)
	}
}

// TestAdaptiveObserveDoesNotModifyInput checks that the observation is only
// read.
func TestAdaptiveObserveDoesNotModifyInput(t *testing.T) {
	machine := NewAdaptive(adaptiveEcoThresholds(t), mock.NewFakeClock(adaptiveStart))
	input := AdaptiveInput{
		RTFEWMA:      1.5,
		PendingAudio: 40 * time.Second,
		QueueAge:     30 * time.Second,
		BufferUtil:   0.99,
	}
	before := input
	machine.Observe(input)
	if input != before {
		t.Fatalf("input = %+v, want %+v", input, before)
	}
}

// TestAdaptiveConcurrentObserve checks that the state machine is safe for
// concurrent use.
func TestAdaptiveConcurrentObserve(t *testing.T) {
	machine := NewAdaptive(adaptiveEcoThresholds(t), mock.NewFakeClock(adaptiveStart))

	var wg sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		wg.Add(1)
		go func(seed int64) {
			defer wg.Done()
			rng := rand.New(rand.NewSource(seed))
			for i := 0; i < 200; i++ {
				machine.Observe(AdaptiveInput{
					RTFEWMA:      rng.Float64() * 1.2,
					PendingAudio: time.Duration(rng.Float64() * 60 * float64(time.Second)),
					QueueAge:     time.Duration(rng.Float64() * 20 * float64(time.Second)),
					BufferUtil:   rng.Float64(),
				})
				machine.State()
				machine.Thresholds()
			}
		}(int64(worker))
	}
	wg.Wait()

	if state := machine.State(); state < StateNormal || state > StateOverloaded {
		t.Fatalf("state = %v, want a defined state", state)
	}
}

// TestAdaptiveThresholdsAccessor checks the thresholds accessor.
func TestAdaptiveThresholdsAccessor(t *testing.T) {
	thresholds := adaptiveEcoThresholds(t)
	machine := NewAdaptive(thresholds, nil)
	got := machine.Thresholds()
	if got != thresholds {
		t.Fatalf("Thresholds() = %+v, want %+v", got, thresholds)
	}
}
