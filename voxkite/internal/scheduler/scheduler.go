package scheduler

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ipadroid/voxkite/internal/clock"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// Lane identifies one of the three execution lanes of the scheduler.
type Lane int

const (
	// LaneHeavy carries inference work: ASR decode, TTS synthesis, LLM
	// rewrite and model load or warmup. Version 1 of Voxkite runs a single
	// heavy slot, so at most one heavy task executes at any time.
	LaneHeavy Lane = iota
	// LaneLight carries cheap CPU work: VAD frame processing, segmentation
	// and resampling. Light work never occupies the heavy slot.
	LaneLight
	// LaneControl carries control operations: cancel, unload, status,
	// heartbeat and shutdown. Control tasks are never queued.
	LaneControl
)

// String returns the stable lowercase name of the lane.
func (l Lane) String() string {
	switch l {
	case LaneHeavy:
		return "heavy"
	case LaneLight:
		return "light"
	case LaneControl:
		return "control"
	default:
		return "unknown"
	}
}

// Task describes one unit of work handed to the scheduler.
type Task struct {
	// ID identifies the task. It must not be empty and must not collide
	// with the ID of a task that has not finished yet.
	ID string
	// Lane selects the execution lane.
	Lane Lane
	// IdleOnly admits heavy work only when no heavy task is running or queued.
	// Admission does not reserve the slot or guarantee immediate execution.
	// It is invalid on other lanes.
	IdleOnly bool
	// Priority orders work inside a lane. Larger values run earlier.
	Priority int
	// SessionID groups work that belongs to the same session. It may be
	// empty; an empty SessionID is a single anonymous session. It is used
	// for the heavy lane round robin only.
	SessionID string
	// AudioSeconds is the length of the audio carried by the task. It is
	// used to compute the queue wait timeout budget.
	AudioSeconds float64
	// Run performs the work. It is mandatory and is called exactly once
	// unless the task is canceled or times out while queued.
	Run func(ctx context.Context) error
}

// Options configures a Scheduler.
type Options struct {
	// HeavySlots is the number of heavy slots. Version 1 accepts exactly
	// one; any other value is rejected with INVALID_ARGUMENT.
	HeavySlots int
	// LightSlots is the number of light workers. It must not be negative;
	// zero selects the default of one worker.
	LightSlots int
	// MaxHeavyQueue is the maximum number of queued heavy tasks. It must
	// be at least one; a longer queue is rejected with BACKPRESSURE.
	MaxHeavyQueue int
	// MaxLightQueue is the maximum number of queued light tasks. It must
	// be at least one; a longer queue is rejected with BACKPRESSURE.
	MaxLightQueue int
	// MaxControl is the maximum number of control tasks that may run at
	// the same time. It must not be negative; zero selects the default of
	// sixteen.
	MaxControl int
	// AgingInterval is the queue wait that adds one point of effective
	// priority. It must be positive.
	AgingInterval time.Duration
	// MaxAgingBoost caps the aging bonus of a single task. It must not be
	// negative.
	MaxAgingBoost int
	// Clock is the time source. A nil Clock selects clock.New().
	Clock clock.Clock
	// QueueWaitTimeout computes the queue wait budget of a heavy task from
	// the audio seconds queued ahead of it. A nil function disables the
	// queue wait timeout. It is called synchronously and must not call
	// back into the scheduler.
	QueueWaitTimeout func(aheadAudioSeconds float64) time.Duration
	// OnEvent observes scheduler events. It may be nil. It is called
	// synchronously, must not block and must not call back into the
	// scheduler.
	OnEvent func(Event)
}

// EventType enumerates the scheduler events.
type EventType int

const (
	// EventStarted is emitted when the task function starts running.
	EventStarted EventType = iota
	// EventFinished is emitted when the task function returns.
	EventFinished
	// EventCanceled is emitted when a task is canceled, either while it
	// was queued or while it was running.
	EventCanceled
	// EventRejected is emitted when Submit refuses a task.
	EventRejected
	// EventQueueTimeout is emitted when a queued task expires before it
	// gets the heavy slot.
	EventQueueTimeout
)

