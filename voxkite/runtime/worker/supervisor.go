// This file implements the supervisor side of the worker process.
//
// The supervisor owns the lifecycle of one worker child process: it starts
// the worker with an absolute path, keeps the framed IPC connection to it,
// watches the worker with a startup, a heartbeat and a task watchdog, restarts
// it with an exponential backoff and a circuit breaker, and shuts it down
// without leaking a goroutine, a file descriptor or a zombie process.
//
// The file also holds the transport of the supervisor side of the standard
// input and the standard output, because the parent process owns the pipes of
// the child. See ADR 0001-L: the standard input and the standard output of the
// worker carry the frames and the supervisor builds the transport that holds
// them.
//
// The supervisor manages exactly one worker and never replays audio: a
// request that is lost with a worker fails with WORKER_LOST and the caller
// decides what to do with it. See Voxkite-design/docs/WORKER.md.
//
// This file is not a package comment; the package comment lives in doc.go.

package worker

import (
	"bytes"
	"context"
	crand "crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ipadroid/voxkite/internal/clock"
	"github.com/ipadroid/voxkite/internal/llmruntime"
	"github.com/ipadroid/voxkite/internal/workerhost"
	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/protocol/ipc"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// The defaults of the supervisor. They are the values of Voxkite-design/docs/WORKER.md.
const (
	// defaultStartupTimeout bounds the handshake of a worker. The model
	// load has its own deadline and is not part of it.
	defaultStartupTimeout = 10 * time.Second
	// defaultHeartbeatInterval is the interval between two heartbeats.
	defaultHeartbeatInterval = 5 * time.Second
	// defaultHeartbeatTimeout bounds the answer to a heartbeat.
	defaultHeartbeatTimeout = 5 * time.Second
	// defaultHeartbeatMissLimit is the number of consecutive missed
	// heartbeats that mark a worker unhealthy.
	defaultHeartbeatMissLimit = 3
	// defaultTaskTimeout bounds one request that carries no deadline of its
	// own. Zero disables the task watchdog.
	defaultTaskTimeout = 0
	// defaultCancelGrace is the time a worker may take to drop a task that
	// was cancelled before the worker is terminated.
	defaultCancelGrace = 2 * time.Second
	// defaultShutdownTimeout is the time the worker may take to leave after
	// the shutdown command before it is killed.
	defaultShutdownTimeout = 5 * time.Second
	// defaultBackoffBase is the first restart delay.
	defaultBackoffBase = 500 * time.Millisecond
	// defaultBackoffMax caps the restart delay.
	defaultBackoffMax = 30 * time.Second
	// defaultJitterFraction is the relative size of the random part of the
	// restart delay.
	defaultJitterFraction = 0.2
	// defaultCircuitFailures is the number of failures in the circuit window
	// that open the circuit breaker.
	defaultCircuitFailures = 3
	// defaultCircuitWindow is the window in which the failures are counted.
	defaultCircuitWindow = 60 * time.Second
	// defaultCircuitOpen is the time the circuit breaker stays open.
	defaultCircuitOpen = 30 * time.Second
	// defaultMaxPending is the number of requests that may wait for an
	// answer at the same time.
	defaultMaxPending = 64
	// defaultControlQueue is the number of control frames that may wait
	// for the writer.
	defaultControlQueue = 16
	// frameQueue is the number of frames of the worker that may wait for
	// the serving goroutine.
	frameQueue = 32
)

// State is the state of a supervisor.
type State int

const (
	// StateIdle is the state of a supervisor that was not started yet.
	StateIdle State = iota
	// StateStarting is the state of a supervisor that spawns a worker.
	StateStarting
	// StateReady is the state of a supervisor whose worker is connected.
	StateReady
	// StateBackoff is the state of a supervisor that waits before it
	// restarts a worker.
	StateBackoff
	// StateCircuitOpen is the state of a supervisor whose circuit breaker is
	// open.
	StateCircuitOpen
	// StateStopping is the state of a supervisor that shuts down.
	StateStopping
	// StateStopped is the state of a supervisor that was stopped.
	StateStopped
)

// String returns the name of the state.
func (s State) String() string {
	switch s {
	case StateIdle:
		return "IDLE"
	case StateStarting:
		return "STARTING"
	case StateReady:
		return "READY"
	case StateBackoff:
		return "BACKOFF"
	case StateCircuitOpen:
		return "CIRCUIT_OPEN"
	case StateStopping:
		return "STOPPING"
	case StateStopped:
		return "STOPPED"
	default:
		return "UNKNOWN"
	}
}

// Spec describes the worker to start.
type Spec struct {
	// Binary is the absolute path of the worker executable. The supervisor
	// never starts a worker through a shell and never searches the PATH.
	Binary string
	// Args are the arguments of the worker executable.
	Args []string
	// Env is the environment of the worker. A nil value inherits the
	// environment of the supervisor.
	Env []string
	// Dir is the working directory of the worker. An empty value uses the
	// working directory of the supervisor.
	Dir string
	// TrackManagedOwners enables the private Darwin owner cleanup stream.
	TrackManagedOwners bool
}

// Process is the supervisor's handle on a worker process.
type Process interface {
	// Stdin returns the writer of the standard input of the worker.
	Stdin() io.WriteCloser
	// Stdout returns the reader of the standard output of the worker.
	Stdout() io.ReadCloser
	// Wait waits for the worker to exit and returns its exit error.
	Wait() error
	// Kill terminates the worker.
	Kill() error
	// PID returns the process id of the worker, or zero when the platform
	// does not report it.
	PID() int
}

// Spawner starts a worker process.
//
// The supervisor owns the spawner so that a test can replace the operating
// system process with a fake child.
type Spawner interface {
	// Spawn starts a worker that matches spec.
	Spawn(ctx context.Context, spec Spec) (Process, error)
}

// execSpawner starts the worker with the absolute path of its binary.
type execSpawner struct{}

// Spawn starts the worker executable of spec.
func (execSpawner) Spawn(ctx context.Context, spec Spec) (Process, error) {
	if !filepath.IsAbs(spec.Binary) {
		return nil, speech.NewError(speech.CodeInvalidArgument,
			"worker: the binary %q must be an absolute path", spec.Binary)
	}
	cmd := exec.CommandContext(ctx, spec.Binary, spec.Args...)
	cmd.Dir = spec.Dir
	if spec.Env != nil {
		cmd.Env = spec.Env
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, speech.WrapError(speech.CodeInternal, err, "worker: cannot open the standard input of the worker")
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, speech.WrapError(speech.CodeInternal, err, "worker: cannot open the standard output of the worker")
	}
	var ownerRead, ownerWrite *os.File
	if spec.TrackManagedOwners && runtime.GOOS == "darwin" {
		ownerRead, ownerWrite, err = os.Pipe()
		if err != nil {
			_ = stdin.Close()
			_ = stdout.Close()
			return nil, speech.NewError(speech.CodeUnavailable, "worker: cannot open the managed owner cleanup pipe")
		}
		cmd.ExtraFiles = []*os.File{ownerWrite}
		cmd.Env = append(cmd.Environ(), llmruntime.OwnerTrackingEnv+"=1")
	}
	sink := newLogSink()
	cmd.Stderr = sink
	startErr := cmd.Start()
	if ownerWrite != nil {
		_ = ownerWrite.Close()
	}
	if startErr != nil {
		if ownerRead != nil {
			_ = ownerRead.Close()
		}
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, speech.WrapError(speech.CodeUnavailable, startErr, "worker: cannot start the worker")
	}
	proc := &execProcess{cmd: cmd, stdin: stdin, stdout: stdout, stderr: sink}
	if ownerRead != nil {
		proc.cleanup = observeManagedOwnerCleanup(ownerRead)
	}
	return proc, nil
}

// workerLog is implemented by a process that keeps the log of the worker.
type workerLog interface {
	// workerStderr returns the sink that holds the log of the worker.
	workerStderr() *logSink
}

// execProcess is a worker process started by the operating system.
type execProcess struct {
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	stdout  io.ReadCloser
	stderr  *logSink
	cleanup *managedOwnerCleanup
}

func (p *execProcess) managedOwnerCleanupWaiter() func() error {
	if p.cleanup == nil {
		return nil
	}
	return func() error { return p.cleanup.wait(managedOwnerCleanupTimeout) }
}

// stderr returns the sink that holds the log of the worker.
func (p *execProcess) workerStderr() *logSink { return p.stderr }

// Stdin returns the writer of the standard input of the worker.
func (p *execProcess) Stdin() io.WriteCloser { return p.stdin }

// Stdout returns the reader of the standard output of the worker.
func (p *execProcess) Stdout() io.ReadCloser { return p.stdout }

// Wait waits for the worker to exit.
func (p *execProcess) Wait() error { return p.cmd.Wait() }

// Kill terminates the worker.
func (p *execProcess) Kill() error {
	if p.cmd.Process == nil {
		return nil
	}
	return p.cmd.Process.Kill()
}

// PID returns the process id of the worker.
func (p *execProcess) PID() int {
	if p.cmd.Process == nil {
		return 0
	}
	return p.cmd.Process.Pid
}

// logSink keeps bounded, redacted standard error output from a worker.
// Incomplete raw lines are bounded and never exposed to callers.
type logSink struct {
	redactor                                        *workerhost.Redactor
	mu                                              sync.Mutex
	buf                                             bytes.Buffer
	line                                            []byte
	discarding                                      bool
	limit                                           int
	dropped                                         int64
	finished                                        bool
	live                                            func(adaptiveTransition) bool
	liveCount, liveUnknown, liveExcess, liveDropped int
}

// logLineLimit bounds the raw body of a line, excluding its newline.
const logLineLimit = 8 << 10

func newLogSink() *logSink {
	return &logSink{limit: 64 << 10, redactor: workerhost.NewRedactor("", nil)}
}

func (s *logSink) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(p)
	if s.finished {
		return n, nil
	}
	for len(p) > 0 {
		if s.buf.Len() >= s.limit {
			s.dropped += int64(len(p))
			return n, nil
		}
		i := bytes.IndexByte(p, '\n')
		part := p
		if i >= 0 {
			part = p[:i]
		}
		if s.discarding {
			s.dropped += int64(len(part))
		} else if len(part) > logLineLimit-len(s.line) {
			s.dropped += int64(len(s.line) + len(part))
			clear(s.line)
			s.line = nil
			s.discarding = true
		} else {
			s.line = append(s.line, part...)
		}
		if i < 0 {
			break
		}
		if s.discarding {
			s.dropped++
			s.discarding = false
		} else {
			s.line = append(s.line, '\n')
			s.flushLine()
		}
		p = p[i+1:]
	}
	return n, nil
}

