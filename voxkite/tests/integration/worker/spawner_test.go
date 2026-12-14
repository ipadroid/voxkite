package worker

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/protocol/ipc"
	wk "github.com/ipadroid/voxkite/runtime/worker"
)

// workerSpawner starts the real worker binary and records the frames that
// travel over its pipes.
//
// The pipes of the child are real pipes: the worker reads its standard input
// and writes its standard output through ordinary file descriptors. Two
// relays sit between the supervisor and the child so that the test can
// observe the frames of both directions and, when a test needs it, inject a
// frame into the stream of the worker.
//
// The relays keep the semantics of a pipe: the reader blocks until a frame
// arrives and the end of the stream is seen when the writer closes its end.
type workerSpawner struct {
	// dropPing drops the ping frames that reach the worker. A worker that
	// never sees the ping never answers it, which is how the test reaches
	// the state of a handover whose wake-up never comes.
	dropPing atomic.Bool

	// mu guards the fields below.
	mu sync.Mutex
	// processes holds the processes that were started, in order.
	processes []*workerProcess
}

// Spawn starts the real worker binary of spec.
func (s *workerSpawner) Spawn(ctx context.Context, spec wk.Spec) (wk.Process, error) {
	if !filepath.IsAbs(spec.Binary) {
		return nil, fmt.Errorf("the binary %q is not an absolute path", spec.Binary)
	}

	// The standard input of the child: the relay writes the frames of the
	// supervisor into the pipe of the child.
	childInR, childInW, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("cannot create the pipe of the standard input: %w", err)
	}
	// The frames of the supervisor reach the relay through this pipe.
	relayInR, relayInW, err := os.Pipe()
	if err != nil {
		_ = childInR.Close()
		_ = childInW.Close()
		return nil, fmt.Errorf("cannot create the pipe of the relay: %w", err)
	}
	// The standard output of the child.
	childOutR, childOutW, err := os.Pipe()
	if err != nil {
		_ = childInR.Close()
		_ = childInW.Close()
		_ = relayInR.Close()
		_ = relayInW.Close()
		return nil, fmt.Errorf("cannot create the pipe of the standard output: %w", err)
	}
	// The frames of the child reach the supervisor through this pipe.
	relayOutR, relayOutW, err := os.Pipe()
	if err != nil {
		_ = childInR.Close()
		_ = childInW.Close()
		_ = relayInR.Close()
		_ = relayInW.Close()
		_ = childOutR.Close()
		_ = childOutW.Close()
		return nil, fmt.Errorf("cannot create the pipe of the relay: %w", err)
	}

	cmd := exec.CommandContext(ctx, spec.Binary, spec.Args...)
	cmd.Stdin = childInR
	cmd.Stdout = childOutW
	cmd.Stderr = &syncBuffer{}
	if err := cmd.Start(); err != nil {
		_ = childInR.Close()
		_ = childInW.Close()
		_ = relayInR.Close()
		_ = relayInW.Close()
		_ = childOutR.Close()
		_ = childOutW.Close()
		_ = relayOutR.Close()
		_ = relayOutW.Close()
		return nil, fmt.Errorf("cannot start the worker: %w", err)
	}
	// The child holds the ends that belong to it: the parent closes its
	// copies, so the end of the stream is seen when the child leaves.
	_ = childInR.Close()
	_ = childOutW.Close()

	p := &workerProcess{
		cmd:       cmd,
		spawner:   s,
		childInW:  childInW,
		relayInR:  relayInR,
		relayInW:  relayInW,
		childOutR: childOutR,
		relayOutR: relayOutR,
		relayOutW: relayOutW,
		stderr:    cmd.Stderr.(*syncBuffer),
	}
	go p.relayIn()
	go p.relayOut()

	s.mu.Lock()
	s.processes = append(s.processes, p)
	s.mu.Unlock()
	return p, nil
}

// count returns the number of processes that were started.
func (s *workerSpawner) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.processes)
}

// last returns the process that was started last.
func (s *workerSpawner) last() *workerProcess {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.processes) == 0 {
		return nil
	}
	return s.processes[len(s.processes)-1]
}

