// This file implements the client side of the framed connection to a worker.
//
// The client sends the commands of the caller, matches every reply with the
// request that asked for it and turns the events of the worker into
// speech.Event values. Every request ends exactly once: by its reply, by the
// deadline of its task, by the cancellation of its context, by the cancel of
// its session or by the loss of the connection.
//
// The cancel of a session ends every request of that session, because the
// worker drops the work of a cancelled session and can never answer it
// (ADR 0001-R). The client never replays audio: a request that is lost with
// the worker fails with WORKER_LOST and the caller decides what to do with
// it.
//
// The events of a session are delivered by the goroutine of the session, so a
// consumer that is too slow never blocks the reader of the connection. The
// queue of a session is bounded: a consumer that is too slow fails its
// session with SLOW_CONSUMER instead of growing the memory of the client.
//
// This file is not a package comment; the package comment lives in doc.go.

package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ipadroid/voxkite/internal/clock"
	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/protocol/ipc"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// The limits of the client.
const (
	// defaultClientMaxPending is the number of requests that may wait for a
	// reply at the same time. The value is the limit of the wire contract.
	defaultClientMaxPending = 64
	// defaultClientEventBuffer is the capacity of the event channel of a
	// session.
	defaultClientEventBuffer = 64
	// defaultClientQueueFactor is the factor between the capacity of the
	// event channel of a session and the number of events that may wait in
	// its queue.
	defaultClientQueueFactor = 4
	// defaultClientRequestTimeout bounds one request that carries no
	// deadline of its own. A zero value disables the watchdog.
	defaultClientRequestTimeout = 0
)

// ClientOptions configures a Client.
type ClientOptions struct {
	// MaxPending is the number of requests that may wait for a reply at the
	// same time. A zero value selects the default of 64.
	MaxPending int
	// RequestTimeout bounds one request that carries no deadline of its own.
	// A zero value disables the watchdog.
	RequestTimeout time.Duration
	// EventBuffer is the capacity of the event channel of a session. A zero
	// value selects the default of 64 events.
	EventBuffer int
	// QueueFactor is the factor between the capacity of the event channel
	// of a session and the number of events that may wait in its queue. A
	// zero value selects the default of 4.
	QueueFactor int
	// Clock is the time source of the client. A nil value selects the clock
	// of the time package.
	Clock clock.Clock
	// Logger receives the structured logs of the client. A nil value
	// discards them.
	Logger *slog.Logger
}

// withDefaults returns a copy of o with the zero values replaced by the
// defaults of the client.
func (o ClientOptions) withDefaults() ClientOptions {
	if o.MaxPending <= 0 {
		o.MaxPending = defaultClientMaxPending
	}
	if o.EventBuffer <= 0 {
		o.EventBuffer = defaultClientEventBuffer
	}
	if o.QueueFactor <= 0 {
		o.QueueFactor = defaultClientQueueFactor
	}
	if o.Clock == nil {
		o.Clock = clock.New()
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return o
}

// Client is the client side of the framed connection to a worker.
//
// The client owns the connection: it closes it when it is closed. The client
// is safe for concurrent use.
type Client struct {
	conn *ipc.Conn
	log  *slog.Logger
	clk  clock.Clock

	// maxPending is the number of requests that may wait for a reply.
	maxPending int
	// requestTimeout bounds one request that carries no deadline.
	requestTimeout time.Duration
	// eventBuffer is the capacity of the event channel of a session.
	eventBuffer int
	// queueFactor is the factor between the event channel of a session and
	// its queue.
	queueFactor int

	// mu guards the fields below.
	mu sync.Mutex
	// pending holds the requests that wait for a reply.
	pending map[string]*pendingCall
	// sinks holds the event streams of the sessions.
	sinks map[string]*eventSink
	// closed records that the owner closed the client.
	closed bool
	// failed records that the connection ended.
	failed bool
	// failure holds the cause of the failure of the connection.
	failure             error
	heartbeatID         string
	heartbeatGeneration uint64
	heartbeatAck        chan struct{}
	generation          uint64
	wireSeq             uint64
	admission           bool
	rewrite             bool
	embedding           bool
	admissions          map[string]*pendingAdmission

	// reqSeq numbers the requests of the client.
	reqSeq atomic.Uint64

	// ctx stops the goroutines of the client.
	ctx context.Context
	// cancel stops the goroutines of the client.
	cancel context.CancelFunc
	// wg counts the goroutines of the client.
	wg sync.WaitGroup
	// closeOnce guards the closing of the client.
	closeOnce sync.Once
}

// NewClient returns a client of the connection.
//
// The client starts the reader of the connection right away, so the events of
// the worker are never missed. The client closes the connection when it is
// closed.
func NewClient(conn *ipc.Conn, opts ClientOptions) *Client {
	return newClient(conn, opts, 0)
}

func newClient(conn *ipc.Conn, opts ClientOptions, generation uint64) *Client {
	opts = opts.withDefaults()
	ctx, cancel := context.WithCancel(context.Background())
	c := &Client{
		conn:           conn,
		log:            opts.Logger,
		clk:            opts.Clock,
		maxPending:     opts.MaxPending,
		requestTimeout: opts.RequestTimeout,
		eventBuffer:    opts.EventBuffer,
		queueFactor:    opts.QueueFactor,
		generation:     generation,
		pending:        make(map[string]*pendingCall),
		sinks:          make(map[string]*eventSink),
		admissions:     make(map[string]*pendingAdmission),
		ctx:            ctx,
		cancel:         cancel,
	}
	c.wg.Add(1)
	go c.readLoop()
	return c
}

// NextRequestID returns a request id that is unique inside the client.
//
// The prefix of the id is the one of the client, so the ids of the client and
// the ids of the supervisor of the same connection never collide.
func (c *Client) NextRequestID() string {
	return fmt.Sprintf("cli-%d", c.reqSeq.Add(1))
}

// Err returns the cause of the failure of the connection.
//
// It returns nil while the connection is alive. A connection that ended fails
// with WORKER_LOST, a client that its owner closed fails with CANCELED.
func (c *Client) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.failure
}

