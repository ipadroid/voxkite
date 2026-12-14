package scheduler

import (
	"math"
	"sync"
	"testing"
	"time"
)

func TestDecodeRTFSequence(t *testing.T) {
	s := &Scheduler{}
	if v, ok := s.DecodeRTF(); v != 0 || ok {
		t.Fatalf("unsampled = %v, %v", v, ok)
	}
	for i, tc := range []struct {
		elapsed       time.Duration
		seconds, want float64
	}{{0, 1, 0}, {2 * time.Second, 1, 1}, {4 * time.Second, 1, 2.5}} {
		if v, ok := s.RecordDecodeRTF(tc.elapsed, tc.seconds); !ok || v != tc.want {
			t.Fatalf("sample %d = %v, %v; want %v", i, v, ok, tc.want)
		}
		if v, ok := s.DecodeRTF(); !ok || v != tc.want {
			t.Fatalf("read %d = %v, %v", i, v, ok)
		}
	}
}

func TestDecodeRTFInvalidAndIsolation(t *testing.T) {
	s, other := &Scheduler{}, &Scheduler{}
	s.RecordDecodeRTF(time.Second, 1)
	for _, tc := range []struct {
		elapsed time.Duration
		seconds float64
	}{
		{time.Second, -1}, {time.Second, 0}, {time.Second, math.NaN()}, {time.Second, math.Inf(1)}, {time.Second, math.Inf(-1)}, {-time.Nanosecond, 1}, {time.Second, math.SmallestNonzeroFloat64},
	} {
		if v, ok := s.RecordDecodeRTF(tc.elapsed, tc.seconds); v != 0 || ok {
			t.Errorf("invalid (%v, %v) = %v, %v", tc.elapsed, tc.seconds, v, ok)
		}
		if v, ok := s.DecodeRTF(); !ok || v != 1 {
			t.Errorf("value after rejection = %v, %v", v, ok)
		}
	}
	if v, ok := other.DecodeRTF(); v != 0 || ok {
		t.Fatalf("other instance = %v, %v", v, ok)
	}
	other.RecordDecodeRTF(2*time.Second, 1)
	if v, ok := s.DecodeRTF(); !ok || v != 1 {
		t.Fatalf("first instance = %v, %v", v, ok)
	}
}

func TestDecodeRTFLargeFinite(t *testing.T) {
	s := &Scheduler{}
	seconds := 1 / (math.MaxFloat64 * 0.75)
	sample := time.Second.Seconds() / seconds
	if math.IsInf(sample, 0) {
		t.Fatal("test sample must be finite")
	}
	for i := 0; i < 3; i++ {
		if v, ok := s.RecordDecodeRTF(time.Second, seconds); !ok || v != sample {
			t.Fatalf("large sample %d = %v, %v; want %v", i, v, ok, sample)
		}
	}
}

func TestDecodeRTFConcurrent(t *testing.T) {
	s := &Scheduler{}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 1000; j++ {
				if v, ok := s.RecordDecodeRTF(time.Second, 1); !ok || v != 1 {
					t.Errorf("record = %v, %v", v, ok)
					return
				}
				if v, ok := s.DecodeRTF(); !ok || v != 1 {
					t.Errorf("read = %v, %v", v, ok)
					return
				}
			}
		}()
	}
	wg.Wait()
}
