package session

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ipadroid/voxkite/internal/clock"
	"github.com/ipadroid/voxkite/internal/resource"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// Defaults of a session.
const (
	// defaultEventBuffer is the capacity of the event channel.
	defaultEventBuffer           = 64
	defaultMaxFinalTextBytes     = 1 << 20
	defaultMaxPendingResultBytes = 16 << 20
	// defaultCommandBuffer is the capacity of the mailbox of the actor.
	defaultCommandBuffer = 64
	// defaultSlowConsumerTimeout bounds the delivery of a single event.
	defaultSlowConsumerTimeout = 2 * time.Second
	// defaultAudioAcceptedInterval is the amount of audio between two
	// audio.accepted events.
	defaultAudioAcceptedInterval = time.Second
)

// terminalEventGrace is the extra time the session waits for the delivery of
// the terminal event before it gives up on it.
//
// It is a variable so that the tests can shorten it.
var terminalEventGrace = 2 * time.Second

// commandKind is the kind of a command of the actor.
type commandKind int

const (
	// cmdFeed admits a frame.
	cmdFeed commandKind = iota
	// cmdFinish stops the admission and flushes the engine.
	cmdFinish
	// cmdCancel discards the pending work.
	cmdCancel
	// cmdClose releases the resources of the session.
	cmdClose
	// cmdSegment reports a final transcript segment.
	cmdSegment
	// cmdPartial reports a provisional transcript segment.
	cmdPartial
	// cmdSpeech reports a voice activity transition.
	cmdSpeech
	// cmdCorrected reports a corrected transcript.
	cmdCorrected
	// cmdComplete reports the end of the drain.
	cmdComplete
	// cmdFail reports a fatal error.
	cmdFail
)

// feedDecision arbitrates ownership of the caller's borrowed frame.
// A withdrawal wins only before the actor claims the command.
type feedDecision struct{ state atomic.Uint32 }

const (
	feedQueued uint32 = iota
	feedClaimed
	feedWithdrawn
)

// command is one message of the mailbox of the actor.
type command struct {
	// kind is the kind of the command.
	kind commandKind
	// ctx is the context of the caller, when there is one.
	ctx context.Context
	// reply receives the outcome of the command. It may be nil.
	reply chan error

	// frame carries the admitted frame of a cmdFeed.
	frame    speech.AudioFrame
	decision *feedDecision
	// segment carries the segment of a cmdSegment or a cmdPartial.
	segment speech.Segment
	// started and sample carry a voice activity transition.
	started bool
	sample  int64
	// corrected carries the corrected transcript of a cmdCorrected.
	corrected speech.TranscriptCorrectedPayload
	// transcript carries the final transcript of a cmdComplete.
	transcript speech.Transcript
	// err carries the fatal error of a cmdFail.
	err error
}

// Options configures a Session.
type Options struct {
	// MaxPendingResultBytes limits bytes reserved by pending result batches.
	// Zero selects 16 MiB; negative values are invalid.
	MaxPendingResultBytes int
	// MaxFinalTextBytes limits cumulative final segment text and language bytes.
	// Zero selects 1 MiB; negative values are invalid.
	MaxFinalTextBytes int
	// ID identifies the session. It must not be empty.
	ID string
	// Config is the public configuration of the session.
	Config speech.SessionConfig
	// Budget is the audio budget of the session. It must not be nil.
	Budget *resource.SessionBudget
	// Engine builds the engine of the session. It must not be nil.
	Engine EngineFactory
	// EventBuffer is the capacity of the event channel. Zero selects the
	// default of 64 events.
	EventBuffer int
	// SlowConsumerTimeout bounds the delivery of a single event. Zero
	// selects the default of two seconds.
	SlowConsumerTimeout time.Duration
	// AudioAcceptedInterval is the amount of audio between two
	// audio.accepted events. Zero selects the default of one second.
	AudioAcceptedInterval time.Duration
	// Clock is the time source of the session. A nil clock selects the
	// production clock.
	Clock clock.Clock
	// MaxSessionDuration and SessionIdleTimeout bound wall-clock lifetime and idle time.
	// Zero disables the respective limit.
	MaxSessionDuration time.Duration
	SessionIdleTimeout time.Duration
	// OnReleased runs once after engine cleanup and budget settlement.
	OnReleased func()
}