// workerProcess is a real worker process with observable pipes.
//
// It implements the process interface of the supervisor, so the supervisor
// spawns, watches, kills and reaps a real child.
type workerProcess struct {
	// cmd is the command of the child.
	cmd *exec.Cmd
	// spawner is the spawner that started the process.
	spawner *workerSpawner

	// childInW is the write end of the standard input of the child.
	childInW *os.File
	// relayInR is the read end of the pipe that carries the frames of the
	// supervisor to the relay.
	relayInR *os.File
	// relayInW is the write end of that pipe: the supervisor writes here.
	relayInW *os.File
	// childOutR is the read end of the standard output of the child.
	childOutR *os.File
	// relayOutR is the read end of the pipe that carries the frames of the
	// child to the supervisor.
	relayOutR *os.File
	// relayOutW is the write end of that pipe.
	relayOutW *os.File
	// stderr holds the log of the child.
	stderr *syncBuffer

	// outMu serialises the writes into the stream of the supervisor, so an
	// injected frame never interleaves with a frame of the child.
	outMu sync.Mutex

	// sentMu guards the frames that the supervisor sent.
	sentMu sync.Mutex
	// sent holds the envelopes that the supervisor sent to the worker.
	sent []protocol.Envelope
	// sentFrames counts the frames of any kind that the supervisor sent.
	sentFrames int
	// audioSent counts the audio frames that the supervisor sent.
	audioSent int

	// receivedMu guards the frames that the worker sent.
	receivedMu sync.Mutex
	// received holds the envelopes that the worker sent to the supervisor.
	received []protocol.Envelope
	// audioReceived counts the audio frames that the worker sent.
	audioReceived int

	// waitOnce guards the single wait of the child.
	waitOnce sync.Once
	// waitErr holds the outcome of the wait of the child.
	waitErr error
}

// Stdin returns the writer of the standard input of the child.
func (p *workerProcess) Stdin() io.WriteCloser { return p.relayInW }

// Stdout returns the reader of the standard output of the child.
func (p *workerProcess) Stdout() io.ReadCloser { return p.relayOutR }

// Wait waits for the child to leave.
func (p *workerProcess) Wait() error {
	p.waitOnce.Do(func() { p.waitErr = p.cmd.Wait() })
	return p.waitErr
}

// Kill terminates the child.
func (p *workerProcess) Kill() error {
	if p.cmd.Process == nil {
		return nil
	}
	return p.cmd.Process.Kill()
}

// PID returns the process id of the child.
func (p *workerProcess) PID() int {
	if p.cmd.Process == nil {
		return 0
	}
	return p.cmd.Process.Pid
}

// stderrLog returns the log of the child.
func (p *workerProcess) stderrLog() string { return p.stderr.String() }

// relayIn forwards the frames of the supervisor to the worker.
//
// The relay closes the standard input of the child when the supervisor closes
// its end, so the worker sees the end of the stream and leaves.
func (p *workerProcess) relayIn() {
	defer func() { _ = p.childInW.Close() }()
	for {
		raw, kind, env, err := readRawFrame(p.relayInR)
		if err != nil {
			return
		}
		p.recordSent(kind, env)
		if p.spawner.dropPing.Load() && env != nil && env.Type == protocol.CmdPing {
			// The worker never sees the ping, so it never answers it.
			continue
		}
		if _, err := p.childInW.Write(raw); err != nil {
			return
		}
	}
}

// countAudioFrames returns the number of audio frames that the supervisor sent
// to the worker.
func (p *workerProcess) countAudioFrames() int {
	p.sentMu.Lock()
	defer p.sentMu.Unlock()
	return p.audioSent
}

// relayOut forwards the frames of the worker to the supervisor.
//
// The relay closes its end when the child leaves, so the reader of the
// supervisor sees the end of the stream.
func (p *workerProcess) relayOut() {
	defer func() { _ = p.relayOutW.Close() }()
	for {
		raw, kind, env, err := readRawFrame(p.childOutR)
		if err != nil {
			return
		}
		p.recordReceived(kind, env)
		p.outMu.Lock()
		_, err = p.relayOutW.Write(raw)
		p.outMu.Unlock()
		if err != nil {
			return
		}
	}
}

// recordSent remembers a frame that the supervisor sent.
func (p *workerProcess) recordSent(kind byte, env *protocol.Envelope) {
	p.sentMu.Lock()
	defer p.sentMu.Unlock()
	p.sentFrames++
	if kind == ipc.KindAudio {
		p.audioSent++
	}
	if env == nil {
		return
	}
	p.sent = append(p.sent, *env)
}