// Event describes a scheduler event.
type Event struct {
	// Type is the event kind.
	Type EventType
	// TaskID is the ID of the task the event refers to.
	TaskID string
	// Lane is the lane of the task the event refers to.
	Lane Lane
	// SessionID is the session of the task the event refers to.
	SessionID string
	// Priority is the priority the task was submitted with.
	Priority int
	// QueueWait is the time the task waited in its queue.
	QueueWait time.Duration
	// RunDuration is the time the task function ran.
	RunDuration time.Duration
	// Err is the error the task function returned, if any.
	Err error
}

// Stats is a snapshot of scheduler counters and queue depths.
//
// Invariants maintained by the scheduler:
//
// - Submitted == Completed + Canceled + QueueTimedOut + in-flight tasks,
// where in-flight tasks are HeavyRunning + LightRunning +
// ControlRunning.
// - Every task that emitted EventStarted emits exactly one EventFinished.
// - Canceled counts tasks that were canceled, either while queued or
// while running; QueueTimedOut counts queued tasks that expired before
// they ran. Neither category ever runs its task function.
type Stats struct {
	// HeavyRunning is the number of running heavy tasks, at most one.
	HeavyRunning int
	// HeavyQueued is the number of queued heavy tasks.
	HeavyQueued int
	// LightRunning is the number of running light tasks.
	LightRunning int
	// LightQueued is the number of queued light tasks.
	LightQueued int
	// ControlRunning is the number of running control tasks.
	ControlRunning int
	// Submitted counts accepted tasks.
	Submitted int64
	// Completed counts tasks whose function returned without being
	// canceled.
	Completed int64
	// Canceled counts canceled tasks.
	Canceled int64
	// Rejected counts refused submissions.
	Rejected int64
	// QueueTimedOut counts queued tasks that expired.
	QueueTimedOut int64
}

// taskPhase is the lifecycle phase of a task.
type taskPhase int

const (
	// phaseQueued means the task waits in a queue.
	phaseQueued taskPhase = iota
	// phaseRunning means the task function is executing.
	phaseRunning
	// phaseTerminal means the task reached its final state.
	phaseTerminal
)

// taskState is the scheduler owned state of one task.
type taskState struct {
	id           string
	lane         Lane
	priority     int
	sessionID    string
	audioSeconds float64
	run          func(ctx context.Context) error

	handle *taskHandle
	runCtx context.Context
	cancel context.CancelFunc
	// submitCtx is the context of the Submit call. It constrains the
	// queueing phase only and is ignored once the task runs.
	submitCtx context.Context

	seq         uint64
	enqueuedAt  time.Time
	deadline    time.Time
	hasDeadline bool
	startedAt   time.Time

	phase    taskPhase
	canceled bool
	timedOut bool
}

// sessionState tracks the heavy lane round robin state of one session.
type sessionState struct {
	started   bool
	lastStart time.Time
	lastSeq   uint64
}

// Scheduler runs tasks on the heavy, light and control lanes.
//
// A Scheduler is safe for concurrent use.
type Scheduler struct {
	mu  sync.Mutex
	clk clock.Clock

	// decodeRTF and decodeRTFValid hold the instance-wide decode EWMA.
	// Both are protected by mu.
	decodeRTF      float64
	decodeRTFValid bool

	opts Options

	closed bool

	heavyQ []*taskState
	lightQ []*taskState

	sessions  map[string]*sessionState
	activeIDs map[string]struct{}
	running   map[*taskState]struct{}

	heavyRunning   bool
	lightRunning   int
	controlRunning int

	submitted     atomic.Int64
	completed     atomic.Int64
	canceled      atomic.Int64
	rejected      atomic.Int64
	queueTimedOut atomic.Int64

	submitSeq uint64
	startSeq  uint64

	wakeHeavy chan struct{}
	wakeLight chan struct{}
	closeCh   chan struct{}

	wg           sync.WaitGroup
	shutdownOnce sync.Once
	shutdownDone chan struct{}
}