// flushLine only redacts a complete bounded line or the final EOF fragment.
func (s *logSink) flushLine() {
	red := s.redactor.Redact(string(s.line))
	clear(s.line)
	s.line = nil
	room := s.limit - s.buf.Len()
	if len(red) > room {
		s.dropped += int64(len(red) - room)
		red = red[:room]
	}
	s.buf.WriteString(red)
	if s.live != nil && strings.HasSuffix(red, "\n") && len(red) <= room {
		s.processLiveLine(red)
	}
}

// enableLive processes already drained complete lines before enabling streaming.
// The callback only enqueues bounded internal data; it never invokes the logger.
func (s *logSink) enableLive(enqueue func(adaptiveTransition) bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.live = enqueue
	text := s.buf.String()
	for _, line := range strings.SplitAfter(text, "\n") {
		if strings.HasSuffix(line, "\n") {
			s.processLiveLine(line)
		}
	}
}

func (s *logSink) processLiveLine(line string) {
	if strings.TrimSpace(line) == "" {
		return
	}
	transition, ok := parseAdaptiveTransition(strings.TrimSuffix(line, "\n"))
	if !ok {
		s.liveUnknown++
		return
	}
	if s.liveCount >= 128 {
		s.liveExcess++
		return
	}
	s.liveCount++
	if !s.live(transition) {
		s.liveDropped++
	}
}

func (s *logSink) liveSummary() (bool, int, int, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.live != nil, s.liveUnknown, s.liveExcess, s.liveDropped
}

func (s *logSink) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

// Dropped returns the number of log bytes that were dropped.
func (s *logSink) Dropped() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dropped
}

// Close stops the sink and processes the final unterminated line.
func (s *logSink) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.finished {
		return nil
	}
	s.finished = true
	if len(s.line) > 0 {
		if s.live != nil {
			s.liveUnknown++
		}
		s.flushLine()
	}
	return nil
}

// Options configures a Supervisor.
type Options struct {
	// Spec describes the worker to start.
	Spec Spec
	// Spawner starts the worker process. A nil value starts the worker with
	// the operating system.
	Spawner Spawner
	// StartupTimeout bounds the handshake of a worker. A zero value selects
	// the default of ten seconds.
	StartupTimeout time.Duration
	// HeartbeatInterval is the interval between two heartbeats. A zero value
	// selects the default of five seconds.
	HeartbeatInterval time.Duration
	// HeartbeatTimeout bounds the answer to a heartbeat. A zero value
	// selects the default of five seconds.
	HeartbeatTimeout time.Duration
	// HeartbeatMissLimit is the number of consecutive missed heartbeats that
	// mark a worker unhealthy. A zero value selects the default of three.
	HeartbeatMissLimit int
	// TaskTimeout bounds one request that carries no deadline of its own. A
	// zero value disables the task watchdog.
	TaskTimeout time.Duration
	// CancelGrace is the time a worker may take to drop a cancelled task
	// before the worker is terminated. A zero value selects the default of
	// two seconds.
	CancelGrace time.Duration
	// ShutdownTimeout is the time the worker may take to leave after the
	// shutdown command before it is killed. A zero value selects the default
	// of five seconds.
	ShutdownTimeout time.Duration
	// BackoffBase is the first restart delay. A zero value selects the
	// default of 500 milliseconds.
	BackoffBase time.Duration
	// BackoffMax caps the restart delay. A zero value selects the default of
	// 30 seconds.
	BackoffMax time.Duration
	// JitterFraction is the relative size of the random part of the restart
	// delay. A negative value selects the default of 0.2.
	JitterFraction float64
	// CircuitFailures is the number of failures in the circuit window that
	// open the circuit breaker. A zero value selects the default of three.
	CircuitFailures int
	// CircuitWindow is the window in which the failures are counted. A zero
	// value selects the default of 60 seconds.
	CircuitWindow time.Duration
	// CircuitOpen is the time the circuit breaker stays open. A zero value
	// selects the default of 30 seconds.
	CircuitOpen time.Duration
	// MaxPending is the number of requests that may wait for an answer at
	// the same time. A zero value selects the default of 64.
	MaxPending int
	// Clock is the time source of the supervisor. A nil value selects the
	// clock of the time package.
	Clock clock.Clock
	// Rand is the source of the jitter of the restart delay. A nil value
	// selects a seeded source that is not safe for concurrent use, so the
	// supervisor guards it.
	Rand *rand.Rand
	// Logger receives the structured logs of the supervisor. A nil value
	// discards them.
	Logger *slog.Logger
	// OnEvent receives the session events of the worker. It is called from
	// the goroutine that serves the worker and must not block.
	OnEvent func(protocol.Envelope)
}

