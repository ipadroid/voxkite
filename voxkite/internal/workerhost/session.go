package workerhost

import (
	"context"
	"crypto/sha256"
	"sync"
	"time"

	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/protocol/ipc"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// Limits of the session route.
const (
	// audioQueueDepth is the number of audio frames that may wait for the
	// session. The queue is bounded, so a slow session cannot grow the
	// memory of the worker. A frame that does not fit cancels the session,
	// because the audio of a session must not have a gap.
	audioQueueDepth = 64
	// PCM already admitted to routes is bounded independently of the engine.
	maxHostIngressBytes    = 4 << 20
	maxSessionIngressBytes = 1 << 20
	// closeSessionGrace is the time that the worker waits for the
	// resources of a session to come back.
	closeSessionGrace = 5 * time.Second
	// closeSessionRetryDelay is the pause between two attempts to release
	// the resources of a session.
	closeSessionRetryDelay = 20 * time.Millisecond
)

// sessionRoute is one session of the peer.
//
// The route owns the UUID that the peer uses, the sequence number of the
// events of the session and the state that fences the events of an older
// generation.
type sessionRoute struct {
	// id is the UUID of the session on the wire.
	id string
	// uuid is the binary form of the id.
	uuid [16]byte
	// sess is the session of the runtime.
	sess speech.Session
	// format is the format of the audio frames of the session.
	format speech.AudioFormat
	// ctx stops audio delivery when the route is canceled or closed.
	ctx    context.Context
	cancel context.CancelFunc
	// audio carries the audio frames to the session.
	audio chan ipc.AudioFrame
	// audioDone is closed when the audio pump exits.
	audioDone chan struct{}
	// eventsDone is closed after all runtime events have been processed.
	eventsDone chan struct{}

	// mu guards the fields below.
	mu sync.Mutex
	// audioSealed records that no more frames can be added to audio.
	audioSealed bool
	// audioErr records an error that interrupted the audio drain.
	audioErr         error
	accepted         uint64
	lastSeq          uint64
	lastStart        uint64
	lastSize         int
	lastHash         [32]byte
	admissionPending chan struct{}
	// audioBytes includes queued frames and the frame currently in Feed.
	audioBytes int
	// seq is the sequence number of the last event of the session.
	seq uint64
	// nextAudioSeq is the sequence number that the next audio frame must
	// carry.
	nextAudioSeq uint64
	// nextStartSample is the offset that the next audio frame must carry.
	nextStartSample uint64
	// finishPending records that a finish command of the session is in
	// flight. The terminal event belongs to that command then.
	finishPending bool
	// cancelPending records that a cancel command of the session is in
	// flight. The terminal event belongs to that command then.
	cancelPending bool
	// terminalSent records that the terminal event of the session was sent.
	terminalSent bool
	// terminalState is the outcome observed or already sent by the route.
	terminalState speech.SessionState
}

// newSessionRoute creates the route of a session.
func newSessionRoute(ctx context.Context, sess speech.Session, format speech.AudioFormat) (*sessionRoute, error) {
	uuid, err := newUUID()
	if err != nil {
		return nil, err
	}
	sessionCtx, cancel := context.WithCancel(ctx)
	return &sessionRoute{
		id:              formatUUID(uuid),
		uuid:            uuid,
		sess:            sess,
		format:          format,
		ctx:             sessionCtx,
		cancel:          cancel,
		audio:           make(chan ipc.AudioFrame, audioQueueDepth),
		audioDone:       make(chan struct{}),
		eventsDone:      make(chan struct{}),
		nextAudioSeq:    1,
		nextStartSample: 0,
	}, nil
}

// nextSeq reserves the sequence number of the next event of the session.
func (s *sessionRoute) nextSeq() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	return s.seq
}

// terminalSequence reserves the sequence number of the terminal event of the
// session.
//
// It reports false when a terminal event was already sent or the session
// reached a different outcome.
func (s *sessionRoute) terminalSequence(state speech.SessionState) (uint64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.terminalSent || (s.terminalState != "" && s.terminalState != state) {
		return 0, false
	}
	s.terminalSent = true
	s.terminalState = state
	s.seq++
	return s.seq, true
}

// terminalStateOf returns the state that the terminal event of the session
// reported.
func (s *sessionRoute) terminalStateOf() speech.SessionState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.terminalState
}

// forwardSequence records the runtime's terminal outcome. Only the matching
// command can supply the terminal event in its reply.
func (s *sessionRoute) forwardSequence(ev speech.Event) (uint64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.terminalSent {
		return 0, false
	}
	state := stateOfEvent(ev.Type)
	s.terminalState = state
	if state == speech.StateFailed && s.audioErr == nil {
		s.audioErr = terminalEventError(ev.Payload)
	}
	if (state == speech.StateCompleted && s.finishPending) ||
		(state == speech.StateCanceled && s.cancelPending) {
		return 0, false
	}
	s.terminalSent = true
	s.seq++
	return s.seq, true
}

