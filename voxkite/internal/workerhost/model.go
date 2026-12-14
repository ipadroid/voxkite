package workerhost

import (
	"context"

	"github.com/ipadroid/voxkite/pkg/protocol"
)

// ModelController is the optional extension of a runtime that controls the
// residency of the models.
//
// A runtime that does not implement it answers the model commands with
// UNSUPPORTED. The host never manages a model itself: the runtime of the
// host owns the models.
type ModelController interface {
	// UnloadModel releases the model and reports its new state.
	UnloadModel(ctx context.Context, model string) (protocol.ModelStatusPayload, error)
	// ModelStatus reports the residency of the model.
	ModelStatus(ctx context.Context, model string) (protocol.ModelStatusPayload, error)
}

// ModelLoader is the optional extension of a runtime that loads a model on
// demand.
//
// A runtime that does not implement it answers the model load with
// UNSUPPORTED. The lazy load of a model of a session belongs to the runtime
// of the host and has its own deadline.
type ModelLoader interface {
	// LoadModel loads the model and reports its new state.
	LoadModel(ctx context.Context, model string) (protocol.ModelStatusPayload, error)
}
