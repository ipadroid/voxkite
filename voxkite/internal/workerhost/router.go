package workerhost

import (
	"context"
	"errors"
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

// frameResult is one frame of the connection or the error that ended it.
type frameResult struct {
	// frame is the frame that was read.
	frame ipc.Frame
	// err is the error that ended the connection.
	err error
}

// router serves one connection of the peer.
type router struct {
	// host owns the router.
	host *Host
	// conn frames the reads and the writes of the connection.
	conn *ipc.Conn
	// framed counts the frames that the writer of the framing connection
	// did not write yet.
	framed *framedConn
	// peer is the connection of the transport.
	peer ipc.PeerConn
	// clk is the time source of the router.
	clk clock.Clock
	// log receives the structured logs of the connection.
	log *slog.Logger
	// redactor removes the private local paths from the logs.
	redactor *Redactor

	// ctx stops the goroutines of the connection.
	ctx context.Context
	// cancel stops the goroutines of the connection.
	cancel context.CancelFunc

	// mu guards the fields below.
	mu sync.Mutex
	// generation is the generation of the connection. A frame that carries
	// another generation belongs to an older worker and is dropped.
	generation       uint64
	admission        bool
	rewriteEnabled   bool
	embeddingEnabled bool
	// sessions holds the sessions of the peer by their UUID.
	sessions map[string]*sessionRoute
	// pending holds the requests of the peer that are not answered yet.
	pending *requestMap
	// lastPing is the time of the last heartbeat of the peer.
	lastPing time.Time
	// missed is the number of heartbeats that the peer missed.
	missed int
	// closed records that the connection was closed.
	closed bool

	// capsOnce guards the capabilities of the runtime.
	capsOnce sync.Once
	// caps holds the capabilities of the runtime.
	caps speech.Capabilities
	// capsErr holds the error of the capabilities of the runtime.
	capsErr error

	// shutdown records that the connection must end.
	shutdown atomic.Bool
}

// newRouter creates the router of a connection.
func newRouter(host *Host, peer ipc.PeerConn) *router {
	framed := newFramedConn(peer)
	return &router{
		host:     host,
		conn:     ipc.NewConn(framed, 0),
		framed:   framed,
		peer:     peer,
		clk:      host.clk,
		log:      host.log,
		redactor: host.redactor,
		sessions: make(map[string]*sessionRoute),
		pending:  newRequestMap(host.opts.MaxPending),
	}
}

// serve runs the protocol of the connection.
func (r *router) serve(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	r.ctx = ctx
	r.cancel = cancel
	defer cancel()

	// A decoded frame is handed directly to the router. This keeps the
	// reader from accumulating a second queue outside the route PCM budget.
	frames := make(chan frameResult)
	go r.readLoop(frames)

	if err := r.handshake(frames); err != nil {
		r.teardown()
		return err
	}

	heartbeat := r.clk.NewTimer(r.host.opts.HeartbeatInterval)
	defer heartbeat.Stop()

	for {
		select {
		case <-ctx.Done():
			r.teardown()
			return speech.NewError(speech.CodeCanceled, "workerhost: the connection was canceled")
		case <-r.conn.Done():
			err := r.conn.WriteError()
			r.teardown()
			if err != nil {
				return speech.WrapError(speech.CodeUnavailable, err, "workerhost: the writer failed")
			}
			return nil
		case <-heartbeat.C():
			r.checkHeartbeat()
			heartbeat.Reset(r.host.opts.HeartbeatInterval)
		case res, ok := <-frames:
			if !ok {
				r.teardown()
				return nil
			}
			if res.err != nil {
				err := r.frameError(res.err)
				r.teardown()
				return err
			}
			r.handleFrame(res.frame)
			if r.shutdown.Load() {
				r.teardown()
				return nil
			}
		}
	}
}

// readLoop reads the frames of the connection.
func (r *router) readLoop(out chan<- frameResult) {
	defer close(out)

	for {
		frame, err := r.conn.ReadFrame()
		if err != nil {
			select {
			case out <- frameResult{err: err}:
			case <-r.ctx.Done():
			}
			return
		}
		select {
		case out <- frameResult{frame: frame}:
		case <-r.ctx.Done():
			return
		}
	}
}

// frameError maps the error of the reader to the error of the contract.
//
// The end of the stream is not a failure: the peer closed the connection.
func (r *router) frameError(err error) error {
	if errors.Is(err, io.EOF) {
		return nil
	}
	return speech.WrapError(speech.CodeUnavailable, err, "workerhost: the connection failed")
}

// teardown ends the connection.
//
// It stops the admission, closes the sessions of the peer, terminates every
// request that is still pending and closes the connection. Nothing of the
// connection survives the teardown.
func (r *router) teardown() {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	r.closed = true
	sessions := make([]*sessionRoute, 0, len(r.sessions))
	for _, route := range r.sessions {
		sessions = append(sessions, route)
	}
	r.sessions = make(map[string]*sessionRoute)
	r.mu.Unlock()

	r.cancel()

	for _, route := range sessions {
		r.host.stats.sessions.Add(-1)
		route.close()
		// The cleanup waits for the resources of the session with a
		// context of its own: the context of the connection is already
		// canceled at that moment.
		if err := closeSession(context.Background(), r.clk, route.sess); err != nil {
			r.log.Warn("the session could not be released",
				"code", speech.CodeOf(err),
				"session", route.id)
		}
	}

	if failed := r.pending.failAll(speech.NewError(speech.CodeUnavailable,
		"workerhost: the connection ended before the request was answered")); failed > 0 {
		r.host.stats.pending.Add(int64(-failed))
	}

	// The frames that the host queued must reach the peer before the
	// connection is closed: the framing connection drops the frames of its
	// queue when it is closed.
	if !r.framed.flushed(flushTimeout) {
		r.log.Warn("the frames of the queue did not reach the peer in time")
	}
	if err := r.conn.Close(); err != nil {
		r.log.Warn("the connection could not be closed", "code", speech.CodeOf(err))
	}
}

// handshake performs the handshake of the connection.
//
// The major version of the peer must match the major version of the wire
// contract, otherwise the connection is refused. The minor version is
// negotiated with the capabilities of the peer.
func (r *router) handshake(frames <-chan frameResult) error {
	timer := r.clk.NewTimer(r.host.opts.StartupTimeout)
	defer timer.Stop()

	var res frameResult
	select {
	case <-r.ctx.Done():
		return speech.NewError(speech.CodeCanceled, "workerhost: the connection was canceled")
	case <-timer.C():
		return speech.NewError(speech.CodeDeadlineExceeded, "workerhost: the handshake timed out")
	case res = <-frames:
	}
	if res.err != nil {
		return r.frameError(res.err)
	}

	env, err := ipc.DecodeJSON(res.frame)
	if err != nil {
		r.log.Warn("the handshake is not a valid envelope", "code", speech.CodeOf(err))
		return speech.NewError(speech.CodeInvalidArgument, "workerhost: the handshake is not a valid envelope")
	}
	if env.Type != protocol.CmdHello {
		err := speech.NewError(speech.CodeInvalidArgument, "workerhost: the first command must be the handshake")
		r.sendHandshakeError(env.RequestID, err)
		return err
	}

	var payload protocol.HelloPayload
	if err := env.DecodePayload(&payload); err != nil {
		r.sendHandshakeError(env.RequestID, err)
		return err
	}
	if payload.ProtocolMajor != protocol.Version {
		err := speech.NewError(speech.CodeUnsupported, "workerhost: the protocol version is not supported")
		r.sendHandshakeError(env.RequestID, err)
		return err
	}

	generation := env.Generation
	if r.host.opts.Generation != 0 && generation != 0 && generation != r.host.opts.Generation {
		err := speech.NewError(speech.CodeUnsupported, "workerhost: the generation of the connection is not served")
		r.sendHandshakeError(env.RequestID, err)
		return err
	}
	if generation == 0 {
		generation = r.host.opts.Generation
	}
	r.setGeneration(generation)

	common := negotiateCapabilities(r.host.opts.Capabilities, payload.Capabilities)
	negotiated := common[:0]
	for _, cap := range common {
		if cap == protocol.CmdTextRewrite || cap == protocol.EmbeddingV1 {
			offered := false
			for _, want := range payload.Capabilities {
				if want == cap {
					offered = true
					break
				}
			}
			if !offered || env.Generation == 0 {
				continue
			}
			switch cap {
			case protocol.CmdTextRewrite:
				r.rewriteEnabled = true
			case protocol.EmbeddingV1:
				if _, ok := r.host.opts.Runtime.(speech.EmbeddingRuntime); !ok {
					continue
				}
				r.embeddingEnabled = true
			}
		}
		if cap == protocol.AudioAdmission {
			if generation == 0 {
				continue
			}
			r.admission = true
		}
		negotiated = append(negotiated, cap)
	}
	common = negotiated
	ack, err := protocol.NewEnvelope(protocol.CmdHelloAck, protocol.HelloAckPayload{
		ProtocolMajor: protocol.Version,
		ProtocolMinor: negotiateMinor(r.host.opts.MinorVersion, payload.ProtocolMinor),
		Capabilities:  common,
		ServerVersion: r.host.opts.Version,
	})
	if err != nil {
		return err
	}
	ack.RequestID = env.RequestID
	ack.Generation = generation
	r.notePing()
	r.framed.queued()
	if err := r.conn.SendJSON(ack); err != nil {
		r.framed.unqueued()
		return speech.WrapError(speech.CodeUnavailable, err, "workerhost: the handshake could not be answered")
	}
	return nil
}

// setGeneration records the generation of the connection.
func (r *router) setGeneration(generation uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.generation = generation
}

// currentGeneration returns the generation of the connection.
func (r *router) currentGeneration() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.generation
}