// PendingCount returns the number of requests that wait for a reply.
func (c *Client) PendingCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.pending)
}

// Done is closed when the reader of the connection ended.
func (c *Client) Done() <-chan struct{} {
	return c.ctx.Done()
}

// Call sends a command to the worker and waits for its reply.
//
// The envelope must carry a request id: the reply of the worker is matched
// with it. A reply that carries an error envelope is returned as an error.
//
// The request ends exactly once. It ends with the reply of the worker, with
// DEADLINE_EXCEEDED when the request timeout of the client expires, with
// CANCELED or DEADLINE_EXCEEDED when the context of the caller ends, with
// CANCELED when the session of the request is cancelled and with WORKER_LOST
// when the worker is lost before it answered.
func (c *Client) Call(ctx context.Context, env protocol.Envelope) (protocol.Envelope, error) {
	return c.call(ctx, env, false)
}

// CancelSession asks the worker to drop work for a session. Accepted cancels
// settle existing requests for that session without replaying their audio.
func (c *Client) CancelSession(ctx context.Context, sessionID string) error {
	if sessionID == "" {
		return speech.NewError(speech.CodeInvalidArgument, "worker: the cancel needs a session id")
	}
	env, err := protocol.NewEnvelope(protocol.CmdSessionCancel, nil)
	if err != nil {
		return err
	}
	env.RequestID = c.NextRequestID()
	env.SessionID = sessionID
	c.mu.Lock()
	env.Generation = c.generation
	c.mu.Unlock()
	_, err = c.call(ctx, env, true)
	return err
}

