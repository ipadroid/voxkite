package scheduler

import (
	"math"
	"time"

	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// DynamicTimeout computes a deadline that grows with the amount of work.
//
// The deadline is Base plus PerUnit times the number of units, capped at Max.
// It is the shape of every dynamic deadline of the runtime, as described in
// docs/SCHEDULER.md.
type DynamicTimeout struct {
	// Base is the constant part of the deadline.
	Base time.Duration
	// PerUnit is the part of the deadline added per unit of work.
	PerUnit time.Duration
	// Max caps the deadline.
	Max time.Duration
}

// NewDynamicTimeout validates and builds a DynamicTimeout.
//
// base and perUnit must not be negative, max must be positive and max must
// not be smaller than base. Every violation yields a *speech.Error carrying
// speech.CodeInvalidArgument.
func NewDynamicTimeout(base, perUnit, max time.Duration) (DynamicTimeout, error) {
	if base < 0 {
		return DynamicTimeout{}, speech.NewError(speech.CodeInvalidArgument,
			"scheduler: timeout: base must not be negative, got %s", base)
	}
	if perUnit < 0 {
		return DynamicTimeout{}, speech.NewError(speech.CodeInvalidArgument,
			"scheduler: timeout: per unit must not be negative, got %s", perUnit)
	}
	if max <= 0 {
		return DynamicTimeout{}, speech.NewError(speech.CodeInvalidArgument,
			"scheduler: timeout: max must be positive, got %s", max)
	}
	if max < base {
		return DynamicTimeout{}, speech.NewError(speech.CodeInvalidArgument,
			"scheduler: timeout: max %s must not be smaller than base %s", max, base)
	}
	return DynamicTimeout{Base: base, PerUnit: perUnit, Max: max}, nil
}

// Deadline returns the deadline for the given number of units.
//
// The result is Base plus PerUnit times units, rounded up to a whole
// nanosecond and capped at Max. A negative unit count, a NaN and a negative
// infinity count as zero units, so the result never drops below Base. The
// result never exceeds Max.
func (d DynamicTimeout) Deadline(units float64) time.Duration {
	base := d.Base
	if base < 0 {
		base = 0
	}
	perUnit := d.PerUnit
	if perUnit < 0 {
		perUnit = 0
	}
	max := d.Max
	if max < base {
		max = base
	}
	if max <= 0 {
		return base
	}
	if math.IsNaN(units) || units <= 0 {
		return base
	}

	scaled := float64(perUnit) * units
	headroom := float64(max - base)
	if math.IsInf(scaled, 1) || scaled >= headroom {
		return max
	}
	// Step one unit of the last place down before rounding up: the binary
	// representation of the product may sit one ulp above the exact value
	// and would otherwise cost a whole nanosecond.
	return base + time.Duration(math.Ceil(math.Nextafter(scaled, math.Inf(-1))))
}

// QueueWaitDeadline returns the deadline of a task waiting in the heavy
// queue.
//
// aheadAudioSeconds is the audio queued ahead of the task. A configuration
// that violates the rules of DynamicTimeout is sanitised: a negative base or
// coefficient counts as zero, a non positive max yields the base and a max
// below the base yields the max.
func QueueWaitDeadline(cfg config.QueueWaitTimeout, aheadAudioSeconds float64) time.Duration {
	return timeoutDeadline(
		time.Duration(cfg.Base),
		time.Duration(cfg.PerAheadAudioSecond),
		time.Duration(cfg.Max),
		aheadAudioSeconds,
	)
}

// DecodeDeadline returns the deadline of the decoding of one segment.
//
// audioSeconds is the duration of the audio of the segment.
func DecodeDeadline(cfg config.AudioTimeout, audioSeconds float64) time.Duration {
	return timeoutDeadline(
		time.Duration(cfg.Base),
		time.Duration(cfg.PerAudioSecond),
		time.Duration(cfg.Max),
		audioSeconds,
	)
}

// FinishDrainDeadline returns the deadline of the drain of the remaining
// audio on Finish.
//
// remainingAudioSeconds is the duration of the audio that is still admitted.
func FinishDrainDeadline(cfg config.AudioTimeout, remainingAudioSeconds float64) time.Duration {
	return timeoutDeadline(
		time.Duration(cfg.Base),
		time.Duration(cfg.PerAudioSecond),
		time.Duration(cfg.Max),
		remainingAudioSeconds,
	)
}

// ModelLoadDeadline returns the deadline of a model load.
//
// The nominal deadline is the base of the configuration, capped at the max of
// the configuration. A configuration that violates the rules of
// DynamicTimeout is sanitised the same way as the other deadlines.
func ModelLoadDeadline(cfg config.ModelLoadTimeout) time.Duration {
	base := time.Duration(cfg.Base)
	if base < 0 {
		base = 0
	}
	max := time.Duration(cfg.Max)
	switch {
	case max <= 0:
		return base
	case max < base:
		return max
	default:
		return base
	}
}

// WarmupDeadline returns the deadline of a model warmup.
//
// The warmup deadline is fixed: it is returned unchanged, and a value that is
// not positive becomes zero.
func WarmupDeadline(warmup time.Duration) time.Duration {
	if warmup <= 0 {
		return 0
	}
	return warmup
}

// timeoutDeadline returns the deadline of a dynamic timeout built from
// configuration values that may be invalid.
func timeoutDeadline(base, perUnit, max time.Duration, units float64) time.Duration {
	if base < 0 {
		base = 0
	}
	if perUnit < 0 {
		perUnit = 0
	}
	switch {
	case max <= 0:
		return base
	case max < base:
		return max
	default:
		return DynamicTimeout{Base: base, PerUnit: perUnit, Max: max}.Deadline(units)
	}
}
