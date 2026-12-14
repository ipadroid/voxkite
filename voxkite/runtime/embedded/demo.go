package embedded

import (
	"context"
	"fmt"

	"github.com/ipadroid/voxkite/internal/scheduler"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// RunDemoGeneration admits one direct Demo LLM call to the runtime's heavy
// lane. The callback must finish its synchronous work before returning and
// must not submit another heavy task.
func (r *Runtime) RunDemoGeneration(ctx context.Context, run func(context.Context) error) error {
	r.mu.Lock()
	sched, lifetime := r.sched, r.openingCtx
	r.mu.Unlock()
	if sched == nil {
		return speech.NewError(speech.CodeUnavailable, "embedded: demo generation is unavailable")
	}

	ctx, stop := combineTaskContext(ctx, lifetime)
	defer stop()
	h, err := sched.Submit(ctx, scheduler.Task{
		ID:   fmt.Sprintf("demo-generate-%d", r.seq.Add(1)),
		Lane: scheduler.LaneHeavy,
		Run: func(runCtx context.Context) error {
			// Close cancels the lifetime before it drains the scheduler.
			// Check it directly because its AfterFunc may still be pending.
			if err := lifetime.Err(); err != nil {
				return err
			}
			combined, cancel := combineTaskContext(ctx, runCtx)
			defer cancel()
			if err := combined.Err(); err != nil {
				return err
			}
			return run(combined)
		},
	})
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	// The submission context cancels queued work. Once running, wait for the
	// callback to return, including its cleanup, before returning to the caller.
	<-h.Done()
	if !h.Started() && ctx.Err() != nil {
		return ctx.Err()
	}
	return h.Err()
}
