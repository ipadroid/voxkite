package audio

import (
	"fmt"
	"math"
	"math/rand"
	"slices"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// resampleAll feeds the samples to the resampler in chunks of the given
// size and returns the produced output plus the tail of Flush.
func resampleAll(t *testing.T, r *Resampler, samples []float32, chunk int) []float32 {
	t.Helper()
	var out []float32
	for i := 0; i < len(samples); i += chunk {
		end := i + chunk
		if end > len(samples) {
			end = len(samples)
		}
		out = append(out, r.Process(samples[i:end])...)
	}
	out = append(out, r.Flush()...)
	return out
}

// measureAmplitude estimates the amplitude of a sine at the given frequency
// from the steady state part of the signal.
func measureAmplitude(samples []float32, rate int, freq float64) float64 {
	if len(samples) < 32 {
		return 0
	}
	// Skip the stream edges, where the kernel is truncated: about 64 input
	// samples, which is up to 192 output samples when upsampling by 3.
	skip := len(samples) / 8
	body := samples[skip : len(samples)-skip]
	var re, im float64
	for i, v := range body {
		phase := 2 * math.Pi * freq * float64(i) / float64(rate)
		re += float64(v) * math.Cos(phase)
		im += float64(v) * math.Sin(phase)
	}
	return 2 * math.Hypot(re, im) / float64(len(body))
}

// meanSquare returns the mean of the squared samples.
func meanSquare(samples []float32) float64 {
	if len(samples) == 0 {
		return 0
	}
	var sum float64
	for _, v := range samples {
		sum += float64(v) * float64(v)
	}
	return sum / float64(len(samples))
}

func TestResamplerRejectsInvalidRates(t *testing.T) {
	cases := [][2]int{{0, 16000}, {16000, 0}, {4000, 16000}, {16000, 192000}, {96001, 16000}, {16000, 7999}}
	for _, c := range cases {
		r, err := NewResampler(c[0], c[1])
		if err == nil {
			t.Errorf("NewResampler(%d, %d) returned no error", c[0], c[1])
			continue
		}
		if r != nil {
			t.Errorf("NewResampler(%d, %d) returned a resampler together with an error", c[0], c[1])
		}
		if speech.CodeOf(err) != speech.CodeInvalidArgument {
			t.Errorf("NewResampler(%d, %d): code = %q, want %q", c[0], c[1], speech.CodeOf(err), speech.CodeInvalidArgument)
		}
	}
}

func TestResamplerRates(t *testing.T) {
	r, err := NewResampler(44100, 16000)
	if err != nil {
		t.Fatalf("NewResampler: %v", err)
	}
	if r.InRate() != 44100 || r.OutRate() != 16000 {
		t.Errorf("rates = %d -> %d, want 44100 -> 16000", r.InRate(), r.OutRate())
	}
}

// TestResamplerOutputCount checks invariant (a): the number of produced
// samples plus the flush tail is floor(N * outRate / inRate) for every
// chunking of the input.
func TestResamplerOutputCount(t *testing.T) {
	cases := []struct {
		inRate  int
		outRate int
	}{
		{8000, 16000},
		{16000, 8000},
		{16000, 16000},
		{44100, 16000},
		{48000, 16000},
		{16000, 48000},
		{48000, 44100},
		{96000, 8000},
		{8000, 96000},
	}
	rng := rand.New(rand.NewSource(11))
	for _, c := range cases {
		n := 2000
		samples := make([]float32, n)
		for i := range samples {
			samples[i] = rng.Float32()*2 - 1
		}
		want := int64(n) * int64(c.outRate) / int64(c.inRate)
		for _, chunk := range []int{1, 7, 100, 512, 2000} {
			r, err := NewResampler(c.inRate, c.outRate)
			if err != nil {
				t.Fatalf("NewResampler: %v", err)
			}
			var produced int
			for i := 0; i < len(samples); i += chunk {
				end := i + chunk
				if end > len(samples) {
					end = len(samples)
				}
				produced += len(r.Process(samples[i:end]))
			}
			produced += len(r.Flush())
			if int64(produced) != want {
				t.Errorf("%d -> %d, chunk %d: produced %d samples, want %d", c.inRate, c.outRate, chunk, produced, want)
			}
		}
	}
}

// TestResamplerChunkingIsBitIdentical checks invariant (b): the output does
// not depend on how the input is split into chunks.
func TestResamplerChunkingIsBitIdentical(t *testing.T) {
	cases := []struct {
		inRate  int
		outRate int
	}{
		{8000, 16000},
		{16000, 8000},
		{16000, 16000},
		{44100, 16000},
		{48000, 16000},
		{16000, 48000},
	}
	rng := rand.New(rand.NewSource(23))
	for _, c := range cases {
		samples := make([]float32, 1500)
		for i := range samples {
			samples[i] = rng.Float32()*2 - 1
		}
		whole, err := NewResampler(c.inRate, c.outRate)
		if err != nil {
			t.Fatalf("NewResampler: %v", err)
		}
		want := resampleAll(t, whole, samples, len(samples))
		for _, chunk := range []int{1, 3, 64, 333, 1499} {
			r, err := NewResampler(c.inRate, c.outRate)
			if err != nil {
				t.Fatalf("NewResampler: %v", err)
			}
			got := resampleAll(t, r, samples, chunk)
			if len(got) != len(want) {
				t.Fatalf("%d -> %d, chunk %d: got %d samples, want %d", c.inRate, c.outRate, chunk, len(got), len(want))
			}
			for i := range want {
				if got[i] != want[i] {
					t.Fatalf("%d -> %d, chunk %d: sample %d = %v, want %v", c.inRate, c.outRate, chunk, i, got[i], want[i])
				}
			}
		}
	}
}

// TestResamplerOutputIsFinite checks invariant (c).
func TestResamplerOutputIsFinite(t *testing.T) {
	rng := rand.New(rand.NewSource(31))
	for _, c := range [][2]int{{8000, 16000}, {16000, 8000}, {44100, 16000}, {48000, 16000}, {16000, 48000}} {
		samples := make([]float32, 1000)
		for i := range samples {
			samples[i] = rng.Float32()*2 - 1
		}
		r, err := NewResampler(c[0], c[1])
		if err != nil {
			t.Fatalf("NewResampler: %v", err)
		}
		out := resampleAll(t, r, samples, 37)
		for i, v := range out {
			if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
				t.Fatalf("%d -> %d: sample %d is not finite: %v", c[0], c[1], i, v)
			}
		}
	}
}