// New validates opts and starts the scheduler workers.
//
// It returns a *speech.Error with code INVALID_ARGUMENT when the options are
// inconsistent. Version 1 accepts exactly one heavy slot.
func New(opts Options) (*Scheduler, error) {
	if opts.HeavySlots != 1 {
		return nil, speech.NewError(speech.CodeInvalidArgument,
			"scheduler: heavy_slots must be 1, got %d", opts.HeavySlots)
	}
	if opts.LightSlots < 0 {
		return nil, speech.NewError(speech.CodeInvalidArgument,
			"scheduler: light_slots must not be negative, got %d", opts.LightSlots)
	}
	if opts.LightSlots == 0 {
		opts.LightSlots = 1
	}
	if opts.MaxHeavyQueue < 1 {
		return nil, speech.NewError(speech.CodeInvalidArgument,
			"scheduler: max_heavy_queue must be at least 1, got %d", opts.MaxHeavyQueue)
	}
	if opts.MaxLightQueue < 1 {
		return nil, speech.NewError(speech.CodeInvalidArgument,
			"scheduler: max_light_queue must be at least 1, got %d", opts.MaxLightQueue)
	}
	if opts.MaxControl < 0 {
		return nil, speech.NewError(speech.CodeInvalidArgument,
			"scheduler: max_control must not be negative, got %d", opts.MaxControl)
	}
	if opts.MaxControl == 0 {
		opts.MaxControl = 16
	}
	if opts.AgingInterval <= 0 {
		return nil, speech.NewError(speech.CodeInvalidArgument,
			"scheduler: aging_interval must be positive, got %s", opts.AgingInterval)
	}
	if opts.MaxAgingBoost < 0 {
		return nil, speech.NewError(speech.CodeInvalidArgument,
			"scheduler: max_aging_boost must not be negative, got %d", opts.MaxAgingBoost)
	}
	if opts.Clock == nil {
		opts.Clock = clock.New()
	}

	s := &Scheduler{
		clk:          opts.Clock,
		opts:         opts,
		sessions:     make(map[string]*sessionState),
		activeIDs:    make(map[string]struct{}),
		running:      make(map[*taskState]struct{}),
		wakeHeavy:    make(chan struct{}, 1),
		wakeLight:    make(chan struct{}, 1),
		closeCh:      make(chan struct{}),
		shutdownDone: make(chan struct{}),
	}

	s.wg.Add(1)
	go s.heavyLoop()
	for i := 0; i < opts.LightSlots; i++ {
		s.wg.Add(1)
		go s.lightLoop()
	}
	return s, nil
}

