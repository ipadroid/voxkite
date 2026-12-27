package workerhost

import (
	"context"
	"encoding/json"

	"github.com/ipadroid/voxkite/internal/resource"

	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/protocol/ipc"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// replyRuntimeMetrics answers the runtime metrics command of the peer.
//
// The answer carries the state of the adaptive slicing state machine of the
// worker. The field is omitted when the worker holds no state machine.
//
// The command is answered from the read loop: the read of the registry is
// short and never waits for the work of a session.
func (r *router) replyRuntimeMetrics(requestID string) {
	var payload protocol.RuntimeMetricsPayload
	if state, ok := AdaptiveStateOf(r.host.opts.Metrics); ok {
		value := state
		payload.AdaptiveState = &value
	}
	if reporter, ok := r.host.opts.Runtime.(interface{ BudgetSnapshot() resource.Snapshot }); ok {
		s := reporter.BudgetSnapshot()
		budget := protocol.AudioBudgetPayload{
			TotalBytes: s.TotalBytes, UsedBytes: s.UsedBytes, FreeBytes: s.FreeBytes,
			UncappedBytes: s.UncappedBytes, GlobalBytes: s.GlobalBytes,
			ActiveLeases: s.ActiveLeases, Rejected: s.Rejected,
			ByCategory: make(map[string]int64, len(s.ByCategory)),
		}
		for category, used := range s.ByCategory {
			budget.ByCategory[category.String()] = used
		}
		payload.AudioBudget = &budget
	}
	r.replyResponse(requestID, payload)
}

// handleCancel answers a cancel command of the peer.
//
// The command runs in its own goroutine, because the cancellation of a
// session may wait for the native call that is running. The control channel
// of the connection stays free while the cancellation runs.
func (r *router) handleCancel(env protocol.Envelope, req *request) {
	defer r.removeRequest(req.id)

	route := r.lookupSession(env.SessionID)
	if route == nil {
		r.sendError(env.RequestID, speech.NewError(speech.CodeInvalidArgument,
			"workerhost: the session does not exist"))
		return
	}

	route.beginCancel()
	route.close()
	if err := route.sess.Cancel(); err != nil {
		route.endCancel()
		r.sendError(env.RequestID, err)
		return
	}

	if err := route.waitEvents(r.ctx); err != nil {
		r.sendError(env.RequestID, err)
		return
	}

	seq, ok := route.terminalSequence(speech.StateCanceled)
	if !ok {
		// The terminal event of the session was already sent, so the
		// session reached another terminal state.
		state := route.terminalStateOf()
		if state == "" {
			state = speech.StateCanceled
		}
		r.replyResponse(env.RequestID, map[string]any{"session_id": route.id, "state": string(state)})
		return
	}
	canceled, err := protocol.NewEnvelope(string(speech.EventSessionCanceled),
		speech.SessionCanceledPayload{Reason: "canceled by the peer"})
	if err != nil {
		r.sendError(env.RequestID, err)
		return
	}
	canceled.RequestID = env.RequestID
	canceled.SessionID = route.id
	canceled.Seq = seq
	canceled.Generation = r.currentGeneration()
	r.send(canceled)
}

// handleSessionCreate answers a session creation of the peer.
//
// The session belongs to the runtime of the host. The host never creates a
// provider and never loads a model itself: the runtime of the host does
// that, and the lazy load of a model has its own deadline.
func (r *router) handleSessionCreate(env protocol.Envelope, req *request) {
	defer r.removeRequest(req.id)

	var payload protocol.SessionCreatePayload
	if len(env.Payload) > 0 {
		if err := env.DecodePayload(&payload); err != nil {
			r.sendError(env.RequestID, err)
			return
		}
	}
	if err := speech.ValidatePurposeMode(payload.Purpose, payload.Mode); err != nil {
		r.sendError(env.RequestID, err)
		return
	}
	if env.Type != protocol.CmdTranscribeBegin && payload.WordTimestamps {
		r.sendError(env.RequestID, speech.NewError(speech.CodeInvalidArgument,
			"workerhost: word_timestamps is only supported on transcribe.begin"))
		return
	}
	format := speech.FormatPCM16Mono16k
	if payload.Audio != nil {
		format = *payload.Audio
	}
	if err := validateAudioFormat(format); err != nil {
		r.sendError(env.RequestID, err)
		return
	}

	ctx, cancel := context.WithTimeout(r.ctx, r.host.opts.ModelTimeout)
	defer cancel()

	sess, err := r.host.opts.Runtime.NewSession(ctx, speech.SessionConfig{
		Model:          payload.Model,
		Language:       payload.Language,
		Mode:           payload.Mode,
		Purpose:        payload.Purpose,
		Format:         format,
		Segmentation:   payload.Segmentation,
		Preview:        payload.Preview,
		WordTimestamps: env.Type == protocol.CmdTranscribeBegin && payload.WordTimestamps,
	})
	if err != nil {
		r.log.Warn("the session could not be created", "code", speech.CodeOf(err))
		r.sendError(env.RequestID, err)
		return
	}

	route, err := newSessionRoute(r.ctx, sess, format)
	if err != nil {
		_ = sess.Close()
		r.sendError(env.RequestID, err)
		return
	}

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		route.close()
		_ = sess.Close()
		r.sendError(env.RequestID, speech.NewError(speech.CodeUnavailable,
			"workerhost: the connection is closed"))
		return
	}
	r.sessions[route.id] = route
	r.mu.Unlock()
	r.host.stats.sessions.Add(1)

	go r.forwardEvents(route)
	go r.feedAudio(route)

	created, err := protocol.NewEnvelope(string(speech.EventSessionCreated), speech.SessionCreatedPayload{
		Streaming:    r.streamingOf(),
		Segmentation: r.segmentationOf(payload.Segmentation),
		SampleRate:   format.SampleRate,
	})
	if err != nil {
		r.sendError(env.RequestID, err)
		return
	}
	created.RequestID = env.RequestID
	created.SessionID = route.id
	created.Seq = route.nextSeq()
	created.Generation = r.currentGeneration()
	r.send(created)
}