// Session is a streaming transcription session.
//
// It implements speech.Session. A session has one writer — the Feed and the
// Finish calls are serialized by the actor — one event consumer and one
// terminal outcome.
type Session struct {
	id     string
	cfg    speech.SessionConfig
	format speech.AudioFormat
	budget *resource.SessionBudget
	clk    clock.Clock

	wallDeadline time.Time
	idleDeadline time.Time
	idleTimeout  time.Duration
	wallTimer    clock.Timer
	idleTimer    clock.Timer

	engine Engine
	sink   *sink

	events                chan speech.Event
	cmds                  chan command
	results               chan *resultSlot
	resultMu              sync.Mutex
	resultSlots           map[*resultSlot]struct{}
	resultsClosed         bool
	maxPendingResultBytes int
	pendingResultBytes    int
	fatal                 chan error
	fatalOnce             sync.Once
	cancelWake            chan struct{}
	cancelOnce            sync.Once

	// admissionMu serializes Feed enqueue with actor shutdown. admissionChanged
	// broadcasts mailbox space and shutdown without holding a lock while waiting.
	admissionMu      sync.Mutex
	admissionClosed  bool
	admissionChanged chan struct{}

	// actorDone is closed when the actor goroutine returns.
	actorDone chan struct{}
	// finished is closed when the session reaches a terminal state.
	finished chan struct{}

	// slowConsumer bounds the delivery of a single event.
	slowConsumer time.Duration
	// acceptedInterval is the number of samples between two audio.accepted
	// events.
	acceptedInterval int64

	// mu guards the fields below.
	mu sync.Mutex
	// state is the lifecycle state of the session.
	state speech.SessionState
	// seq is the number of the last emitted event.
	seq uint64
	// accepted is the number of samples admitted since the session started.
	accepted int64
	// acceptedReported is the number of samples of the last audio.accepted
	// event.
	acceptedReported int64
	// finalTextRemaining is the remaining cumulative final text and language budget.
	finalTextRemaining int
	// lastSegmentID is the id of the last committed final segment.
	lastSegmentID int
	// partialID and partialRevision track the most recently admitted preview.
	partialID       int
	partialRevision int
	// terminal reports whether the session reached a terminal state.
	terminal bool
	// final is the transcript of a completed session.
	final speech.Transcript
	// err is the error that ended the session, if any.
	err error

	// releaseOnce guards the release of the resources of the session.
	releaseOnce sync.Once
	// releaseErr is the outcome of the release of the resources.
	releaseErr      error
	releaseMu       sync.Mutex
	releasedOnce    sync.Once
	engineDrainOnce sync.Once
	onReleased      func()
}

// Session implements the public session contract of the SDK.
var _ speech.Session = (*Session)(nil)

