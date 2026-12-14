package worker

import (
	"context"
	"encoding/json"
	"unicode/utf8"

	"github.com/ipadroid/voxkite/internal/transcript"
	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// Process sends a standalone text rewrite to the negotiated worker.
func (r *Runtime) Process(ctx context.Context, in transcript.Input) (transcript.Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return transcript.Result{}, contextError(err)
	}
	if in.Scope != "" || in.Language != "" || in.MaxOutput != 0 || !utf8.ValidString(in.Text) {
		return transcript.Result{}, speech.ErrInvalidArgument
	}
	env, err := protocol.NewEnvelope(protocol.CmdTextRewrite, protocol.TextRewritePayload{Text: in.Text, Mode: in.Mode, Purpose: in.Purpose, Style: in.Style})
	if err != nil {
		return transcript.Result{}, err
	}
	if _, err = env.DecodeTextRewrite(); err != nil {
		return transcript.Result{}, err
	}
	client, generation, err := r.ready()
	if err != nil {
		return transcript.Result{}, err
	}
	client.mu.Lock()
	enabled := client.rewrite && generation != 0 && client.generation == generation
	client.mu.Unlock()
	if !enabled {
		return transcript.Result{}, speech.ErrUnavailable
	}
	env.RequestID, env.Generation = client.NextRequestID(), generation
	reply, err := client.Call(ctx, env)
	if err != nil {
		return transcript.Result{}, err
	}
	var response protocol.ResponsePayload
	if err = reply.DecodePayload(&response); err != nil {
		return transcript.Result{}, speech.ErrInvalidArgument
	}
	if len(response.Result) > protocol.MaxTextRewriteResultBytes {
		return transcript.Result{}, speech.ErrResourceExhausted
	}
	if !utf8.Valid(response.Result) || len(response.Result) == 0 || string(response.Result) == "null" {
		return transcript.Result{}, speech.ErrInvalidArgument
	}
	var result protocol.TextRewriteResult
	if err = json.Unmarshal(response.Result, &result); err != nil {
		return transcript.Result{}, speech.ErrInvalidArgument
	}
	if result.RawText != in.Text {
		return transcript.Result{}, speech.NewError(speech.CodeInternal, "worker: rewrite response changed the raw text")
	}
	return transcript.Result{Raw: result.RawText, Normalized: result.NormalizedText, Rewritten: result.RewrittenText, Selected: result.SelectedText, Warnings: result.Warnings}, nil
}

// Process forwards standalone rewrite to the current worker generation.
func (s *ServiceRuntime) Process(ctx context.Context, in transcript.Input) (transcript.Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return transcript.Result{}, contextError(err)
	}
	r, err := s.get(ctx)
	if err != nil {
		return transcript.Result{}, err
	}
	result, err := r.Process(ctx, in)
	if err != nil {
		return transcript.Result{}, err
	}
	s.mu.Lock()
	state, generation := s.snapshot()
	current := !s.closed && state == StateReady && s.current == r && s.generation == generation
	s.mu.Unlock()
	if !current {
		return transcript.Result{}, speech.ErrWorkerLost
	}
	return result, nil
}