// handleSessionFinish answers a finish command of the peer.
//
// The command waits for the transcript of the session, so it runs in its own
// goroutine: the control channel of the connection stays free while the
// session drains.
func (r *router) handleSessionFinish(env protocol.Envelope, req *request, route *sessionRoute) {
	defer r.removeRequest(req.id)

	if route == nil {
		r.sendError(env.RequestID, speech.NewError(speech.CodeInvalidArgument,
			"workerhost: the session does not exist"))
		return
	}

	if err := route.waitAudio(); err != nil {
		r.sendError(env.RequestID, err)
		return
	}

	route.beginFinish()
	transcript, err := route.sess.Finish(r.ctx)
	if err != nil {
		route.endFinish()
		r.sendError(env.RequestID, err)
		return
	}

	// The runtime can return before its buffered admission and transcript
	// events have been forwarded. Queue them before the terminal reply.
	if err := route.waitEvents(r.ctx); err != nil {
		r.sendError(env.RequestID, err)
		return
	}

	seq, ok := route.terminalSequence(speech.StateCompleted)
	if !ok {
		// The terminal event of the session was already sent, so the
		// command is answered with the result of the session.
		raw, err := json.Marshal(map[string]any{
			"session_id": route.id,
			"state":      string(speech.StateCompleted),
			"transcript": transcript,
		})
		if err != nil {
			r.sendError(env.RequestID, wrapInternal(err, "workerhost: the result cannot be encoded"))
			return
		}
		reply, err := protocol.NewEnvelope(protocol.TypeResponse, protocol.ResponsePayload{Result: raw})
		if err != nil {
			r.sendError(env.RequestID, err)
			return
		}
		reply.RequestID = env.RequestID
		reply.Generation = r.currentGeneration()
		if !ipcEnvelopeFits(reply) {
			r.sendError(env.RequestID, speech.NewError(speech.CodeResourceExhausted,
				"workerhost: the transcript exceeds the IPC frame limit"))
			return
		}
		r.send(reply)
		return
	}
	completed, err := protocol.NewEnvelope(string(speech.EventSessionCompleted), transcript)
	if err != nil {
		r.sendError(env.RequestID, err)
		return
	}
	completed.RequestID = env.RequestID
	completed.SessionID = route.id
	completed.Seq = seq
	completed.Generation = r.currentGeneration()
	if !ipcEnvelopeFits(completed) {
		r.sendError(env.RequestID, speech.NewError(speech.CodeResourceExhausted,
			"workerhost: the transcript exceeds the IPC frame limit"))
		return
	}
	r.send(completed)
}

// ipcEnvelopeFits reports whether the encoded envelope fits into one JSON
// frame, including the one byte frame kind.
func ipcEnvelopeFits(env protocol.Envelope) bool {
	raw, err := protocol.Encode(env)
	return err == nil && len(raw)+1 <= ipc.MaxFrameBytes
}