// Submit hands a task to the scheduler.
//
// The context of Submit only constrains the queueing phase: it is watched
// while the task waits in a queue and is ignored once the task function
// starts. Canceling the context therefore removes a queued task, it never
// interrupts a running task.
//
// Submit returns a *speech.Error with code CANCELED when the context is
// already done, INVALID_ARGUMENT for a malformed task or a duplicate ID,
// UNAVAILABLE when the scheduler is closed and BACKPRESSURE when the target
// queue or the control concurrency limit is full, or idle-only heavy work
// is submitted while heavy work is running or queued. A rejected task never runs
// and emits EventRejected.
func (s *Scheduler) Submit(ctx context.Context, t Task) (Handle, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, s.rejectTask(t, speech.NewError(speech.CodeCanceled,
			"scheduler: submit context is already done"))
	}
	if t.ID == "" {
		return nil, s.rejectTask(t, speech.NewError(speech.CodeInvalidArgument,
			"scheduler: task ID must not be empty"))
	}
	if t.Run == nil {
		return nil, s.rejectTask(t, speech.NewError(speech.CodeInvalidArgument,
			"scheduler: task %q has no Run function", t.ID))
	}
	if t.Lane < LaneHeavy || t.Lane > LaneControl {
		return nil, s.rejectTask(t, speech.NewError(speech.CodeInvalidArgument,
			"scheduler: task %q has an invalid lane %d", t.ID, int(t.Lane)))
	}

	if t.IdleOnly && t.Lane != LaneHeavy {
		return nil, s.rejectTask(t, speech.NewError(speech.CodeInvalidArgument,
			"scheduler: idle-only task %q must use the heavy lane", t.ID))
	}

	var (
		rejection   error
		h           *taskHandle
		ts          *taskState
		watchSubmit bool
	)

	// The locked section is a closure so that the scheduler lock is
	// released even when the queue wait budget callback panics.
	func() {
		s.mu.Lock()
		defer s.mu.Unlock()

		if s.closed {
			rejection = speech.NewError(speech.CodeUnavailable,
				"scheduler: scheduler is closed")
			return
		}
		if _, dup := s.activeIDs[t.ID]; dup {
			rejection = speech.NewError(speech.CodeInvalidArgument,
				"scheduler: task %q is already in flight", t.ID)
			return
		}
		switch t.Lane {
		case LaneHeavy:
			if t.IdleOnly && (s.heavyRunning || len(s.heavyQ) > 0) {
				rejection = speech.NewError(speech.CodeBackpressure,
					"scheduler: heavy lane is busy")
				return
			}
			if len(s.heavyQ) >= s.opts.MaxHeavyQueue {
				rejection = speech.NewError(speech.CodeBackpressure,
					"scheduler: heavy queue is full (%d)", s.opts.MaxHeavyQueue)
				return
			}
		case LaneLight:
			if len(s.lightQ) >= s.opts.MaxLightQueue {
				rejection = speech.NewError(speech.CodeBackpressure,
					"scheduler: light queue is full (%d)", s.opts.MaxLightQueue)
				return
			}
		case LaneControl:
			if s.controlRunning >= s.opts.MaxControl {
				rejection = speech.NewError(speech.CodeBackpressure,
					"scheduler: control concurrency limit reached (%d)", s.opts.MaxControl)
				return
			}
		}

		runCtx, cancel := context.WithCancel(context.Background())
		s.submitSeq++
		ts = &taskState{
			id:           t.ID,
			lane:         t.Lane,
			priority:     t.Priority,
			sessionID:    t.SessionID,
			audioSeconds: t.AudioSeconds,
			run:          t.Run,
			runCtx:       runCtx,
			cancel:       cancel,
			submitCtx:    ctx,
			seq:          s.submitSeq,
			phase:        phaseQueued,
		}
		h = &taskHandle{owner: s, task: ts, done: make(chan struct{})}
		ts.handle = h

		switch t.Lane {
		case LaneHeavy:
			ts.enqueuedAt = s.clk.Now()
			if s.opts.QueueWaitTimeout != nil {
				budget := s.opts.QueueWaitTimeout(s.aheadAudioSecondsLocked())
				if budget < 0 {
					budget = 0
				}
				ts.deadline = ts.enqueuedAt.Add(budget)
				ts.hasDeadline = true
			}
			s.heavyQ = append(s.heavyQ, ts)
			s.wg.Add(1)
			watchSubmit = true
		case LaneLight:
			ts.enqueuedAt = s.clk.Now()
			s.lightQ = append(s.lightQ, ts)
			s.wg.Add(1)
			watchSubmit = true
		case LaneControl:
			// Control tasks are never queued: they are handed to a worker
			// goroutine immediately. The task is registered as running so
			// that Close can cancel it and so that a cancel request that
			// arrives before the goroutine starts is not mistaken for a
			// queued task.
			ts.startedAt = s.clk.Now()
			ts.phase = phaseRunning
			s.running[ts] = struct{}{}
			s.controlRunning++
			s.wg.Add(1)
		}

		s.activeIDs[t.ID] = struct{}{}
		s.submitted.Add(1)
	}()

	if rejection != nil {
		return nil, s.rejectTask(t, rejection)
	}

	switch t.Lane {
	case LaneHeavy:
		s.wake(s.wakeHeavy)
	case LaneLight:
		s.wake(s.wakeLight)
	case LaneControl:
		go s.runControlTask(ts)
	}
	if watchSubmit {
		go s.watchSubmitCtx(ts)
	}
	return h, nil
}

