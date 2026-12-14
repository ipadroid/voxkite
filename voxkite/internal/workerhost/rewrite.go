package workerhost

import (
	"context"
	"encoding/json"

	"github.com/ipadroid/voxkite/internal/transcript"
	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/speech"
)

type rewriteProcessor interface {
	Process(context.Context, transcript.Input) (transcript.Result, error)
}

func (r *router) handleRewrite(ctx context.Context, env protocol.Envelope, req *request) {
	defer r.removeRequest(req.id)
	defer req.cancel()
	fail := func(err error) {
		if canceled := r.pending.completeStandalone(req, ctx); canceled != nil {
			err = canceled
		}
		r.sendError(req.id, err)
	}
	if !r.rewriteEnabled || env.Generation == 0 || env.Generation != r.currentGeneration() {
		fail(speech.NewError(speech.CodeUnavailable, "workerhost: text rewrite is unavailable"))
		return
	}
	input, err := env.DecodeTextRewrite()
	if err != nil {
		fail(err)
		return
	}
	processor, ok := r.host.opts.Runtime.(rewriteProcessor)
	if !ok {
		fail(speech.NewError(speech.CodeUnavailable, "workerhost: text rewrite is unavailable"))
		return
	}
	result, err := processor.Process(ctx, transcript.Input{Text: input.Text, Mode: input.Mode, Purpose: input.Purpose, Style: input.Style})
	if err != nil {
		fail(speech.NewError(speech.CodeOf(err), "workerhost: text rewrite failed"))
		return
	}
	output := protocol.TextRewriteResult{RawText: result.Raw, NormalizedText: result.Normalized, RewrittenText: result.Rewritten, SelectedText: result.Selected, Warnings: result.Warnings}
	encoded, err := json.Marshal(output)
	if err != nil {
		fail(speech.NewError(speech.CodeInternal, "workerhost: text rewrite result cannot be encoded"))
		return
	}
	if len(encoded) > protocol.MaxTextRewriteResultBytes {
		fail(speech.ErrResourceExhausted)
		return
	}
	if err := r.pending.completeStandalone(req, ctx); err != nil {
		r.sendError(req.id, speech.NewError(speech.CodeOf(err), "workerhost: text rewrite failed"))
		return
	}
	r.replyResponse(req.id, output)
}

func (r *router) handleRewriteCancel(env protocol.Envelope, req *request) {
	defer r.removeRequest(req.id)
	if !r.rewriteEnabled || env.Generation == 0 || env.Generation != r.currentGeneration() {
		r.sendError(req.id, speech.NewError(speech.CodeUnavailable, "workerhost: text rewrite is unavailable"))
		return
	}
	var payload protocol.TextRewriteCancelPayload
	if len(env.Payload) > protocol.MaxTextRewritePayloadBytes {
		r.sendError(req.id, speech.ErrResourceExhausted)
		return
	}
	if err := json.Unmarshal(env.Payload, &payload); err != nil || payload.TargetRequestID == "" {
		r.sendError(req.id, speech.ErrInvalidArgument)
		return
	}
	r.pending.cancelStandalone(payload.TargetRequestID, protocol.CmdTextRewrite)
	r.replyResponse(req.id, nil)
}
