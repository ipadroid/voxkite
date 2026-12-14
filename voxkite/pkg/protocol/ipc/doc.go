// Package ipc implements the transport independent Voxkite IPC framing.
//
// A frame is a 4 byte big endian length that counts the bytes after the
// length prefix, followed by one kind byte and the frame body. Kind 1 carries
// a JSON encoded protocol.Envelope, kind 2 carries a PCM16 little endian
// audio payload behind a fixed 32 byte header of session UUID, seq and start
// sample. A frame must be between 1 and MaxFrameBytes bytes long and the
// length is validated before any body buffer is allocated.
//
// Conn adds the write side discipline of the wire contract: every write goes
// through one writer goroutine that is fed by a bounded queue, so two
// concurrent senders can never interleave halves of two frames. A full queue
// makes a send fail with BACKPRESSURE instead of blocking.
//
// The package contains no transport. The same framing and the same event
// semantics run over a Unix domain socket, a named pipe or stdio.
package ipc
