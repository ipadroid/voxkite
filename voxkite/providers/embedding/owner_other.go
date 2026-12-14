//go:build !darwin

package embedding

import (
	"context"

	"github.com/ipadroid/voxkite/internal/llmruntime"
	"github.com/ipadroid/voxkite/pkg/speech"
)

func startOwnedEmbedding(context.Context, string, llmruntime.SupervisorOptions, int) (speech.EmbeddingModel, error) {
	return nil, speech.ErrUnsupported
}
