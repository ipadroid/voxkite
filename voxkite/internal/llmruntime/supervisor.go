package llmruntime

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ipadroid/voxkite/internal/clock"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// Default settings of the managed supervisor.
const (
	// DefaultLoopbackHost is the address the managed server binds to. The
	// managed server never listens on a routable address.
	DefaultLoopbackHost = "127.0.0.1"
	// DefaultContextSize is the context size of the managed server.
	DefaultContextSize = 2048
	// DefaultThreads is the number of CPU threads of the managed server.
	// It is the value measured in the G20-3 benchmark, see ADR 0001-BB.
	DefaultThreads = 4
	// DefaultParallel is the number of server slots of the managed server.
	DefaultParallel = 1
	// DefaultGPULayers is the number of layers offloaded to the GPU. The
	// managed server runs on the CPU only.
	DefaultGPULayers = 0
	// DefaultIdleUnload is the idle time after which the managed server is
	// unloaded again.
	DefaultIdleUnload = 300 * time.Second
	// DefaultStartupTimeout is the longest wait for the health endpoint of
	// the managed server.
	DefaultStartupTimeout = 120 * time.Second
	// DefaultCORSOrigins restricts the origins the managed server accepts.
	// The value "localhost" only allows same-origin requests.
	DefaultCORSOrigins = "localhost"
	// APIKeyEnv is the environment variable llama-server reads the API key
	// from. The key is passed through the environment and never through the
	// command line: the command line of a process is readable by every user
	// of the same machine.
	APIKeyEnv = "LLAMA_API_KEY"
)

// ProcessSpec describes the command the supervisor starts.
type ProcessSpec struct {
	// Path is the executable of the process.
	Path string
	// Args are the arguments of the process.
	Args []string
	// Dir is the working directory of the process.
	Dir string
	// Env is the environment of the process. A nil environment inherits the
	// environment of the supervisor.
	Env []string
}

// Process is a running process the supervisor owns.
//
// The supervisor only ever stops a process it started itself.
type Process interface {
	// BaseURL returns the base URL of the HTTP server of the process.
	BaseURL() string
	// Stop terminates the process.
	Stop() error
}

// ProcessStarter starts the managed process.
//
// The interface exists so the supervisor can be tested without a real
// llama-server.
type ProcessStarter interface {
	// Start starts the process and waits until its health endpoint
	// answers.
	Start(ctx context.Context, spec ProcessSpec) (Process, error)
}

// InstanceMode selects the supported managed server workload.
type InstanceMode uint8

const (
	// InstanceModeGeneration starts a text generation server. It is the zero value.
	InstanceModeGeneration InstanceMode = iota
	// InstanceModeEmbedding starts a server with the E00-verified Qwen embedding settings.
	InstanceModeEmbedding
	// InstanceModeEmbeddingGemma uses the pinned encoder's mean pooling.
	InstanceModeEmbeddingGemma
)

// SupervisorOptions configures a Supervisor.
type SupervisorOptions struct {
	// Mode selects generation (the zero value) or Qwen embedding settings.
	Mode InstanceMode
	// InstallDir is the directory that holds the llama-server binary. It
	// is the payload directory of an installed runtime.
	InstallDir string
	// ModelPath is the path of the GGUF model the managed server loads.
	ModelPath string
	// Host is the address the managed server binds to. It defaults to
	// 127.0.0.1. A non-loopback address is refused.
	Host string
	// Port is the port the managed server binds to. Zero selects a free
	// port.
	Port int
	// APIKey is the key the managed server requires. An empty key is
	// generated, so the managed server is never reachable without a key.
	//
	// The key is handed to llama-server through the environment variable
	// APIKeyEnv, not through the command line.
	APIKey string
	// CORSOrigins restricts the origins the managed server accepts. It
	// defaults to "localhost", which only allows same-origin requests.
	CORSOrigins string
	// ContextSize is the context size of the managed server. Zero means
	// DefaultContextSize.
	ContextSize int
	// Threads is the number of CPU threads of the managed server. Zero
	// means DefaultThreads.
	Threads int
	// Parallel is the number of server slots. Zero means DefaultParallel.
	Parallel int
	// GPULayers is the number of layers offloaded to the GPU. Zero means
	// DefaultGPULayers.
	GPULayers int
	// IdleUnload is the idle time after which the managed server is
	// unloaded. Zero means DefaultIdleUnload.
	IdleUnload time.Duration
	// StartupTimeout is the longest wait for the health endpoint. Zero
	// means DefaultStartupTimeout.
	StartupTimeout time.Duration
	// Starter starts the managed process. A nil starter uses the exec
	// based starter of the package.
	Starter ProcessStarter
	// Clock is the time source of the supervisor. A nil clock uses the
	// real clock.
	Clock clock.Clock
	// LogFile is the file the output of the managed process is written to.
	// An empty path discards the output.
	LogFile string
}

