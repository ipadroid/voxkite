package ipc

import (
	"encoding/binary"
	"io"
	"sync"

	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// The normal and heartbeat budgets are independent, but both include frames
// being encoded, queued and written. The sum bounds all outbound frames.
const (
	maxQueuedBytes    = 4 * (MaxFrameBytes + 4)
	maxHeartbeatBytes = 256 << 10
)

type outbound struct {
	data    []byte
	control bool
	done    chan error
}

// Conn frames reads and writes over a single io.ReadWriter. One writer owns
// the stream. Heartbeats may pass queued ordinary frames, but never a frame
// already being written; ordinary frames retain FIFO order.
type Conn struct {
	rw                          io.ReadWriter
	readMu                      sync.Mutex
	mu                          sync.Mutex
	normal, control             []outbound
	normalCount, controlCount   int
	normalBytes, controlBytes   int
	maxFrames, maxControlFrames int
	stopped                     bool
	wake                        chan struct{}
	closed                      chan struct{}
	done                        chan struct{}
	closeOnce                   sync.Once
	closeErr                    error
	writeErr                    error
}

// NewConn starts a bounded single-writer connection. sendQueue limits normal
// frames including the frame being written; heartbeats have a separate bound.
func NewConn(rw io.ReadWriter, sendQueue int) *Conn {
	if sendQueue <= 0 {
		// Preserve the previous default of 64 queued plus one active frame.
		sendQueue = MaxSendQueue + 1
	}
	controlLimit := sendQueue
	if controlLimit < 2 {
		controlLimit = 2
	}
	c := &Conn{rw: rw, maxFrames: sendQueue, maxControlFrames: controlLimit, wake: make(chan struct{}, 1), closed: make(chan struct{}), done: make(chan struct{})}
	go c.writeLoop()
	return c
}

// ReadFrame reads one frame from the connection.
func (c *Conn) ReadFrame() (Frame, error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()
	select {
	case <-c.closed:
		return Frame{}, io.EOF
	default:
	}
	return ReadFrame(c.rw)
}

// SendJSON queues an envelope without waiting for its write.
func (c *Conn) SendJSON(env protocol.Envelope) error {
	_, err := c.sendJSON(env, false)
	return err
}

// SendHeartbeat queues a ping or pong and reports the completed write. The
// returned channel is buffered and receives exactly one result, including on
// shutdown. Its receiver may stop waiting without blocking the writer.
func (c *Conn) SendHeartbeat(env protocol.Envelope) (<-chan error, error) {
	if env.Type != protocol.CmdPing && env.Type != protocol.CmdPong {
		return nil, speech.NewError(speech.CodeInvalidArgument, "heartbeat must be ping or pong")
	}
	return c.sendJSON(env, true)
}

func (c *Conn) sendJSON(env protocol.Envelope, tracked bool) (<-chan error, error) {
	payload, err := protocol.Encode(env)
	if err != nil {
		return nil, err
	}
	size := 5 + len(payload)
	if size > MaxFrameBytes+4 {
		return nil, speech.NewError(speech.CodeInvalidArgument, "frame exceeds limit")
	}
	control := env.Type == protocol.CmdPing || env.Type == protocol.CmdPong
	if err := c.reserve(size, control); err != nil {
		return nil, err
	}
	frame, err := encodeFrame(KindJSON, payload)
	if err != nil {
		c.release(size, control)
		return nil, err
	}
	var done chan error
	if tracked {
		done = make(chan error, 1)
	}
	if err := c.publish(outbound{data: frame, control: control, done: done}); err != nil {
		return nil, err
	}
	return done, nil
}

// SendAudio queues a copy of PCM after reserving frame and byte capacity.
func (c *Conn) SendAudio(a AudioFrame) error {
	n := len(a.PCM)
	if n < 2 || n%2 != 0 {
		return speech.NewError(speech.CodeInvalidArgument, "invalid PCM length %d", n)
	}
	if n > MaxFrameBytes-1-AudioHeaderBytes {
		return speech.NewError(speech.CodeInvalidArgument, "audio frame exceeds limit")
	}
	size := 5 + AudioHeaderBytes + n
	if err := c.reserve(size, false); err != nil {
		return err
	}
	frame := make([]byte, size)
	binary.BigEndian.PutUint32(frame[:4], uint32(size-4))
	frame[4] = KindAudio
	copy(frame[5:21], a.SessionID[:])
	binary.BigEndian.PutUint64(frame[21:29], a.Seq)
	binary.BigEndian.PutUint64(frame[29:37], a.StartSample)
	copy(frame[37:], a.PCM)
	return c.publish(outbound{data: frame})
}

func (c *Conn) reserve(n int, control bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopped {
		return speech.NewError(speech.CodeUnavailable, "connection is closed")
	}
	if control {
		if c.controlCount >= c.maxControlFrames || n > maxHeartbeatBytes-c.controlBytes {
			return speech.NewError(speech.CodeBackpressure, "heartbeat queue is full")
		}
		c.controlCount++
		c.controlBytes += n
	} else {
		if c.normalCount >= c.maxFrames || n > maxQueuedBytes-c.normalBytes {
			return speech.NewError(speech.CodeBackpressure, "send queue is full")
		}
		c.normalCount++
		c.normalBytes += n
	}
	return nil
}

func (c *Conn) releaseLocked(n int, control bool) {
	if control {
		c.controlCount--
		c.controlBytes -= n
	} else {
		c.normalCount--
		c.normalBytes -= n
	}
}
func (c *Conn) release(n int, control bool) { c.mu.Lock(); c.releaseLocked(n, control); c.mu.Unlock() }
func (c *Conn) publish(f outbound) error {
	c.mu.Lock()
	if c.stopped {
		c.releaseLocked(len(f.data), f.control)
		c.mu.Unlock()
		return speech.NewError(speech.CodeUnavailable, "connection is closed")
	}
	if f.control {
		c.control = append(c.control, f)
	} else {
		c.normal = append(c.normal, f)
	}
	c.mu.Unlock()
	select {
	case c.wake <- struct{}{}:
	default:
	}
	return nil
}

// Close rejects sends, drops queued frames and closes the transport to unblock
// its writer. It waits for the writer to exit.
func (c *Conn) Close() error {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.stopped = true
		close(c.closed)
		c.mu.Unlock()
		if closer, ok := c.rw.(io.Closer); ok {
			c.closeErr = closer.Close()
		}
		<-c.done
	})
	return c.closeErr
}