// withDefaults returns a copy of o with the zero values replaced by the
// defaults of Voxkite-design/docs/WORKER.md.
func (o Options) withDefaults() Options {
	if o.StartupTimeout <= 0 {
		o.StartupTimeout = defaultStartupTimeout
	}
	if o.HeartbeatInterval <= 0 {
		o.HeartbeatInterval = defaultHeartbeatInterval
	}
	if o.HeartbeatTimeout <= 0 {
		o.HeartbeatTimeout = defaultHeartbeatTimeout
	}
	if o.HeartbeatMissLimit <= 0 {
		o.HeartbeatMissLimit = defaultHeartbeatMissLimit
	}
	if o.CancelGrace <= 0 {
		o.CancelGrace = defaultCancelGrace
	}
	if o.ShutdownTimeout <= 0 {
		o.ShutdownTimeout = defaultShutdownTimeout
	}
	if o.BackoffBase <= 0 {
		o.BackoffBase = defaultBackoffBase
	}
	if o.BackoffMax <= 0 {
		o.BackoffMax = defaultBackoffMax
	}
	if o.JitterFraction < 0 {
		o.JitterFraction = defaultJitterFraction
	}
	if o.CircuitFailures <= 0 {
		o.CircuitFailures = defaultCircuitFailures
	}
	if o.CircuitWindow <= 0 {
		o.CircuitWindow = defaultCircuitWindow
	}
	if o.CircuitOpen <= 0 {
		o.CircuitOpen = defaultCircuitOpen
	}
	if o.MaxPending <= 0 {
		o.MaxPending = defaultMaxPending
	}
	if o.Clock == nil {
		o.Clock = clock.New()
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return o
}

// validate reports whether the options are usable.
func (o Options) validate() error {
	if o.Spawner == nil {
		if o.Spec.Binary == "" {
			return speech.NewError(speech.CodeInvalidArgument,
				"worker: the binary of the worker must not be empty")
		}
		if !filepath.IsAbs(o.Spec.Binary) {
			return speech.NewError(speech.CodeInvalidArgument,
				"worker: the binary %q must be an absolute path", o.Spec.Binary)
		}
	}
	if o.TaskTimeout < 0 {
		return speech.NewError(speech.CodeInvalidArgument,
			"worker: the task timeout must not be negative")
	}
	return nil
}

// pipeConn joins the standard input and the standard output of a worker into
// the single stream that the framing connection expects.
//
// The parent process owns the pipes of the child, so the supervisor builds the
// transport of the standard input and the standard output here. The standard
// input and the standard output of the worker carry the frames, the standard
// error carries the log of the worker. See ADR 0001-L.
type pipeConn struct {
	r io.Reader
	w io.WriteCloser
	// closeOnce guards the closing of the pipes.
	closeOnce sync.Once
	// closeErr holds the error of the first close.
	closeErr error
}

// newPipeConn returns the supervisor side of the pipes of proc.
func newPipeConn(proc Process) *pipeConn {
	return &pipeConn{r: proc.Stdout(), w: proc.Stdin()}
}

// Read reads the frames of the standard output of the worker.
func (p *pipeConn) Read(b []byte) (int, error) { return p.r.Read(b) }

// Write writes the frames to the standard input of the worker.
func (p *pipeConn) Write(b []byte) (int, error) { return p.w.Write(b) }

// Close closes the pipes of the worker.
//
// It is idempotent. Closing the standard output ends the reader of the
// connection, so a reader that waits for a frame never outlives the worker.
func (p *pipeConn) Close() error {
	p.closeOnce.Do(func() {
		// exec.Cmd.Wait also closes both parent pipes. Classify each close
		// independently so an already-closed pipe cannot hide the other's error.
		if err := p.w.Close(); !errors.Is(err, os.ErrClosed) {
			p.closeErr = err
		}
		if closer, ok := p.r.(io.Closer); ok {
			if err := closer.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
				p.closeErr = errors.Join(p.closeErr, err)
			}
		}
	})
	return p.closeErr
}

// randomNonce returns a random hexadecimal nonce of the handshake.
func randomNonce() (string, error) {
	buf := make([]byte, 16)
	if _, err := crand.Read(buf); err != nil {
		return "", speech.WrapError(speech.CodeInternal, err,
			"worker: cannot generate a handshake nonce")
	}
	return hex.EncodeToString(buf), nil
}

// inbound is one frame of the worker or the error that ended the stream.
type inbound struct {
	// frame holds the frame that was read.
	frame ipc.Frame
	// err holds the error that ended the stream.
	err error
}

// pendingResult is the outcome of one pending request.
type pendingResult struct {
	// env holds the reply of the worker.
	env protocol.Envelope
	// err holds the error that ended the request.
	err error
}

// pendingRequest is one request that waits for the answer of the worker.
type pendingRequest struct {
	// requestID is the request id of the request.
	requestID string
	// sessionID is the session the request belongs to. It may be empty.
	sessionID string
	// reply carries the outcome of the request. It is buffered, so the
	// supervisor never blocks on a caller that gave up.
	reply chan pendingResult
	// timer is the task watchdog of the request. It is nil when the task
	// watchdog is disabled.
	timer clock.Timer
	// isCancel marks the request that asks the worker to drop a session.
	isCancel bool
}

// stop returns the timer of the request.
func (p *pendingRequest) stop() {
	if p.timer != nil {
		p.timer.Stop()
	}
}

// Supervisor owns the lifecycle of one worker process.
//
// The supervisor spawns the worker with an absolute path, keeps the framed
// connection to it, watches it with a startup, a heartbeat and a task
// watchdog, restarts it with an exponential backoff and a circuit breaker and
// shuts it down without leaking a goroutine, a file descriptor or a zombie
// process.
//
// A request that is lost with its worker fails with WORKER_LOST. The
// supervisor never replays audio. See Voxkite-design/docs/WORKER.md.
type Supervisor struct {
	opts  Options
	clock clock.Clock
	log   *slog.Logger

	logMu      sync.Mutex
	logActive  bool
	logPending *workerLogBatch

	// randMu guards rand, because a *rand.Rand is not safe for concurrent
	// use.
	randMu sync.Mutex
	rand   *rand.Rand

	// reqMu guards reqSeq.
	reqMu  sync.Mutex
	reqSeq uint64

	// mu guards the fields below.
	mu sync.Mutex
	// state is the state of the supervisor.
	state State
	// generation is the generation of the running worker. It grows with
	// every start and fences the events of an older worker.
	generation uint64
	// proc is the running worker process.
	proc Process
	// conn is the framing connection to the worker.
	conn *ipc.Conn
	// handover is the handover of the connection of the running worker. It
	// is nil while no worker is running.
	handover *workerHandover
	// pending holds the requests that wait for an answer.
	pending map[string]*pendingRequest
	// cancelled holds the sessions whose work was dropped on request.
	cancelled map[string]bool
	// failures holds the times of the recent failures of the worker.
	failures []time.Time
	// stopping records that the supervisor is shutting down.
	stopping bool
	// readySent records that the result of the first start was reported.
	readySent bool
	// handshakeDone records that a worker answered the handshake.
	handshakeDone bool
	// started records that Start was called.
	started bool
	// cleanupErr is written by run and published by closing done.
	cleanupErr error

	// ctx is the lifetime of the supervisor.
	ctx context.Context
	// cancel ends the lifetime of the supervisor.
	cancel context.CancelFunc
	// done is closed when the run loop of the supervisor has ended.
	done chan struct{}
	// wg counts the goroutines of the supervisor.
	wg sync.WaitGroup

	// cancelSignal tells the serving goroutine that a cancel waits for an
	// answer of the worker.
	cancelSignal chan struct{}
	// cancelDone tells the serving goroutine that the worker answered a
	// cancel.
	cancelDone chan struct{}
	// pongs counts the heartbeats the running worker answered.
	pongs atomic.Int64
}

// negotiatedAdmissions associates an owned connection with its negotiated generation.
var negotiatedAdmissions sync.Map
var negotiatedRewrites sync.Map
var negotiatedEmbeddings sync.Map

// workerHandover coordinates one transfer for one worker generation.
type workerHandover struct {
	// signal closes when Conn claims the transfer. It publishes requestID.
	signal    chan struct{}
	requestID string
	// result reports the outcome of the transfer to its sole claimant.
	result chan error
	// readerDone publishes readerErr after the IPC reader returns. A nil
	// readerErr means the reader consumed the matching wake-up pong.
	readerDone chan struct{}
	readerErr  error
	client     chan *Client
	admission  bool
}

func (h *workerHandover) requested() bool {
	select {
	case <-h.signal:
		return true
	default:
		return false
	}
}

// New creates a supervisor for opts.
//
// The options are checked and the zero values are replaced by the defaults of
// Voxkite-design/docs/WORKER.md. The supervisor is not started, use Start for that.
func New(opts Options) (*Supervisor, error) {
	opts = opts.withDefaults()
	if err := opts.validate(); err != nil {
		return nil, err
	}
	if opts.Spawner == nil {
		opts.Spawner = execSpawner{}
	}
	if opts.Rand == nil {
		opts.Rand = rand.New(rand.NewSource(time.Now().UnixNano()))
	}
	return &Supervisor{
		opts:         opts,
		clock:        opts.Clock,
		log:          opts.Logger,
		rand:         opts.Rand,
		pending:      make(map[string]*pendingRequest),
		cancelled:    make(map[string]bool),
		done:         make(chan struct{}),
		cancelSignal: make(chan struct{}, 1),
		cancelDone:   make(chan struct{}, 1),
	}, nil
}

// State returns the state of the supervisor.
func (s *Supervisor) State() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

// Generation returns the generation of the running worker.
//
// The generation grows with every start of a worker. An event of an older
// generation is stale and is dropped.
func (s *Supervisor) Generation() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.generation
}

// NewRequestID returns a request id that is unique inside the supervisor.
//
// The caller sets it on the envelope of a command, so it can match the reply
// of the worker and cancel the request later.
func (s *Supervisor) NewRequestID() string {
	s.reqMu.Lock()
	defer s.reqMu.Unlock()
	s.reqSeq++
	return fmt.Sprintf("req-%d", s.reqSeq)
}