// Endpoint describes a running managed server.
type Endpoint struct {
	// BaseURL is the base URL of the managed server.
	BaseURL string
	// APIKey is the key the managed server requires.
	APIKey string
}

// Residency is a consistent snapshot of the managed server residency.
//
// A snapshot never starts the server. When the server is not running all
// fields are zero.
type Residency struct {
	// Running reports whether an owned process is alive.
	Running bool
	// Inflight is the number of requests that hold the server.
	Inflight int
	// LoadedAt is the time the current process became ready.
	LoadedAt time.Time
	// LastActivity is the time of the last acquire or release.
	LastActivity time.Time
}

// residencyState is the lock-free snapshot published for status queries.
type residencyState struct {
	proc         Process
	retiring     bool
	closed       bool
	inflight     int
	loadedAt     time.Time
	lastActivity time.Time
}

// Supervisor manages a llama-server process.
//
// The supervisor always starts the server lazily: the process is started by
// the first Acquire and unloaded again after the idle timeout. An eager start
// is not implemented; a caller that needs one has to add it deliberately.
//
// The supervisor starts the server on the first request, unloads it again
// when it stays idle and only ever stops a process it started itself. The
// server binds to the loopback interface only and always requires an API
// key, so it is never reachable from another host.
type Supervisor struct {
	opts     SupervisorOptions
	starter  ProcessStarter
	autoPort bool
	clk      clock.Clock

	// mu guards the state below and arbitrates the start of the server
	// against its unload.
	mu sync.Mutex
	// proc is the running process, nil when the server is not running.
	proc Process
	// retiring marks an owned process whose exit has not yet been confirmed.
	retiring bool
	// baseURL is the base URL of the running process.
	baseURL string
	// loadedAt is the time the current process became ready.
	loadedAt time.Time
	// inflight counts the requests that use the running server.
	inflight int
	// lastActivity is the time of the last request that used the server.
	lastActivity time.Time
	// closed reports whether Close was called.
	closed bool
	// residencyMu guards the published snapshot used by status queries.
	// It is separate from mu so a query does not wait for a slow start.
	residencyMu sync.Mutex
	residency   residencyState
	// idleSignal wakes the idle watcher when the state changed.
	idleSignal chan struct{}
	// done is closed when the idle watcher must stop.
	done chan struct{}
	// stopOnce guards the closing of done.
	stopOnce sync.Once
}