// call assigns a unique wire identity to every attempt. Caller IDs are
// restored on replies and can safely be reused, including after cancellation.
func (c *Client) call(ctx context.Context, env protocol.Envelope, cancelSession bool) (protocol.Envelope, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if env.RequestID == "" {
		return protocol.Envelope{}, speech.NewError(speech.CodeInvalidArgument, "worker: the request must carry a request id")
	}
	if err := ctx.Err(); err != nil {
		return protocol.Envelope{}, contextError(err)
	}
	p := &pendingCall{requestID: env.RequestID, sessionID: env.SessionID, generation: env.Generation, command: env.Type, reply: make(chan callResult, 1)}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return protocol.Envelope{}, speech.NewError(speech.CodeUnavailable, "worker: the client is closed")
	}
	if c.failed {
		err := c.failure
		c.mu.Unlock()
		return protocol.Envelope{}, err
	}
	if err := ctx.Err(); err != nil {
		c.mu.Unlock()
		return protocol.Envelope{}, contextError(err)
	}
	if len(c.pending) >= c.maxPending {
		c.mu.Unlock()
		return protocol.Envelope{}, speech.NewError(speech.CodeResourceExhausted, "worker: %d requests are already pending", c.maxPending)
	}
	if c.wireSeq == ^uint64(0) {
		c.mu.Unlock()
		return protocol.Envelope{}, speech.NewError(speech.CodeResourceExhausted, "worker: request identities exhausted")
	}
	c.wireSeq++
	p.wireID = fmt.Sprintf("rpc-%d", c.wireSeq)
	env.RequestID = p.wireID
	if c.requestTimeout > 0 {
		p.timer = c.clk.NewTimer(c.requestTimeout)
	}
	c.pending[p.wireID] = p
	// Registration and queue admission are serialized with cancellation and
	// connection failure, so a retired request cannot be sent afterwards.
	err := c.conn.SendJSON(env)
	if err != nil {
		delete(c.pending, p.wireID)
		p.finish(callResult{err: err})
		c.mu.Unlock()
		return protocol.Envelope{}, c.sendFailure(err)
	}
	if c.generation == 0 && env.Generation != 0 {
		c.generation = env.Generation
	}
	if cancelSession {
		c.cancelSessionRequestsLocked(env.SessionID, p)
	}
	c.mu.Unlock()
	var timeoutC <-chan time.Time
	if p.timer != nil {
		timeoutC = p.timer.C()
	}
	select {
	case result := <-p.reply:
		return result.env, result.err
	case <-timeoutC:
		c.finishPending(p, callResult{err: speech.NewError(speech.CodeDeadlineExceeded, "worker: the request %q exceeded the task timeout of %s", p.requestID, c.requestTimeout)})
	case <-ctx.Done():
		c.finishPending(p, callResult{err: contextError(ctx.Err())})
	}
	result := <-p.reply
	return result.env, result.err
}

// SendAudio sends one audio frame to the worker.
//
// The frame must carry the sequence number and the offset of the session, so
// the audio of a session has no gap. A frame that the connection refuses was
// not sent: the caller keeps the frame and its numbers.
func (c *Client) SendAudio(a ipc.AudioFrame) error {
	if err := c.usable(); err != nil {
		return err
	}
	if err := c.conn.SendAudio(a); err != nil {
		return c.sendFailure(err)
	}
	return nil
}

// Subscribe returns the stream of the events of a session.
//
// The stream of a session that the worker already mentioned is returned as it
// is, so no event is lost between the creation of the session and the
// subscription of its events.
func (c *Client) Subscribe(sessionID string) *Subscription {
	return &Subscription{sink: c.ensureSink(sessionID)}
}

// Close ends the client and closes the connection.
//
// It is idempotent. Every request that waits for a reply ends with CANCELED
// and every session of the client is released.
func (c *Client) Close() error {
	var err error
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closed = true
		c.mu.Unlock()

		c.cancel()
		cause := speech.NewError(speech.CodeCanceled,
			"worker: the client was closed before the request was answered")
		c.failAll(cause)
		c.finishSinks(cause)
		err = c.conn.Close()
		c.wg.Wait()
	})
	return err
}

// usable reports whether the client accepts a request.
func (c *Client) usable() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return speech.NewError(speech.CodeUnavailable, "worker: the client is closed")
	}
	if c.failure != nil {
		return c.failure
	}
	return nil
}

// sendFailure maps the failure of a send to the error of the contract.
//
// A connection that broke lost its worker: the request fails with
// WORKER_LOST. A client that its owner closed fails with UNAVAILABLE.
func (c *Client) sendFailure(err error) error {
	c.mu.Lock()
	closed := c.closed
	failure := c.failure
	c.mu.Unlock()
	if failure != nil {
		return failure
	}
	if closed {
		return speech.NewError(speech.CodeUnavailable, "worker: the client is closed")
	}
	if speech.CodeOf(err) == speech.CodeUnavailable {
		return speech.NewError(speech.CodeWorkerLost,
			"worker: the connection to the worker failed before the request was answered")
	}
	return err
}

// readLoop reads the frames of the worker until the connection ends.
func (c *Client) readLoop() {
	defer c.wg.Done()
	for {
		frame, err := c.conn.ReadFrame()
		if err != nil {
			c.connectionLost(err)
			return
		}
		if frame.Kind != ipc.KindJSON {
			// The worker never sends audio to a client of the ASR
			// protocol: the audio of a session travels from the client
			// to the worker.
			c.log.Warn("worker: the worker sent a frame that is not a control frame")
			continue
		}
		env, err := ipc.DecodeJSON(frame)
		if err != nil {
			c.logError("worker: the worker sent an illegal frame", err)
			continue
		}
		c.handleEnvelope(env)
	}
}