// New creates a session and starts its actor.
//
// The engine is built before the actor starts, so the session.created event
// can already declare the resolved segmentation and streaming behaviour.
//
// It returns a *speech.Error carrying speech.CodeInvalidArgument when the
// options are not usable.
func New(ctx context.Context, opts Options) (*Session, error) {
	if opts.ID == "" {
		return nil, speech.NewError(speech.CodeInvalidArgument, "session: the session id must not be empty")
	}
	if opts.Budget == nil {
		return nil, speech.NewError(speech.CodeInvalidArgument, "session: the audio budget must not be nil")
	}
	if opts.Engine == nil {
		return nil, speech.NewError(speech.CodeInvalidArgument, "session: the engine factory must not be nil")
	}
	if opts.MaxFinalTextBytes < 0 {
		return nil, speech.NewError(speech.CodeInvalidArgument, "session: final text byte limit must not be negative")
	}
	if opts.MaxPendingResultBytes < 0 {
		return nil, speech.NewError(speech.CodeInvalidArgument, "session: pending result byte limit must not be negative")
	}
	maxPendingResultBytes := opts.MaxPendingResultBytes
	if maxPendingResultBytes == 0 {
		maxPendingResultBytes = defaultMaxPendingResultBytes
	}
	maxFinalTextBytes := opts.MaxFinalTextBytes
	if maxFinalTextBytes == 0 {
		maxFinalTextBytes = defaultMaxFinalTextBytes
	}
	format := opts.Config.Format
	if err := format.Validate(); err != nil {
		return nil, err
	}
	if err := speech.ValidatePurposeMode(opts.Config.Purpose, opts.Config.Mode); err != nil {
		return nil, err
	}

	clk := opts.Clock
	if clk == nil {
		clk = clock.New()
	}
	eventBuffer := opts.EventBuffer
	if eventBuffer <= 0 {
		eventBuffer = defaultEventBuffer
	}
	slowConsumer := opts.SlowConsumerTimeout
	if slowConsumer <= 0 {
		slowConsumer = defaultSlowConsumerTimeout
	}
	interval := opts.AudioAcceptedInterval
	if interval <= 0 {
		interval = defaultAudioAcceptedInterval
	}

	s := &Session{
		finalTextRemaining:    maxFinalTextBytes,
		maxPendingResultBytes: maxPendingResultBytes,
		id:                    opts.ID,
		cfg:                   opts.Config,
		format:                format,
		budget:                opts.Budget,
		clk:                   clk,
		onReleased:            opts.OnReleased,
		events:                make(chan speech.Event, eventBuffer),
		cmds:                  make(chan command, defaultCommandBuffer),
		results:               make(chan *resultSlot, defaultCommandBuffer),
		resultSlots:           make(map[*resultSlot]struct{}),
		fatal:                 make(chan error, 1),
		cancelWake:            make(chan struct{}),
		actorDone:             make(chan struct{}),
		finished:              make(chan struct{}),
		slowConsumer:          slowConsumer,
		acceptedInterval:      int64(interval.Seconds() * float64(format.SampleRate)),
		state:                 speech.StateNew,
	}
	s.sink = &sink{s: s}

	engine, err := opts.Engine(ctx, s.sink)
	if err != nil {
		return nil, err
	}
	s.engine = engine
	now := clk.Now()
	if opts.MaxSessionDuration > 0 {
		s.wallDeadline = now.Add(opts.MaxSessionDuration)
		s.wallTimer = clk.NewTimer(opts.MaxSessionDuration)
	}
	if opts.SessionIdleTimeout > 0 {
		s.idleTimeout = opts.SessionIdleTimeout
		s.idleDeadline = now.Add(opts.SessionIdleTimeout)
		s.idleTimer = clk.NewTimer(opts.SessionIdleTimeout)
	}

	go s.run()
	return s, nil
}

// ID returns the id of the session.
func (s *Session) ID() string { return s.id }

// Config returns the configuration of the session.
func (s *Session) Config() speech.SessionConfig { return s.cfg }

// State returns the lifecycle state of the session.
func (s *Session) State() speech.SessionState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

// Events returns the channel of the session events.
//
// The channel is closed after the terminal event. The consumer must keep
// reading it.
func (s *Session) Events() <-chan speech.Event { return s.events }

// Feed admits a frame.
//
// A successful return means that the frame was admitted and copied. The
// caller may reuse its buffer after any return. A cancellation before the
// actor claims the frame consumes no audio; preflight and budget refusals also
// consume none. Engine.Audio errors retain the engine's existing semantics.
//
// Cancellation can withdraw a queued frame. Once the actor claims it, Feed
// waits for its result even if ctx is canceled. This wait includes synchronous
// Engine.Audio and is not bounded by the caller's deadline.
func (s *Session) Feed(ctx context.Context, frame speech.AudioFrame) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return s.contextError(ctx)
	}
	if err := frame.Format.Validate(); err != nil {
		return err
	}
	if frame.Format != s.format {
		return speech.NewError(speech.CodeInvalidArgument,
			"session: the frame format %v does not match the session format %v", frame.Format, s.format)
	}
	if bytesPerFrame := s.format.BytesPerFrame(); len(frame.Data)%bytesPerFrame != 0 {
		return speech.NewError(speech.CodeInvalidArgument,
			"session: the frame holds %d bytes, which is not a whole number of frames", len(frame.Data))
	}

	decision := &feedDecision{}
	cmd := command{kind: cmdFeed, ctx: ctx, frame: frame, reply: make(chan error, 1), decision: decision}
	if err := s.enqueueFeed(ctx, cmd); err != nil {
		return err
	}
	var err error
	select {
	case err = <-cmd.reply:
	case <-ctx.Done():
		if decision.state.CompareAndSwap(feedQueued, feedWithdrawn) {
			return s.contextError(ctx)
		}
		// Once claimed, only the actor can determine the result. Engine.Audio is
		// synchronous and may outlast the caller's deadline; it has no hard bound here.
		err = <-cmd.reply
	case <-s.actorDone:
		if decision.state.CompareAndSwap(feedQueued, feedWithdrawn) {
			if terminal := s.terminalError(); terminal != nil {
				return terminal
			}
			return speech.NewError(speech.CodeCanceled, "session: the session %q is closed", s.id)
		}
		err = <-cmd.reply
	}
	if err != nil {
		if terminal := s.terminalError(); terminal != nil {
			return terminal
		}
	}
	return err
}