// NewSupervisor creates a Supervisor.
//
// A missing install directory, a missing model, a non-loopback host or a
// missing binary returns a *speech.Error with code INVALID_ARGUMENT.
func NewSupervisor(opts SupervisorOptions) (*Supervisor, error) {
	if opts.Mode != InstanceModeGeneration && opts.Mode != InstanceModeEmbedding && opts.Mode != InstanceModeEmbeddingGemma {
		return nil, speech.NewError(speech.CodeInvalidArgument, "unsupported managed server instance mode")
	}
	if opts.InstallDir == "" {
		return nil, speech.NewError(speech.CodeInvalidArgument, "the supervisor needs an install directory")
	}
	if opts.ModelPath == "" {
		return nil, speech.NewError(speech.CodeInvalidArgument, "the supervisor needs a model path")
	}
	host := opts.Host
	if host == "" {
		host = DefaultLoopbackHost
	}
	if !isLoopbackHost(host) {
		return nil, speech.NewError(speech.CodeInvalidArgument,
			"the managed llama-server may only listen on the loopback interface, not on %q", host)
	}
	opts.Host = host
	if opts.ContextSize <= 0 {
		opts.ContextSize = DefaultContextSize
	}
	if opts.Threads <= 0 {
		opts.Threads = DefaultThreads
	}
	if opts.Parallel <= 0 {
		opts.Parallel = DefaultParallel
	}
	if opts.GPULayers < 0 {
		opts.GPULayers = DefaultGPULayers
	}
	if opts.CORSOrigins == "" {
		opts.CORSOrigins = DefaultCORSOrigins
	}
	if opts.IdleUnload <= 0 {
		opts.IdleUnload = DefaultIdleUnload
	}
	if opts.StartupTimeout <= 0 {
		opts.StartupTimeout = DefaultStartupTimeout
	}
	if opts.APIKey == "" {
		key, err := generateAPIKey()
		if err != nil {
			return nil, speech.WrapError(speech.CodeInternal, err, "cannot generate the api key of the managed server")
		}
		opts.APIKey = key
	}
	binary := filepath.Join(opts.InstallDir, ServerEntrypoint)
	info, err := os.Stat(binary)
	if err != nil {
		return nil, speech.WrapError(speech.CodeInvalidArgument, err, "the managed llama-server is not installed")
	}
	if info.IsDir() {
		return nil, speech.NewError(speech.CodeInvalidArgument, "the managed llama-server is a directory")
	}
	model, err := os.Stat(opts.ModelPath)
	if err != nil {
		return nil, speech.WrapError(speech.CodeInvalidArgument, err, "the model of the managed llama-server is missing")
	}
	if model.IsDir() {
		return nil, speech.NewError(speech.CodeInvalidArgument, "the model of the managed llama-server is a directory")
	}

	starter := opts.Starter
	if starter == nil {
		starter = &execStarter{
			timeout: opts.StartupTimeout,
			logFile: opts.LogFile,
			client:  &http.Client{Timeout: 5 * time.Second},
		}
	}
	clk := opts.Clock
	if clk == nil {
		clk = clock.New()
	}

	s := &Supervisor{
		opts:       opts,
		autoPort:   opts.Port == 0,
		starter:    starter,
		clk:        clk,
		idleSignal: make(chan struct{}, 1),
		done:       make(chan struct{}),
	}
	go s.watchIdle()
	return s, nil
}

// Options returns the effective options of the supervisor.
func (s *Supervisor) Options() SupervisorOptions {
	return s.opts
}

// APIKey returns the key the managed server requires.
func (s *Supervisor) APIKey() string {
	return s.opts.APIKey
}

// Args returns the command line the supervisor passes to llama-server.
//
// The arguments are part of the contract of the managed server: the server
// uses the configured resources and the selected fixed workload settings.
// Generation disables thinking; embedding uses the E00-verified Qwen settings.
//
// The command line never holds the API key. The key is passed through the
// environment variable APIKeyEnv, because the command line of a process is
// readable by every user of the same machine.
func (s *Supervisor) Args() []string {
	args := []string{
		"--host", s.opts.Host,
		"--port", strconv.Itoa(s.opts.Port),
		"--cors-origins", s.opts.CORSOrigins,
	}
	switch s.opts.Mode {
	case InstanceModeEmbedding:
		args = append(args, "--embedding", "--pooling", "last", "--embd-normalize", "2")
	case InstanceModeEmbeddingGemma:
		args = append(args, "--embedding", "--pooling", "mean", "--embd-normalize", "2")
	default:
		args = append(args, "--reasoning", "off")
	}
	return append(args,
		"-c", strconv.Itoa(s.opts.ContextSize),
		"-t", strconv.Itoa(s.opts.Threads),
		"-np", strconv.Itoa(s.opts.Parallel),
		"-ngl", strconv.Itoa(s.opts.GPULayers),
		"-m", s.opts.ModelPath,
	)
}

