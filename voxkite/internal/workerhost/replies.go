package workerhost

import (
	"encoding/json"
	"errors"

	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/protocol/ipc"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// replyPong answers a heartbeat of the peer.
//
// The answer leaves the read loop at once, so a heartbeat is never delayed by
// the heavy work of the connection.
func (r *router) replyPong(requestID string) {
	pong, err := protocol.NewEnvelope(protocol.CmdPong, nil)
	if err != nil {
		r.sendError(requestID, err)
		return
	}
	pong.RequestID = requestID
	pong.Generation = r.currentGeneration()
	r.send(pong)
}

// replyResponse answers a command with a result.
func (r *router) replyResponse(requestID string, result any) {
	var raw json.RawMessage
	if result != nil {
		encoded, err := json.Marshal(result)
		if err != nil {
			r.sendError(requestID, wrapInternal(err, "workerhost: the result cannot be encoded"))
			return
		}
		raw = encoded
	}
	env, err := protocol.NewEnvelope(protocol.TypeResponse, protocol.ResponsePayload{Result: raw})
	if err != nil {
		r.sendError(requestID, err)
		return
	}
	env.RequestID = requestID
	env.Generation = r.currentGeneration()
	r.send(env)
}

// sendHandshakeError answers a failed handshake with an error.
//
// The frame is written into the connection of the transport and not into the
// queue of the framing connection: the queue of the framing connection is
// dropped when the connection is closed, and the peer must learn why the
// handshake failed. Nothing else was queued at that moment, so the frame
// cannot be interleaved with another one.
func (r *router) sendHandshakeError(requestID string, err error) {
	env, envErr := r.errorEnvelope(requestID, err)
	if envErr != nil {
		r.log.Warn("the error cannot be encoded", "code", speech.CodeOf(envErr))
		return
	}
	if writeErr := ipc.WriteJSONFrame(r.framed, env); writeErr != nil {
		r.log.Warn("the error of the handshake could not be sent", "code", speech.CodeOf(writeErr))
	}
}

// errorEnvelope builds the envelope of an error of a command.
func (r *router) errorEnvelope(requestID string, err error) (protocol.Envelope, error) {
	code := speech.CodeOf(err)
	payload := speech.ErrorPayload{
		Error: speech.ErrorBody{
			Code:      code,
			Message:   r.errorMessage(err),
			Retryable: code.Retryable(),
			RequestID: requestID,
		},
		Terminal: false,
	}
	env, envErr := protocol.NewEnvelope(protocol.TypeError, payload)
	if envErr != nil {
		return protocol.Envelope{}, envErr
	}
	env.RequestID = requestID
	env.Generation = r.currentGeneration()
	return env, nil
}

// sendError answers a command with an error.
//
// Only the fixed error code and a message without a private local path reach
// the peer.
func (r *router) sendError(requestID string, err error) {
	env, envErr := r.errorEnvelope(requestID, err)
	if envErr != nil {
		r.log.Warn("the error cannot be encoded", "code", speech.CodeOf(envErr))
		return
	}
	r.send(env)
}

// errorMessage returns the message of an error without the private local
// paths of the machine.
func (r *router) errorMessage(err error) string {
	if err == nil {
		return ""
	}
	var typed *speech.Error
	if errors.As(err, &typed) {
		return r.redactor.Redact(typed.Message)
	}
	return r.redactor.Redact(err.Error())
}

// send writes one envelope to the peer.
func (r *router) send(env protocol.Envelope) {
	r.framed.queued()
	if err := r.conn.SendJSON(env); err != nil {
		r.framed.unqueued()
		r.log.Warn("the envelope could not be sent", "code", speech.CodeOf(err), "type", env.Type)
		r.shutdown.Store(true)
	}
}