// handleFrame dispatches one frame of the connection.
func (r *router) handleFrame(frame ipc.Frame) {
	switch frame.Kind {
	case ipc.KindJSON:
		env, err := ipc.DecodeJSON(frame)
		if err != nil {
			r.log.Warn("the frame is not a valid envelope", "code", speech.CodeOf(err))
			r.shutdown.Store(true)
			return
		}
		r.handleEnvelope(env)
	case ipc.KindAudio:
		r.handleAudio(frame.Audio)
	default:
		r.log.Warn("the frame has an unknown kind", "kind", frame.Kind)
		r.shutdown.Store(true)
	}
}

// handleEnvelope dispatches one command of the peer.
//
// The control commands never wait for the heavy work of the connection: they
// are answered from the read loop or from a goroutine of their own, so a
// decoding that runs for minutes never delays a heartbeat.
func (r *router) handleEnvelope(env protocol.Envelope) {
	if env.Generation != 0 && env.Generation != r.currentGeneration() {
		// The frame belongs to an older worker: the events of a session of
		// an older generation must not mix into this connection.
		r.host.stats.stale.Add(1)
		r.log.Debug("the frame of an older generation was dropped", "command", env.Type)
		return
	}
	r.host.stats.commands.Add(1)

	req := newRequest(env.RequestID, env.Type)
	var standaloneCtx context.Context
	if env.Type == protocol.CmdTextRewrite || env.Type == protocol.CmdEmbedding {
		standaloneCtx, req.cancel = context.WithCancel(r.ctx)
	}
	if err := r.addRequest(req); err != nil {
		if req.cancel != nil {
			req.cancel()
		}
		r.log.Warn("the request was refused", "code", speech.CodeOf(err), "command", env.Type)
		if errors.Is(err, errDuplicateRequest) {
			// A reply with this ID could be mistaken for the original request.
			// Retire the connection rather than issue an ambiguous response.
			r.shutdown.Store(true)
			if err := r.conn.Close(); err != nil {
				r.log.Warn("the connection could not be closed", "code", speech.CodeOf(err))
			}
			return
		}
		r.sendError(env.RequestID, err)
		return
	}

	switch env.Type {
	case protocol.CmdEmbedding:
		r.host.stats.heavy.Add(1)
		go r.handleEmbedding(standaloneCtx, env, req)
	case protocol.CmdRequestCancel:
		r.host.stats.control.Add(1)
		r.handleEmbeddingCancel(env, req)
	case protocol.CmdTextRewrite:
		r.host.stats.heavy.Add(1)
		go r.handleRewrite(standaloneCtx, env, req)
	case protocol.CmdTextRewriteCancel:
		r.host.stats.control.Add(1)
		r.handleRewriteCancel(env, req)
	case protocol.CmdPing:
		r.host.stats.control.Add(1)
		r.host.stats.heartbeats.Add(1)
		r.notePing()
		r.replyPong(env.RequestID)
		r.removeRequest(req.id)
	case protocol.CmdShutdown:
		r.host.stats.control.Add(1)
		r.replyResponse(env.RequestID, map[string]any{"state": "SHUTTING_DOWN"})
		r.removeRequest(req.id)
		r.shutdown.Store(true)
	case protocol.CmdRuntimeMetrics:
		// The command is a control command: it never takes the heavy slot
		// of the runtime and the read loop answers it at once, so the
		// work of a session never delays it.
		r.host.stats.control.Add(1)
		r.replyRuntimeMetrics(env.RequestID)
		r.removeRequest(req.id)
	case protocol.CmdSessionCancel:
		r.host.stats.control.Add(1)
		go r.handleCancel(env, req)
	case protocol.CmdModelUnload, protocol.CmdModelStatus:
		r.host.stats.control.Add(1)
		go r.handleModelControl(env, req)
	case protocol.CmdSessionCreate, protocol.CmdTranscribeBegin:
		r.host.stats.heavy.Add(1)
		go r.handleSessionCreate(env, req)
	case protocol.CmdSessionFinish:
		r.host.stats.heavy.Add(1)
		route := r.lookupSession(env.SessionID)
		if route != nil {
			// Seal admission in wire order, before dispatching later frames.
			route.sealAudio()
		}
		go r.handleSessionFinish(env, req, route)
	case protocol.CmdModelLoad:
		r.host.stats.heavy.Add(1)
		go r.handleModelLoad(env, req)
	case protocol.CmdModelList, protocol.CmdRuntimeCapabilities:
		r.host.stats.heavy.Add(1)
		go r.handleCapabilities(env, req)
	case protocol.CmdSessionFeed:
		r.sendError(env.RequestID, speech.NewError(speech.CodeUnsupported,
			"workerhost: the audio of a session travels in an audio frame"))
		r.removeRequest(req.id)
	case protocol.CmdHello:
		r.sendError(env.RequestID, speech.NewError(speech.CodeInvalidArgument,
			"workerhost: the handshake was already done"))
		r.removeRequest(req.id)
	default:
		r.sendError(env.RequestID, speech.NewError(speech.CodeInvalidArgument,
			"workerhost: the command is not known"))
		r.removeRequest(req.id)
	}
}