// Acquire makes sure the managed server runs and returns its endpoint.
//
// The call counts as an in-flight request, so the idle watcher does not
// unload the server while the request runs. Every successful call must be
// followed by a Release.
func (s *Supervisor) Acquire(ctx context.Context) (Endpoint, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return Endpoint{}, speech.WrapError(speech.CodeCanceled, err, "the request was cancelled")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return Endpoint{}, speech.WrapError(speech.CodeCanceled, err, "the request was cancelled")
	}
	if s.closed {
		return Endpoint{}, speech.NewError(speech.CodeUnavailable, "the supervisor is closed")
	}
	if p, ok := s.proc.(*execProcess); ok {
		if p.exited() {
			if p.groupErr != nil {
				return Endpoint{}, speech.WrapError(speech.CodeUnavailable, p.groupErr, "previous managed process group cleanup was not confirmed")
			}
			s.proc = nil
			s.retiring = false
			s.baseURL = ""
			s.loadedAt = time.Time{}
			s.publishLocked()
		} else if p.groupCleanupStarted() {
			return Endpoint{}, speech.NewError(speech.CodeUnavailable, "the managed process group is stopping")
		}
	}
	if s.retiring {
		return Endpoint{}, speech.NewError(speech.CodeUnavailable, "the managed llama-server is stopping")
	}
	if s.proc == nil {
		if err := s.startLocked(ctx); err != nil {
			return Endpoint{}, err
		}
	}
	s.inflight++
	s.lastActivity = s.clk.Now()
	s.publishLocked()
	s.signalIdle()

	return Endpoint{BaseURL: s.baseURL, APIKey: s.opts.APIKey}, nil
}

// Release marks a request as finished.
//
// The server is unloaded once the idle timeout expired and no request is in
// flight anymore.
func (s *Supervisor) Release() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.inflight > 0 {
		s.inflight--
	}
	s.lastActivity = s.clk.Now()
	s.publishLocked()
	s.signalIdle()
	return nil
}

// Running reports whether the managed server runs.
func (s *Supervisor) Running() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p, ok := s.proc.(*execProcess); ok && (p.exited() || p.groupCleanupStarted()) {
		return false
	}
	return s.proc != nil && !s.retiring
}

// Residency returns a consistent snapshot of the managed server.
//
// The snapshot uses a published copy instead of the lifecycle lock, so a
// status query never waits for a slow startup and never starts the server.
func (s *Supervisor) Residency() Residency {
	s.residencyMu.Lock()
	state := s.residency
	s.residencyMu.Unlock()
	if state.proc == nil || state.retiring || state.closed {
		return Residency{}
	}
	if p, ok := state.proc.(*execProcess); ok && (p.exited() || p.groupCleanupStarted()) {
		return Residency{}
	}
	return Residency{
		Running:      true,
		Inflight:     state.inflight,
		LoadedAt:     state.loadedAt,
		LastActivity: state.lastActivity,
	}
}

// UnloadIdle stops the managed server when no request uses it and keeps the
// supervisor open so a later request can start the server again.
//
// It refuses with CodeModelNotReady while a request is in flight. The
// supervisor only ever stops the process it started itself.
func (s *Supervisor) UnloadIdle() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return speech.NewError(speech.CodeUnavailable, "the supervisor is closed")
	}
	if s.inflight > 0 {
		return speech.NewError(speech.CodeModelNotReady, "the managed llama-server is in use")
	}
	if p, ok := s.proc.(*execProcess); ok {
		if p.exited() {
			if p.groupErr != nil {
				return speech.WrapError(speech.CodeUnavailable, p.groupErr, "previous managed process group cleanup was not confirmed")
			}
			s.proc = nil
			s.retiring = false
			s.baseURL = ""
			s.loadedAt = time.Time{}
			s.publishLocked()
			s.signalIdle()
			return nil
		}
		if p.groupCleanupStarted() {
			return speech.NewError(speech.CodeUnavailable, "the managed process group is stopping")
		}
	}
	if s.proc == nil {
		s.publishLocked()
		return nil
	}
	err := s.stopLocked()
	s.signalIdle()
	return err
}

// publishLocked copies the lifecycle state into the residency snapshot. The
// caller holds s.mu.
func (s *Supervisor) publishLocked() {
	s.residencyMu.Lock()
	s.residency = residencyState{
		proc:         s.proc,
		retiring:     s.retiring,
		closed:       s.closed,
		inflight:     s.inflight,
		loadedAt:     s.loadedAt,
		lastActivity: s.lastActivity,
	}
	s.residencyMu.Unlock()
}

// Close stops the managed server and releases the supervisor.
//
// The supervisor only stops the process it started itself.
func (s *Supervisor) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.closed {
		return nil
	}
	s.closed = true
	s.stopOnce.Do(func() {
		close(s.done)
	})
	return s.stopLocked()
}