func TestResamplerPassthrough(t *testing.T) {
	r, err := NewResampler(16000, 16000)
	if err != nil {
		t.Fatalf("NewResampler: %v", err)
	}
	in := []float32{0.25, -0.5, 1}
	out := r.Process(in)
	if len(out) != len(in) {
		t.Fatalf("got %d samples, want %d", len(out), len(in))
	}
	for i := range in {
		if out[i] != in[i] {
			t.Errorf("sample %d = %v, want %v", i, out[i], in[i])
		}
	}
	out[0] = 99
	if in[0] != 0.25 {
		t.Error("Process must return a copy")
	}
	if tail := r.Flush(); len(tail) != 0 {
		t.Errorf("Flush returned %d samples, want 0", len(tail))
	}
}

func TestResamplerDCGain(t *testing.T) {
	cases := []struct {
		inRate  int
		outRate int
	}{
		{8000, 16000},
		{16000, 8000},
		{16000, 16000},
		{44100, 16000},
		{48000, 16000},
		{16000, 48000},
	}
	for _, c := range cases {
		samples := make([]float32, 2000)
		for i := range samples {
			samples[i] = 1
		}
		r, err := NewResampler(c.inRate, c.outRate)
		if err != nil {
			t.Fatalf("NewResampler: %v", err)
		}
		out := resampleAll(t, r, samples, 64)
		for i, v := range out {
			if math.Abs(float64(v)-1) > 1e-6 {
				t.Fatalf("%d -> %d: sample %d = %v, want 1 (DC gain)", c.inRate, c.outRate, i, v)
			}
		}
	}
}

