package pipeline

import (
	"context"
	"errors"
	"io"
	"math"

	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/pkg/vad"
)

// drainNative consumes provider-closed speech ranges on both Feed and Flush.
func (e *engine) drainNative(ctx context.Context) ([]*segment, error) {
	var out []*segment
	for {
		vs, err := e.vad.NextSegment(ctx)
		if err != nil {
			if errors.Is(err, vad.ErrNoSegment) || errors.Is(err, io.EOF) {
				return out, nil
			}
			return nil, err
		}
		if !vs.Speech {
			continue
		}
		base := e.baseOffset()
		if vs.StartSample < 0 || vs.EndSample <= vs.StartSample || base > math.MaxInt64-vs.EndSample {
			return nil, speech.NewError(speech.CodeInternal, "pipeline: invalid native segment range %d..%d", vs.StartSample, vs.EndSample)
		}
		start, end := base+vs.StartSample, base+vs.EndSample
		if e.nativeEndSet && start < e.nativeEnd {
			return nil, speech.NewError(speech.CodeInternal, "pipeline: overlapping native segment range %d..%d", start, end)
		}
		samples, ok := e.ring.slice(start, end)
		if !ok {
			return nil, speech.NewError(speech.CodeInternal, "pipeline: the segment %d..%d is no longer buffered", start, end)
		}
		e.nativeEnd, e.nativeEndSet = end, true
		maxSamples := len(samples)
		if duration := e.opts.VADConfig.MaxSegment.Std(); duration > 0 {
			limit := duration.Seconds() * float64(e.rate)
			if limit < float64(maxSamples) {
				maxSamples = int(limit)
				if maxSamples < 1 {
					maxSamples = 1
				}
			}
		}
		for len(samples) > maxSamples {
			cut := nativeCut(samples, maxSamples, e.rate)
			out = append(out, e.newSegment(start, start+int64(cut), samples[:cut]))
			start += int64(cut)
			samples = samples[cut:]
		}
		out = append(out, e.newSegment(start, end, samples))
	}
}

// nativeCut chooses the end of a quiet window within the final second.
// Constant energy supplies no meaningful quiet boundary and uses a hard cut.
func nativeCut(samples []float32, limit, rate int) int {
	window := rate / 50
	if window < 1 {
		window = 1
	}
	if window > limit {
		return limit
	}
	first := limit - rate
	if first < 0 {
		first = 0
	}
	last := limit - window
	if first > last {
		return limit
	}
	var energy float64
	for _, x := range samples[first : first+window] {
		energy += float64(x) * float64(x)
	}
	minEnergy, maxEnergy, best := energy, energy, first+window
	for i := first + 1; i <= last; i++ {
		old, next := float64(samples[i-1]), float64(samples[i+window-1])
		energy += next*next - old*old
		if energy < minEnergy {
			minEnergy, best = energy, i+window
		}
		if energy > maxEnergy {
			maxEnergy = energy
		}
	}
	if maxEnergy-minEnergy <= math.Max(1e-12, maxEnergy*1e-9) {
		return limit
	}
	return best
}