// startLocked starts the managed server.
//
// The caller holds the lock, so a concurrent request and the idle watcher
// cannot start or unload a second process at the same time.
func (s *Supervisor) startLocked(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, s.opts.StartupTimeout)
	defer cancel()
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if err := ctx.Err(); err != nil {
			return speech.WrapError(speech.CodeUnavailable, errors.Join(lastErr, err), "cannot start the managed llama-server")
		}
		if s.opts.Port == 0 || (s.autoPort && attempt > 0) {
			free, err := freePort(s.opts.Host)
			if err != nil {
				return speech.WrapError(speech.CodeUnavailable, errors.Join(lastErr, err), "cannot reserve a port for the managed llama-server")
			}
			s.opts.Port = free
		}
		spec := ProcessSpec{Path: filepath.Join(s.opts.InstallDir, ServerEntrypoint), Args: s.Args(), Dir: s.opts.InstallDir, Env: environmentWithAPIKey(s.opts.APIKey)}
		proc, err := s.starter.Start(ctx, spec)
		if err != nil {
			lastErr = errors.Join(lastErr, err)
			if p, ok := proc.(*execProcess); ok && (!p.exited() || p.groupErr != nil) {
				s.proc = p
				s.retiring = true
				s.loadedAt = time.Time{}
				s.publishLocked()
				s.signalIdle()
				return speech.WrapError(speech.CodeUnavailable, lastErr, "cannot start the managed llama-server")
			}
			var conflict *portConflictError
			if s.autoPort && errors.As(err, &conflict) && ctx.Err() == nil && attempt < 2 && (proc == nil || processExited(proc)) {
				continue
			}
			return speech.WrapError(speech.CodeUnavailable, lastErr, "cannot start the managed llama-server")
		}
		s.proc = proc
		if err := ctx.Err(); err != nil {
			stopErr := s.stopLocked()
			s.signalIdle()
			return speech.WrapError(speech.CodeUnavailable, errors.Join(lastErr, err, stopErr), "cannot start the managed llama-server")
		}
		s.baseURL = proc.BaseURL()
		s.lastActivity = s.clk.Now()
		s.loadedAt = s.lastActivity
		s.publishLocked()
		return nil
	}
	return speech.NewError(speech.CodeUnavailable, "cannot start the managed llama-server")
}

func processExited(proc Process) bool {
	p, ok := proc.(*execProcess)
	return ok && p.exited()
}

// portConflictError marks an early exit with an independently observed occupied port.
type portConflictError struct{ cause error }

func (e *portConflictError) Error() string { return e.cause.Error() }
func (e *portConflictError) Unwrap() error { return e.cause }

func earlyExitError(proc *execProcess) error {
	err := errors.New("the managed llama-server exited during startup")
	if proc.waitErr != nil {
		err = fmt.Errorf("the managed llama-server exited during startup: %w", proc.waitErr)
	}
	parsed, parseErr := url.Parse(proc.baseURL)
	if parseErr != nil || !isLoopbackHost(parsed.Hostname()) {
		return err
	}
	l, listenErr := net.Listen("tcp", parsed.Host)
	if listenErr == nil {
		_ = l.Close()
		return err
	}
	if errors.Is(listenErr, syscall.EADDRINUSE) {
		return &portConflictError{err}
	}
	return err
}

// stopLocked stops the managed server.
//
// The caller holds the lock, so the process is not stopped while a request
// uses it.
func (s *Supervisor) stopLocked() error {
	if s.proc == nil {
		s.publishLocked()
		return nil
	}
	proc := s.proc
	s.baseURL = ""
	s.loadedAt = time.Time{}
	if s.retiring {
		if p, ok := proc.(*execProcess); ok && p.exited() {
			s.publishLocked()
			return p.groupErr
		}
		s.publishLocked()
		return nil
	}
	err := proc.Stop()
	if p, ok := proc.(*execProcess); ok && (!p.exited() || p.groupErr != nil) {
		s.retiring = true
	} else {
		s.proc = nil
	}
	s.publishLocked()
	return err
}