func TestResamplerSineAmplitude(t *testing.T) {
	cases := []struct {
		inRate  int
		outRate int
		freq    float64
	}{
		{8000, 16000, 1000},
		{16000, 16000, 1000},
		{44100, 16000, 1000},
		{48000, 16000, 1000},
		{16000, 48000, 1000},
		{44100, 16000, 4000},
		{48000, 16000, 4000},
	}
	for _, c := range cases {
		samples := make([]float32, 4000)
		for i := range samples {
			samples[i] = float32(math.Sin(2 * math.Pi * c.freq * float64(i) / float64(c.inRate)))
		}
		r, err := NewResampler(c.inRate, c.outRate)
		if err != nil {
			t.Fatalf("NewResampler: %v", err)
		}
		out := resampleAll(t, r, samples, 128)
		amp := measureAmplitude(out, c.outRate, c.freq)
		if math.Abs(amp-1) > 0.01 {
			t.Errorf("%d -> %d: amplitude = %v, want 1 within 1%%", c.inRate, c.outRate, amp)
		}
	}
}

// TestResamplerRejectsAliasFrequency checks that tones above the output
// Nyquist rate are removed before decimation. The passband reaches about
// 6.4 kHz, so the tones are at 10 kHz and 12 kHz: without a filter they
// would alias to 6 kHz and 4 kHz.
func TestResamplerRejectsAliasFrequency(t *testing.T) {
	const outRate = 16000
	cases := []struct {
		inRate int
		freq   float64
	}{
		{48000, 10000},
		{48000, 12000},
		{44100, 10000},
	}
	for _, c := range cases {
		samples := make([]float32, c.inRate/10)
		for i := range samples {
			samples[i] = float32(math.Sin(2 * math.Pi * c.freq * float64(i) / float64(c.inRate)))
		}
		r, err := NewResampler(c.inRate, outRate)
		if err != nil {
			t.Fatalf("NewResampler: %v", err)
		}
		out := resampleAll(t, r, samples, 256)
		inPower := meanSquare(samples)
		outPower := meanSquare(out)
		if inPower == 0 {
			t.Fatal("input power is zero")
		}
		ratio := outPower / inPower
		if ratio >= 0.01 {
			t.Errorf("%d -> %d at %v Hz: output energy ratio = %v, want < 0.01", c.inRate, outRate, c.freq, ratio)
		}
	}
}

func TestResamplerReset(t *testing.T) {
	r, err := NewResampler(48000, 16000)
	if err != nil {
		t.Fatalf("NewResampler: %v", err)
	}
	samples := make([]float32, 500)
	for i := range samples {
		samples[i] = float32(i%100) / 100
	}
	first := resampleAll(t, r, samples, 64)
	r.Reset()
	second := resampleAll(t, r, samples, 64)
	if len(first) != len(second) {
		t.Fatalf("after reset: got %d samples, want %d", len(second), len(first))
	}
	for i := range first {
		if first[i] != second[i] {
			t.Fatalf("after reset: sample %d = %v, want %v", i, second[i], first[i])
		}
	}
}

func TestResamplerFlushIsFinal(t *testing.T) {
	r, err := NewResampler(48000, 16000)
	if err != nil {
		t.Fatalf("NewResampler: %v", err)
	}
	if out := r.Process([]float32{1, 1, 1}); len(out) != 0 {
		t.Fatalf("expected no output yet, got %d samples", len(out))
	}
	r.Flush()
	if out := r.Process([]float32{1, 1, 1}); len(out) != 0 {
		t.Errorf("Process after Flush returned %d samples, want 0", len(out))
	}
}

func TestResamplerFlushLifecycle(t *testing.T) {
	for _, rate := range []int{16000, 44100, 48000} {
		for _, empty := range []bool{true, false} {
			t.Run(fmt.Sprintf("%d/empty=%t", rate, empty), func(t *testing.T) {
				r, err := NewResampler(rate, 16000)
				if err != nil {
					t.Fatal(err)
				}
				samples := make([]float32, 500)
				for i := range samples {
					samples[i] = float32(i%100) / 100
				}
				if !empty {
					r.Process(samples)
				}
				r.Flush()
				if out := r.Process(samples); len(out) != 0 {
					t.Errorf("Process after Flush returned %d samples", len(out))
				}
				if out := r.Flush(); len(out) != 0 {
					t.Errorf("repeated Flush returned %d samples", len(out))
				}
				r.Reset()
				got := resampleAll(t, r, samples, 64)
				fresh, err := NewResampler(rate, 16000)
				if err != nil {
					t.Fatal(err)
				}
				want := resampleAll(t, fresh, samples, 64)
				if !slices.Equal(got, want) {
					t.Error("output after Reset differs from a fresh stream")
				}
			})
		}
	}
}
