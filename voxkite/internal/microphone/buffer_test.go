package microphone

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func buffer(t *testing.T, n int) *pcmBuffer {
	t.Helper()
	b, err := newPCMBuffer(n)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
func TestCapacity(t *testing.T) {
	for _, n := range []int{0, -1, int(^uint(0)>>1)/2 + 1} {
		if _, err := newPCMBuffer(n); !errors.Is(err, speech.ErrInvalidArgument) {
			t.Fatalf("capacity %d: %v", n, err)
		}
	}
	b := buffer(t, 2)
	dst := []byte{9, 9, 9, 9, 9}
	if b.pop(dst) != 0 {
		t.Fatal("empty")
	}
	if !b.push([]byte{1, 2, 3, 4}) {
		t.Fatal("exact fill")
	}
	if n := b.pop(dst); n != 4 || !bytes.Equal(dst, []byte{1, 2, 3, 4, 9}) {
		t.Fatalf("pop %d %v", n, dst)
	}
}
func TestWrapAndBorrow(t *testing.T) {
	b := buffer(t, 3)
	src := []byte{1, 2, 3, 4}
	if !b.push(src) {
		t.Fatal("push")
	}
	clear(src)
	out := make([]byte, 6)
	if n := b.pop(out[:2]); n != 2 || !bytes.Equal(out[:2], []byte{1, 2}) {
		t.Fatal(out)
	}
	if !b.push([]byte{5, 6, 7, 8}) {
		t.Fatal("wrap")
	}
	if n := b.pop(out); n != 6 || !bytes.Equal(out, []byte{3, 4, 5, 6, 7, 8}) {
		t.Fatalf("%d %v", n, out)
	}
	for i := 0; i < 50; i++ {
		if !b.push([]byte{byte(i), 0}) || b.pop(out) != 2 || out[0] != byte(i) {
			t.Fatal(i)
		}
	}
}
func TestFailureAndNotifications(t *testing.T) {
	b := buffer(t, 2)
	if !b.push(nil) {
		t.Fatal("empty push")
	}
	select {
	case <-b.ready():
		t.Fatal("empty notification")
	default:
	}
	if !b.push([]byte{1, 2, 3, 4}) || b.push([]byte{5, 6}) {
		t.Fatal("overflow")
	}
	if !errors.Is(b.err(), speech.ErrResourceExhausted) {
		t.Fatal(b.err())
	}
	select {
	case <-b.ready():
	default:
		t.Fatal("notification")
	}
	select {
	case <-b.ready():
		t.Fatal("not coalesced")
	default:
	}
	if b.push([]byte{9}) || !errors.Is(b.err(), speech.ErrResourceExhausted) {
		t.Fatal("sticky")
	}
	select {
	case <-b.ready():
	default:
		t.Fatal("failure notification")
	}
	out := make([]byte, 4)
	if b.pop(out) != 4 || !bytes.Equal(out, []byte{1, 2, 3, 4}) {
		t.Fatal(out)
	}
	if b.push(nil) {
		t.Fatal("sticky empty")
	}
	c := buffer(t, 2)
	if c.push([]byte{1}) || !errors.Is(c.err(), speech.ErrInvalidArgument) {
		t.Fatal(c.err())
	}
	select {
	case <-c.ready():
	default:
		t.Fatal("odd notification")
	}
	if c.pop(out) != 0 {
		t.Fatal("odd enqueued")
	}
}
func TestNoAlloc(t *testing.T) {
	b := buffer(t, 2)
	src := []byte{1, 2, 3, 4}
	dst := make([]byte, 4)
	a := testing.AllocsPerRun(1000, func() {
		if !b.push(src) || b.pop(dst) != 4 {
			t.Fatal("roundtrip")
		}
		select {
		case <-b.ready():
		default:
			t.Fatal("ready")
		}
	})
	if a != 0 {
		t.Fatalf("allocations %v", a)
	}
}
func TestConcurrentOrder(t *testing.T) {
	const count, capacity = 20000, 31
	b := buffer(t, capacity)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// Each credit permits one input sample. Credits return after pop, so the
	// two goroutines can wrap the same small buffer without causing overflow.
	credits := make(chan struct{}, capacity)
	for i := 0; i < capacity; i++ {
		credits <- struct{}{}
	}
	done := make(chan bool, 1)
	go func() {
		var sample [2]byte
		for i := 0; i < count; i++ {
			select {
			case <-credits:
			case <-ctx.Done():
				return
			}
			sample[0] = byte(i)
			sample[1] = byte(i >> 8)
			if !b.push(sample[:]) {
				done <- false
				return
			}
		}
		done <- true
	}()
	var out [38]byte
	read := 0
	for read < count {
		n := b.pop(out[:])
		for j := 0; j < n; j += 2 {
			if out[j] != byte(read) || out[j+1] != byte(read>>8) {
				t.Fatalf("sample %d: %v", read, out[j:j+2])
			}
			read++
			credits <- struct{}{}
		}
		if n == 0 {
			if err := b.err(); err != nil {
				t.Fatal(err)
			}
			select {
			case <-b.ready():
			case <-ctx.Done():
				t.Fatalf("read %d samples: %v", read, ctx.Err())
			}
		}
	}
	select {
	case ok := <-done:
		if !ok {
			t.Fatal(b.err())
		}
	case <-ctx.Done():
		t.Fatal("producer timeout")
	}
}