// watchIdle unloads the managed server when it stays idle.
//
// The watcher waits for the idle deadline, then takes the same lock the
// request path uses. A request that arrives at the same moment therefore
// either keeps the server or restarts it, never both.
func (s *Supervisor) watchIdle() {
	for {
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return
		}
		if s.proc == nil || s.inflight > 0 {
			s.mu.Unlock()
			select {
			case <-s.idleSignal:
			case <-s.done:
				return
			}
			continue
		}
		if s.retiring {
			p := s.proc.(*execProcess)
			s.mu.Unlock()
			select {
			case <-p.done:
				s.mu.Lock()
				if s.proc == p && s.retiring {
					if p.groupErr != nil {
						// Preserve uncertain group ownership until the supervisor closes.
						s.mu.Unlock()
						<-s.done
						return
					}
					s.proc = nil
					s.retiring = false
					s.loadedAt = time.Time{}
					s.publishLocked()
				}
				s.mu.Unlock()
			case <-s.done:
				return
			}
			continue
		}
		deadline := s.lastActivity.Add(s.opts.IdleUnload)
		s.mu.Unlock()

		wait := deadline.Sub(s.clk.Now())
		if wait < 0 {
			wait = 0
		}
		timer := s.clk.NewTimer(wait)
		select {
		case <-timer.C():
			s.mu.Lock()
			if s.proc != nil && !s.retiring && s.inflight == 0 && !s.clk.Now().Before(s.lastActivity.Add(s.opts.IdleUnload)) {
				_ = s.stopLocked()
			}
			s.mu.Unlock()
		case <-s.idleSignal:
			timer.Stop()
		case <-s.done:
			timer.Stop()
			return
		}
	}
}

// signalIdle wakes the idle watcher.
func (s *Supervisor) signalIdle() {
	select {
	case s.idleSignal <- struct{}{}:
	default:
	}
}

// execStarter starts llama-server and verifies its authenticated model endpoint.
type execStarter struct {
	// timeout is the longest wait for the health endpoint.
	timeout time.Duration
	// logFile is the file the output of the process is written to.
	logFile string
	// client is the HTTP client of the health probe.
	client *http.Client
}

