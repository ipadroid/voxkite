package audio

import (
	"math"

	"github.com/ipadroid/voxkite/pkg/speech"
)

const (
	// resampTaps is the number of zero crossings of the interpolation
	// kernel on each side of the centre (L). With a Hann window the
	// transition band is about 4*inRate/128 Hz wide: at 48 kHz that is
	// 1.5 kHz, so the passband reaches about 6.4 kHz and everything from
	// about 8 kHz up is attenuated by at least 31 dB before it can alias
	// into the 16 kHz output. A shorter kernel leaves most of 8-10 kHz
	// speech energy aliasing into 6-8 kHz.
	resampTaps = 64
	// resampCutoff is the kernel cutoff as a fraction of the lower of the
	// two sample rates, that is 0.9 times its Nyquist rate.
	resampCutoff = 0.45
)

// Resampler converts a stream of float32 samples between two sample rates.
//
// The kernel is a Hann windowed sinc evaluated directly, without a lookup
// table. The resampler keeps the filter history across calls, so the output
// does not depend on how the input is split into chunks.
//
// The resampler is not safe for concurrent use.
type Resampler struct {
	inRate  int
	outRate int
	// fc is the cutoff of the kernel in cycles per input sample.
	fc float64
	// step is the number of input samples per output sample.
	step float64
	// retain is the number of input samples kept as history.
	retain int
	// hist holds the most recent input samples; base is the index of
	// hist[0] in the input stream.
	hist  []float32
	base  int64
	total int64
	// nextOut is the index of the next output sample to produce.
	nextOut int64
	// passthrough is true when both rates are equal.
	passthrough bool
	// flushed marks a finished stream.
	flushed bool
}

// NewResampler creates a streaming resampler.
//
// Both rates must be between 8000 and 96000 Hz, otherwise a *speech.Error
// with CodeInvalidArgument is returned. Equal rates mean a pass-through.
func NewResampler(inRate, outRate int) (*Resampler, error) {
	if inRate < 8000 || inRate > 96000 {
		return nil, speech.NewError(speech.CodeInvalidArgument, "audio: unsupported input sample rate %d", inRate)
	}
	if outRate < 8000 || outRate > 96000 {
		return nil, speech.NewError(speech.CodeInvalidArgument, "audio: unsupported output sample rate %d", outRate)
	}
	r := &Resampler{inRate: inRate, outRate: outRate}
	if inRate == outRate {
		r.passthrough = true
		return r, nil
	}
	r.step = float64(inRate) / float64(outRate)
	// fc is in cycles per input sample: 0.45 of the lower rate.
	r.fc = resampCutoff
	if outRate < inRate {
		r.fc = resampCutoff * float64(outRate) / float64(inRate)
	}
	// Keep enough history for the kernel and for the tail that Flush
	// produces after the last input sample.
	r.retain = 2*resampTaps + 1
	if need := 2*int(math.Ceil(r.step)) + resampTaps + 1; need > r.retain {
		r.retain = need
	}
	r.hist = make([]float32, 0, r.retain)
	return r, nil
}

// InRate returns the input sample rate in Hz.
func (r *Resampler) InRate() int { return r.inRate }

// OutRate returns the output sample rate in Hz.
func (r *Resampler) OutRate() int { return r.outRate }

// Process feeds samples into the resampler and returns the output produced
// so far. The returned slice may be empty.
func (r *Resampler) Process(in []float32) []float32 {
	if r.flushed {
		return nil
	}
	if r.passthrough {
		out := make([]float32, len(in))
		copy(out, in)
		return out
	}
	if len(in) == 0 {
		return nil
	}
	r.hist = append(r.hist, in...)
	r.total += int64(len(in))
	out := r.produce()
	r.trim()
	return out
}

// Flush ends the stream and returns the remaining output.
//
// After Flush the stream is closed and Process returns no output.
func (r *Resampler) Flush() []float32 {
	if r.flushed {
		return nil
	}
	r.flushed = true
	if r.passthrough {
		return nil
	}
	// The number of output samples of the whole stream.
	total := r.total * int64(r.outRate) / int64(r.inRate)
	var out []float32
	for r.nextOut < total {
		t := float64(r.nextOut) * r.step
		out = append(out, r.sample(t))
		r.nextOut++
	}
	return out
}

// Reset clears the filter state so the resampler can be used again.
func (r *Resampler) Reset() {
	r.hist = r.hist[:0]
	r.base = 0
	r.total = 0
	r.nextOut = 0
	r.flushed = false
}

// produce emits every output sample whose neighbourhood is fully available.
func (r *Resampler) produce() []float32 {
	var out []float32
	for {
		t := float64(r.nextOut) * r.step
		kMax := int(math.Ceil(t+resampTaps)) - 1
		if int64(kMax) >= r.total {
			// The right hand side of the kernel is not complete yet.
			break
		}
		out = append(out, r.sample(t))
		r.nextOut++
	}
	return out
}

// trim drops the history that no pending output sample can reach anymore.
func (r *Resampler) trim() {
	if len(r.hist) <= r.retain {
		return
	}
	drop := len(r.hist) - r.retain
	copy(r.hist, r.hist[drop:])
	r.hist = r.hist[:r.retain]
	r.base += int64(drop)
}

// sample evaluates the kernel at the input time t.
//
// The taps cover the input samples k with |k - t| < resampTaps that are
// available; the weights are normalized so that the DC gain is one.
func (r *Resampler) sample(t float64) float32 {
	kMin := int(math.Ceil(t - resampTaps))
	kMax := int(math.Ceil(t+resampTaps)) - 1
	if kMin < 0 {
		kMin = 0
	}
	if kMin < int(r.base) {
		kMin = int(r.base)
	}
	if kMax > int(r.total)-1 {
		kMax = int(r.total) - 1
	}
	sum := 0.0
	weight := 0.0
	for k := kMin; k <= kMax; k++ {
		d := float64(k) - t
		w := 2 * r.fc * sinc(2*r.fc*d) * hann(d/float64(resampTaps+1))
		sum += w * float64(r.hist[k-int(r.base)])
		weight += w
	}
	if weight == 0 {
		return 0
	}
	return float32(sum / weight)
}

// sinc returns sin(pi*x)/(pi*x) with sinc(0) = 1.
func sinc(x float64) float64 {
	if x == 0 {
		return 1
	}
	px := math.Pi * x
	return math.Sin(px) / px
}

// hann returns the Hann window value 0.5*(1+cos(pi*x)).
func hann(x float64) float64 {
	return 0.5 * (1 + math.Cos(math.Pi*x))
}