// enqueueFeed waits for mailbox space without allowing a send after shutdown.
func (s *Session) enqueueFeed(ctx context.Context, cmd command) error {
	for {
		s.admissionMu.Lock()
		if s.admissionClosed {
			s.admissionMu.Unlock()
			if terminal := s.terminalError(); terminal != nil {
				return terminal
			}
			return speech.NewError(speech.CodeCanceled, "session: the session %q is closed", s.id)
		}
		if ctx.Err() != nil {
			s.admissionMu.Unlock()
			return s.contextError(ctx)
		}
		select {
		case s.cmds <- cmd:
			s.admissionMu.Unlock()
			return nil
		default:
			if s.admissionChanged == nil {
				s.admissionChanged = make(chan struct{})
			}
			changed := s.admissionChanged
			s.admissionMu.Unlock()
			select {
			case <-changed:
			case <-ctx.Done():
				return s.contextError(ctx)
			}
		}
	}
}

// signalAdmission wakes waiting Feed calls after a dequeue or shutdown.
func (s *Session) signalAdmission(closed bool) {
	s.admissionMu.Lock()
	if closed {
		s.admissionClosed = true
	}
	if s.admissionChanged != nil {
		close(s.admissionChanged)
		s.admissionChanged = nil
	}
	s.admissionMu.Unlock()
}

// Finish stops the admission, flushes the engine and waits for the drain of
// the admitted work.
//
// It returns the final transcript of the session. Calling it again returns
// the same result. A context that expires stops the wait; it does not cancel
// the session.
func (s *Session) Finish(ctx context.Context) (speech.Transcript, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return speech.Transcript{}, s.contextError(ctx)
	}

	cmd := command{kind: cmdFinish, ctx: ctx, reply: make(chan error, 1)}
	select {
	case s.cmds <- cmd:
	case <-s.actorDone:
		return s.outcome()
	case <-ctx.Done():
		return speech.Transcript{}, s.contextError(ctx)
	}
	select {
	case err := <-cmd.reply:
		if err != nil {
			// The session may have failed while it was draining: its
			// outcome is more precise than the refusal of the command.
			if s.isTerminal() {
				return s.outcome()
			}
			return speech.Transcript{}, err
		}
	case <-s.actorDone:
	case <-ctx.Done():
		return speech.Transcript{}, s.contextError(ctx)
	}

	select {
	case <-s.finished:
		return s.outcome()
	case <-ctx.Done():
		return speech.Transcript{}, s.contextError(ctx)
	}
}

// Cancel discards the uncommitted audio and the pending results.
//
// It is idempotent: a session that already reached a terminal state is left
// alone and no second terminal event is emitted.
func (s *Session) Cancel() error {
	s.cancelOnce.Do(func() { close(s.cancelWake) })
	select {
	case <-s.finished:
	case <-s.actorDone:
	}
	return nil
}

// Close cancels an unfinished session and releases its resources.
//
// It is idempotent.
func (s *Session) Close() error {
	// An unfinished session is canceled first: the cancel emits the
	// terminal event and stops the admission.
	_ = s.Cancel()

	cmd := command{kind: cmdClose, reply: make(chan error, 1)}
	select {
	case s.cmds <- cmd:
		select {
		case err := <-cmd.reply:
			if err != nil {
				return err
			}
		case <-s.actorDone:
		}
	case <-s.actorDone:
	}
	return s.release()
}

// run is the actor loop. It owns the state, the sequence numbers and the
// delivery of the events.
func (s *Session) run() {
	defer close(s.actorDone)
	defer s.release()
	defer s.stopTimers()
	s.emit(speech.Event{
		Type: speech.EventSessionCreated,
		Payload: speech.SessionCreatedPayload{
			Streaming:    s.engine.Streaming(),
			Segmentation: s.engine.Segmentation(),
			SampleRate:   s.format.SampleRate,
		},
	})
	for {
		if s.isTerminal() {
			break
		}
		if s.expire() {
			continue
		}
		select {
		case err := <-s.fatal:
			s.failSession(err)
			continue
		default:
		}
		select {
		case <-s.cancelWake:
			s.handleCancel(command{})
			continue
		default:
		}
		// Results already published before a command retain their ordering.
		select {
		case slot := <-s.results:
			if slot.apply != nil {
				slot.apply(actorSink{s})
			}
			slot.consumed()
			continue
		default:
		}
		select {
		case err := <-s.fatal:
			s.failSession(err)
		case <-s.cancelWake:
			s.handleCancel(command{})
		case <-s.wallC():
			s.expire()
		case <-s.idleC():
			s.expire()
		case slot := <-s.results:
			if slot.apply != nil {
				slot.apply(actorSink{s})
			}
			slot.consumed()
		case cmd := <-s.cmds:
			s.signalAdmission(false)
			s.handle(cmd)
		}
	}
	s.signalAdmission(true)
	s.closeResults()
	s.drainCommands()
}