// Done closes after the writer has stopped.
func (c *Conn) Done() <-chan struct{} { return c.done }

// WriteError returns the failure that stopped the writer, if any.
func (c *Conn) WriteError() error { c.mu.Lock(); defer c.mu.Unlock(); return c.writeErr }

// frameWriteObserver receives one completion per accepted frame, including
// dropped frames. It lets a transport wrapper track full writes, not partial
// io.Writer calls.
type frameWriteObserver interface{ FrameWritten(error) }

func (c *Conn) completed(f outbound, err error) {
	if observer, ok := c.rw.(frameWriteObserver); ok {
		observer.FrameWritten(err)
	}
	if f.done != nil {
		f.done <- err
	}
}

func (c *Conn) writeLoop() {
	defer close(c.done)
	for {
		c.mu.Lock()
		if c.stopped {
			dropped := append(c.control, c.normal...)
			c.control, c.normal = nil, nil
			for _, f := range dropped {
				c.releaseLocked(len(f.data), f.control)
			}
			c.mu.Unlock()
			for _, f := range dropped {
				c.completed(f, io.ErrClosedPipe)
			}
			return
		}
		var f outbound
		if len(c.control) > 0 {
			f = c.control[0]
			c.control[0] = outbound{}
			c.control = c.control[1:]
		} else if len(c.normal) > 0 {
			f = c.normal[0]
			c.normal[0] = outbound{}
			c.normal = c.normal[1:]
		} else {
			c.mu.Unlock()
			select {
			case <-c.wake:
			case <-c.closed:
			}
			continue
		}
		c.mu.Unlock()
		err := writeFull(c.rw, f.data)
		c.mu.Lock()
		c.releaseLocked(len(f.data), f.control)
		if err != nil {
			c.writeErr = err
			c.stopped = true
		}
		c.mu.Unlock()
		c.completed(f, err)
	}
}
