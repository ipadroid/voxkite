package scheduler

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// timeoutEco returns the eco configuration, the one of configs/eco.yaml.
func timeoutEco() config.Config { return config.Default() }

// TestTimeoutNewDynamicTimeoutRejectsInvalidInput checks every invalid
// combination of the constructor arguments.
func TestTimeoutNewDynamicTimeoutRejectsInvalidInput(t *testing.T) {
	cases := []struct {
		name    string
		base    time.Duration
		perUnit time.Duration
		max     time.Duration
	}{
		{name: "negative base", base: -time.Second, perUnit: time.Second, max: time.Minute},
		{name: "negative per unit", base: time.Second, perUnit: -time.Second, max: time.Minute},
		{name: "zero max", base: time.Second, perUnit: time.Second, max: 0},
		{name: "negative max", base: time.Second, perUnit: time.Second, max: -time.Second},
		{name: "max below base", base: 10 * time.Second, perUnit: time.Second, max: time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NewDynamicTimeout(tc.base, tc.perUnit, tc.max)
			if err == nil {
				t.Fatalf("NewDynamicTimeout(%v, %v, %v) = %+v, nil error; want error",
					tc.base, tc.perUnit, tc.max, got)
			}
			var se *speech.Error
			if !errors.As(err, &se) {
				t.Fatalf("error type = %T, want *speech.Error", err)
			}
			if se.Code != speech.CodeInvalidArgument {
				t.Fatalf("error code = %q, want %q", se.Code, speech.CodeInvalidArgument)
			}
			if !errors.Is(err, speech.ErrInvalidArgument) {
				t.Fatalf("errors.Is(err, speech.ErrInvalidArgument) = false, want true")
			}
		})
	}
}

// TestTimeoutNewDynamicTimeoutAcceptsValidInput checks the accepted
// combinations, including the border cases.
func TestTimeoutNewDynamicTimeoutAcceptsValidInput(t *testing.T) {
	cases := []struct {
		name    string
		base    time.Duration
		perUnit time.Duration
		max     time.Duration
	}{
		{name: "eco decode", base: 2 * time.Second, perUnit: 1500 * time.Millisecond, max: time.Minute},
		{name: "zero base", base: 0, perUnit: time.Second, max: time.Minute},
		{name: "zero per unit", base: time.Second, perUnit: 0, max: time.Minute},
		{name: "max equals base", base: time.Second, perUnit: time.Second, max: time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NewDynamicTimeout(tc.base, tc.perUnit, tc.max)
			if err != nil {
				t.Fatalf("NewDynamicTimeout(%v, %v, %v) error = %v; want nil",
					tc.base, tc.perUnit, tc.max, err)
			}
			if got.Base != tc.base || got.PerUnit != tc.perUnit || got.Max != tc.max {
				t.Fatalf("NewDynamicTimeout = %+v, want {Base:%v PerUnit:%v Max:%v}",
					got, tc.base, tc.perUnit, tc.max)
			}
		})
	}
}

// TestTimeoutDecodeDeadlineMatchesEcoConfig checks the decode deadline of the
// eco profile against the values of configs/eco.yaml.
func TestTimeoutDecodeDeadlineMatchesEcoConfig(t *testing.T) {
	cfg := timeoutEco().Timeouts.Decode
	cases := []struct {
		name    string
		seconds float64
		want    time.Duration
	}{
		{name: "no audio", seconds: 0, want: 2 * time.Second},
		{name: "one second", seconds: 1, want: 3500 * time.Millisecond},
		{name: "ten seconds", seconds: 10, want: 17 * time.Second},
		{name: "thirty seconds", seconds: 30, want: 47 * time.Second},
		{name: "hundred seconds is capped", seconds: 100, want: 60 * time.Second},
		{name: "huge is capped", seconds: 1e18, want: 60 * time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := DecodeDeadline(cfg, tc.seconds); got != tc.want {
				t.Fatalf("DecodeDeadline(%v s) = %v, want %v", tc.seconds, got, tc.want)
			}
		})
	}
}