// Close shuts the scheduler down.
//
// Close refuses new tasks, cancels every queued task, cancels the context of
// every running task and waits until the running task functions return or
// the context of Close is done, in which case Close returns ctx.Err().
//
// Close is idempotent: a second call returns nil as soon as the shutdown
// completed.
func (s *Scheduler) Close(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	s.shutdownOnce.Do(func() {
		s.mu.Lock()
		s.closed = true

		pending := make([]*taskState, 0, len(s.heavyQ)+len(s.lightQ))
		pending = append(pending, s.heavyQ...)
		pending = append(pending, s.lightQ...)
		s.heavyQ = nil
		s.lightQ = nil
		for _, ts := range pending {
			ts.phase = phaseTerminal
			ts.canceled = true
			delete(s.activeIDs, ts.id)
			s.canceled.Add(1)
			ts.handle.setErr(speech.ErrCanceled)
			ts.handle.close()
			if ts.lane == LaneHeavy {
				s.dropSessionLocked(ts.sessionID)
			}
		}

		running := make([]*taskState, 0, len(s.running))
		for ts := range s.running {
			running = append(running, ts)
		}
		for _, ts := range running {
			ts.canceled = true
			ts.cancel()
		}
		s.mu.Unlock()

		for _, ts := range pending {
			s.emit(Event{
				Type:      EventCanceled,
				TaskID:    ts.id,
				Lane:      ts.lane,
				SessionID: ts.sessionID,
				Priority:  ts.priority,
			})
		}
		close(s.closeCh)
		go func() {
			s.wg.Wait()
			close(s.shutdownDone)
		}()
	})

	select {
	case <-s.shutdownDone:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Stats returns a snapshot of the scheduler counters and queue depths.
func (s *Scheduler) Stats() Stats {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := Stats{
		HeavyRunning:   0,
		HeavyQueued:    len(s.heavyQ),
		LightRunning:   s.lightRunning,
		LightQueued:    len(s.lightQ),
		ControlRunning: s.controlRunning,
		Submitted:      s.submitted.Load(),
		Completed:      s.completed.Load(),
		Canceled:       s.canceled.Load(),
		Rejected:       s.rejected.Load(),
		QueueTimedOut:  s.queueTimedOut.Load(),
	}
	if s.heavyRunning {
		st.HeavyRunning = 1
	}
	return st
}

// heavyLoop runs the single heavy slot.
func (s *Scheduler) heavyLoop() {
	defer s.wg.Done()
	for {
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return
		}
		if s.heavyRunning {
			s.mu.Unlock()
			s.waitSignal(s.wakeHeavy)
			continue
		}
		ts := s.pickHeavyLocked()
		if ts == nil {
			s.mu.Unlock()
			s.waitSignal(s.wakeHeavy)
			continue
		}
		now := s.clk.Now()
		// The task leaves the queue as soon as it is selected.
		s.removeHeavyLocked(ts)
		if ts.submitCtx.Err() != nil {
			// The context of the Submit call is done: the task never
			// runs.
			s.cancelQueuedLocked(ts)
			s.mu.Unlock()
			s.emit(canceledEvent(ts))
			continue
		}
		if ts.hasDeadline && !now.Before(ts.deadline) {
			ts.timedOut = true
			s.finishTaskLocked(ts, nil)
			s.mu.Unlock()
			s.emit(Event{
				Type:      EventQueueTimeout,
				TaskID:    ts.id,
				Lane:      ts.lane,
				SessionID: ts.sessionID,
				Priority:  ts.priority,
				QueueWait: now.Sub(ts.enqueuedAt),
			})
			continue
		}

		s.heavyRunning = true
		s.markRunningLocked(ts, now)
		s.mu.Unlock()

		s.emit(Event{
			Type:      EventStarted,
			TaskID:    ts.id,
			Lane:      ts.lane,
			SessionID: ts.sessionID,
			Priority:  ts.priority,
			QueueWait: now.Sub(ts.enqueuedAt),
		})
		err := ts.run(ts.runCtx)
		end := s.clk.Now()

		s.mu.Lock()
		s.heavyRunning = false
		s.finishTaskLocked(ts, err)
		s.mu.Unlock()

		s.emit(Event{
			Type:        EventFinished,
			TaskID:      ts.id,
			Lane:        ts.lane,
			SessionID:   ts.sessionID,
			Priority:    ts.priority,
			RunDuration: end.Sub(ts.startedAt),
			Err:         err,
		})
		s.wake(s.wakeHeavy)
	}
}

// lightLoop runs one of the light workers.
func (s *Scheduler) lightLoop() {
	defer s.wg.Done()
	for {
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return
		}
		ts := s.pickLightLocked()
		if ts == nil {
			s.mu.Unlock()
			s.waitSignal(s.wakeLight)
			continue
		}
		now := s.clk.Now()
		// The task leaves the queue as soon as it is selected.
		s.removeLightLocked(ts)
		if ts.submitCtx.Err() != nil {
			// The context of the Submit call is done: the task never
			// runs.
			s.cancelQueuedLocked(ts)
			s.mu.Unlock()
			s.emit(canceledEvent(ts))
			continue
		}
		s.lightRunning++
		s.markRunningLocked(ts, now)
		s.mu.Unlock()

		s.emit(Event{
			Type:      EventStarted,
			TaskID:    ts.id,
			Lane:      ts.lane,
			SessionID: ts.sessionID,
			Priority:  ts.priority,
			QueueWait: now.Sub(ts.enqueuedAt),
		})
		err := ts.run(ts.runCtx)
		end := s.clk.Now()

		s.mu.Lock()
		s.lightRunning--
		s.finishTaskLocked(ts, err)
		s.mu.Unlock()

		s.emit(Event{
			Type:        EventFinished,
			TaskID:      ts.id,
			Lane:        ts.lane,
			SessionID:   ts.sessionID,
			Priority:    ts.priority,
			RunDuration: end.Sub(ts.startedAt),
			Err:         err,
		})
	}
}