// countSentFrames returns the number of frames that the supervisor sent to
// the worker.
//
// The count covers the frames of any kind, so a command that reached the
// worker after its death is counted as well.
func (p *workerProcess) countSentFrames() int {
	p.sentMu.Lock()
	defer p.sentMu.Unlock()
	return p.sentFrames
}

// recordReceived remembers a frame that the worker sent.
func (p *workerProcess) recordReceived(kind byte, env *protocol.Envelope) {
	p.receivedMu.Lock()
	defer p.receivedMu.Unlock()
	if kind == ipc.KindAudio {
		p.audioReceived++
	}
	if env == nil {
		return
	}
	p.received = append(p.received, *env)
}

// sentOfType returns every envelope of the given type that the supervisor
// sent.
//
// The helper counts all of them: a test that only looks at the first match
// misses a command that the worker received twice (ADR 0001-U).
func (p *workerProcess) sentOfType(typ string) []protocol.Envelope {
	p.sentMu.Lock()
	defer p.sentMu.Unlock()
	var out []protocol.Envelope
	for _, env := range p.sent {
		if env.Type == typ {
			out = append(out, env)
		}
	}
	return out
}

// receivedOfType returns every envelope of the given type that the worker
// sent.
func (p *workerProcess) receivedOfType(typ string) []protocol.Envelope {
	p.receivedMu.Lock()
	defer p.receivedMu.Unlock()
	var out []protocol.Envelope
	for _, env := range p.received {
		if env.Type == typ {
			out = append(out, env)
		}
	}
	return out
}

// sentBytes returns the number of bytes that the supervisor wrote to the
// worker.
func (p *workerProcess) sentBytes() int {
	p.sentMu.Lock()
	defer p.sentMu.Unlock()
	return len(p.sent)
}

// inject writes one frame into the stream of the supervisor.
//
// The frame is written as if the worker had sent it, so the supervisor reads
// it from its own pipe. The write is serialised with the relay of the
// worker, so the frames never interleave.
func (p *workerProcess) inject(t *testing.T, env protocol.Envelope) {
	t.Helper()
	var buf writeBuffer
	if err := ipc.WriteJSONFrame(&buf, env); err != nil {
		t.Fatalf("cannot encode the injected frame: %v", err)
	}
	p.outMu.Lock()
	defer p.outMu.Unlock()
	if _, err := p.relayOutW.Write(buf.data); err != nil {
		t.Fatalf("cannot inject the frame: %v", err)
	}
}

// readRawFrame reads one frame of a stream.
//
// It returns the raw bytes of the frame, the length prefix included, so the
// relay can forward them unchanged. The envelope is nil for an audio frame
// and for a frame that is not a valid envelope.
func readRawFrame(r io.Reader) ([]byte, byte, *protocol.Envelope, error) {
	hdr := make([]byte, 4)
	if _, err := io.ReadFull(r, hdr); err != nil {
		return nil, 0, nil, err
	}
	length := binary.BigEndian.Uint32(hdr)
	if length < 1 || length > ipc.MaxFrameBytes {
		return nil, 0, nil, fmt.Errorf("the length %d of the frame is out of range", length)
	}
	body := make([]byte, length)
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, 0, nil, err
	}
	raw := make([]byte, 0, len(hdr)+len(body))
	raw = append(raw, hdr...)
	raw = append(raw, body...)
	if body[0] != ipc.KindJSON {
		return raw, body[0], nil, nil
	}
	env, err := protocol.Decode(body[1:])
	if err != nil {
		// The frame is not a valid envelope: it is forwarded unchanged, so
		// the reader of the supervisor rejects it as it should.
		return raw, body[0], nil, nil
	}
	return raw, body[0], &env, nil
}

// syncBuffer is a buffer that the worker and the test may use at the same
// time.
type syncBuffer struct {
	mu  sync.Mutex
	buf []byte
}

// Write appends p to the buffer.
func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf = append(b.buf, p...)
	return len(p), nil
}

// String returns the content of the buffer.
func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.buf)
}

// writeBuffer collects the bytes of one frame.
type writeBuffer struct {
	data []byte
}

// Write appends p to the buffer.
func (b *writeBuffer) Write(p []byte) (int, error) {
	b.data = append(b.data, p...)
	return len(p), nil
}