// Start starts the process and verifies its authenticated model endpoint.
func (e *execStarter) Start(ctx context.Context, spec ProcessSpec) (Process, error) {
	cmd := exec.Command(spec.Path, spec.Args...)
	cmd.Dir = spec.Dir
	if spec.Env != nil {
		cmd.Env = spec.Env
	}
	var log *os.File
	if e.logFile != "" {
		f, err := os.OpenFile(e.logFile, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
		if err != nil {
			return nil, fmt.Errorf("cannot open the log file of the managed llama-server: %w", err)
		}
		log = f
		cmd.Stdout = f
		cmd.Stderr = f
	}
	configureManagedCommand(cmd)
	if err := cmd.Start(); err != nil {
		if log != nil {
			_ = log.Close()
		}
		return nil, fmt.Errorf("cannot start the managed llama-server: %w", err)
	}
	proc := &execProcess{cmd: cmd, baseURL: baseURLFromArgs(spec.Args), done: make(chan struct{})}
	go func() {
		proc.waitErr = proc.waitManaged()
		if log != nil {
			proc.logErr = log.Close()
		}
		close(proc.done)
	}()

	if err := e.waitHealthy(ctx, proc, spec); err != nil {
		return proc, errors.Join(err, proc.Stop())
	}
	return proc, nil
}

// waitHealthy verifies authentication and the loaded model before returning.
func (e *execStarter) waitHealthy(ctx context.Context, proc *execProcess, spec ProcessSpec) error {
	key, model := "", ""
	for _, entry := range spec.Env {
		if strings.HasPrefix(entry, APIKeyEnv+"=") {
			key = strings.TrimPrefix(entry, APIKeyEnv+"=")
		}
	}
	for i := 0; i+1 < len(spec.Args); i++ {
		if spec.Args[i] == "-m" {
			model = spec.Args[i+1]
		}
	}
	parsed, err := url.Parse(proc.baseURL)
	if err != nil || !isLoopbackHost(parsed.Hostname()) || key == "" || model == "" {
		return errors.New("invalid loopback probe configuration")
	}
	negativeKey, err := generateAPIKey()
	if err != nil {
		return fmt.Errorf("cannot generate a negative probe credential: %w", err)
	}
	if negativeKey == key {
		negativeKey = ""
	}
	ctx, cancel := context.WithTimeout(ctx, e.timeout)
	defer cancel()
	probeCtx, stopProbe := context.WithCancel(ctx)
	defer stopProbe()
	go func() {
		select {
		case <-proc.done:
			stopProbe()
		case <-probeCtx.Done():
		}
	}()
	client := http.Client{}
	if e.client != nil {
		client = *e.client
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	probe := func(auth string, decode bool) (int, bool) {
		requestCtx, cancel := context.WithTimeout(probeCtx, time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(requestCtx, http.MethodGet, proc.baseURL+"/v1/models", nil)
		if err != nil {
			return 0, false
		}
		if auth != "" {
			req.Header.Set("Authorization", "Bearer "+auth)
		}
		resp, err := client.Do(req)
		if err != nil {
			return 0, false
		}
		defer resp.Body.Close()
		if !decode || resp.StatusCode != http.StatusOK {
			return resp.StatusCode, false
		}
		var result struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&result) != nil {
			return resp.StatusCode, false
		}
		for _, item := range result.Data {
			if item.ID == model {
				return resp.StatusCode, true
			}
		}
		return resp.StatusCode, false
	}
	for {
		if proc.exited() {
			return earlyExitError(proc)
		}
		status, _ := probe(negativeKey, false)
		if status == http.StatusUnauthorized {
			status, matches := probe(key, true)
			if status == http.StatusOK && matches && !proc.exited() && !proc.groupCleanupStarted() && ctx.Err() == nil {
				return nil
			}
		}
		select {
		case <-proc.done:
			return earlyExitError(proc)
		case <-ctx.Done():
			return fmt.Errorf("the startup of the managed llama-server ended: %w", ctx.Err())
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// execProcess is a llama-server process started by the supervisor.
type execProcess struct {
	// cmd is the running command.
	cmd *exec.Cmd
	// baseURL is the base URL of the server.
	baseURL              string
	groupMu              sync.Mutex
	groupSignalsDisabled bool
	groupErr             error
	// stopOnce guards the termination of the process.
	stopOnce sync.Once
	// stopErr is the error of the termination.
	stopErr error
	// done publishes the sole Wait result and log close result.
	done    chan struct{}
	waitErr error
	logErr  error
}

// BaseURL returns the base URL of the server.
func (p *execProcess) BaseURL() string {
	return p.baseURL
}

func (p *execProcess) exited() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

func (p *execProcess) groupCleanupStarted() bool {
	p.groupMu.Lock()
	defer p.groupMu.Unlock()
	return p.groupSignalsDisabled
}

// Stop terminates the process.
//
// The process is the one the supervisor started, so no other process is
// affected.
func (p *execProcess) Stop() error {
	p.stopOnce.Do(func() {
		p.stopErr = p.stopManaged()
		if p.exited() {
			p.stopErr = errors.Join(p.stopErr, p.groupErr, p.logErr)
		}
	})
	return p.stopErr
}

// baseURLFromArgs derives the base URL of the server from its arguments.
func baseURLFromArgs(args []string) string {
	host := DefaultLoopbackHost
	port := ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--host":
			if i+1 < len(args) {
				host = args[i+1]
			}
		case "--port":
			if i+1 < len(args) {
				port = args[i+1]
			}
		}
	}
	return "http://" + net.JoinHostPort(host, port)
}

// freePort reserves a free port on the loopback interface.
func freePort(host string) (int, error) {
	addr, err := net.ResolveTCPAddr("tcp", net.JoinHostPort(host, "0"))
	if err != nil {
		return 0, err
	}
	l, err := net.ListenTCP("tcp", addr)
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// isLoopbackHost reports whether the host names the loopback interface.
func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// environmentWithAPIKey returns the environment of the supervisor with
// the API key of the managed server added.
//
// The environment of the supervisor is preserved: only the entries of
// APIKeyEnv are replaced, so the child process keeps its PATH and every
// other variable it needs.
func environmentWithAPIKey(key string) []string {
	prefix := APIKeyEnv + "="
	environ := os.Environ()
	env := make([]string, 0, len(environ)+1)
	for _, entry := range environ {
		if strings.HasPrefix(entry, prefix) {
			continue
		}
		env = append(env, entry)
	}
	return append(env, prefix+key)
}

// generateAPIKey returns a random key for the managed server.
func generateAPIKey() (string, error) {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}