// runControlTask runs a control task in its own goroutine.
func (s *Scheduler) runControlTask(ts *taskState) {
	defer s.wg.Done()

	s.mu.Lock()
	if ts.canceled {
		// The task was canceled before the function started: it never
		// runs and reports the cancellation.
		s.controlRunning--
		s.finishTaskLocked(ts, nil)
		s.mu.Unlock()
		return
	}
	now := s.clk.Now()
	ts.startedAt = now
	ts.handle.markStarted()
	s.mu.Unlock()

	s.emit(Event{
		Type:      EventStarted,
		TaskID:    ts.id,
		Lane:      ts.lane,
		SessionID: ts.sessionID,
		Priority:  ts.priority,
	})
	err := ts.run(ts.runCtx)
	end := s.clk.Now()

	s.mu.Lock()
	delete(s.running, ts)
	s.controlRunning--
	s.finishTaskLocked(ts, err)
	s.mu.Unlock()

	s.emit(Event{
		Type:        EventFinished,
		TaskID:      ts.id,
		Lane:        ts.lane,
		SessionID:   ts.sessionID,
		Priority:    ts.priority,
		RunDuration: end.Sub(ts.startedAt),
		Err:         err,
	})
}

// markRunningLocked moves a task into the running phase. The caller holds
// the scheduler lock.
func (s *Scheduler) markRunningLocked(ts *taskState, now time.Time) {
	ts.phase = phaseRunning
	ts.startedAt = now
	ts.handle.markStarted()
	s.running[ts] = struct{}{}
	if ts.lane == LaneHeavy {
		s.startSeq++
		sess := s.sessionLocked(ts.sessionID)
		sess.started = true
		sess.lastStart = now
		sess.lastSeq = s.startSeq
	}
}

// finishTaskLocked records the terminal state of a task and releases its
// handle. The caller holds the scheduler lock.
func (s *Scheduler) finishTaskLocked(ts *taskState, runErr error) {
	if ts.phase == phaseTerminal {
		return
	}
	ts.phase = phaseTerminal
	delete(s.running, ts)
	delete(s.activeIDs, ts.id)
	if ts.lane == LaneHeavy {
		s.dropSessionLocked(ts.sessionID)
	}

	final := runErr
	switch {
	case ts.timedOut:
		s.queueTimedOut.Add(1)
		final = speech.ErrDeadlineExceeded
	case ts.canceled:
		s.canceled.Add(1)
		if final == nil {
			final = speech.ErrCanceled
		}
	default:
		s.completed.Add(1)
	}
	ts.handle.setErr(final)
	ts.handle.close()
}