// Conn returns the framed connection to the running worker and its
// generation.
//
// The call hands the connection over to the caller: the supervisor stops
// reading the frames of the worker, so the caller is the only reader of the
// connection and no frame is read twice. The supervisor keeps the process of
// the worker and starts it again when it dies, so the connection of an older
// worker dies with it and the caller learns that the worker was lost.
//
// The supervisor answers with an error and with no connection when no worker
// is running, when the supervisor stopped and when the connection of the
// worker is gone.
//
// The owner of the connection closes it. The supervisor closes it when the
// worker dies, so a caller must not close it while the supervisor still uses
// it. Only one caller can claim a generation. If the transfer fails, the
// supervisor retires that worker and starts a replacement.
func (s *Supervisor) Conn() (*ipc.Conn, uint64, error) {
	s.mu.Lock()
	generation, conn, err := s.readyLocked()
	if err != nil {
		s.mu.Unlock()
		return nil, 0, err
	}
	handover := s.handover
	handover.requestID = s.NewRequestID()
	close(handover.signal)
	s.mu.Unlock()

	select {
	case err, ok := <-handover.result:
		if !ok {
			return nil, 0, speech.NewError(speech.CodeUnavailable,
				"worker: the worker stopped before the handover")
		}
		if err != nil {
			return nil, 0, err
		}
		return conn, generation, nil
	case <-s.ctx.Done():
		return nil, 0, speech.NewError(speech.CodeUnavailable,
			"worker: the supervisor stopped during the handover")
	}
}

// handOver wakes the blocked reader with a ping after serveLoop stops sending
// heartbeats. Only the pong for this request and generation ends the reader
// successfully. The caller can start reading once readerDone is closed.
func (s *Supervisor) handOver(conn *ipc.Conn, generation uint64, handover *workerHandover) error {
	env, err := protocol.NewEnvelope(protocol.CmdPing, nil)
	if err != nil {
		return speech.WrapError(speech.CodeInternal, err,
			"worker: cannot build the ping of the handover")
	}
	env.RequestID = handover.requestID
	env.Generation = generation
	if err := conn.SendJSON(env); err != nil {
		return speech.WrapError(speech.CodeUnavailable, err,
			"worker: cannot queue the ping of the handover")
	}

	timer := s.clock.NewTimer(s.opts.StartupTimeout)
	defer timer.Stop()
	select {
	case <-handover.readerDone:
		if handover.readerErr != nil {
			return speech.WrapError(speech.CodeUnavailable, handover.readerErr,
				"worker: the reader stopped during the handover")
		}
	case <-conn.Done():
		return speech.NewError(speech.CodeUnavailable,
			"worker: the writer stopped during the handover")
	case <-s.ctx.Done():
		return speech.NewError(speech.CodeUnavailable,
			"worker: the supervisor stopped during the handover")
	case <-timer.C():
		return speech.NewError(speech.CodeDeadlineExceeded,
			"worker: the worker did not answer the ping of the handover in %s",
			s.opts.StartupTimeout)
	}

	// Reader and writer completion can race. Decide whether the transfer
	// succeeded here so a failed transfer always goes through termination.
	if s.isStopping() {
		return speech.NewError(speech.CodeUnavailable,
			"worker: the supervisor stopped during the handover")
	}
	select {
	case <-conn.Done():
		return speech.NewError(speech.CodeUnavailable,
			"worker: the writer stopped during the handover")
	default:
		return nil
	}
}

// HeartbeatsAnswered returns the number of heartbeats the running worker
// answered.
//
// The counter starts at zero for every worker, so a caller can measure the
// liveness of the worker that is running now.
func (s *Supervisor) HeartbeatsAnswered() uint64 {
	return uint64(s.pongs.Load())
}

// Done is closed when the supervisor has stopped.
func (s *Supervisor) Done() <-chan struct{} { return s.done }

