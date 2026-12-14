package audio

import (
	"bytes"
	"io"
	"math"
	"runtime"
	"testing"
)

// FuzzPCM16ToFloat32 checks that arbitrary bytes never panic, always yield
// finite samples in [-1, 1] and report an odd length as ErrOddLength.
func FuzzPCM16ToFloat32(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte{0x01})
	f.Add([]byte{0x00, 0x80})
	f.Add([]byte{0xff, 0x7f, 0x00, 0x00, 0x10})
	f.Fuzz(func(t *testing.T, data []byte) {
		out, err := PCM16ToFloat32(data, nil)
		if len(data)%2 != 0 {
			if err == nil {
				t.Fatalf("odd length %d: expected an error", len(data))
			}
			assertSentinel(t, err, ErrOddLength)
			if out != nil {
				t.Fatalf("odd length: got %d samples, want none", len(out))
			}
			return
		}
		if err != nil {
			t.Fatalf("PCM16ToFloat32: %v", err)
		}
		if len(out) != len(data)/2 {
			t.Fatalf("got %d samples, want %d", len(out), len(data)/2)
		}
		for i, v := range out {
			if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
				t.Fatalf("sample %d is not finite: %v", i, v)
			}
			if v < -1 || v > 1 {
				t.Fatalf("sample %d = %v, want a value in [-1, 1]", i, v)
			}
		}
		// The same conversion through a reused destination buffer must give
		// the same values.
		dst := make([]float32, 0, 64)
		again, err := PCM16ToFloat32(data, dst)
		if err != nil {
			t.Fatalf("PCM16ToFloat32 with dst: %v", err)
		}
		if len(again) != len(out) {
			t.Fatalf("got %d samples with dst, want %d", len(again), len(out))
		}
		for i := range out {
			if again[i] != out[i] {
				t.Fatalf("sample %d = %v with dst, want %v", i, again[i], out[i])
			}
		}
	})
}

// FuzzWAVReader checks that arbitrary bytes never panic, never produce non
// finite samples and never allocate an unbounded amount of memory.
func FuzzWAVReader(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte("RIFF"))
	f.Add(buildWAV(wavOpts{rate: 16000, channels: 1, data: pcmBytes([]float32{0.5, -0.5})}))
	f.Add(buildWAV(wavOpts{rate: 48000, channels: 2, data: pcmBytes([]float32{0.1, 0.2, 0.3, 0.4})}))
	f.Fuzz(func(t *testing.T, data []byte) {
		r, err := NewWAVReader(bytes.NewReader(data), 0)
		if err != nil {
			switch {
			case errorsIs(err, ErrBadHeader):
			case errorsIs(err, ErrUnsupportedWAV):
			case errorsIs(err, ErrLimitExceeded):
			default:
				t.Fatalf("unexpected error: %v", err)
			}
			return
		}
		if info := r.Info(); info.SampleRate <= 0 || info.Channels <= 0 {
			t.Fatalf("implausible info: %+v", info)
		}
		buf := make([]float32, 1024)
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		for {
			n, err := r.Read(buf)
			for i := 0; i < n; i++ {
				v := buf[i]
				if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
					t.Fatalf("sample %d is not finite: %v", i, v)
				}
			}
			if err != nil {
				if err != io.EOF {
					t.Fatalf("Read: %v", err)
				}
				break
			}
		}
		runtime.ReadMemStats(&after)
		if used := after.TotalAlloc - before.TotalAlloc; used > 1<<20 {
			t.Fatalf("allocated %d bytes for a %d byte input, want at most 1 MiB", used, len(data))
		}
	})
}

// errorsIs reports whether err matches one of the sentinels of this package.
func errorsIs(err error, want error) bool {
	if err == nil {
		return false
	}
	return err.Error() == want.Error()
}