// rejectTask records a refused submission and emits EventRejected.
func (s *Scheduler) rejectTask(t Task, err error) error {
	s.rejected.Add(1)
	s.emit(Event{
		Type:      EventRejected,
		TaskID:    t.ID,
		Lane:      t.Lane,
		SessionID: t.SessionID,
		Priority:  t.Priority,
		Err:       err,
	})
	return err
}

// cancelTask implements Handle.Cancel.
func (s *Scheduler) cancelTask(h *taskHandle) {
	s.mu.Lock()
	ts := h.task
	if ts == nil || ts.phase == phaseTerminal {
		s.mu.Unlock()
		return
	}
	if ts.phase == phaseQueued {
		s.cancelQueuedLocked(ts)
		s.mu.Unlock()
		s.emit(canceledEvent(ts))
		return
	}
	// The task is running: cancel its context. The slot is released only
	// when the task function returns.
	ts.canceled = true
	ts.cancel()
	s.mu.Unlock()
	s.emit(canceledEvent(ts))
}

// watchSubmitCtx removes a queued task as soon as the context of its Submit
// call is done. One watcher runs per queued task, so the number of watchers
// is bounded by the configured queue limits.
func (s *Scheduler) watchSubmitCtx(ts *taskState) {
	defer s.wg.Done()
	select {
	case <-ts.submitCtx.Done():
		s.mu.Lock()
		if ts.phase != phaseQueued {
			s.mu.Unlock()
			return
		}
		s.cancelQueuedLocked(ts)
		s.mu.Unlock()
		s.emit(canceledEvent(ts))
	case <-ts.handle.done:
	}
}

// cancelQueuedLocked removes a queued task from its queue and records the
// cancellation. The caller holds the scheduler lock.
func (s *Scheduler) cancelQueuedLocked(ts *taskState) {
	switch ts.lane {
	case LaneHeavy:
		s.removeHeavyLocked(ts)
		s.dropSessionLocked(ts.sessionID)
	case LaneLight:
		s.removeLightLocked(ts)
	}
	ts.phase = phaseTerminal
	ts.canceled = true
	delete(s.activeIDs, ts.id)
	s.canceled.Add(1)
	ts.handle.setErr(speech.ErrCanceled)
	ts.handle.close()
}

// canceledEvent builds the cancellation event of a task.
func canceledEvent(ts *taskState) Event {
	return Event{
		Type:      EventCanceled,
		TaskID:    ts.id,
		Lane:      ts.lane,
		SessionID: ts.sessionID,
		Priority:  ts.priority,
	}
}

// sessionLocked returns the round robin state of a session, creating it on
// first use. The caller holds the scheduler lock.
func (s *Scheduler) sessionLocked(id string) *sessionState {
	sess, ok := s.sessions[id]
	if !ok {
		sess = &sessionState{}
		s.sessions[id] = sess
	}
	return sess
}

// dropSessionLocked forgets the fairness state of a session that has no
// heavy task queued or running. The state is only used to choose between
// sessions that have queued tasks, so keeping it for idle sessions would
// make the map grow with the number of sessions a long-lived scheduler has
// seen. The caller holds the mutex.
func (s *Scheduler) dropSessionLocked(id string) {
	for _, ts := range s.heavyQ {
		if ts.sessionID == id {
			return
		}
	}
	for ts := range s.running {
		if ts.lane == LaneHeavy && ts.sessionID == id {
			return
		}
	}
	delete(s.sessions, id)
}

// emit delivers an event to the optional event sink.
func (s *Scheduler) emit(ev Event) {
	if s.opts.OnEvent == nil {
		return
	}
	s.opts.OnEvent(ev)
}

// wake signals a lane worker without blocking.
func (s *Scheduler) wake(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

// waitSignal blocks until the lane is woken up or the scheduler is closed.
func (s *Scheduler) waitSignal(ch chan struct{}) {
	select {
	case <-ch:
	case <-s.closeCh:
	}
}
