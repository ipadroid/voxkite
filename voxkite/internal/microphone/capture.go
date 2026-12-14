package microphone

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
)

// Capture owns a single capture device and its PCM stream. Read has one consumer.
type Capture struct {
	stream   *captureStream
	stop     func() error
	stopping atomic.Bool
	once     sync.Once
	stopErr  error
}

// newCapture starts the driver after preparing the stream. The driver owns
// cleanup on start failure; on success stop must wait for all data callbacks.
func newCapture(capacityFrames int, start func(onData func([]byte), onStop func()) (stop func() error, err error)) (*Capture, error) {
	stream, err := newCaptureStream(capacityFrames)
	if err != nil {
		return nil, err
	}
	c := &Capture{stream: stream}
	if start == nil {
		return nil, errors.New("microphone: nil start")
	}
	stop, err := start(func(data []byte) {
		if len(data) != 0 {
			c.stream.push(data)
		}
	}, func() {
		if !c.stopping.Load() {
			c.stream.deviceLost()
		}
	})
	if err != nil {
		return nil, err
	}
	if stop == nil {
		return nil, errors.New("microphone: successful start returned nil stop")
	}
	c.stop = stop
	return c, nil
}

// Read reads PCM from the capture stream. It must have only one consumer.
func (c *Capture) Read(ctx context.Context, dst []byte) (int, error) {
	return c.stream.read(ctx, dst)
}

// Stop releases the device once and waits for its final data callback.
func (c *Capture) Stop() error {
	c.once.Do(func() {
		c.stopping.Store(true)
		c.stopErr = c.stop()
		if c.stopErr != nil {
			c.stream.deviceLost()
		} else {
			c.stream.finish()
		}
	})
	return c.stopErr
}
