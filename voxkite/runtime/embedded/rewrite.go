package embedded

import (
	"context"
	"fmt"

	"github.com/ipadroid/voxkite/internal/scheduler"
	"github.com/ipadroid/voxkite/internal/transcript"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// Process applies the standalone rewrite policy using the runtime's heavy lane.
func (r *Runtime) Process(ctx context.Context, in transcript.Input) (transcript.Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if in.Mode != speech.ModeSmart && in.Mode != speech.ModeRewrite {
		return transcript.Result{}, speech.NewError(speech.CodeInvalidArgument, "embedded: invalid rewrite mode")
	}
	switch in.Purpose {
	case "", speech.PurposeGeneral:
	case speech.PurposeAssessment:
		return transcript.Result{}, speech.NewError(speech.CodeAssessmentPolicy, "embedded: assessment policy prohibits rewriting")
	default:
		return transcript.Result{}, speech.NewError(speech.CodeInvalidArgument, "embedded: invalid rewrite purpose")
	}
	if !in.Style.Valid() || in.MaxOutput < 0 {
		return transcript.Result{}, speech.NewError(speech.CodeInvalidArgument, "embedded: invalid rewrite options")
	}
	r.mu.Lock()
	if r.closed || !r.started || r.sched == nil || r.processor == nil || isNilModel(r.opts.Rewriter) {
		r.mu.Unlock()
		return transcript.Result{}, speech.NewError(speech.CodeUnavailable, "embedded: rewrite is unavailable")
	}
	sched, processor := r.sched, r.processor
	r.mu.Unlock()
	var result transcript.Result
	h, err := sched.Submit(ctx, scheduler.Task{ID: fmt.Sprintf("rewrite-%d", r.seq.Add(1)), Lane: scheduler.LaneHeavy, Run: func(runCtx context.Context) error {
		combined, cancel := context.WithCancel(ctx)
		stop := context.AfterFunc(runCtx, cancel)
		defer func() { stop(); cancel() }()
		var processErr error
		result, processErr = processor.Process(combined, in)
		return processErr
	}})
	if err != nil {
		if ctx.Err() != nil {
			return transcript.Result{}, ctx.Err()
		}
		return transcript.Result{}, err
	}
	select {
	case <-ctx.Done():
		h.Cancel()
		return transcript.Result{}, ctx.Err()
	case <-h.Done():
		if ctx.Err() != nil {
			return transcript.Result{}, ctx.Err()
		}
		if err := h.Err(); err != nil {
			return transcript.Result{}, err
		}
		return result, nil
	}
}
