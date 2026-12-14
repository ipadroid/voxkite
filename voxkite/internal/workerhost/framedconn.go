package workerhost

import (
	"io"
	"sync"
	"time"
)

// flushTimeout bounds the wait for the frames that the host queued before it
// closes the connection.
const flushTimeout = 250 * time.Millisecond

// framedConn is the connection of the transport with the counter of the
// frames that the writer of the framing connection did not write yet.
//
// The framing connection drops the frames of its queue when it is closed, so
// the host has to know when the frames that it queued reached the peer. The
// counter answers that question.
type framedConn struct {
	// peer is the connection of the transport.
	peer io.ReadWriteCloser

	// writeMu serialises the writes, so that a frame that the host writes
	// itself cannot be interleaved with a frame of the writer of the
	// framing connection.
	writeMu sync.Mutex

	// mu guards the counter.
	mu sync.Mutex
	// outstanding counts the frames that the writer did not write yet.
	outstanding int
	failed      bool
}

// newFramedConn wraps the connection of the transport.
func newFramedConn(peer io.ReadWriteCloser) *framedConn {
	return &framedConn{peer: peer}
}

// Read reads from the connection of the transport.
func (c *framedConn) Read(p []byte) (int, error) {
	return c.peer.Read(p)
}

// Write writes into the connection of the transport.
func (c *framedConn) Write(p []byte) (int, error) {
	c.writeMu.Lock()
	n, err := c.peer.Write(p)
	c.writeMu.Unlock()

	return n, err
}

// FrameWritten accounts for a complete frame (or a failed/dropped frame),
// rather than an individual partial Write call.
func (c *framedConn) FrameWritten(err error) {
	c.mu.Lock()
	if c.outstanding > 0 {
		c.outstanding--
	}
	if err != nil {
		c.failed = true
	}
	c.mu.Unlock()
}

// Close closes the connection of the transport.
func (c *framedConn) Close() error {
	return c.peer.Close()
}

// queued registers a frame that the writer of the framing connection will
// write.
func (c *framedConn) queued() {
	c.mu.Lock()
	c.outstanding++
	c.mu.Unlock()
}

// unqueued forgets a frame that the framing connection refused.
func (c *framedConn) unqueued() {
	c.mu.Lock()
	if c.outstanding > 0 {
		c.outstanding--
	}
	c.mu.Unlock()
}

// flushed reports whether every queued frame reached the peer.
//
// The wait is bounded: a peer that does not read must not keep the worker
// alive.
func (c *framedConn) flushed(timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		c.mu.Lock()
		outstanding := c.outstanding
		failed := c.failed
		c.mu.Unlock()
		if failed {
			return false
		}
		if outstanding == 0 {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(time.Millisecond)
	}
}