// handleEnvelope routes one envelope of the worker.
//
// A reply ends the request that carries its request id. The events of a
// session carry the request id of the command they answer, so the reply and
// the event are the same envelope: the request ends and the event is
// delivered.
func (c *Client) handleEnvelope(env protocol.Envelope) {
	if env.Type == protocol.AudioAdmission {
		payload, err := env.DecodeAudioAdmission()
		if err != nil {
			return
		}
		c.mu.Lock()
		pending := c.admissions[env.SessionID]
		if env.Generation == c.generation && pending != nil && payload.FrameSeq == pending.seq && payload.StartSample == pending.start && ((payload.Error == nil && payload.AcceptedSamples == pending.end) || (payload.Error != nil && payload.AcceptedSamples == pending.start)) {
			select {
			case pending.reply <- admissionResult{payload: payload}:
			default:
			}
		}
		c.mu.Unlock()
		return
	}
	existingOnly := false
	c.mu.Lock()
	if env.Type == protocol.CmdPong && c.heartbeatID != "" && env.RequestID == c.heartbeatID && env.Generation == c.heartbeatGeneration {
		c.heartbeatID = ""
		select {
		case c.heartbeatAck <- struct{}{}:
		default:
		}
		c.mu.Unlock()
		return
	}
	if p := c.pending[env.RequestID]; p != nil {
		if env.Generation != p.generation || !p.accepts(env) {
			c.mu.Unlock()
			return
		}
		delete(c.pending, p.wireID)
		restoreErrorRequestID(&env, p.wireID, p.requestID)
		env.RequestID = p.requestID
		p.finish(callResult{env: env, err: replyError(env)})
		c.mu.Unlock()
	} else {
		generation := c.generation
		c.mu.Unlock()
		if generation != 0 && env.Generation != generation {
			return
		}
		// A late reply cannot resolve a different request. It may still
		// carry the terminal outcome of a session we already know about.
		existingOnly = env.RequestID != ""
	}
	if env.SessionID == "" || !protocol.IsEvent(env.Type) {
		return
	}
	terminal := env.Type == string(speech.EventSessionCompleted) || env.Type == string(speech.EventSessionCanceled)
	if env.Type == string(speech.EventError) {
		var body speech.ErrorPayload
		terminal = env.DecodePayload(&body) == nil && body.Terminal
	}
	if terminal {
		c.mu.Lock()
		if p := c.admissions[env.SessionID]; p != nil {
			select {
			case p.reply <- admissionResult{terminal: true, envelope: env}:
			default:
			}
		}
		c.mu.Unlock()
	}
	c.deliver(env, existingOnly)
}

// Restore the optional nested request ID as well as the envelope ID while
// preserving any extra fields sent by a compatible worker.
func restoreErrorRequestID(env *protocol.Envelope, wireID, callerID string) {
	if env.Type != protocol.TypeError || len(env.Payload) == 0 {
		return
	}
	var payload map[string]json.RawMessage
	if json.Unmarshal(env.Payload, &payload) != nil {
		return
	}
	var body map[string]json.RawMessage
	if json.Unmarshal(payload["error"], &body) != nil || body == nil {
		return
	}
	var id string
	if json.Unmarshal(body["request_id"], &id) != nil || id != wireID {
		return
	}
	encodedID, err := json.Marshal(callerID)
	if err != nil {
		return
	}
	body["request_id"] = encodedID
	encodedBody, err := json.Marshal(body)
	if err != nil {
		return
	}
	payload["error"] = encodedBody
	encodedPayload, err := json.Marshal(payload)
	if err == nil {
		env.Payload = encodedPayload
	}
}

// deliver hands one event of the worker to the session it belongs to.
func (c *Client) deliver(env protocol.Envelope, existingOnly bool) {
	ev, err := protocol.EnvelopeToEvent(env)
	if err != nil {
		c.logError("worker: the event of the worker is malformed", err)
		return
	}
	var sink *eventSink
	if existingOnly {
		if !isTerminalEvent(ev.Type) {
			return
		}
		if payload, ok := ev.Payload.(speech.ErrorPayload); ok && !payload.Terminal {
			return
		}
		c.mu.Lock()
		sink = c.sinks[ev.SessionID]
		c.mu.Unlock()
		if sink == nil {
			return
		}
	} else {
		sink = c.ensureSink(ev.SessionID)
	}
	sink.enqueue(ev)
	if isTerminalEvent(ev.Type) {
		// The channel of the session is closed after its terminal event.
		sink.finish(nil)
	}
}

