package audio

import (
	"errors"
	"io"
	"sync"
	"testing"
)

func TestNewRingPanicsOnNonPositiveCapacity(t *testing.T) {
	for _, capacity := range []int{0, -1} {
		func() {
			defer func() {
				r := recover()
				if r == nil {
					t.Fatalf("NewRing(%d) did not panic", capacity)
				}
				if msg, ok := r.(string); !ok || msg != "audio: non-positive ring capacity" {
					t.Fatalf("NewRing(%d) panicked with %v, want \"audio: non-positive ring capacity\"", capacity, r)
				}
			}()
			_ = NewRing(capacity)
		}()
	}
}

func TestRingWriteReadFIFO(t *testing.T) {
	r := NewRing(4)
	if r.Cap() != 4 || r.Len() != 0 || r.Free() != 4 {
		t.Fatalf("fresh ring: cap=%d len=%d free=%d", r.Cap(), r.Len(), r.Free())
	}
	if err := r.Write([]float32{1, 2, 3}); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if r.Len() != 3 || r.Free() != 1 {
		t.Fatalf("after write: len=%d free=%d", r.Len(), r.Free())
	}
	out := make([]float32, 3)
	n, err := r.Read(out)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if n != 3 {
		t.Fatalf("Read n = %d, want 3", n)
	}
	for i, want := range []float32{1, 2, 3} {
		if out[i] != want {
			t.Errorf("sample %d = %v, want %v", i, out[i], want)
		}
	}
	if r.Len() != 0 {
		t.Fatalf("len after read = %d, want 0", r.Len())
	}
}

func TestRingReadEmptyReturnsEOF(t *testing.T) {
	r := NewRing(4)
	out := make([]float32, 2)
	n, err := r.Read(out)
	if n != 0 {
		t.Errorf("n = %d, want 0", n)
	}
	if !errors.Is(err, io.EOF) {
		t.Errorf("err = %v, want io.EOF", err)
	}
}

func TestRingReadPartial(t *testing.T) {
	r := NewRing(4)
	if err := r.Write([]float32{1, 2}); err != nil {
		t.Fatalf("Write: %v", err)
	}
	out := make([]float32, 5)
	n, err := r.Read(out)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if n != 2 {
		t.Fatalf("n = %d, want 2", n)
	}
	if out[0] != 1 || out[1] != 2 {
		t.Errorf("samples = %v", out[:2])
	}
}

func TestRingWrapsAround(t *testing.T) {
	r := NewRing(4)
	if err := r.Write([]float32{1, 2, 3, 4}); err != nil {
		t.Fatalf("Write: %v", err)
	}
	out := make([]float32, 2)
	if _, err := r.Read(out); err != nil {
		t.Fatalf("Read: %v", err)
	}
	if err := r.Write([]float32{5, 6}); err != nil {
		t.Fatalf("Write: %v", err)
	}
	all := make([]float32, 4)
	n, err := r.Read(all)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if n != 4 {
		t.Fatalf("n = %d, want 4", n)
	}
	for i, want := range []float32{3, 4, 5, 6} {
		if all[i] != want {
			t.Errorf("sample %d = %v, want %v", i, all[i], want)
		}
	}
}

func TestRingWriteFullReturnsErrRingFullWithoutWriting(t *testing.T) {
	r := NewRing(3)
	if err := r.Write([]float32{1, 2, 3}); err != nil {
		t.Fatalf("Write: %v", err)
	}
	err := r.Write([]float32{4})
	if err == nil {
		t.Fatal("expected an error")
	}
	if !errors.Is(err, ErrRingFull) {
		t.Errorf("err = %v, want ErrRingFull", err)
	}
	if r.Len() != 3 {
		t.Fatalf("len = %d, want 3 (nothing may be written)", r.Len())
	}
	out := make([]float32, 3)
	if _, err := r.Read(out); err != nil {
		t.Fatalf("Read: %v", err)
	}
	for i, want := range []float32{1, 2, 3} {
		if out[i] != want {
			t.Errorf("sample %d = %v, want %v (old data must survive)", i, out[i], want)
		}
	}
}