// Wait waits until the supervisor has stopped.
func (s *Supervisor) Wait(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-s.done:
		return s.cleanupErr
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Start starts the supervisor and waits for the first worker.
//
// It returns when the worker answered the handshake, or when the first start
// attempt failed. A worker that dies later is restarted by the supervisor
// with an exponential backoff, so a failure of the worker never takes the
// application down.
func (s *Supervisor) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	if s.started {
		s.mu.Unlock()
		return speech.NewError(speech.CodeInvalidArgument,
			"worker: the supervisor was already started")
	}
	s.started = true
	s.state = StateStarting
	s.ctx, s.cancel = context.WithCancel(context.Background())
	s.mu.Unlock()

	ready := make(chan error, 1)
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.run(ready)
	}()

	select {
	case err := <-ready:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// run keeps one worker alive.
//
// It starts a worker, serves it and restarts it with a backoff when it dies.
// The first start attempt reports its result to ready: a failure ends the
// supervisor, a success hands it over to the caller.
func (s *Supervisor) run(ready chan<- error) {
	defer close(s.done)
	attempt := 0
	for {
		err := s.serve(ready)
		if errors.Is(err, errManagedOwnerCleanup) {
			s.cleanupErr = speech.WrapError(speech.CodeUnavailable, errManagedOwnerCleanup, "worker: managed owner cleanup could not be confirmed")
			s.logError("worker: managed owner cleanup could not be confirmed, stopping supervisor", s.cleanupErr)
			s.setState(StateStopped)
			return
		}
		if s.isStopping() {
			s.setState(StateStopped)
			return
		}
		if !s.workerAnswered() {
			// The first start attempt failed. The caller of Start knows
			// the reason, so the supervisor stops instead of retrying
			// a worker that never answered.
			s.logError("worker: the worker did not start", err)
			s.setState(StateStopped)
			return
		}
		attempt++
		delay, circuitOpen := s.failureDelay(attempt)
		if circuitOpen {
			s.log.Warn("worker: the circuit breaker is open", "attempt", attempt)
			if !s.sleepFor(StateCircuitOpen, s.opts.CircuitOpen) {
				s.setState(StateStopped)
				return
			}
			s.resetFailures()
			attempt = 0
		} else {
			s.log.Warn("worker: restarting the worker", "attempt", attempt, "delay", delay)
			if !s.sleepFor(StateBackoff, delay) {
				s.setState(StateStopped)
				return
			}
		}
		if s.isStopping() {
			s.setState(StateStopped)
			return
		}
		s.setState(StateStarting)
	}
}

// serve runs one lifetime of a worker.
//
// It spawns the worker, performs the handshake and serves the worker until
// the worker dies, the heartbeat fails or the supervisor stops.
func (s *Supervisor) serve(ready chan<- error) (result error) {
	proc, err := s.opts.Spawner.Spawn(s.ctx, s.opts.Spec)
	if err != nil {
		err = speech.WrapError(speech.CodeUnavailable, err,
			"worker: cannot start the worker")
		s.logError("worker: cannot start the worker", err)
		s.signalReady(ready, err)
		return err
	}

	// Only the default process has a streaming sink. Older process adapters keep
	// retirement-only diagnostics.
	if p, ok := proc.(*execProcess); ok {
		p.stderr.enableLive(func(t adaptiveTransition) bool {
			return s.queueWorkerLog(&workerLogBatch{transitions: []adaptiveTransition{t}})
		})
	}
	conn := ipc.NewConn(newPipeConn(proc), defaultControlQueue)
	handover := &workerHandover{
		signal:     make(chan struct{}),
		result:     make(chan error, 1),
		readerDone: make(chan struct{}),
		client:     make(chan *Client, 1),
	}
	defer close(handover.result)
	s.mu.Lock()
	s.generation++
	generation := s.generation
	s.proc = proc
	s.conn = conn
	s.handover = handover
	s.mu.Unlock()
	s.pongs.Store(0)
	defer func() {
		negotiatedAdmissions.Delete(conn)
		negotiatedRewrites.Delete(conn)
		negotiatedEmbeddings.Delete(conn)
		s.mu.Lock()
		s.proc = nil
		s.conn = nil
		s.handover = nil
		s.mu.Unlock()
	}()
	// exec.Cmd.Wait drains stderr on both the termination and watch paths.
	defer s.reportWorkerLog(proc)
	var waitCleanup func() error
	if tracked, ok := proc.(interface{ managedOwnerCleanupWaiter() func() error }); ok {
		waitCleanup = tracked.managedOwnerCleanupWaiter()
	}
	if waitCleanup != nil {
		defer func() {
			s.mu.Lock()
			if s.state == StateReady && !s.stopping {
				s.state = StateStarting
			}
			s.mu.Unlock()
			if err := waitCleanup(); err != nil {
				result = errors.Join(result, errManagedOwnerCleanup)
			}
		}()
	}

	serveCtx, cancelServe := context.WithCancel(s.ctx)
	defer cancelServe()

	// The heartbeat starts when the worker is spawned, so a caller that
	// waits for the worker can move the clock without losing a heartbeat.
	heartbeat := s.clock.NewTimer(s.opts.HeartbeatInterval)
	defer heartbeat.Stop()

	frames := make(chan inbound, frameQueue)
	go func() {
		defer close(handover.readerDone)
		handover.readerErr = s.readFrames(serveCtx, conn, frames, generation, handover)
	}()

	if err := s.handshake(conn, frames, generation); err != nil {
		s.signalReady(ready, err)
		cancelServe()
		s.terminateWorker(proc, conn, handover.readerDone)
		return err
	}
	s.mu.Lock()
	s.handshakeDone = true
	if !s.stopping {
		s.state = StateReady
	}
	s.mu.Unlock()
	s.signalReady(ready, nil)

	err = s.serveLoop(conn, frames, generation, proc, heartbeat, handover)
	if err == nil {
		err = s.handOver(conn, generation, handover)
		if err == nil {
			s.failPending(speech.NewError(speech.CodeWorkerLost,
				"worker: the connection of the worker was handed over"))
			handover.result <- nil
			s.watchWorker(proc, conn, generation, handover)
			if err := conn.Close(); err != nil {
				s.logError("worker: cannot close the connection", err)
			}
			return nil
		}
		s.logError("worker: cannot hand over the connection", err)
		handover.result <- err
	}

	cancelServe()
	s.terminateWorker(proc, conn, handover.readerDone)
	s.failPending(speech.NewError(speech.CodeWorkerLost,
		"worker: the worker was lost before the request was answered"))
	return err
}

// watchWorker waits for the worker to leave.
//
// The supervisor does not read frames after handover. A service Client
// reports matching pongs and connection loss. The supervisor owns process
// retirement and reaping.
func (s *Supervisor) watchWorker(proc Process, conn *ipc.Conn, generation uint64, handover *workerHandover) {
	if proc == nil {
		return
	}
	exited := make(chan error, 1)
	go func() { exited <- proc.Wait() }()
	var client *Client
	var clientDone <-chan struct{}
	var ack <-chan struct{}
	var sent <-chan error
	var timer clock.Timer
	var timerC <-chan time.Time
	var writeTimer clock.Timer
	var writeC <-chan time.Time
	earlyAck := false
	waiting := false
	misses := 0
	defer func() {
		if timer != nil {
			timer.Stop()
		}
		if writeTimer != nil {
			writeTimer.Stop()
		}
	}()
	for {
		select {
		case err := <-exited:
			if err != nil {
				s.logError("worker: the worker left with an error", err)
			}
			return
		case <-s.ctx.Done():
			s.killProcess(proc)
			if err := <-exited; err != nil {
				s.logError("worker: the worker left with an error", err)
			}
			return
		case client = <-handover.client:
			clientDone = client.Done()
			client.mu.Lock()
			client.heartbeatAck = make(chan struct{}, 1)
			ack = client.heartbeatAck
			client.mu.Unlock()
			timer = s.clock.NewTimer(s.opts.HeartbeatInterval)
			timerC = timer.C()
		case <-clientDone:
			s.killProcess(proc)
			if err := <-exited; err != nil {
				s.logError("worker: the worker left with an error", err)
			}
			return
		case <-conn.Done():
			s.killProcess(proc)
			if err := <-exited; err != nil {
				s.logError("worker: the worker left with an error", err)
			}
			return
		case <-ack:
			if waiting && sent != nil {
				earlyAck = true
			} else if waiting {
				waiting = false
				misses = 0
				s.pongs.Add(1)
				timer.Reset(s.opts.HeartbeatInterval)
				timerC = timer.C()
			}
		case err := <-sent:
			sent = nil
			writeTimer.Stop()
			writeC = nil
			if err != nil {
				s.logError("worker: heartbeat write failed", err)
				s.killProcess(proc)
				if err := <-exited; err != nil {
					s.logError("worker: the worker left with an error", err)
				}
				return
			}
			if earlyAck {
				earlyAck = false
				waiting = false
				misses = 0
				s.pongs.Add(1)
				timer.Reset(s.opts.HeartbeatInterval)
				timerC = timer.C()
			} else if waiting {
				timer.Reset(s.opts.HeartbeatTimeout)
				timerC = timer.C()
			}
		case <-writeC:
			// A completed write wins over a simultaneously ready deadline.
			select {
			case err := <-sent:
				sent = nil
				writeC = nil
				if err != nil {
					s.logError("worker: heartbeat write failed", err)
					s.killProcess(proc)
					<-exited
					return
				}
				if earlyAck {
					earlyAck = false
					waiting = false
					misses = 0
					s.pongs.Add(1)
					timer.Reset(s.opts.HeartbeatInterval)
				} else {
					timer.Reset(s.opts.HeartbeatTimeout)
				}
				timerC = timer.C()
				continue
			default:
			}
			s.log.Warn("worker: heartbeat write deadline exceeded")
			s.killProcess(proc)
			if err := <-exited; err != nil {
				s.logError("worker: the worker left with an error", err)
			}
			return
		case <-timerC:
			if waiting {
				misses++
				if misses >= s.opts.HeartbeatMissLimit {
					s.killProcess(proc)
					if err := <-exited; err != nil {
						s.logError("worker: the worker left with an error", err)
					}
					return
				}
			}
			env, err := protocol.NewEnvelope(protocol.CmdPing, nil)
			if err == nil {
				env.RequestID = s.NewRequestID()
				env.Generation = generation
				client.mu.Lock()
				select {
				case <-client.heartbeatAck:
				default:
				}
				client.heartbeatID, client.heartbeatGeneration = env.RequestID, generation
				client.mu.Unlock()
				sent, err = conn.SendHeartbeat(env)
			}
			if speech.CodeOf(err) == speech.CodeBackpressure {
				// A full data queue only reports local contention. There is
				// no outstanding probe until one can be queued.
				client.mu.Lock()
				client.heartbeatID = ""
				client.mu.Unlock()
				waiting = false
				timer.Reset(s.opts.HeartbeatInterval)
				continue
			}
			if err != nil {
				s.logError("worker: cannot send heartbeat", err)
				s.killProcess(proc)
				if err := <-exited; err != nil {
					s.logError("worker: the worker left with an error", err)
				}
				return
			}
			waiting = true
			earlyAck = false
			writeTimer = s.clock.NewTimer(s.opts.HeartbeatTimeout)
			writeC = writeTimer.C()
			timerC = nil
		}
	}
}

// terminateWorker closes the connection of a worker and reaps the process.
//
// The process is killed and waited for, so it never stays a zombie.
func (s *Supervisor) terminateWorker(proc Process, conn *ipc.Conn, readerDone <-chan struct{}) {
	// Terminating the process unblocks reads and writes on its pipe ends.
	s.killProcess(proc)
	if err := conn.Close(); err != nil {
		s.logError("worker: cannot close the connection", err)
	}
	if err := proc.Wait(); err != nil {
		s.logError("worker: the worker left with an error", err)
	}
	<-readerDone
}

// workerLogBatch contains only bounded, validated retirement diagnostics.
type workerLogBatch struct {
	closeErr                    error
	dropped                     int64
	transitions                 []adaptiveTransition
	unknown, excess, congestion int
}

// reportWorkerLog snapshots and validates diagnostics before queuing them.
// At most one batch waits behind the single logger goroutine; further batches
// are dropped when a handler cannot keep up.
func (s *Supervisor) reportWorkerLog(proc Process) {
	holder, ok := proc.(workerLog)
	if !ok {
		return
	}
	sink := holder.workerStderr()
	if sink == nil {
		return
	}
	batch := &workerLogBatch{closeErr: sink.Close(), dropped: sink.Dropped()}
	if live, unknown, excess, congestion := sink.liveSummary(); live {
		batch.unknown, batch.excess, batch.congestion = unknown, excess, congestion
	} else {
		batch.parseText(sink.String())
	}
	if batch.closeErr == nil && batch.dropped == 0 && len(batch.transitions) == 0 && batch.unknown == 0 && batch.excess == 0 && batch.congestion == 0 {
		return
	}
	s.queueWorkerLog(batch)
}

// queueWorkerLog never waits for the handler. A full waiting slot drops the
// incoming batch; streaming transitions count these drops for retirement.
func (s *Supervisor) queueWorkerLog(batch *workerLogBatch) bool {
	s.logMu.Lock()
	if s.logActive {
		if s.logPending == nil {
			s.logPending = batch
			s.logMu.Unlock()
			return true
		}
		s.logMu.Unlock()
		return false
	}
	s.logActive = true
	s.logMu.Unlock()
	go s.emitWorkerLogs(batch)
	return true
}

func (batch *workerLogBatch) parseText(text string) {
	const transitionLimit = 128
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		transition, ok := parseAdaptiveTransition(line)
		if !ok {
			batch.unknown++
			continue
		}
		if len(batch.transitions) >= transitionLimit {
			batch.excess++
			continue
		}
		batch.transitions = append(batch.transitions, transition)
	}
}

