package microphone

import (
	"context"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestCaptureStartCallbacks(t *testing.T) {
	c, err := newCapture(4, func(data func([]byte), stopped func()) (func() error, error) {
		data(nil)
		data([]byte{1, 2})
		return func() error { stopped(); return nil }, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 2)
	if n, err := c.Read(context.Background(), b); n != 2 || err != nil || b[0] != 1 || b[1] != 2 {
		t.Fatalf("read = %d %v %v", n, err, b)
	}
	if err := c.Stop(); err != nil {
		t.Fatal(err)
	}
	if n, err := c.Read(context.Background(), b); n != 0 || err != io.EOF {
		t.Fatalf("end = %d %v", n, err)
	}
}

func TestCaptureStopWaitsForLastCallback(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	var calls atomic.Int32
	c, err := newCapture(4, func(data func([]byte), stopped func()) (func() error, error) {
		return func() error {
			calls.Add(1)
			close(entered)
			<-release
			data([]byte{3, 4})
			stopped()
			return nil
		}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	const count = 8
	results := make(chan error, count)
	for i := 0; i < count; i++ {
		go func() { results <- c.Stop() }()
	}
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("stop did not enter the driver")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	waiting := make(chan struct{}, 1)
	read := make(chan error, 1)
	go func() {
		b := make([]byte, 2)
		n, err := c.Read(readWaitContext{Context: ctx, waiting: waiting}, b)
		if n != 2 || err != nil || b[0] != 3 || b[1] != 4 {
			read <- errors.New("last frame missing or early EOF")
			return
		}
		read <- nil
	}()
	select {
	case <-waiting:
	case <-ctx.Done():
		t.Fatal("reader did not wait for the last frame")
	}
	if state := c.stream.state.Load(); state != captureActive {
		t.Fatalf("stream ended before driver stop: %d", state)
	}
	select {
	case err := <-results:
		t.Fatalf("stop returned before the last callback: %v", err)
	default:
	}
	unblock()
	if err := <-read; err != nil {
		t.Fatal(err)
	}
	for i := 0; i < count; i++ {
		select {
		case err := <-results:
			if err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal("stop did not return")
		}
	}
	if err := c.Stop(); err != nil || calls.Load() != 1 {
		t.Fatalf("stop %v calls %d", err, calls.Load())
	}
	if _, err := c.Read(context.Background(), make([]byte, 2)); err != io.EOF {
		t.Fatalf("end: %v", err)
	}
}

func TestCaptureDeviceLostAndStopFailure(t *testing.T) {
	stopErr := errors.New("stop failed")
	for _, lostFirst := range []bool{false, true} {
		t.Run(map[bool]string{false: "failure", true: "device lost"}[lostFirst], func(t *testing.T) {
			var notify func()
			var calls atomic.Int32
			c, err := newCapture(2, func(_ func([]byte), stopped func()) (func() error, error) {
				notify = stopped
				return func() error { calls.Add(1); return stopErr }, nil
			})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			waiting := make(chan struct{}, 1)
			result := make(chan error, 1)
			go func() {
				_, err := c.Read(readWaitContext{Context: ctx, waiting: waiting}, make([]byte, 2))
				result <- err
			}()
			select {
			case <-waiting:
			case <-ctx.Done():
				t.Fatal("reader did not start waiting")
			}
			if lostFirst {
				notify()
			} else if err := c.Stop(); err != stopErr {
				t.Fatal(err)
			}
			if err := <-result; !errors.Is(err, speech.ErrUnavailable) {
				t.Fatalf("read: %v", err)
			}
			if err := c.Stop(); err != stopErr || calls.Load() != 1 {
				t.Fatalf("stop %v calls %d", err, calls.Load())
			}
		})
	}
}

func TestCaptureConstructionErrors(t *testing.T) {
	startErr := errors.New("start failed")
	c, err := newCapture(2, func(data func([]byte), stopped func()) (func() error, error) {
		data([]byte{1, 2})
		stopped()
		return nil, startErr
	})
	if c != nil || err != startErr {
		t.Fatalf("start: %v %v", c, err)
	}
	c, err = newCapture(2, func(_ func([]byte), stopped func()) (func() error, error) { stopped(); return nil, nil })
	if c != nil || err == nil {
		t.Fatalf("nil stop: %v %v", c, err)
	}
	called := false
	c, err = newCapture(0, func(_ func([]byte), _ func()) (func() error, error) { called = true; return nil, nil })
	if c != nil || err == nil || called {
		t.Fatalf("invalid capacity: %v %v called %v", c, err, called)
	}
}

func TestCaptureSynchronousDeviceLossPreserved(t *testing.T) {
	c, err := newCapture(2, func(_ func([]byte), stopped func()) (func() error, error) {
		stopped()
		return func() error { return nil }, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Stop(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Read(context.Background(), make([]byte, 2)); !errors.Is(err, speech.ErrUnavailable) {
		t.Fatalf("read: %v", err)
	}
}
