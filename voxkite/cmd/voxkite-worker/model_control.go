package main

import (
	"context"

	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/internal/workerhost"
	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/runtime/embedded"
)

// workerRuntime adapts the resident runtime to the IPC model commands.
type workerRuntime struct {
	*embedded.Runtime
	catalog *model.Catalog
}

var (
	_ workerhost.ModelController = workerRuntime{}
	_ workerhost.ModelLoader     = workerRuntime{}
)

func (r workerRuntime) LoadModel(ctx context.Context, id string) (protocol.ModelStatusPayload, error) {
	if r.catalog == nil {
		return protocol.ModelStatusPayload{}, speech.ErrModelNotFound
	}
	entry, ok := r.catalog.Find(id, "")
	if !ok {
		return protocol.ModelStatusPayload{}, speech.ErrModelNotFound
	}
	if entry.IsOnlineASR() {
		return protocol.ModelStatusPayload{}, speech.ErrUnsupported
	}
	if err := r.Runtime.LoadModel(ctx, entry.ID, entry.Task); err != nil {
		return protocol.ModelStatusPayload{}, err
	}
	return r.ModelStatus(ctx, id)
}

func (r workerRuntime) UnloadModel(ctx context.Context, id string) (protocol.ModelStatusPayload, error) {
	if err := r.Runtime.UnloadModel(ctx, id); err != nil {
		return protocol.ModelStatusPayload{}, err
	}
	return r.ModelStatus(ctx, id)
}

func (r workerRuntime) ModelStatus(ctx context.Context, id string) (protocol.ModelStatusPayload, error) {
	status, err := r.Runtime.ModelStatus(ctx, id)
	if err != nil {
		return protocol.ModelStatusPayload{}, err
	}
	out := protocol.ModelStatusPayload{Model: id, State: string(status.State), RefCount: status.RefCount}
	if !status.LoadedAt.IsZero() {
		out.LoadedAt = &status.LoadedAt
	}
	if !status.LastUsed.IsZero() {
		out.LastUsed = &status.LastUsed
	}
	if status.LastErr != nil {
		out.ErrorCode = speech.CodeOf(status.LastErr)
		out.Retryable = status.Retryable
	}
	return out, nil
}