// reportWorkerLogText is also used to verify diagnostic filtering independently.
func (s *Supervisor) reportWorkerLogText(text string) {
	batch := &workerLogBatch{}
	batch.parseText(text)
	s.emitWorkerLogBatch(batch)
}

func (s *Supervisor) emitWorkerLogs(batch *workerLogBatch) {
	for {
		s.emitWorkerLogBatch(batch)
		s.logMu.Lock()
		batch = s.logPending
		s.logPending = nil
		if batch == nil {
			s.logActive = false
			s.logMu.Unlock()
			return
		}
		s.logMu.Unlock()
	}
}

func (s *Supervisor) emitWorkerLogBatch(batch *workerLogBatch) {
	if batch.closeErr != nil {
		s.logError("worker: cannot close the log of the worker", batch.closeErr)
	}
	if batch.dropped > 0 {
		s.log.Warn("worker: the log of the worker was truncated", "dropped_bytes", batch.dropped)
	}
	for _, transition := range batch.transitions {
		s.log.Info(adaptiveTransitionMessage, "from", transition.from, "to", transition.to, "reason", transition.reason)
	}
	if batch.unknown > 0 || batch.excess > 0 || batch.congestion > 0 {
		if batch.congestion > 0 {
			s.log.Debug("worker: log lines omitted", "unknown_lines", batch.unknown, "excess_transitions", batch.excess, "congestion_transitions", batch.congestion)
		} else {
			s.log.Debug("worker: log lines omitted", "unknown_lines", batch.unknown, "excess_transitions", batch.excess)
		}
	}
}

// logError writes a failure to the structured log.
//
// Only the code of the typed error of the contract is written. The raw error
// string may carry a path of the host or a credential, so it never reaches
// the log.
func (s *Supervisor) logError(msg string, err error) {
	s.log.Warn(msg, "code", string(speech.CodeOf(err)))
}