// Deadline timers are actor-owned; no timer goroutine touches the engine.
func (s *Session) wallC() <-chan time.Time {
	if s.wallTimer == nil {
		return nil
	}
	return s.wallTimer.C()
}
func (s *Session) idleC() <-chan time.Time {
	if s.idleTimer == nil || s.idleDeadline.IsZero() {
		return nil
	}
	return s.idleTimer.C()
}
func (s *Session) expired() bool {
	now := s.clk.Now()
	return (!s.wallDeadline.IsZero() && !now.Before(s.wallDeadline)) || (!s.idleDeadline.IsZero() && !now.Before(s.idleDeadline))
}
func (s *Session) expire() bool {
	if s.isTerminal() || !s.expired() {
		return false
	}
	s.failSession(speech.NewError(speech.CodeDeadlineExceeded, "session: session deadline exceeded"))
	return true
}
func (s *Session) refreshIdle() {
	if s.idleTimer == nil || s.idleDeadline.IsZero() {
		return
	}
	if !s.idleTimer.Stop() {
		select {
		case <-s.idleTimer.C():
		default:
		}
	}
	s.idleDeadline = s.clk.Now().Add(s.idleTimeout)
	s.idleTimer.Reset(s.idleTimeout)
}
func (s *Session) stopTimers() {
	if s.wallTimer != nil {
		s.wallTimer.Stop()
	}
	if s.idleTimer != nil {
		s.idleTimer.Stop()
	}
}

// drainCommands answers the commands that are still queued after the session
// reached its terminal state. A caller that waits for the answer of a
// command must never wait forever.
//
// Cancel and Close are idempotent: they are answered the way the actor would
// have answered them, so cancelling or closing a session that already
// finished reports no error and still releases its resources. Every other
// command is refused: the session no longer admits audio.
func (s *Session) drainCommands() {
	for {
		select {
		case cmd := <-s.cmds:
			switch cmd.kind {
			case cmdCancel:
				s.reply(cmd, nil)
			case cmdClose:
				s.reply(cmd, s.release())
			default:
				s.reply(cmd, speech.NewError(speech.CodeCanceled,
					"session: the session %q is closed", s.id))
			}
		default:
			return
		}
	}
}

// handle executes one command of the mailbox.
func (s *Session) handle(cmd command) {
	switch cmd.kind {
	case cmdFeed:
		s.handleFeed(cmd)
	case cmdFinish:
		s.handleFinish(cmd)
	case cmdCancel:
		s.handleCancel(cmd)
	case cmdClose:
		s.handleClose(cmd)
	case cmdSegment:
		s.handleSegment(cmd)
	case cmdPartial:
		s.handlePartial(cmd)
	case cmdSpeech:
		s.handleSpeech(cmd)
	case cmdCorrected:
		s.handleCorrected(cmd)
	case cmdComplete:
		s.handleComplete(cmd)
	case cmdFail:
		s.handleFail(cmd)
	}
}