// ensureSink returns the stream of the events of a session.
//
// The stream is created when the worker mentions the session for the first
// time, so an event that arrives before the subscription of the session is
// never lost.
func (c *Client) ensureSink(sessionID string) *eventSink {
	c.mu.Lock()
	defer c.mu.Unlock()
	sink, ok := c.sinks[sessionID]
	if ok {
		return sink
	}
	sink = newEventSink(sessionID, c.eventBuffer, c.eventBuffer*c.queueFactor)
	c.sinks[sessionID] = sink
	return sink
}

// finishPending settles only the exact registered attempt. If another path
// won, the waiter consumes that path's result instead.
func (c *Client) finishPending(p *pendingCall, result callResult) {
	c.mu.Lock()
	if c.pending[p.wireID] == p {
		delete(c.pending, p.wireID)
		p.finish(result)
		if (p.command == protocol.CmdTextRewrite || p.command == protocol.CmdEmbedding) && !c.closed && !c.failed && c.wireSeq != ^uint64(0) {
			// SendJSON only admits to the bounded writer queue. The original
			// command was admitted under this same lock, preserving order.
			c.wireSeq++
			command := protocol.CmdTextRewriteCancel
			if p.command == protocol.CmdEmbedding {
				command = protocol.CmdRequestCancel
			}
			env, err := protocol.NewEnvelope(command, protocol.RequestCancelPayload{TargetRequestID: p.wireID})
			if err == nil {
				env.RequestID = fmt.Sprintf("rpc-%d", c.wireSeq)
				env.Generation = p.generation
				if err := c.conn.SendJSON(env); err != nil {
					c.log.Debug("worker: standalone cancellation was not queued")
				}
			}
		}
	}
	c.mu.Unlock()
}

func (c *Client) cancelSessionRequestsLocked(sessionID string, keep *pendingCall) {
	for id, p := range c.pending {
		if p.sessionID != sessionID || p == keep {
			continue
		}
		delete(c.pending, id)
		p.finish(callResult{err: speech.NewError(speech.CodeCanceled, "worker: the task of the session %q was cancelled", sessionID)})
	}
}

// connectionLost ends the client after the connection broke.
//
// Every request that waits for a reply ends with WORKER_LOST: the worker was
// lost before it answered. The audio of the requests is never replayed.
func (c *Client) connectionLost(err error) {
	c.cancel()
	cause := speech.NewError(speech.CodeWorkerLost,
		"worker: the worker was lost before the request was answered")
	c.logError("worker: the connection to the worker failed", err)
	c.failAll(cause)
	c.finishSinks(cause)
}

// failAll ends every request that waits for a reply.
//
// Every request ends exactly once: the guard of the pending call delivers its
// result to the first caller only.
func (c *Client) failAll(cause error) {
	c.mu.Lock()
	if c.failed {
		c.mu.Unlock()
		return
	}
	c.failed = true
	c.failure = cause
	pending := c.pending
	c.pending = make(map[string]*pendingCall)
	c.mu.Unlock()

	for _, p := range pending {
		p.finish(callResult{err: cause})
	}
}

// finishSinks ends the streams of the sessions.
func (c *Client) finishSinks(cause error) {
	c.mu.Lock()
	sinks := c.sinks
	c.sinks = make(map[string]*eventSink)
	c.mu.Unlock()
	for _, sink := range sinks {
		sink.finish(cause)
	}
}

// logError writes a failure to the structured log.
//
// Only the code of the typed error of the contract is written. The raw error
// string may carry a path of the host or a credential, so it never reaches
// the log.
func (c *Client) logError(msg string, err error) {
	c.log.Warn(msg, "code", string(speech.CodeOf(err)))
}

// pendingCall is one request that waits for the reply of the worker.
type pendingCall struct {
	// requestID is the request id of the request.
	requestID  string
	wireID     string
	command    string
	generation uint64
	// sessionID is the session the request belongs to. It may be empty.
	sessionID string
	// reply carries the outcome of the request. It is buffered, so the
	// client never blocks on a caller that gave up.
	reply chan callResult
	// timer is the watchdog of the request. It is nil when the watchdog is
	// disabled.
	timer clock.Timer
	// once guards the termination of the request.
	once sync.Once
}