// beginFinish marks the finish command of the peer as in flight.
func (s *sessionRoute) beginFinish() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.finishPending = true
}

// endFinish marks the finish command of the peer as finished.
func (s *sessionRoute) endFinish() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.finishPending = false
}

// beginCancel marks the cancel command of the peer as in flight.
func (s *sessionRoute) beginCancel() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cancelPending = true
}

// endCancel marks the cancel command of the peer as finished.
func (s *sessionRoute) endCancel() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cancelPending = false
}

// acceptAudio checks an audio frame and puts it into the queue of the
// session.
//
// The sequence number and the offset of the frame must follow the frames
// that the session already received: the audio of a session must not have a
// gap.
func (s *sessionRoute) acceptAudio(frame ipc.AudioFrame, host *Host) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.audioSealed || s.ctx.Err() != nil {
		return speech.NewError(speech.CodeCanceled, "workerhost: the session is closed")
	}
	if frame.Seq != s.nextAudioSeq {
		return speech.NewError(speech.CodeInvalidArgument,
			"workerhost: the audio frame %d arrived, the session expected %d", frame.Seq, s.nextAudioSeq)
	}
	if frame.StartSample != s.nextStartSample {
		return speech.NewError(speech.CodeInvalidArgument,
			"workerhost: the audio frame starts at %d, the session expected %d",
			frame.StartSample, s.nextStartSample)
	}
	size := len(frame.PCM)
	host.ingressMu.Lock()
	if size > maxSessionIngressBytes-s.audioBytes || size > maxHostIngressBytes-host.ingressBytes {
		host.ingressMu.Unlock()
		return speech.NewError(speech.CodeBackpressure, "workerhost: the audio ingress byte budget is full")
	}
	s.audioBytes += size
	host.ingressBytes += size
	host.ingressMu.Unlock()

	select {
	case s.audio <- frame:
		s.nextAudioSeq++
		s.nextStartSample += uint64(len(frame.PCM) / 2)
		return nil
	default:
		host.ingressMu.Lock()
		s.audioBytes -= size
		host.ingressBytes -= size
		host.ingressMu.Unlock()
		return speech.NewError(speech.CodeBackpressure,
			"workerhost: the audio queue of the session is full")
	}
}

// releaseAudio is called by the pump after Feed returns or while draining a
// canceled route. Route then host is the same lock order as admission.
func (s *sessionRoute) releaseAudio(host *Host, size int) {
	s.mu.Lock()
	host.ingressMu.Lock()
	s.audioBytes -= size
	host.ingressBytes -= size
	host.ingressMu.Unlock()
	s.mu.Unlock()
}

// sealAudio stops admission and leaves queued frames available to the pump.
func (s *sessionRoute) sealAudio() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.audioSealed {
		s.audioSealed = true
		close(s.audio)
	}
}

// close stops admission and interrupts the audio pump without draining it.
func (s *sessionRoute) close() {
	s.mu.Lock()
	s.cancel()
	if !s.audioSealed {
		s.audioSealed = true
		close(s.audio)
	}
	s.mu.Unlock()
}

