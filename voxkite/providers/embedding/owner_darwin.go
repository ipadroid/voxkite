package embedding

import (
	"context"
	"time"

	"github.com/ipadroid/voxkite/internal/llmruntime"
	"github.com/ipadroid/voxkite/pkg/speech"
)

func startOwnedEmbedding(ctx context.Context, workerPath string, opts llmruntime.SupervisorOptions, dimensions int) (speech.EmbeddingModel, error) {
	owner, err := llmruntime.StartDarwinOwner(ctx, workerPath, opts)
	if err != nil {
		return nil, managedError(err)
	}
	closeOwner := func() error {
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return owner.Close(cleanup)
	}
	endpoint := owner.Endpoint()
	m, err := NewLlamaCPP(LlamaCPPOptions{Endpoint: endpoint.BaseURL, APIKey: endpoint.APIKey, Release: closeOwner, dimensions: dimensions})
	if err != nil {
		return nil, managedCleanupError(err, closeOwner())
	}
	if err := ctx.Err(); err != nil {
		return nil, managedCleanupError(err, m.Close())
	}
	return m, nil
}