// accepts recognizes only replies defined for the original command.
func (p *pendingCall) accepts(env protocol.Envelope) bool {
	if env.Type == protocol.TypeError {
		return env.SessionID == "" || (p.sessionID != "" && env.SessionID == p.sessionID)
	}
	switch p.command {
	case protocol.CmdHello:
		return env.Type == protocol.CmdHelloAck && env.SessionID == ""
	case protocol.CmdPing:
		return env.Type == protocol.CmdPong && env.SessionID == ""
	case protocol.CmdSessionCreate, protocol.CmdTranscribeBegin:
		return env.Type == string(speech.EventSessionCreated) && env.SessionID != ""
	case protocol.CmdSessionFinish:
		return (env.Type == string(speech.EventSessionCompleted) && env.SessionID == p.sessionID) || (env.Type == protocol.TypeResponse && env.SessionID == "")
	case protocol.CmdSessionCancel:
		return (env.Type == string(speech.EventSessionCanceled) && env.SessionID == p.sessionID) || (env.Type == protocol.TypeResponse && env.SessionID == "")
	default:
		return env.Type == protocol.TypeResponse && env.SessionID == ""
	}
}

// callResult is the outcome of one request.
type callResult struct {
	// env holds the reply of the worker.
	env protocol.Envelope
	// err holds the error that ended the request.
	err error
}

// finish ends the request.
//
// The guard makes the request end exactly once, whichever path arrives first:
// the reply of the worker, the deadline of the task, the cancellation of the
// context or the loss of the connection.
func (p *pendingCall) finish(result callResult) {
	p.once.Do(func() {
		p.stop()
		p.reply <- result
	})
}

// stop stops the watchdog of the request.
func (p *pendingCall) stop() {
	if p.timer != nil {
		p.timer.Stop()
	}
}

// Subscription is the stream of the events of one session.
//
// The channel of the subscription is closed after the terminal event of the
// session. The consumer must keep reading it.
type Subscription struct {
	sink *eventSink
}

// Events returns the channel of the events of the session.
func (s *Subscription) Events() <-chan speech.Event { return s.sink.events }

// Err returns the cause of the failure of the session.
//
// It returns nil while the session is alive.
func (s *Subscription) Err() error { return s.sink.Err() }

// Close releases the subscription.
//
// It is idempotent. The events that were not delivered yet are dropped and
// the channel of the subscription is closed.
func (s *Subscription) Close() { s.sink.release() }

// eventSink delivers the events of one session.
//
// The events are queued by the reader of the connection and delivered by the
// goroutine of the session, so a consumer that is too slow never blocks the
// reader. The queue is bounded: a consumer that is too slow fails its
// session with SLOW_CONSUMER instead of growing the memory of the client.
type eventSink struct {
	// id is the id of the session.
	id string
	// events carries the events to the consumer.
	events chan speech.Event
	// maxQueue is the number of events that may wait in the queue.
	maxQueue int
	// notify wakes the goroutine of the session.
	notify chan struct{}
	// stop ends the goroutine of the session.
	stop chan struct{}
	// done is closed when the goroutine of the session ended.
	done chan struct{}

	// mu guards the fields below.
	mu sync.Mutex
	// queue holds the events that were not delivered yet.
	queue []speech.Event
	// finished records that the session reached its terminal event.
	finished bool
	// released records that the consumer released the subscription.
	released bool
	// err holds the cause of the failure of the session.
	err error
	// lastSeq is the sequence number of the last event.
	lastSeq uint64
	// dropped counts the events that were dropped.
	dropped int64
	// stopOnce guards the stopping of the session.
	stopOnce sync.Once
}

// newEventSink returns the stream of the events of a session.
//
// The goroutine of the session starts right away.
func newEventSink(id string, buffer, maxQueue int) *eventSink {
	s := &eventSink{
		id:       id,
		events:   make(chan speech.Event, buffer),
		maxQueue: maxQueue,
		notify:   make(chan struct{}, 1),
		stop:     make(chan struct{}),
		done:     make(chan struct{}),
	}
	go s.pump()
	return s
}

