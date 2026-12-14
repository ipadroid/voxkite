package workerhost

import (
	"context"
	"encoding/json"

	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/speech"
)

func (r *router) handleEmbedding(ctx context.Context, env protocol.Envelope, req *request) {
	defer r.removeRequest(req.id)
	defer req.cancel()
	fail := func(err error) {
		if canceled := r.pending.completeStandalone(req, ctx); canceled != nil {
			err = canceled
		}
		r.sendError(req.id, speech.NewError(speech.CodeOf(err), "workerhost: embedding failed"))
	}
	runtime, ok := r.host.opts.Runtime.(speech.EmbeddingRuntime)
	if !ok || !r.embeddingEnabled || env.Generation != r.currentGeneration() {
		fail(speech.ErrUnavailable)
		return
	}
	input, err := env.DecodeEmbedding()
	if err != nil {
		fail(err)
		return
	}
	result, err := runtime.Embed(ctx, input)
	if err != nil {
		fail(err)
		return
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		fail(speech.ErrInternal)
		return
	}
	if len(encoded) > protocol.MaxEmbeddingResultBytes {
		fail(speech.ErrResourceExhausted)
		return
	}
	if err := r.pending.completeStandalone(req, ctx); err != nil {
		r.sendError(req.id, speech.NewError(speech.CodeOf(err), "workerhost: embedding failed"))
		return
	}
	r.replyResponse(req.id, json.RawMessage(encoded))
}

func (r *router) handleEmbeddingCancel(env protocol.Envelope, req *request) {
	defer r.removeRequest(req.id)
	if !r.embeddingEnabled || env.Generation != r.currentGeneration() {
		r.sendError(req.id, speech.ErrUnavailable)
		return
	}
	var payload protocol.RequestCancelPayload
	if len(env.Payload) > 1024 || env.DecodePayload(&payload) != nil || payload.TargetRequestID == "" {
		r.sendError(req.id, speech.ErrInvalidArgument)
		return
	}
	r.pending.cancelStandalone(payload.TargetRequestID, protocol.CmdEmbedding)
	r.replyResponse(req.id, nil)
}
