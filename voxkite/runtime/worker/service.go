package worker

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// ServiceRuntime owns a supervisor and borrows its connection once per generation.
type ServiceRuntime struct {
	supervisor        *Supervisor
	opts              RuntimeOptions
	life              sync.Mutex
	mu                sync.Mutex
	started, closed   bool
	cancel            context.CancelFunc
	current           *Runtime
	generation        uint64
	attaching         chan struct{}
	attachErr         error
	closeDone         chan struct{}
	closeErr          error
	metricsInFlight   bool
	metricsRuntime    *Runtime
	metricsClient     *Client
	metricsGeneration uint64
	metricsExpires    time.Time
	metricsPayload    protocol.RuntimeMetricsPayload
}

var _ speech.Runtime = (*ServiceRuntime)(nil)

// NewServiceRuntime creates an unstarted supervised worker runtime.
func NewServiceRuntime(supervisorOpts Options, runtimeOpts RuntimeOptions) (*ServiceRuntime, error) {
	if runtimeOpts.Conn != nil || runtimeOpts.Connector != nil || runtimeOpts.Generation != 0 {
		return nil, speech.NewError(speech.CodeInvalidArgument, "worker: service owns the connection")
	}
	supervisor, err := New(supervisorOpts)
	if err != nil {
		return nil, err
	}
	return &ServiceRuntime{supervisor: supervisor, opts: runtimeOpts}, nil
}

// Start starts the supervisor and waits for its first handshake.
func (s *ServiceRuntime) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	s.life.Lock()
	defer s.life.Unlock()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return speech.NewError(speech.CodeUnavailable, "worker: service closed")
	}
	if s.started {
		s.mu.Unlock()
		return nil
	}
	owner, cancel := context.WithCancel(ctx)
	s.cancel = cancel
	s.mu.Unlock()
	err := s.supervisor.Start(owner)
	cancel()
	s.mu.Lock()
	s.cancel = nil
	if err == nil && !s.closed {
		s.started = true
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.mu.Unlock()
	shutdownErr := s.supervisor.Shutdown(context.Background())
	if err == nil {
		err = speech.NewError(speech.CodeUnavailable, "worker: service closed")
	}
	return errors.Join(err, shutdownErr)
}

// Ready reports whether the current worker can accept requests.
func (s *ServiceRuntime) Ready() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, gen := s.snapshot()
	if s.closed || !s.started || state != StateReady {
		return false
	}
	if s.current != nil && s.generation == gen {
		c := s.current.currentClient()
		if c == nil || c.Err() != nil {
			return false
		}
		select {
		case <-c.Done():
			return false
		default:
		}
	}
	return true
}

func (s *ServiceRuntime) get(ctx context.Context) (*Runtime, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, contextError(err)
		}
		s.mu.Lock()
		state, gen := s.snapshot()
		if s.closed || !s.started || state != StateReady {
			s.mu.Unlock()
			return nil, speech.NewError(speech.CodeUnavailable, "worker: service is not ready")
		}
		if s.current != nil && s.generation == gen {
			r := s.current
			s.mu.Unlock()
			return r, nil
		}
		ch := s.attaching
		if ch == nil {
			ch = make(chan struct{})
			s.attaching = ch
			go s.attach(ch)
		}
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, contextError(ctx.Err())
		case <-ch:
		}
		// A failed handover is not retried on the same generation.
		s.mu.Lock()
		r := s.current
		state, gen = s.snapshot()
		ok := !s.closed && state == StateReady && s.generation == gen && r != nil
		attachErr := s.attachErr
		s.mu.Unlock()
		if ok {
			return r, nil
		}
		return nil, errors.Join(speech.NewError(speech.CodeUnavailable, "worker: connection handover failed"), attachErr)
	}
}

func (s *ServiceRuntime) attach(done chan struct{}) {
	conn, gen, err := s.supervisor.Conn()
	var r *Runtime
	if err == nil {
		opts := s.opts
		opts.Conn = conn
		opts.Generation = gen
		s.supervisor.mu.Lock()
		if s.supervisor.generation == gen && s.supervisor.handover != nil {
			opts.audioAdmission = s.supervisor.handover.admission
		}
		s.supervisor.mu.Unlock()
		r, err = NewRuntime(opts)
		if err == nil {
			err = r.Start(context.Background())
		}
		if err == nil {
			s.supervisor.mu.Lock()
			if s.supervisor.generation != gen || s.supervisor.stopping || s.supervisor.handover == nil {
				err = speech.NewError(speech.CodeUnavailable, "worker: generation retired during attach")
			} else {
				s.supervisor.handover.client <- r.currentClient()
			}
			s.supervisor.mu.Unlock()
		}
	}
	s.mu.Lock()
	state, currentGen := s.snapshot()
	var old *Runtime
	if err == nil && !s.closed && s.started && state == StateReady && currentGen == gen {
		old = s.current
		if old != nil {
			markRetired(old)
		}
		s.current = r
		s.generation = gen
		r = nil
	}
	s.mu.Unlock()
	if old != nil {
		waitRetired(old)
	}
	if r != nil {
		_, latestGen := s.snapshot()
		if latestGen != gen {
			retireRuntime(r)
		} else {
			err = errors.Join(err, r.Close())
		}
	}
	s.mu.Lock()
	s.attachErr = err
	s.attaching = nil
	close(done)
	s.mu.Unlock()
}