// enqueue puts one event into the queue of the session.
//
// A provisional partial and an optional statistic are dropped when the queue
// is full: the contract of the session allows it. Every other event fails the
// session with SLOW_CONSUMER, because a final result must never be lost.
func (s *eventSink) enqueue(ev speech.Event) {
	s.mu.Lock()
	if s.finished || s.released {
		s.mu.Unlock()
		return
	}
	if ev.Seq > s.lastSeq {
		s.lastSeq = ev.Seq
	}
	s.queue = append(s.queue, ev)
	overfull := len(s.queue) > s.maxQueue
	if overfull {
		s.queue = dropProvisional(s.queue)
	}
	if len(s.queue) > s.maxQueue {
		s.queue = nil
		s.err = speech.NewError(speech.CodeSlowConsumer,
			"worker: the consumer of the session %q is too slow", s.id)
		s.finished = true
	}
	s.mu.Unlock()
	s.signal()
}

// finish ends the session.
//
// The events that are still queued are delivered, the cause of the failure is
// delivered as the terminal error of the session and the channel of the
// session is closed.
func (s *eventSink) finish(cause error) {
	s.mu.Lock()
	if s.finished {
		s.mu.Unlock()
		return
	}
	s.finished = true
	if cause != nil && s.err == nil {
		s.err = cause
	}
	s.mu.Unlock()
	s.signal()
}

// release ends the session without a terminal event.
//
// The events that were not delivered yet are dropped and the channel of the
// session is closed.
func (s *eventSink) release() {
	s.mu.Lock()
	if s.released {
		s.mu.Unlock()
		return
	}
	s.released = true
	s.finished = true
	s.queue = nil
	s.mu.Unlock()
	s.stopOnce.Do(func() { close(s.stop) })
}

// Err returns the cause of the failure of the session.
func (s *eventSink) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

// Dropped returns the number of events that were dropped.
func (s *eventSink) Dropped() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dropped
}

// signal wakes the goroutine of the session.
func (s *eventSink) signal() {
	select {
	case s.notify <- struct{}{}:
	default:
	}
}

// pump delivers the events of the session to its consumer.
func (s *eventSink) pump() {
	defer close(s.done)
	defer close(s.events)

	for {
		s.mu.Lock()
		if len(s.queue) > 0 {
			ev := s.queue[0]
			s.queue = s.queue[1:]
			s.mu.Unlock()
			select {
			case s.events <- ev:
			case <-s.stop:
				return
			}
			continue
		}
		finished := s.finished
		err := s.err
		seq := s.lastSeq + 1
		s.mu.Unlock()

		if finished {
			if err != nil {
				select {
				case s.events <- terminalError(s.id, seq, err):
				case <-s.stop:
				}
			}
			return
		}
		select {
		case <-s.notify:
		case <-s.stop:
			return
		}
	}
}

// dropProvisional removes the provisional events of a queue.
//
// The contract of the session allows a client to drop a provisional partial
// and an optional statistic: they never carry a result that cannot be
// recovered.
func dropProvisional(queue []speech.Event) []speech.Event {
	kept := queue[:0]
	for _, ev := range queue {
		if droppableEvent(ev.Type) {
			continue
		}
		kept = append(kept, ev)
	}
	return kept
}

// terminalError builds the terminal error event of a session.
func terminalError(sessionID string, seq uint64, err error) speech.Event {
	return speech.Event{
		Type:      speech.EventError,
		SessionID: sessionID,
		Seq:       seq,
		Payload: speech.ErrorPayload{
			Error: speech.ErrorBody{
				Code:      speech.CodeOf(err),
				Message:   "worker: the session ended before it was answered",
				Retryable: false,
			},
			Terminal: true,
		},
	}
}

// isTerminalEvent reports whether the type ends a session.
func isTerminalEvent(t speech.EventType) bool {
	switch t {
	case speech.EventSessionCompleted, speech.EventSessionCanceled, speech.EventError:
		return true
	default:
		return false
	}
}

// droppableEvent reports whether a client may drop an event of the type.
//
// Only a provisional partial and an optional statistic may be dropped: they
// never carry a result that cannot be recovered.
func droppableEvent(t speech.EventType) bool {
	switch t {
	case speech.EventTranscriptPartial, speech.EventAudioAccepted:
		return true
	default:
		return false
	}
}

type admissionResult struct {
	payload  protocol.AudioAdmissionPayload
	terminal bool
	envelope protocol.Envelope
}
type pendingAdmission struct {
	seq, start, end uint64
	reply           chan admissionResult
}