// handleFeed admits a frame. The budget is reserved before the audio is
// copied, so a refused reservation consumes nothing.
func (s *Session) handleFeed(cmd command) {
	if cmd.decision != nil && !cmd.decision.state.CompareAndSwap(feedQueued, feedClaimed) {
		return
	}
	if s.expire() {
		s.reply(cmd, s.terminalError())
		return
	}
	if err := s.admissible(); err != nil {
		s.reply(cmd, err)
		return
	}
	frame := cmd.frame
	if len(frame.Data) == 0 {
		s.markActive()
		s.reply(cmd, nil)
		return
	}

	bytes := int64(len(frame.Data))
	lease, err := s.budget.Reserve(bytes, resource.CategoryRing)
	if err != nil {
		// Nothing was reserved and nothing was copied.
		s.reply(cmd, err)
		return
	}

	data := make([]byte, bytes)
	copy(data, frame.Data)

	s.mu.Lock()
	start := s.accepted
	s.mu.Unlock()

	chunk := AudioChunk{
		Format:      s.format,
		Data:        data,
		StartSample: start,
		SampleCount: bytes / int64(s.format.BytesPerFrame()),
	}
	ctx := cmd.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	// The actor owns these bounded effects; asynchronous producers continue to
	// post through the ordinary sink. A claimed transaction is not canceled by
	// a caller deadline after irreversible engine progress.
	effects := &operationEffects{sink: s.sink, limit: len(frame.Data)/s.format.BytesPerFrame() + 16}
	ctx = context.WithValue(context.WithoutCancel(ctx), effectKey{}, effects)
	engineErr := s.engine.Audio(ctx, chunk)
	lease.Release()
	var committed *CommittedError
	if engineErr != nil && !errors.As(engineErr, &committed) {
		s.reply(cmd, engineErr)
		return
	}

	s.mu.Lock()
	s.accepted += chunk.SampleCount
	accepted := s.accepted
	reported := s.acceptedReported
	s.mu.Unlock()

	if !s.expired() {
		s.refreshIdle()
	}
	s.markActive()
	if reported == 0 || accepted-reported >= s.acceptedInterval {
		s.mu.Lock()
		s.acceptedReported = accepted
		s.mu.Unlock()
		s.emit(speech.Event{
			Type:    speech.EventAudioAccepted,
			Payload: speech.AudioAcceptedPayload{AcceptedSamples: accepted},
		})
	}
	if s.expire() {
		s.reply(cmd, nil)
		return
	}
	for _, effect := range effects.commands {
		s.handle(effect)
	}
	if effects.overflow != nil {
		s.failSession(effects.overflow)
	}
	if committed != nil {
		s.failSession(committed.Err)
	}
	s.reply(cmd, nil)
}

// handleFinish stops the admission and flushes the engine.
func (s *Session) handleFinish(cmd command) {
	if s.isTerminal() {
		s.reply(cmd, nil)
		return
	}
	if s.State() == speech.StateDraining {
		// The engine was already flushed: the drain is running.
		s.reply(cmd, nil)
		return
	}
	if s.expire() {
		s.reply(cmd, s.terminalError())
		return
	}
	s.setState(speech.StateDraining)
	if s.idleTimer != nil {
		s.idleTimer.Stop()
		s.idleDeadline = time.Time{}
	}
	ctx := cmd.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	effects := &operationEffects{sink: s.sink, limit: 65536}
	ctx = context.WithValue(ctx, effectKey{}, effects)
	err := s.engine.Flush(ctx)
	for _, effect := range effects.commands {
		s.handle(effect)
	}
	if effects.overflow != nil {
		s.failSession(effects.overflow)
	}
	if err != nil {
		s.failSession(err)
		s.reply(cmd, err)
		return
	}
	s.reply(cmd, nil)
}

// handleCancel discards the pending work.
func (s *Session) handleCancel(cmd command) {
	if s.isTerminal() {
		s.reply(cmd, nil)
		return
	}
	s.engine.Cancel()
	s.terminate(speech.StateCanceled, speech.Event{
		Type:    speech.EventSessionCanceled,
		Payload: speech.SessionCanceledPayload{},
	}, nil)
	s.reply(cmd, nil)
}

// handleClose releases the resources of the session.
func (s *Session) handleClose(cmd command) {
	s.reply(cmd, s.release())
}

// handleSegment commits a final transcript segment.
func (s *Session) handleSegment(cmd command) {
	if s.isTerminal() {
		return
	}
	seg := cmd.segment
	s.mu.Lock()
	last := s.lastSegmentID
	if seg.SegmentID <= last {
		s.mu.Unlock()
		s.failSession(speech.NewError(speech.CodeInternal,
			"session: the final segment %d arrived after the segment %d", seg.SegmentID, last))
		return
	}
	remaining := s.finalTextRemaining
	if len(seg.Text) > remaining || len(seg.Language) > remaining-len(seg.Text) {
		s.mu.Unlock()
		s.failSession(speech.NewError(speech.CodeResourceExhausted, "session: final text byte limit exceeded"))
		return
	}
	s.finalTextRemaining -= len(seg.Text) + len(seg.Language)
	s.lastSegmentID = seg.SegmentID
	s.mu.Unlock()

	s.emit(speech.Event{Type: speech.EventTranscriptFinal, Payload: seg})
}