// waitAudio waits for the sealed queue and any in-flight Feed, or for an abort.
func (s *sessionRoute) waitAudio() error {
	select {
	case <-s.audioDone:
	case <-s.ctx.Done():
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.audioErr != nil {
		return s.audioErr
	}
	return s.ctx.Err()
}

// waitEvents waits for prior events to be queued before a terminal reply.
func (s *sessionRoute) waitEvents(ctx context.Context) error {
	select {
	case <-s.eventsDone:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// closeSession releases the resources of a session.
//
// Session.Close is idempotent and never returns CANCELED. It may return
// RESOURCE_EXHAUSTED, which means that the resources of the session are not
// back yet because a decoding that was still running holds its lease
// (ADR 0001-O). The session is closed in that case as well, so the worker
// waits for the lease and retries instead of treating the session as open.
func closeSession(ctx context.Context, clk clockLike, sess speech.Session) error {
	if sess == nil {
		return nil
	}
	deadline := time.Now().Add(closeSessionGrace)
	for {
		err := sess.Close()
		if speech.CodeOf(err) != speech.CodeResourceExhausted {
			return err
		}
		if time.Now().After(deadline) {
			return err
		}
		if err := clk.Sleep(ctx, closeSessionRetryDelay); err != nil {
			return err
		}
	}
}

// clockLike is the part of the clock that the cleanup path needs.
type clockLike interface {
	Sleep(ctx context.Context, d time.Duration) error
}

// isTerminalEvent reports whether the type is a terminal event of a session.
func isTerminalEvent(t speech.EventType) bool {
	switch t {
	case speech.EventSessionCompleted, speech.EventSessionCanceled, speech.EventError:
		return true
	default:
		return false
	}
}

// sessionEventEnvelope converts an event of the runtime into the envelope of
// the wire.
func sessionEventEnvelope(ev speech.Event, sessionID string, seq uint64, generation uint64) (protocol.Envelope, error) {
	env, err := protocol.EventToEnvelope(ev)
	if err != nil {
		return protocol.Envelope{}, err
	}
	env.SessionID = sessionID
	env.Seq = seq
	env.Generation = generation
	return env, nil
}

// forwardEvents forwards the events of a session to the peer.
func (r *router) forwardEvents(route *sessionRoute) {
	defer r.sessionEnded(route)
	defer close(route.eventsDone)

	for ev := range route.sess.Events() {
		r.forwardEvent(route, ev)
	}
}

// forwardEvent forwards one event of a session to the peer.
//
// A completed or canceled event can be answered by its matching command
// with the request ID of the peer. Other terminal outcomes are forwarded.
//
// The created event is dropped as well: the command that created the session
// answers it with the request id of the peer, so forwarding the event of the
// runtime would deliver a second session.created for one session.create.
// The sequence number of the session is not consumed by a dropped event.
func (r *router) forwardEvent(route *sessionRoute, ev speech.Event) {
	if ev.Type == speech.EventSessionCreated {
		return
	}
	if r.admission && isTerminalEvent(ev.Type) {
		route.mu.Lock()
		pending := route.admissionPending
		route.mu.Unlock()
		if pending != nil {
			select {
			case <-pending:
			case <-route.ctx.Done():
			}
		}
	}
	var (
		seq uint64
		ok  bool
	)
	if isTerminalEvent(ev.Type) {
		seq, ok = route.forwardSequence(ev)
	} else {
		seq = route.nextSeq()
		ok = true
	}
	if !ok {
		return
	}

	env, err := sessionEventEnvelope(ev, route.id, seq, r.currentGeneration())
	if err != nil {
		r.log.Warn("the event of the session could not be encoded", "code", speech.CodeOf(err))
		return
	}
	r.send(env)
}

// sessionEnded releases the resources of a session that reached its terminal
// state.
func (r *router) sessionEnded(route *sessionRoute) {
	r.mu.Lock()
	if _, ok := r.sessions[route.id]; ok {
		delete(r.sessions, route.id)
		r.host.stats.sessions.Add(-1)
	}
	r.mu.Unlock()

	route.close()
	if err := closeSession(r.ctx, r.clk, route.sess); err != nil {
		r.log.Warn("the session could not be released", "code", speech.CodeOf(err), "session", route.id)
	}
}

// feedAudio feeds the audio frames of a session into the runtime.
//
// The frames are fed in the order they arrived, because the audio of a
// session must not have a gap.
func (r *router) feedAudio(route *sessionRoute) {
	defer route.endAdmission()
	defer func() {
		route.sealAudio()
		for frame := range route.audio {
			size := len(frame.PCM)
			frame.PCM = nil
			route.releaseAudio(r.host, size)
		}
		close(route.audioDone)
	}()
	for {
		select {
		case <-route.ctx.Done():
			return
		case frame, ok := <-route.audio:
			if !ok {
				return
			}
			if route.ctx.Err() != nil {
				size := len(frame.PCM)
				frame.PCM = nil
				route.releaseAudio(r.host, size)
				return
			}
			size := len(frame.PCM)
			digest := sha256.Sum256(frame.PCM)
			err := route.sess.Feed(route.ctx, speech.AudioFrame{
				Format:      route.format,
				Data:        frame.PCM,
				StartSample: int64(frame.StartSample),
			})
			if r.admission {
				route.mu.Lock()
				if err == nil {
					route.accepted = frame.StartSample + uint64(size/2)
					route.lastSeq, route.lastStart, route.lastSize, route.lastHash = frame.Seq, frame.StartSample, size, digest
				}
				accepted := route.accepted
				route.mu.Unlock()
				r.sendPendingAdmission(route, frame, accepted, err)
			}
			frame.PCM = nil
			route.releaseAudio(r.host, size)
			if err != nil {
				if route.ctx.Err() == nil {
					route.mu.Lock()
					route.audioErr = err
					route.mu.Unlock()
					r.log.Warn("the audio frame was refused", "code", speech.CodeOf(err), "session", route.id)
					r.cancelSession(route, err)
				}
				return
			}
		}
	}
}

// stateOfEvent returns the state of a session that a terminal event
// reported.
func stateOfEvent(t speech.EventType) speech.SessionState {
	switch t {
	case speech.EventSessionCompleted:
		return speech.StateCompleted
	case speech.EventSessionCanceled:
		return speech.StateCanceled
	default:
		return speech.StateFailed
	}
}

// terminalEventError keeps the runtime's failure code for a waiting finish.
func terminalEventError(payload any) error {
	switch p := payload.(type) {
	case speech.ErrorPayload:
		return speech.NewError(p.Error.Code, "%s", p.Error.Message)
	case *speech.ErrorPayload:
		if p != nil {
			return speech.NewError(p.Error.Code, "%s", p.Error.Message)
		}
	}
	return nil
}

// handleAudio routes an audio frame to its session.
func (r *router) handleAudio(frame ipc.AudioFrame) {
	id := formatUUID(frame.SessionID)
	route := r.lookupSession(id)
	if route == nil {
		r.host.stats.unknownAudio.Add(1)
		r.log.Warn("the audio frame named an unknown session", "session", id)
		return
	}
	if r.admission {
		route.mu.Lock()
		duplicate := route.lastSeq != 0 && frame.Seq == route.lastSeq && frame.StartSample == route.lastStart && len(frame.PCM) == route.lastSize && sha256.Sum256(frame.PCM) == route.lastHash
		accepted := route.accepted
		route.mu.Unlock()
		if duplicate {
			r.sendAdmission(route, frame, accepted, nil)
			return
		}
	}
	if r.admission {
		route.mu.Lock()
		if route.admissionPending != nil {
			accepted := route.accepted
			route.mu.Unlock()
			err := speech.NewError(speech.CodeInvalidArgument, "workerhost: audio admission already pending")
			r.sendAdmission(route, frame, accepted, err)
			r.cancelSession(route, err)
			return
		}
		route.admissionPending = make(chan struct{})
		route.mu.Unlock()
	}
	if err := route.acceptAudio(frame, r.host); err != nil {
		if r.admission {
			route.mu.Lock()
			accepted := route.accepted
			route.mu.Unlock()
			r.sendPendingAdmission(route, frame, accepted, err)
		}
		// The audio of a session must not have a gap, so a frame with a
		// wrong sequence number or a wrong offset cancels the session.
		r.log.Warn("the audio frame was refused", "code", speech.CodeOf(err), "session", id)
		if speech.CodeOf(err) != speech.CodeCanceled {
			r.cancelSession(route, err)
		}
		return
	}
	r.host.stats.audio.Add(1)
}

// cancelSession cancels a session that broke the contract of the audio.
func (r *router) cancelSession(route *sessionRoute, reason error) {
	payload := speech.ErrorPayload{
		Error: speech.ErrorBody{
			Code:      speech.CodeOf(reason),
			Message:   r.errorMessage(reason),
			Retryable: false,
		},
		Terminal: true,
	}
	env, err := protocol.NewEnvelope(string(speech.EventError), payload)
	if err != nil {
		return
	}
	seq, ok := route.terminalSequence(speech.StateFailed)
	if !ok {
		return
	}
	route.close()
	env.SessionID = route.id
	env.Seq = seq
	env.Generation = r.currentGeneration()
	r.send(env)

	if err := route.sess.Cancel(); err != nil {
		r.log.Warn("the session could not be canceled", "code", speech.CodeOf(err), "session", route.id)
	}
}

func (r *router) sendAdmission(route *sessionRoute, frame ipc.AudioFrame, accepted uint64, cause error) {
	payload := protocol.AudioAdmissionPayload{FrameSeq: frame.Seq, StartSample: frame.StartSample, AcceptedSamples: accepted}
	if cause != nil {
		payload.Error = &speech.ErrorBody{Code: speech.CodeOf(cause), Message: r.errorMessage(cause), Retryable: false}
	}
	env, err := protocol.NewEnvelope(protocol.AudioAdmission, payload)
	if err != nil {
		r.log.Warn("audio admission could not be encoded", "code", speech.CodeOf(err))
		return
	}
	env.SessionID, env.Generation = route.id, r.currentGeneration()
	r.send(env)
}

func (s *sessionRoute) endAdmission() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.admissionPending != nil {
		close(s.admissionPending)
		s.admissionPending = nil
	}
}

func (r *router) sendPendingAdmission(route *sessionRoute, frame ipc.AudioFrame, accepted uint64, cause error) {
	route.mu.Lock()
	defer route.mu.Unlock()
	r.sendAdmission(route, frame, accepted, cause)
	if route.admissionPending != nil {
		close(route.admissionPending)
		route.admissionPending = nil
	}
}
