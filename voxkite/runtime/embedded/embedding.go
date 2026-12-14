package embedded

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/internal/resource"
	"github.com/ipadroid/voxkite/internal/scheduler"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// Embed executes a bounded embedding request on the runtime's shared heavy lane.
func (r *Runtime) Embed(ctx context.Context, req speech.EmbeddingRequest) (speech.EmbeddingResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return speech.EmbeddingResponse{}, err
	}
	validText := func(s string) bool {
		return utf8.ValidString(s) && !strings.ContainsRune(s, '\x00') && strings.TrimSpace(s) != ""
	}
	if len(req.Model) > 16*1024 || len(req.Input) > 8 {
		return speech.EmbeddingResponse{}, speech.NewError(speech.CodeResourceExhausted, "embedded: embedding request exceeds input limits")
	}
	if !req.Profile.Valid() || req.Dimensions < 0 || !validText(req.Model) || len(req.Input) == 0 {
		return speech.EmbeddingResponse{}, speech.NewError(speech.CodeInvalidArgument, "embedded: invalid embedding request")
	}
	total := 0
	for _, s := range req.Input {
		if len(s) > 16*1024 || len(s) > 64*1024-total {
			return speech.EmbeddingResponse{}, speech.NewError(speech.CodeResourceExhausted, "embedded: embedding request exceeds input limits")
		}
		total += len(s)
		if !validText(s) {
			return speech.EmbeddingResponse{}, speech.NewError(speech.CodeInvalidArgument, "embedded: invalid embedding request")
		}
	}
	req.Model = strings.Clone(req.Model)
	inputs := make([]string, len(req.Input))
	for i, s := range req.Input {
		inputs[i] = strings.Clone(s)
	}
	req.Input = inputs
	r.mu.Lock()
	managed := isNilModel(r.opts.Embedding) && r.opts.BindEmbedding != nil && (!isNilModel(r.opts.EmbeddingProvider) || r.opts.Loader != nil)
	if r.closed || !r.started || r.sched == nil || (isNilModel(r.opts.Embedding) && !managed) {
		r.mu.Unlock()
		return speech.EmbeddingResponse{}, speech.NewError(speech.CodeUnavailable, "embedded: embedding is unavailable")
	}
	sched, executor, budget, resident, manager, bind := r.sched, r.opts.Embedding, r.residentBudget, r.opts.ResidentMemory, r.manager, r.opts.BindEmbedding
	lifetime, finish, err := r.beginInferenceLocked()
	r.mu.Unlock()
	if err != nil {
		return speech.EmbeddingResponse{}, err
	}
	defer finish()
	var lease *model.Lease
	var loaded speech.EmbeddingModel
	if managed {
		loadCtx, stopLoadWait := combineTaskContext(ctx, lifetime)
		lease, err = r.acquireWith(loadCtx, manager, req.Model, TaskEmbedding)
		stopLoadWait()
		if err != nil {
			if ctx.Err() != nil {
				return speech.EmbeddingResponse{}, ctx.Err()
			}
			return speech.EmbeddingResponse{}, err
		}
		var ok bool
		loaded, ok = lease.Model().(speech.EmbeddingModel)
		if !ok || isNilModel(loaded) {
			lease.Release()
			return speech.EmbeddingResponse{}, speech.NewError(speech.CodeUnavailable, "embedded: loaded model is not an embedding model")
		}
	}
	var result speech.EmbeddingResponse
	h, err := sched.Submit(ctx, scheduler.Task{ID: fmt.Sprintf("embedding-%d", r.seq.Add(1)), Lane: scheduler.LaneHeavy, Run: func(runCtx context.Context) error {
		if lease != nil {
			defer lease.Release()
		}
		combined, stop := combineTaskContext(ctx, runCtx)
		defer stop()
		if err := combined.Err(); err != nil {
			return err
		}
		if resident != nil && resident.EstimateEmbedding != nil {
			estimateReq := req
			estimateReq.Input = append([]string(nil), req.Input...)
			size, err := resident.EstimateEmbedding(combined, estimateReq)
			if err != nil {
				return err
			}
			if err := combined.Err(); err != nil {
				return err
			}
			workspace, err := budget.Reserve(resource.ResidentEstimate{WorkspaceBytes: size})
			if err != nil {
				return err
			}
			defer workspace.Release()
		}
		if err := combined.Err(); err != nil {
			return err
		}
		r.mu.Lock()
		closed := r.closed
		r.mu.Unlock()
		if closed {
			return speech.NewError(speech.CodeUnavailable, "embedded: runtime is closed")
		}
		if managed {
			bound, err := bind(combined, lease.Spec(), loaded)
			if err != nil {
				return err
			}
			if isNilModel(bound) {
				return speech.NewError(speech.CodeUnavailable, "embedded: embedding binder returned no executor")
			}
			executor = bound
		}
		if err := combined.Err(); err != nil {
			return err
		}
		var runErr error
		result, runErr = executor.Embed(combined, req)
		return runErr
	}})
	// The caller releases the lease if inference never starts. A running
	// task keeps it through the synchronous binder and encoder.
	if lease != nil {
		defer func() {
			if h == nil || !h.Started() {
				lease.Release()
			}
		}()
	}
	if err != nil {
		if ctx.Err() != nil {
			return speech.EmbeddingResponse{}, ctx.Err()
		}
		return speech.EmbeddingResponse{}, err
	}
	select {
	case <-ctx.Done():
		h.Cancel()
		return speech.EmbeddingResponse{}, ctx.Err()
	case <-h.Done():
		if ctx.Err() != nil {
			return speech.EmbeddingResponse{}, ctx.Err()
		}
		if err := h.Err(); err != nil {
			return speech.EmbeddingResponse{}, err
		}
		return result, nil
	}
}