// TestTimeoutFinishDrainDeadlineMatchesEcoConfig checks the finish drain
// deadline of the eco profile.
func TestTimeoutFinishDrainDeadlineMatchesEcoConfig(t *testing.T) {
	cfg := timeoutEco().Timeouts.FinishDrain
	cases := []struct {
		name    string
		seconds float64
		want    time.Duration
	}{
		{name: "no audio", seconds: 0, want: 2 * time.Second},
		{name: "thirty seconds", seconds: 30, want: 47 * time.Second},
		{name: "ten minutes is capped", seconds: 600, want: 15 * time.Minute},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := FinishDrainDeadline(cfg, tc.seconds); got != tc.want {
				t.Fatalf("FinishDrainDeadline(%v s) = %v, want %v", tc.seconds, got, tc.want)
			}
		})
	}
}

// TestTimeoutQueueWaitDeadlineMatchesEcoConfig checks the queue wait deadline
// of the eco profile.
func TestTimeoutQueueWaitDeadlineMatchesEcoConfig(t *testing.T) {
	cfg := timeoutEco().Timeouts.QueueWait
	cases := []struct {
		name    string
		seconds float64
		want    time.Duration
	}{
		{name: "no audio ahead", seconds: 0, want: 5 * time.Second},
		{name: "four minutes ahead", seconds: 240, want: 245 * time.Second},
		{name: "just below the cap", seconds: 295, want: 300 * time.Second},
		{name: "huge is capped", seconds: 1e9, want: 300 * time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := QueueWaitDeadline(cfg, tc.seconds); got != tc.want {
				t.Fatalf("QueueWaitDeadline(%v s) = %v, want %v", tc.seconds, got, tc.want)
			}
		})
	}
}

// TestTimeoutModelLoadAndWarmupDeadline checks the two fixed deadlines.
func TestTimeoutModelLoadAndWarmupDeadline(t *testing.T) {
	timeouts := timeoutEco().Timeouts

	if got := ModelLoadDeadline(timeouts.ModelLoad); got != 10*time.Second {
		t.Fatalf("ModelLoadDeadline(eco) = %v, want %v", got, 10*time.Second)
	}
	if got := WarmupDeadline(timeouts.Warmup.Std()); got != 10*time.Second {
		t.Fatalf("WarmupDeadline(10s) = %v, want %v", got, 10*time.Second)
	}
	if got := WarmupDeadline(0); got != 0 {
		t.Fatalf("WarmupDeadline(0) = %v, want 0", got)
	}
	if got := WarmupDeadline(-time.Second); got != 0 {
		t.Fatalf("WarmupDeadline(-1s) = %v, want 0", got)
	}
}

// TestTimeoutDeadlineIsMonotonicAndCapped walks the units and checks that the
// deadline never decreases and never exceeds the cap.
func TestTimeoutDeadlineIsMonotonicAndCapped(t *testing.T) {
	d, err := NewDynamicTimeout(2*time.Second, 1500*time.Millisecond, 60*time.Second)
	if err != nil {
		t.Fatalf("NewDynamicTimeout error = %v; want nil", err)
	}
	previous := d.Deadline(0)
	for units := 0.0; units <= 1000; units += 0.5 {
		got := d.Deadline(units)
		if got < previous {
			t.Fatalf("Deadline(%v) = %v, want >= previous %v", units, got, previous)
		}
		if got > d.Max {
			t.Fatalf("Deadline(%v) = %v, want <= max %v", units, got, d.Max)
		}
		if got < d.Base {
			t.Fatalf("Deadline(%v) = %v, want >= base %v", units, got, d.Base)
		}
		previous = got
	}
}

// TestTimeoutDeadlineEdgeCases covers the negative, NaN and infinite inputs
// and the floating point artefacts.
func TestTimeoutDeadlineEdgeCases(t *testing.T) {
	d, err := NewDynamicTimeout(2*time.Second, 1500*time.Millisecond, 60*time.Second)
	if err != nil {
		t.Fatalf("NewDynamicTimeout error = %v; want nil", err)
	}
	cases := []struct {
		name  string
		units float64
		want  time.Duration
	}{
		{name: "negative units", units: -10, want: 2 * time.Second},
		{name: "not a number", units: math.NaN(), want: 2 * time.Second},
		{name: "positive infinity", units: math.Inf(1), want: 60 * time.Second},
		{name: "negative infinity", units: math.Inf(-1), want: 2 * time.Second},
		{name: "exact three", units: 3, want: 6500 * time.Millisecond},
		{name: "exact seven", units: 7, want: 12500 * time.Millisecond},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := d.Deadline(tc.units)
			if got != tc.want {
				t.Fatalf("Deadline(%v) = %v, want %v", tc.units, got, tc.want)
			}
		})
	}
}

