package worker

import (
	"context"
	"encoding/json"
	"unicode/utf8"

	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/speech"
)

var _ speech.EmbeddingRuntime = (*Runtime)(nil)
var _ speech.EmbeddingRuntime = (*ServiceRuntime)(nil)

// Embed calls the negotiated encoder of the worker's current connection.
func (r *Runtime) Embed(ctx context.Context, in speech.EmbeddingRequest) (speech.EmbeddingResponse, error) {
	var zero speech.EmbeddingResponse
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return zero, contextError(err)
	}
	if !utf8.ValidString(in.Model) || len(in.Model) > 4096 || len(in.Input) > 8 {
		return zero, speech.ErrInvalidArgument
	}
	for _, item := range in.Input {
		if !utf8.ValidString(item) || len(item) > 16<<10 {
			return zero, speech.ErrInvalidArgument
		}
	}
	env, err := protocol.NewEnvelope(protocol.CmdEmbedding, in)
	if err != nil {
		return zero, err
	}
	if _, err = env.DecodeEmbedding(); err != nil {
		return zero, err
	}
	client, generation, err := r.ready()
	if err != nil {
		return zero, err
	}
	client.mu.Lock()
	enabled := client.embedding && generation != 0 && client.generation == generation
	client.mu.Unlock()
	if !enabled {
		return zero, speech.ErrUnavailable
	}
	env.RequestID, env.Generation = client.NextRequestID(), generation
	reply, err := client.Call(ctx, env)
	if err != nil {
		return zero, err
	}
	var output protocol.ResponsePayload
	if err := reply.DecodePayload(&output); err != nil {
		return zero, speech.ErrInternal
	}
	if len(output.Result) > protocol.MaxEmbeddingResultBytes {
		return zero, speech.ErrResourceExhausted
	}
	var result speech.EmbeddingResponse
	if !utf8.Valid(output.Result) || json.Unmarshal(output.Result, &result) != nil ||
		result.Model != in.Model || result.Version == "" || result.VectorSpaceID == "" || result.Profile != in.Profile ||
		result.Dimensions <= 0 || (in.Dimensions != 0 && result.Dimensions != in.Dimensions) || len(result.Embeddings) != len(in.Input) ||
		result.Usage == nil || result.Usage.PromptTokens <= 0 || result.Usage.TotalTokens != result.Usage.PromptTokens {
		return zero, speech.ErrInternal
	}
	var wire struct {
		Embeddings [][]json.RawMessage `json:"embeddings"`
	}
	if json.Unmarshal(output.Result, &wire) != nil || len(wire.Embeddings) != len(result.Embeddings) {
		return zero, speech.ErrInternal
	}
	for i, vec := range result.Embeddings {
		if len(vec) != result.Dimensions || len(wire.Embeddings[i]) != len(vec) {
			return zero, speech.ErrInternal
		}
		nonzero := false
		for j, value := range vec {
			if string(wire.Embeddings[i][j]) == "null" {
				return zero, speech.ErrInternal
			}
			nonzero = nonzero || value != 0
		}
		if !nonzero {
			return zero, speech.ErrInternal
		}
	}
	return result, nil
}

// Embed calls the encoder of the supervisor's current worker generation.
func (s *ServiceRuntime) Embed(ctx context.Context, in speech.EmbeddingRequest) (speech.EmbeddingResponse, error) {
	var zero speech.EmbeddingResponse
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return zero, contextError(err)
	}
	r, err := s.get(ctx)
	if err != nil {
		return zero, err
	}
	result, err := r.Embed(ctx, in)
	if err != nil {
		return zero, err
	}
	s.mu.Lock()
	state, generation := s.snapshot()
	current := !s.closed && state == StateReady && s.current == r && s.generation == generation
	s.mu.Unlock()
	if !current {
		return zero, speech.ErrWorkerLost
	}
	return result, nil
}
