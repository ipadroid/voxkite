package embedded

import (
	"context"
	"fmt"

	"github.com/ipadroid/voxkite/internal/scheduler"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// scheduleLoad is called once per shared cold attempt. The handle is drained
// even on cancellation so the manager cannot settle a still-running load.
func (r *Runtime) scheduleLoad(sched *scheduler.Scheduler) func(context.Context, func(context.Context) error) error {
	return func(ctx context.Context, run func(context.Context) error) error {
		h, err := sched.Submit(ctx, scheduler.Task{
			ID:   fmt.Sprintf("model-load-%d", r.loadSeq.Add(1)),
			Lane: scheduler.LaneHeavy,
			Run: func(runCtx context.Context) error {
				combined, stop := combineTaskContext(ctx, runCtx)
				defer stop()
				return run(combined)
			},
		})
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		// Submit watches the attempt context while queued. Once running,
		// combined passes cancellation to the loader without detaching it.
		<-h.Done()
		if ctx.Err() != nil && !h.Started() {
			return ctx.Err()
		}
		return h.Err()
	}
}

func combineTaskContext(ctx, lifetime context.Context) (context.Context, func()) {
	combined, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(lifetime, cancel)
	if lifetime.Err() != nil {
		cancel()
	}
	return combined, func() { stop(); cancel() }
}

// beginInferenceLocked bounds requests waiting for a shared load as well as
// requests that reach inference admission. The scheduler still applies its
// own shared lane limits to both phases. The caller holds r.mu.
func (r *Runtime) beginInferenceLocked() (context.Context, func(), error) {
	if r.inferenceRequests > r.cfg.Resources.MaxPendingSegments {
		return nil, nil, speech.NewError(speech.CodeBackpressure, "embedded: too many pending inference requests")
	}
	r.inferenceRequests++
	r.inferences.Add(1)
	return r.openingCtx, func() {
		r.mu.Lock()
		r.inferenceRequests--
		r.mu.Unlock()
		r.inferences.Done()
	}, nil
}