func TestRingWriteTooLargeIsAllOrNothing(t *testing.T) {
	r := NewRing(4)
	if err := r.Write([]float32{1, 2}); err != nil {
		t.Fatalf("Write: %v", err)
	}
	err := r.Write([]float32{3, 4, 5})
	if !errors.Is(err, ErrRingFull) {
		t.Fatalf("err = %v, want ErrRingFull", err)
	}
	if r.Len() != 2 {
		t.Fatalf("len = %d, want 2 (nothing may be written)", r.Len())
	}
}

func TestRingPeekDoesNotRemove(t *testing.T) {
	r := NewRing(4)
	if err := r.Write([]float32{1, 2, 3}); err != nil {
		t.Fatalf("Write: %v", err)
	}
	out := make([]float32, 2)
	n := r.Peek(out)
	if n != 2 {
		t.Fatalf("Peek n = %d, want 2", n)
	}
	if out[0] != 1 || out[1] != 2 {
		t.Errorf("peeked = %v, want [1 2]", out[:2])
	}
	if r.Len() != 3 {
		t.Fatalf("len = %d, want 3 (Peek must not remove)", r.Len())
	}
	all := make([]float32, 3)
	if _, err := r.Read(all); err != nil {
		t.Fatalf("Read: %v", err)
	}
	if all[0] != 1 || all[2] != 3 {
		t.Errorf("samples = %v, want [1 2 3]", all)
	}
}

func TestRingPeekOnEmptyRing(t *testing.T) {
	r := NewRing(2)
	out := make([]float32, 2)
	if n := r.Peek(out); n != 0 {
		t.Errorf("Peek n = %d, want 0", n)
	}
}

func TestRingDiscard(t *testing.T) {
	r := NewRing(5)
	if err := r.Write([]float32{1, 2, 3, 4}); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if n := r.Discard(2); n != 2 {
		t.Fatalf("Discard = %d, want 2", n)
	}
	if r.Len() != 2 {
		t.Fatalf("len = %d, want 2", r.Len())
	}
	out := make([]float32, 2)
	if _, err := r.Read(out); err != nil {
		t.Fatalf("Read: %v", err)
	}
	if out[0] != 3 || out[1] != 4 {
		t.Errorf("samples = %v, want [3 4]", out)
	}
	if n := r.Discard(10); n != 0 {
		t.Errorf("Discard on empty = %d, want 0", n)
	}
}

func TestRingReset(t *testing.T) {
	r := NewRing(4)
	if err := r.Write([]float32{1, 2, 3}); err != nil {
		t.Fatalf("Write: %v", err)
	}
	r.Reset()
	if r.Len() != 0 || r.Free() != r.Cap() {
		t.Fatalf("after reset: len=%d free=%d", r.Len(), r.Free())
	}
	if err := r.Write([]float32{9}); err != nil {
		t.Fatalf("Write after reset: %v", err)
	}
	out := make([]float32, 1)
	if _, err := r.Read(out); err != nil {
		t.Fatalf("Read: %v", err)
	}
	if out[0] != 9 {
		t.Errorf("sample = %v, want 9", out[0])
	}
}

// TestRingConcurrentAccess exercises the ring from several goroutines. The
// ring itself is not synchronized; the test serializes the access with a
// mutex. The race detector must stay clean.
func TestRingConcurrentAccess(t *testing.T) {
	r := NewRing(64)
	var mu sync.Mutex
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				mu.Lock()
				err := r.Write([]float32{float32(id), float32(j)})
				mu.Unlock()
				if err != nil && !errors.Is(err, ErrRingFull) {
					t.Errorf("Write: %v", err)
					return
				}
				mu.Lock()
				buf := make([]float32, 3)
				r.Peek(buf)
				r.Read(buf)
				r.Discard(1)
				mu.Unlock()
			}
		}(i)
	}
	wg.Wait()
}