// readFrames forwards frames to the serving loop. During a handover it
// reads through the matching pong and then relinquishes the connection.
func (s *Supervisor) readFrames(ctx context.Context, conn *ipc.Conn, out chan<- inbound, generation uint64, handover *workerHandover) error {
	for {
		frame, err := conn.ReadFrame()
		if err != nil {
			select {
			case out <- inbound{err: err}:
			case <-ctx.Done():
			case <-handover.signal:
			}
			return err
		}
		if handover.requested() {
			env, err := ipc.DecodeJSON(frame)
			if err != nil {
				return err
			}
			if env.Type == protocol.CmdPong && env.RequestID == handover.requestID && env.Generation == generation {
				return nil
			}
			continue
		}
		select {
		case out <- inbound{frame: frame}:
		case <-handover.signal:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// signalReady reports the result of the first start attempt exactly once.
func (s *Supervisor) signalReady(ready chan<- error, err error) {
	s.mu.Lock()
	if s.readySent {
		s.mu.Unlock()
		return
	}
	s.readySent = true
	s.mu.Unlock()
	ready <- err
}

// workerAnswered reports whether a worker answered the handshake.
//
// The supervisor stops when the first worker never answered, and it restarts
// a worker that dies later.
func (s *Supervisor) workerAnswered() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.handshakeDone
}

// isStopping reports whether the supervisor is shutting down.
func (s *Supervisor) isStopping() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stopping
}

// setState records the state of the supervisor.
func (s *Supervisor) setState(state State) {
	s.mu.Lock()
	s.state = state
	s.mu.Unlock()
}

// sleepFor waits for d in the given state and reports whether the wait ended
// normally.
//
// The timer is created before the state is published, so a caller that waits
// for the state can move the clock without losing the wait.
func (s *Supervisor) sleepFor(state State, d time.Duration) bool {
	if s.ctx.Err() != nil {
		return false
	}
	timer := s.clock.NewTimer(d)
	s.setState(state)
	defer timer.Stop()
	select {
	case <-timer.C():
		return true
	case <-s.ctx.Done():
		return false
	}
}

// failureDelay records the failure of the worker and returns the restart
// delay.
//
// The second result reports whether the circuit breaker is open: three
// failures inside the circuit window open it.
func (s *Supervisor) failureDelay(attempt int) (time.Duration, bool) {
	now := s.clock.Now()
	cutoff := now.Add(-s.opts.CircuitWindow)

	s.mu.Lock()
	s.failures = append(s.failures, now)
	kept := s.failures[:0]
	for _, t := range s.failures {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	s.failures = kept
	open := len(s.failures) >= s.opts.CircuitFailures
	s.mu.Unlock()

	if open {
		return 0, true
	}
	return s.backoffDelay(attempt), false
}

// resetFailures forgets the failures of the worker.
func (s *Supervisor) resetFailures() {
	s.mu.Lock()
	s.failures = nil
	s.mu.Unlock()
}

// backoffDelay returns the restart delay of the attempt.
//
// The delay grows exponentially from the base delay and is capped by the
// maximum delay. The jitter keeps many supervisors from restarting a worker
// at the same time.
func (s *Supervisor) backoffDelay(attempt int) time.Duration {
	delay := s.opts.BackoffBase
	for i := 1; i < attempt; i++ {
		delay *= 2
		if delay >= s.opts.BackoffMax {
			return s.jitter(s.opts.BackoffMax)
		}
	}
	return s.jitter(delay)
}

// jitter adds the random part of the restart delay.
func (s *Supervisor) jitter(delay time.Duration) time.Duration {
	if s.opts.JitterFraction <= 0 {
		return delay
	}
	s.randMu.Lock()
	factor := s.rand.Float64()*2 - 1
	s.randMu.Unlock()
	return time.Duration(float64(delay) * (1 + s.opts.JitterFraction*factor))
}

// handshake performs the hello and hello_ack exchange of a worker.
//
// The worker has the startup timeout to answer. A worker that answers with a
// different protocol major is refused.
func (s *Supervisor) handshake(conn *ipc.Conn, frames <-chan inbound, generation uint64) error {
	nonce, err := randomNonce()
	if err != nil {
		return err
	}
	env, err := protocol.NewEnvelope(protocol.CmdHello, protocol.HelloPayload{
		ProtocolMajor: protocol.Version,
		ProtocolMinor: 0,
		Nonce:         nonce,
		Transport:     "stdio",
		Capabilities:  []string{protocol.AudioAdmission, protocol.CmdTextRewrite, protocol.EmbeddingV1},
	})
	if err != nil {
		return err
	}
	env.RequestID = s.NewRequestID()
	env.Generation = generation

	timer := s.clock.NewTimer(s.opts.StartupTimeout)
	defer timer.Stop()

	if err := conn.SendJSON(env); err != nil {
		return speech.WrapError(speech.CodeUnavailable, err,
			"worker: cannot send the hello")
	}

	for {
		select {
		case <-s.ctx.Done():
			return speech.NewError(speech.CodeCanceled,
				"worker: the supervisor stopped during the handshake")
		case <-timer.C():
			return speech.NewError(speech.CodeDeadlineExceeded,
				"worker: the worker did not answer the hello in %s", s.opts.StartupTimeout)
		case in := <-frames:
			if in.err != nil {
				return frameError(in.err,
					"worker: the connection failed during the handshake")
			}
			reply, err := ipc.DecodeJSON(in.frame)
			if err != nil {
				return frameError(err, "worker: the worker sent an illegal frame")
			}
			if reply.RequestID != env.RequestID || (reply.Generation != 0 && reply.Generation != generation) {
				continue
			}
			if reply.Type == protocol.TypeError {
				return replyError(reply)
			}
			if reply.Type != protocol.CmdHelloAck {
				continue
			}
			var payload protocol.HelloAckPayload
			if err := reply.DecodePayload(&payload); err != nil {
				return speech.WrapError(speech.CodeInvalidArgument, err,
					"worker: the hello_ack of the worker is malformed")
			}
			if payload.ProtocolMajor != protocol.Version {
				return speech.NewError(speech.CodeUnsupported,
					"worker: the worker speaks the protocol major %d, want %d",
					payload.ProtocolMajor, protocol.Version)
			}
			// Legacy peers may omit generation. They can start, but their
			// acknowledgement cannot enable generation-bound extensions.
			if reply.Generation == 0 {
				return nil
			}
			s.mu.Lock()
			if s.handover != nil && s.generation == generation {
				for _, cap := range payload.Capabilities {
					if cap == protocol.AudioAdmission {
						s.handover.admission = true
					}
				}
			}
			admission := s.handover != nil && s.handover.admission && s.generation == generation
			s.mu.Unlock()
			if admission {
				negotiatedAdmissions.Store(conn, generation)
			}
			for _, capability := range payload.Capabilities {
				if capability == protocol.CmdTextRewrite {
					negotiatedRewrites.Store(conn, generation)
				}
				if capability == protocol.EmbeddingV1 {
					negotiatedEmbeddings.Store(conn, generation)
				}
			}
			return nil
		}
	}
}

// serveLoop serves the worker until it dies.
//
// The loop answers the heartbeat, routes the replies to the pending requests,
// forwards the session events and watches the cancel grace.
//
// A nil result tells serve to wake the IPC reader and finish the handover.
func (s *Supervisor) serveLoop(conn *ipc.Conn, frames <-chan inbound, generation uint64, proc Process, heartbeat clock.Timer, handover *workerHandover) error {
	grace := s.clock.NewTimer(s.opts.CancelGrace)
	grace.Stop()

	var heartbeatC <-chan time.Time = heartbeat.C()
	var graceC <-chan time.Time

	misses := 0
	pingSeq := 0
	pingRequest := ""
	var sent <-chan error
	var sentAt time.Time
	var writeTimer clock.Timer
	var writeC <-chan time.Time
	earlyPong := false
	defer func() {
		if writeTimer != nil {
			writeTimer.Stop()
		}
	}()
	pingSent := false

	for {
		select {
		case <-s.ctx.Done():
			return speech.NewError(speech.CodeCanceled,
				"worker: the supervisor stopped")
		case <-handover.signal:
			return nil
		case <-heartbeatC:
			now := s.clock.Now()
			heartbeat.Reset(s.opts.HeartbeatInterval)
			if sent != nil {
				continue
			}
			if pingSent && now.Sub(sentAt) < s.opts.HeartbeatTimeout {
				continue
			}
			if pingSent {
				misses++
				s.log.Warn("worker: the worker missed a heartbeat", "misses", misses)
				if misses >= s.opts.HeartbeatMissLimit {
					s.killProcess(proc)
					return speech.NewError(speech.CodeUnavailable,
						"worker: the worker missed %d heartbeats", misses)
				}
			}
			pingSeq++
			pingRequest = fmt.Sprintf("hb-%d", pingSeq)
			env, err := protocol.NewEnvelope(protocol.CmdPing, nil)
			if err != nil {
				return err
			}
			env.RequestID = pingRequest
			env.Generation = generation
			sent, err = conn.SendHeartbeat(env)
			if speech.CodeOf(err) == speech.CodeBackpressure {
				pingSent = false
				continue
			}
			if err != nil {
				return speech.WrapError(speech.CodeUnavailable, err,
					"worker: cannot send the heartbeat")
			}
			pingSent = false
			earlyPong = false
			writeTimer = s.clock.NewTimer(s.opts.HeartbeatTimeout)
			writeC = writeTimer.C()
		case err := <-sent:
			sent = nil
			writeTimer.Stop()
			writeC = nil
			if err != nil {
				return speech.WrapError(speech.CodeUnavailable, err, "worker: cannot write the heartbeat")
			}
			pingSent = !earlyPong
			if earlyPong {
				misses = 0
				s.pongs.Add(1)
				earlyPong = false
			}
			sentAt = s.clock.Now()
		case <-writeC:
			select {
			case err := <-sent:
				sent = nil
				writeC = nil
				if err != nil {
					return speech.WrapError(speech.CodeUnavailable, err, "worker: cannot write the heartbeat")
				}
				pingSent = !earlyPong
				if earlyPong {
					misses = 0
					s.pongs.Add(1)
					earlyPong = false
				}
				sentAt = s.clock.Now()
				continue
			default:
			}
			s.log.Warn("worker: heartbeat write deadline exceeded")
			return speech.NewError(speech.CodeUnavailable, "worker: heartbeat write deadline exceeded after %s", s.opts.HeartbeatTimeout)
		case <-s.cancelSignal:
			grace.Reset(s.opts.CancelGrace)
			graceC = grace.C()
		case <-s.cancelDone:
			grace.Stop()
			graceC = nil
		case <-graceC:
			graceC = nil
			s.killProcess(proc)
			return speech.NewError(speech.CodeUnavailable,
				"worker: the worker did not drop the cancelled task in %s",
				s.opts.CancelGrace)
		case in := <-frames:
			if in.err != nil {
				return speech.WrapError(speech.CodeUnavailable, in.err,
					"worker: the connection to the worker failed")
			}
			env, err := ipc.DecodeJSON(in.frame)
			if err != nil {
				return frameError(err, "worker: the worker sent an illegal frame")
			}
			if env.Type == protocol.CmdPong {
				if env.RequestID == pingRequest && env.Generation == generation {
					if sent != nil {
						earlyPong = true
					} else if pingSent {
						pingSent = false
						misses = 0
						s.pongs.Add(1)
					}
				}
				continue
			}
			s.handleEnvelope(env, generation)
		}
	}
}

// handleEnvelope routes one envelope of the worker.
//
// A reply ends a pending request, a session event is forwarded to the caller.
// An event of an older generation is stale and is dropped.
func (s *Supervisor) handleEnvelope(env protocol.Envelope, generation uint64) {
	if env.Type == protocol.TypeResponse || env.Type == protocol.TypeError {
		s.resolvePending(env)
		return
	}
	if env.Generation != generation {
		s.log.Debug("worker: dropped a stale event",
			"type", env.Type, "generation", env.Generation, "current", generation)
		return
	}
	if s.opts.OnEvent != nil {
		s.opts.OnEvent(env)
	}
}

// resolvePending ends the pending request of the reply.
//
// A reply without a pending request is dropped: the supervisor never resolves
// a request twice.
func (s *Supervisor) resolvePending(env protocol.Envelope) {
	s.mu.Lock()
	p, ok := s.pending[env.RequestID]
	if ok {
		delete(s.pending, env.RequestID)
	}
	s.mu.Unlock()
	if !ok {
		s.log.Debug("worker: dropped an unknown reply", "request_id", env.RequestID)
		return
	}
	p.stop()
	if p.isCancel {
		select {
		case s.cancelDone <- struct{}{}:
		default:
		}
	}
	p.reply <- pendingResult{env: env, err: replyError(env)}
}

// killProcess terminates the worker process, if it is still running.
func (s *Supervisor) killProcess(proc Process) {
	if proc == nil {
		return
	}
	// IPC completion and Wait can race. A process that has already exited
	// satisfies the kill request even if the supervisor has yet to see Wait.
	if err := proc.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		s.logError("worker: cannot kill the worker", err)
	}
}

// replyError maps an error reply of the worker to an error.
//
// A reply that is not an error reply yields no error.
func replyError(env protocol.Envelope) error {
	if env.Type != protocol.TypeError {
		return nil
	}
	var payload speech.ErrorPayload
	if err := env.DecodePayload(&payload); err != nil {
		return speech.WrapError(speech.CodeInternal, err,
			"worker: cannot decode the error reply")
	}
	if payload.Error.Message == "" {
		return speech.NewError(payload.Error.Code, "worker: the request failed")
	}
	return speech.NewError(payload.Error.Code, "%s", payload.Error.Message)
}

// frameError maps the error of a frame to the typed error of the contract.
//
// A frame that breaks the wire format keeps its own code, so the caller can
// tell a broken frame from a broken connection.
func frameError(err error, msg string) error {
	var typed *speech.Error
	if errors.As(err, &typed) {
		return speech.NewError(typed.Code, "%s", msg)
	}
	return speech.WrapError(speech.CodeUnavailable, err, "%s", msg)
}

// contextError maps a context error to the typed error of the contract.
func contextError(err error) error {
	switch {
	case errors.Is(err, context.Canceled):
		return speech.NewError(speech.CodeCanceled, "worker: the operation was canceled")
	case errors.Is(err, context.DeadlineExceeded):
		return speech.NewError(speech.CodeDeadlineExceeded, "worker: the operation timed out")
	default:
		return speech.WrapError(speech.CodeInternal, err, "worker: the operation failed")
	}
}

// ready returns the connection and the generation of the running worker.
func (s *Supervisor) ready() (uint64, *ipc.Conn, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readyLocked()
}

func (s *Supervisor) readyLocked() (uint64, *ipc.Conn, error) {
	if s.stopping || s.state != StateReady || s.conn == nil || s.handover == nil {
		return 0, nil, speech.NewError(speech.CodeUnavailable,
			"worker: the worker is not ready (state %s)", s.state)
	}
	if s.handover.requested() {
		return 0, nil, speech.NewError(speech.CodeUnavailable,
			"worker: the handover of this worker was already requested")
	}
	return s.generation, s.conn, nil
}

// Call sends env to the worker and waits for its reply.
//
// The envelope must carry a request id; use NewRequestID to build one. The
// call fails when the worker is not ready, when the pending map is full, when
// the task watchdog fires or when ctx ends. A reply that carries an error
// envelope is returned as an error.
func (s *Supervisor) Call(ctx context.Context, env protocol.Envelope) (protocol.Envelope, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if env.RequestID == "" {
		return protocol.Envelope{}, speech.NewError(speech.CodeInvalidArgument,
			"worker: the request must carry a request id")
	}
	generation, conn, err := s.ready()
	if err != nil {
		return protocol.Envelope{}, err
	}

	p := &pendingRequest{
		requestID: env.RequestID,
		sessionID: env.SessionID,
		reply:     make(chan pendingResult, 1),
	}
	if s.opts.TaskTimeout > 0 {
		p.timer = s.clock.NewTimer(s.opts.TaskTimeout)
	}

	s.mu.Lock()
	if len(s.pending) >= s.opts.MaxPending {
		s.mu.Unlock()
		p.stop()
		return protocol.Envelope{}, speech.NewError(speech.CodeResourceExhausted,
			"worker: %d requests are already pending", s.opts.MaxPending)
	}
	s.pending[env.RequestID] = p
	s.mu.Unlock()

	env.Generation = generation
	if err := conn.SendJSON(env); err != nil {
		s.dropPending(env.RequestID)
		return protocol.Envelope{}, err
	}

	var timeoutC <-chan time.Time
	if p.timer != nil {
		timeoutC = p.timer.C()
	}
	select {
	case result := <-p.reply:
		return result.env, result.err
	case <-timeoutC:
		s.dropPending(env.RequestID)
		s.requestCancel(env.SessionID)
		return protocol.Envelope{}, speech.NewError(speech.CodeDeadlineExceeded,
			"worker: the request %q exceeded the task timeout of %s",
			env.RequestID, s.opts.TaskTimeout)
	case <-ctx.Done():
		s.dropPending(env.RequestID)
		return protocol.Envelope{}, contextError(ctx.Err())
	}
}

// Cancel asks the worker to drop the work of a session.
//
// The worker has the cancel grace to answer. A worker that does not answer in
// time is terminated: the cancelled task fails with CANCELED and every other
// pending request fails with WORKER_LOST. The audio of the session is never
// replayed.
func (s *Supervisor) Cancel(ctx context.Context, sessionID string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if sessionID == "" {
		return speech.NewError(speech.CodeInvalidArgument,
			"worker: the cancel needs a session id")
	}
	generation, conn, err := s.ready()
	if err != nil {
		return err
	}

	p := &pendingRequest{
		requestID: s.NewRequestID(),
		sessionID: sessionID,
		reply:     make(chan pendingResult, 1),
		isCancel:  true,
	}
	s.mu.Lock()
	if len(s.pending) >= s.opts.MaxPending {
		s.mu.Unlock()
		return speech.NewError(speech.CodeResourceExhausted,
			"worker: %d requests are already pending", s.opts.MaxPending)
	}
	s.pending[p.requestID] = p
	s.mu.Unlock()

	env, err := protocol.NewEnvelope(protocol.CmdSessionCancel, nil)
	if err != nil {
		s.dropPending(p.requestID)
		return err
	}
	env.RequestID = p.requestID
	env.SessionID = sessionID
	env.Generation = generation
	if err := conn.SendJSON(env); err != nil {
		s.dropPending(p.requestID)
		return err
	}
	s.armCancel(sessionID)

	select {
	case result := <-p.reply:
		return result.err
	case <-ctx.Done():
		s.dropPending(p.requestID)
		return contextError(ctx.Err())
	}
}

// requestCancel asks the worker to drop the work of a session.
//
// The cancel grace starts, so a worker that ignores the cancel is
// terminated. It is used when the task watchdog fires.
func (s *Supervisor) requestCancel(sessionID string) {
	if sessionID == "" {
		return
	}
	generation, conn, err := s.ready()
	if err != nil {
		return
	}
	env, err := protocol.NewEnvelope(protocol.CmdSessionCancel, nil)
	if err != nil {
		return
	}
	env.RequestID = s.NewRequestID()
	env.SessionID = sessionID
	env.Generation = generation
	if err := conn.SendJSON(env); err != nil {
		s.logError("worker: cannot send the cancel command", err)
		return
	}
	s.armCancel(sessionID)
}

// armCancel marks the session as cancelled and starts the cancel grace.
func (s *Supervisor) armCancel(sessionID string) {
	if sessionID == "" {
		return
	}
	s.mu.Lock()
	s.cancelled[sessionID] = true
	s.mu.Unlock()
	select {
	case s.cancelSignal <- struct{}{}:
	default:
	}
}

// dropPending forgets a pending request without answering it.
func (s *Supervisor) dropPending(requestID string) {
	s.mu.Lock()
	p, ok := s.pending[requestID]
	if ok {
		delete(s.pending, requestID)
	}
	s.mu.Unlock()
	if ok {
		p.stop()
	}
}

// failPending ends every pending request.
//
// The requests of a cancelled session fail with CANCELED, the other requests
// fail with the cause. Every pending request is ended exactly once.
func (s *Supervisor) failPending(cause error) {
	s.mu.Lock()
	pending := s.pending
	s.pending = make(map[string]*pendingRequest)
	cancelled := s.cancelled
	s.cancelled = make(map[string]bool)
	s.mu.Unlock()

	for _, p := range pending {
		p.stop()
		err := cause
		if p.sessionID != "" && cancelled[p.sessionID] {
			err = speech.NewError(speech.CodeCanceled,
				"worker: the task of the session %q was cancelled", p.sessionID)
		}
		p.reply <- pendingResult{err: err}
	}
}

// Shutdown stops the supervisor.
//
// The supervisor stops the admission of new requests, asks the worker to stop
// and waits for the shutdown timeout. A worker that does not leave in time is
// killed and reaped. Every pending request fails.
func (s *Supervisor) Shutdown(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}

	s.mu.Lock()
	if !s.started {
		s.state = StateStopped
		s.mu.Unlock()
		return nil
	}
	alreadyStopping := s.stopping
	s.stopping = true
	s.state = StateStopping
	conn := s.conn
	generation := s.generation
	s.mu.Unlock()

	if !alreadyStopping && conn != nil {
		env, err := protocol.NewEnvelope(protocol.CmdShutdown, nil)
		if err == nil {
			env.RequestID = s.NewRequestID()
			env.Generation = generation
			if err := conn.SendJSON(env); err != nil {
				s.logError("worker: cannot send the shutdown command", err)
			}
		}
	}

	timer := s.clock.NewTimer(s.opts.ShutdownTimeout)
	defer timer.Stop()
	select {
	case <-s.done:
	case <-timer.C():
		s.log.Warn("worker: the worker did not leave in time, killing it")
		s.killCurrentWorker()
	case <-ctx.Done():
		s.killCurrentWorker()
	}

	s.mu.Lock()
	cancel := s.cancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}

	<-s.done
	s.failPending(speech.NewError(speech.CodeCanceled,
		"worker: the supervisor stopped before the request was answered"))
	s.setState(StateStopped)
	return s.cleanupErr
}

// killCurrentWorker terminates the worker that is running, if any.
func (s *Supervisor) killCurrentWorker() {
	s.mu.Lock()
	proc := s.proc
	s.mu.Unlock()
	s.killProcess(proc)
}