// snapshot reads state and generation under one supervisor lock.
func (s *ServiceRuntime) snapshot() (State, uint64) {
	s.supervisor.mu.Lock()
	defer s.supervisor.mu.Unlock()
	return s.supervisor.state, s.supervisor.generation
}

// retireRuntime preserves the outcomes delivered by the lost connection.
func markRetired(r *Runtime) {
	r.mu.Lock()
	r.closed = true
	r.started = false
	r.sessions = make(map[string]*workerSession)
	r.mu.Unlock()
}

func waitRetired(r *Runtime) {
	r.mu.Lock()
	c := r.client
	r.mu.Unlock()
	if c != nil {
		c.wg.Wait()
	}
}

func retireRuntime(r *Runtime) {
	markRetired(r)
	waitRetired(r)
}

// Close stops admission and reaps the worker before releasing its runtime.
func (s *ServiceRuntime) Close() error {
	s.mu.Lock()
	if s.closeDone != nil {
		done := s.closeDone
		s.mu.Unlock()
		<-done
		s.mu.Lock()
		err := s.closeErr
		s.mu.Unlock()
		return err
	}
	s.closeDone = make(chan struct{})
	s.closed = true
	if s.cancel != nil {
		s.cancel()
	}
	s.mu.Unlock()
	s.life.Lock()
	err := s.supervisor.Shutdown(context.Background())
	s.mu.Lock()
	ch := s.attaching
	s.mu.Unlock()
	if ch != nil {
		<-ch
	}
	s.mu.Lock()
	r := s.current
	generation := s.generation
	s.current = nil
	err = errors.Join(err, s.attachErr)
	s.mu.Unlock()
	if r != nil {
		_, gen := s.snapshot()
		if generation != gen {
			retireRuntime(r)
		} else {
			err = errors.Join(err, r.Close())
		}
	}
	s.life.Unlock()
	s.mu.Lock()
	s.closeErr = err
	close(s.closeDone)
	s.mu.Unlock()
	return err
}

// Transcribe forwards a transcription to the current generation.
func (s *ServiceRuntime) Transcribe(ctx context.Context, req speech.TranscribeRequest) (speech.Transcript, error) {
	r, e := s.get(ctx)
	if e != nil {
		return speech.Transcript{}, e
	}
	return r.Transcribe(ctx, req)
}

// NewSession creates a session on the current generation.
func (s *ServiceRuntime) NewSession(ctx context.Context, cfg speech.SessionConfig) (speech.Session, error) {
	r, e := s.get(ctx)
	if e != nil {
		return nil, e
	}
	return r.NewSession(ctx, cfg)
}

// Synthesize forwards a synthesis request.
func (s *ServiceRuntime) Synthesize(ctx context.Context, req speech.SynthesizeRequest) (speech.AudioStream, error) {
	r, e := s.get(ctx)
	if e != nil {
		return nil, e
	}
	return r.Synthesize(ctx, req)
}

// Capabilities returns the current worker capabilities.
func (s *ServiceRuntime) Capabilities(ctx context.Context) (speech.Capabilities, error) {
	r, e := s.get(ctx)
	if e != nil {
		return speech.Capabilities{}, e
	}
	return r.Capabilities(ctx)
}

// ModelStatus returns the current worker's model status.
func (s *ServiceRuntime) ModelStatus(ctx context.Context, id string) (protocol.ModelStatusPayload, error) {
	r, e := s.get(ctx)
	if e != nil {
		return protocol.ModelStatusPayload{}, e
	}
	return r.ModelStatus(ctx, id)
}

// LoadModel asks the current worker to load a model from its catalog.
func (s *ServiceRuntime) LoadModel(ctx context.Context, id string) error {
	r, err := s.get(ctx)
	if err != nil {
		return err
	}
	return r.LoadModel(ctx, id)
}

// QueryBudget returns the generation-scoped audio budget published by the worker.
func (s *ServiceRuntime) QueryBudget(ctx context.Context) (protocol.AudioBudgetPayload, error) {
	metrics, err := s.PullRuntimeMetrics(ctx)
	if err != nil {
		return protocol.AudioBudgetPayload{}, err
	}
	if metrics.AudioBudget == nil {
		return protocol.AudioBudgetPayload{}, speech.ErrUnavailable
	}
	return *metrics.AudioBudget, nil
}

// UnloadModel asks the current worker to unload a model.
func (s *ServiceRuntime) UnloadModel(ctx context.Context, id string) error {
	r, e := s.get(ctx)
	if e != nil {
		return e
	}
	return r.UnloadModel(ctx, id)
}
