package remote

import (
	"context"

	"github.com/ipadroid/voxkite/pkg/speech"
)

var _ speech.EmbeddingRuntime = (*Runtime)(nil)

// Embed sends a batch to the remote embedding endpoint.
func (r *Runtime) Embed(ctx context.Context, req speech.EmbeddingRequest) (speech.EmbeddingResponse, error) {
	ctx, done, err := r.active(ctx)
	if err != nil {
		return speech.EmbeddingResponse{}, err
	}
	defer done()
	return r.client.Embed(ctx, req)
}
