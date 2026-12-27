package embedded

import (
	"context"

	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/internal/resource"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// Ready reports whether the runtime has started and remains usable.
func (r *Runtime) Ready() bool { return r.checkUsable() == nil }

// BudgetSnapshot returns the runtime's current audio budget, or a zero snapshot when unavailable.
func (r *Runtime) BudgetSnapshot() resource.Snapshot {
	r.mu.Lock()
	budget := r.budget
	r.mu.Unlock()
	if budget == nil {
		return resource.Snapshot{}
	}
	return budget.Snapshot()
}

// ModelStatus returns the manager's current status for a model.
func (r *Runtime) ModelStatus(ctx context.Context, modelID string) (model.Status, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return model.Status{}, err
	}
	if modelID == "" {
		return model.Status{}, speech.NewError(speech.CodeInvalidArgument, "embedded: no model was named")
	}
	r.mu.Lock()
	manager := r.manager
	r.mu.Unlock()
	if manager == nil {
		return model.Status{}, speech.NewError(speech.CodeUnavailable, "embedded: the runtime is not started")
	}
	return manager.Status(modelID), nil
}

// LoadModel loads a model through the runtime's resolver and manager, then releases its lease.
func (r *Runtime) LoadModel(ctx context.Context, modelID, task string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if modelID == "" {
		return speech.NewError(speech.CodeInvalidArgument, "embedded: no model was named")
	}
	r.mu.Lock()
	lifetime := r.openingCtx
	if r.manager != nil {
		r.openings.Add(1)
		defer r.openings.Done()
	}
	r.mu.Unlock()
	if lifetime != nil {
		var stop func()
		ctx, stop = combineTaskContext(ctx, lifetime)
		defer stop()
	}
	var lease *model.Lease
	var err error
	switch task {
	case TaskASR:
		_, lease, err = r.acquireASR(ctx, modelID)
	case TaskASROnline:
		_, lease, err = r.acquireOnlineASR(ctx, modelID)
	case TaskVAD:
		_, lease, err = r.acquireVAD(ctx, modelID)
	case TaskTTS:
		if r.opts.TTS == nil {
			return speech.NewError(speech.CodeUnsupported, "embedded: this runtime has no speech synthesis provider")
		}
		_, lease, err = r.acquireTTS(ctx, modelID)
	case TaskPunctuation:
		if isNilModel(r.opts.Punctuation) && r.opts.Loader == nil {
			return speech.NewError(speech.CodeUnsupported, "embedded: this runtime has no punctuation provider")
		}
		_, lease, err = r.acquirePunctuation(ctx, modelID)
	default:
		return speech.NewError(speech.CodeUnsupported, "embedded: unsupported model task %q", task)
	}
	if err != nil {
		return err
	}
	lease.Release()
	return nil
}

// UnloadModel unloads an idle model through the runtime's manager.
func (r *Runtime) UnloadModel(ctx context.Context, modelID string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if modelID == "" {
		return speech.NewError(speech.CodeInvalidArgument, "embedded: no model was named")
	}
	r.mu.Lock()
	manager := r.manager
	r.mu.Unlock()
	if manager == nil {
		return speech.NewError(speech.CodeUnavailable, "embedded: the runtime is not started")
	}
	return manager.Unload(ctx, modelID)
}