// handlePartial forwards a provisional transcript segment.
func (s *Session) handlePartial(cmd command) {
	if !s.cfg.Preview || s.isTerminal() {
		return
	}
	seg := cmd.segment
	if seg.SegmentID <= 0 || seg.Revision <= 0 || seg.SegmentID <= s.lastSegmentID ||
		seg.SegmentID < s.partialID || (seg.SegmentID == s.partialID && seg.Revision <= s.partialRevision) {
		return
	}
	s.partialID, s.partialRevision = seg.SegmentID, seg.Revision
	s.mu.Lock()
	s.seq++
	ev := speech.Event{Type: speech.EventTranscriptPartial, Payload: seg, Seq: s.seq, SessionID: s.id}
	s.mu.Unlock()
	select {
	case s.events <- ev:
	default:
	}
}

// handleSpeech forwards a voice activity transition.
func (s *Session) handleSpeech(cmd command) {
	if s.isTerminal() {
		return
	}
	kind := speech.EventVADSpeechStopped
	if cmd.started {
		kind = speech.EventVADSpeechStarted
	}
	s.emit(speech.Event{Type: kind, Payload: speech.VADSpeechPayload{Sample: cmd.sample}})
}

// handleCorrected forwards a corrected transcript.
func (s *Session) handleCorrected(cmd command) {
	if s.isTerminal() {
		return
	}
	s.emit(speech.Event{Type: speech.EventTranscriptCorrected, Payload: cmd.corrected})
}

// handleComplete ends a completed session.
func (s *Session) handleComplete(cmd command) {
	if s.expire() {
		return
	}
	if s.isTerminal() {
		return
	}
	if !transcriptWithinLimits(cmd.transcript) {
		s.failSession(speech.NewError(speech.CodeResourceExhausted, "session: transcript payload exceeds limit"))
		return
	}
	s.mu.Lock()
	s.final = cmd.transcript
	s.mu.Unlock()
	s.terminate(speech.StateCompleted, speech.Event{
		Type:    speech.EventSessionCompleted,
		Payload: cmd.transcript,
	}, nil)
}

// handleFail ends a failed session.
func (s *Session) handleFail(cmd command) {
	if s.isTerminal() {
		return
	}
	s.failSession(cmd.err)
}

// admissible reports whether the session still accepts audio.
func (s *Session) admissible() error {
	switch st := s.State(); st {
	case speech.StateNew, speech.StateActive:
		return nil
	case speech.StateDraining:
		return speech.NewError(speech.CodeCanceled, "session: the session %q no longer accepts audio", s.id)
	default:
		return speech.NewError(speech.CodeCanceled, "session: the session %q is %s", s.id, st)
	}
}

// markActive moves a new session to the active state.
func (s *Session) markActive() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state == speech.StateNew {
		s.state = speech.StateActive
	}
}

// setState moves the session to a new state.
func (s *Session) setState(state speech.SessionState) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state = state
}

// isTerminal reports whether the session reached a terminal state.
func (s *Session) isTerminal() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.terminal
}

// terminate ends the session with a terminal event.
//
// The terminal event is emitted exactly once: a session that already reached
// a terminal state is left alone.
func (s *Session) terminate(state speech.SessionState, ev speech.Event, err error) {
	s.mu.Lock()
	if s.terminal {
		s.mu.Unlock()
		return
	}
	s.terminal = true
	s.state = state
	s.err = err
	s.mu.Unlock()

	s.emitTerminal(ev)
	close(s.events)
	close(s.finished)
}

// failSession ends the session with a terminal error event.
func (s *Session) failSession(err error) {
	if s.isTerminal() {
		return
	}
	s.engine.Cancel()
	s.terminate(speech.StateFailed, speech.Event{
		Type:    speech.EventError,
		Payload: errorPayload(err),
	}, err)
}