// notePing records the heartbeat of the peer.
func (r *router) notePing() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lastPing = r.clk.Now()
	r.missed = 0
}

// checkHeartbeat counts the heartbeats that the peer missed.
//
// The judgement about the health of the worker belongs to the supervisor
// (G14-1); the host only counts the misses and reports them.
func (r *router) checkHeartbeat() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.lastPing.IsZero() {
		r.lastPing = r.clk.Now()
		return
	}
	if r.clk.Now().Sub(r.lastPing) <= r.host.opts.HeartbeatInterval {
		r.missed = 0
		return
	}
	r.missed++
	r.host.stats.heartbeatMisses.Add(1)
}

// addRequest registers a request of the peer.
func (r *router) addRequest(req *request) error {
	if err := r.pending.add(req); err != nil {
		return err
	}
	r.host.stats.pending.Add(1)
	return nil
}

// removeRequest forgets a request that was answered.
func (r *router) removeRequest(id string) {
	if r.pending.remove(id) {
		r.host.stats.pending.Add(-1)
	}
}

// lookupSession returns the route of a session of the peer.
func (r *router) lookupSession(id string) *sessionRoute {
	if id == "" {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sessions[id]
}

// validateAudioFormat checks the format of the audio frames of a session.
//
// The audio frames of the wire format carry PCM16 little endian samples, so
// a session of the peer must use the canonical format.
func validateAudioFormat(format speech.AudioFormat) error {
	if format.Encoding != speech.EncodingPCM16 {
		return speech.NewError(speech.CodeInvalidArgument,
			"workerhost: the audio of a session must be PCM16 little endian")
	}
	if format.Channels != 1 {
		return speech.NewError(speech.CodeInvalidArgument,
			"workerhost: the audio of a session must have one channel")
	}
	if format.SampleRate != 16000 {
		return speech.NewError(speech.CodeInvalidArgument,
			"workerhost: the audio of a session must run at 16000 Hz")
	}
	return nil
}