// handleModelControl answers the model commands of the peer that do not
// load a model.
//
// The commands run in their own goroutine: the unload of a model waits for
// the lease of the model, and the control channel of the connection must stay
// free while it waits.
func (r *router) handleModelControl(env protocol.Envelope, req *request) {
	defer r.removeRequest(req.id)

	controller, ok := r.host.opts.Runtime.(ModelController)
	if !ok {
		r.sendError(env.RequestID, speech.NewError(speech.CodeUnsupported,
			"workerhost: the runtime does not control the models"))
		return
	}
	ref, err := r.modelRef(env)
	if err != nil {
		r.sendError(env.RequestID, err)
		return
	}

	ctx, cancel := context.WithTimeout(r.ctx, r.host.opts.ModelTimeout)
	defer cancel()

	var status protocol.ModelStatusPayload
	if env.Type == protocol.CmdModelUnload {
		status, err = controller.UnloadModel(ctx, ref.Model)
	} else {
		status, err = controller.ModelStatus(ctx, ref.Model)
	}
	if err != nil {
		r.sendError(env.RequestID, err)
		return
	}
	r.replyResponse(env.RequestID, status)
}

// handleModelLoad answers a model load of the peer.
func (r *router) handleModelLoad(env protocol.Envelope, req *request) {
	defer r.removeRequest(req.id)

	loader, ok := r.host.opts.Runtime.(ModelLoader)
	if !ok {
		r.sendError(env.RequestID, speech.NewError(speech.CodeUnsupported,
			"workerhost: the runtime does not load the models on demand"))
		return
	}
	ref, err := r.modelRef(env)
	if err != nil {
		r.sendError(env.RequestID, err)
		return
	}

	ctx, cancel := context.WithTimeout(r.ctx, r.host.opts.ModelTimeout)
	defer cancel()

	status, err := loader.LoadModel(ctx, ref.Model)
	if err != nil {
		r.sendError(env.RequestID, err)
		return
	}
	r.replyResponse(env.RequestID, status)
}

// handleCapabilities answers the capability commands of the peer.
func (r *router) handleCapabilities(env protocol.Envelope, req *request) {
	defer r.removeRequest(req.id)

	caps, err := r.capabilities()
	if err != nil {
		r.sendError(env.RequestID, err)
		return
	}
	if env.Type == protocol.CmdModelList {
		r.replyResponse(env.RequestID, map[string]any{"models": caps.Models})
		return
	}
	r.replyResponse(env.RequestID, caps)
}

// modelRef decodes the model of a model command.
func (r *router) modelRef(env protocol.Envelope) (protocol.ModelRef, error) {
	var ref protocol.ModelRef
	if err := env.DecodePayload(&ref); err != nil {
		return ref, err
	}
	if ref.Model == "" {
		return ref, speech.NewError(speech.CodeInvalidArgument, "workerhost: the command names no model")
	}
	return ref, nil
}

// capabilities returns the capabilities of the runtime.
//
// The runtime is asked once per connection: the capabilities of the embedded
// runtime describe the model families and do not change while the connection
// runs.
func (r *router) capabilities() (speech.Capabilities, error) {
	r.capsOnce.Do(func() {
		ctx, cancel := context.WithTimeout(r.ctx, r.host.opts.ModelTimeout)
		defer cancel()
		r.caps, r.capsErr = r.host.opts.Runtime.Capabilities(ctx)
		if r.capsErr == nil {
			r.caps.Mode = "worker"
		}
	})
	return r.caps, r.capsErr
}

// streamingOf reports the streaming mode of the runtime.
func (r *router) streamingOf() speech.Streaming {
	caps, err := r.capabilities()
	if err != nil {
		return speech.StreamingOffline
	}
	for _, model := range caps.Models {
		if model.Task == "asr" {
			return model.Streaming
		}
	}
	return speech.StreamingOffline
}

// segmentationOf reports the segmentation authority of a session.
//
// The runtime resolves it when the session is created, so the host asks the
// runtime when the peer did not name one.
func (r *router) segmentationOf(requested speech.Segmentation) speech.Segmentation {
	if requested != "" {
		return requested
	}
	caps, err := r.capabilities()
	if err != nil {
		return speech.SegmentationCustom
	}
	if caps.VAD.NativeSegmentation {
		return speech.SegmentationNative
	}
	return speech.SegmentationCustom
}