// emit assigns the next sequence number to an event and delivers it.
//
// It reports false when the consumer is too slow: the delivery of the event
// timed out. The session then fails with SLOW_CONSUMER.
func (s *Session) emit(ev speech.Event) bool {
	s.mu.Lock()
	ev.Seq = s.seq + 1
	ev.SessionID = s.id
	s.mu.Unlock()

	// A claimed feed must report its accepted progress before a pending fatal
	// when the consumer is ready. Other effects check fatal between events.
	if ev.Type != speech.EventAudioAccepted && ev.Type != speech.EventSessionCreated {
		select {
		case err := <-s.fatal:
			s.failSession(err)
			return false
		default:
		}
	}
	// Prefer immediate delivery when the consumer is ready; a wakeup may
	// interrupt a blocked delivery without consuming a sequence number.
	select {
	case s.events <- ev:
		s.mu.Lock()
		s.seq = ev.Seq
		s.mu.Unlock()
		return true
	default:
	}
	timer := s.clk.NewTimer(s.slowConsumer)
	defer timer.Stop()
	select {
	case s.events <- ev:
		s.mu.Lock()
		s.seq = ev.Seq
		s.mu.Unlock()
		return true
	case err := <-s.fatal:
		s.failSession(err)
		return false
	case <-s.cancelWake:
		s.handleCancel(command{})
		return false
	case <-s.wallC():
		s.expire()
		return false
	case <-s.idleC():
		s.expire()
		return false
	case <-timer.C():
		if s.expire() {
			return false
		}
	}
	s.failSession(speech.NewError(speech.CodeSlowConsumer,
		"session: the consumer of the session %q is too slow", s.id))
	return false
}

// emitTerminal delivers the terminal event. It waits a little longer than a
// regular event: the terminal event is the last one and the consumer may be
// about to catch up.
func (s *Session) emitTerminal(ev speech.Event) {
	s.mu.Lock()
	s.seq++
	ev.Seq = s.seq
	ev.SessionID = s.id
	s.mu.Unlock()

	timer := s.clk.NewTimer(s.slowConsumer + terminalEventGrace)
	defer timer.Stop()
	select {
	case s.events <- ev:
	case <-timer.C():
	}
}

// terminalError returns the error that ended the session, if any.
func (s *Session) terminalError() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	if s.state == speech.StateCanceled {
		return speech.NewError(speech.CodeCanceled, "session: the session %q was canceled", s.id)
	}
	return nil
}

// outcome returns the transcript of a finished session or the error that
// ended it.
func (s *Session) outcome() (speech.Transcript, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return speech.Transcript{}, s.err
	}
	if s.state == speech.StateCanceled {
		return speech.Transcript{}, speech.NewError(speech.CodeCanceled,
			"session: the session %q was canceled", s.id)
	}
	if s.state == speech.StateFailed {
		return speech.Transcript{}, speech.NewError(speech.CodeInternal,
			"session: the session %q failed", s.id)
	}
	return s.final, nil
}

// release frees the engine and the budget of the session. It is idempotent.
func (s *Session) release() error {
	s.releaseMu.Lock()
	s.releaseOnce.Do(func() { s.releaseErr = s.engine.Close() })
	drainingNow := false
	if draining, ok := s.engine.(interface{ CloseDone() <-chan struct{} }); ok {
		select {
		case <-draining.CloseDone():
			s.releaseErr = s.engine.Close()
		default:
			drainingNow = true
			s.engineDrainOnce.Do(func() { go func() { <-draining.CloseDone(); _ = s.release() }() })
		}
	}
	budgetErr := s.budget.Release()
	err := errors.Join(s.releaseErr, budgetErr)
	if drainingNow {
		err = errors.Join(speech.NewError(speech.CodeDeadlineExceeded, "session: engine cleanup is still in progress"), err)
	}
	s.releaseMu.Unlock()
	if budgetErr != nil {
		s.budget.WhenDrained(func() { _ = s.release() })
	} else if !drainingNow {
		s.releasedOnce.Do(func() {
			if s.onReleased != nil {
				s.onReleased()
			}
		})
	}
	return err
}

// reply answers a command.
func (s *Session) reply(cmd command, err error) {
	if cmd.reply == nil {
		return
	}
	cmd.reply <- err
}

// contextError maps the error of a context to a typed error.
func (s *Session) contextError(ctx context.Context) error {
	code := speech.CodeCanceled
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		code = speech.CodeDeadlineExceeded
	}
	return &speech.Error{
		Code:      code,
		Message:   ctx.Err().Error(),
		Retryable: code.Retryable(),
		RequestID: s.id,
		Cause:     ctx.Err(),
	}
}

// errorPayload builds the payload of a terminal error event.
func errorPayload(err error) speech.ErrorPayload {
	code := speech.CodeOf(err)
	message := err.Error()
	var typed *speech.Error
	if errors.As(err, &typed) {
		message = typed.Message
	}
	return speech.ErrorPayload{
		Error: speech.ErrorBody{
			Code:      code,
			Message:   message,
			Retryable: code.Retryable(),
		},
		Terminal: true,
	}
}