// TestTimeoutDeadlineHasNoFloatingPointArtefact checks that a fractional
// product does not lose a nanosecond.
func TestTimeoutDeadlineHasNoFloatingPointArtefact(t *testing.T) {
	d, err := NewDynamicTimeout(0, 1500*time.Millisecond, time.Hour)
	if err != nil {
		t.Fatalf("NewDynamicTimeout error = %v; want nil", err)
	}
	cases := []struct {
		name  string
		units float64
		want  time.Duration
	}{
		{name: "three", units: 3, want: 4500 * time.Millisecond},
		{name: "seven", units: 7, want: 10500 * time.Millisecond},
		{name: "one tenth", units: 0.1, want: 150 * time.Millisecond},
		{name: "seven tenths", units: 0.7, want: 1050 * time.Millisecond},
		{name: "one third", units: 1.0 / 3.0, want: 500 * time.Millisecond},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := d.Deadline(tc.units)
			if got != tc.want {
				t.Fatalf("Deadline(%v) = %v, want %v", tc.units, got, tc.want)
			}
		})
	}
}

// TestTimeoutDeadlineWithInvalidConfiguration checks the sanitisation of the
// configuration values.
func TestTimeoutDeadlineWithInvalidConfiguration(t *testing.T) {
	cases := []struct {
		name string
		cfg  config.AudioTimeout
		want time.Duration
	}{
		{
			name: "max below base returns max",
			cfg:  config.AudioTimeout{Base: config.Duration(10 * time.Second), PerAudioSecond: config.Duration(time.Second), Max: config.Duration(5 * time.Second)},
			want: 5 * time.Second,
		},
		{
			name: "zero max returns base",
			cfg:  config.AudioTimeout{Base: config.Duration(3 * time.Second), PerAudioSecond: config.Duration(time.Second), Max: 0},
			want: 3 * time.Second,
		},
		{
			name: "negative max returns base",
			cfg:  config.AudioTimeout{Base: config.Duration(3 * time.Second), PerAudioSecond: config.Duration(time.Second), Max: config.Duration(-time.Second)},
			want: 3 * time.Second,
		},
		{
			name: "negative base counts as zero",
			cfg:  config.AudioTimeout{Base: config.Duration(-time.Second), PerAudioSecond: config.Duration(time.Second), Max: config.Duration(time.Minute)},
			want: time.Second,
		},
		{
			name: "negative per unit counts as zero",
			cfg:  config.AudioTimeout{Base: config.Duration(4 * time.Second), PerAudioSecond: config.Duration(-time.Second), Max: config.Duration(time.Minute)},
			want: 4 * time.Second,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := DecodeDeadline(tc.cfg, 1); got != tc.want {
				t.Fatalf("DecodeDeadline(%+v, 1) = %v, want %v", tc.cfg, got, tc.want)
			}
		})
	}
}

// TestTimeoutModelLoadDeadlineWithInvalidConfiguration checks the sanitisation
// of the model load configuration.
func TestTimeoutModelLoadDeadlineWithInvalidConfiguration(t *testing.T) {
	cases := []struct {
		name string
		cfg  config.ModelLoadTimeout
		want time.Duration
	}{
		{
			name: "max below base returns max",
			cfg:  config.ModelLoadTimeout{Base: config.Duration(10 * time.Second), Max: config.Duration(4 * time.Second)},
			want: 4 * time.Second,
		},
		{
			name: "zero max returns base",
			cfg:  config.ModelLoadTimeout{Base: config.Duration(7 * time.Second), Max: 0},
			want: 7 * time.Second,
		},
		{
			name: "negative base counts as zero",
			cfg:  config.ModelLoadTimeout{Base: config.Duration(-time.Second), Max: config.Duration(5 * time.Second)},
			want: 0,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ModelLoadDeadline(tc.cfg); got != tc.want {
				t.Fatalf("ModelLoadDeadline(%+v) = %v, want %v", tc.cfg, got, tc.want)
			}
		})
	}
}
