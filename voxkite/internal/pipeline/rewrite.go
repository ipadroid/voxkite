package pipeline

import (
	"context"
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ipadroid/voxkite/internal/clock"
	"github.com/ipadroid/voxkite/internal/scheduler"
	"github.com/ipadroid/voxkite/internal/session"
	"github.com/ipadroid/voxkite/internal/transcript"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// The settings of the scheduled post-processing of a session.
const (
	// rewriteQueueWaitDefault is the longest time a rewrite task may wait
	// in the heavy queue before the pipeline gives it up. The wait bounds
	// the queueing of the task only: the inference itself is bounded by
	// the context of the session and by the timeout of the rewriter.
	rewriteQueueWaitDefault = 2 * time.Second
	// rewritePriorityGap is the distance between the priority of the
	// rewrite tasks and the priority of the decodes of their session.
	rewritePriorityGap = 1
)

// rewriteQueueWait is the longest time a rewrite task may wait in the heavy
// queue before the pipeline gives it up and falls back to the raw text.
//
// It is a variable so that the tests can shorten it. The runtime always
// uses the default of two seconds.
var rewriteQueueWait = rewriteQueueWaitDefault

// rewriteSeq numbers the rewrite tasks. The number keeps the identifiers of
// the tasks unique, even when two pipelines share one scheduler.
var rewriteSeq atomic.Int64

// The warnings of a post-processing that never ran.
const (
	// rewriteUnavailableWarning explains that the heavy lane refused the
	// task of the post-processing.
	rewriteUnavailableWarning = "rewrite skipped: heavy slot unavailable"
	// rewriteTimeoutWarning explains that the task of the post-processing
	// did not get the heavy slot in time.
	rewriteTimeoutWarning = "rewrite skipped: timed out waiting for the heavy slot"
	// rewriteCanceledWarning explains that the session ended before the
	// task of the post-processing got the heavy slot.
	rewriteCanceledWarning = "rewrite skipped: the session was canceled"
	// rewriteClosedWarning explains that the scheduler was closed before
	// the task of the post-processing got the heavy slot.
	rewriteClosedWarning = "rewrite skipped: the scheduler is closed"
)

// rewriteOutcome is the outcome of a scheduled post-processing.
type rewriteOutcome struct {
	// result is the result of the processor. It is the zero value when
	// the post-processing never ran.
	result transcript.Result
	// err is the error of the processor. It is nil when the
	// post-processing never ran.
	err error
	// skipped reports that the post-processing never ran.
	skipped bool
	// warning describes why the post-processing never ran. It is empty
	// when the post-processing ran.
	warning string
}

// rewriteTask is the state that the task of the heavy lane and its caller
// share.
type rewriteTask struct {
	mu     sync.Mutex
	result transcript.Result
	err    error
	ran    bool
}

// finish stores the outcome of the processor. The caller reads it once the
// task is done.
func (t *rewriteTask) finish(result transcript.Result, err error) error {
	if err == nil {
		err = validateProcessed(result)
	}
	if err != nil {
		result = transcript.Result{}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.result = result
	t.err = err
	t.ran = true
	return err
}

// outcome returns the outcome of the processor. The flag reports whether
// the task ran at all.
func (t *rewriteTask) outcome() (transcript.Result, error, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.result, t.err, t.ran
}

// rewriteJob is one post-processing that the heavy lane runs.
type rewriteJob struct {
	// handle is the handle of the task of the scheduler.
	handle scheduler.Handle
	// task holds the outcome of the processor.
	task *rewriteTask
	// deadline is the moment the task has to get the heavy slot.
	deadline time.Time
}

// rewriteRunner runs the text post-processing of a session on the heavy lane
// of the scheduler.
//
// The runner owns the boundary between the pipeline and the scheduler. The
// modes that need the language model run their whole post-processing in one
// task of the heavy lane, at a priority below the decodes: the language
// model never takes the heavy slot before a decoding of its session and it
// never starves the recognition.
type rewriteRunner struct {
	// sched is the scheduler that owns the heavy lane.
	sched *scheduler.Scheduler
	// sessionID is the session the tasks belong to.
	sessionID string
	// priority is the priority of the tasks. It is strictly below the
	// priority of the decodes of the session.
	priority int
	// queueWait is the longest wait of a task in the heavy queue.
	queueWait time.Duration
	// clk is the time source of the queue wait. A nil clock uses the
	// real clock.
	clk clock.Clock
}

// newRewriteRunner builds the runner of a session.
//
// The priority of the rewrite tasks is the priority of the decodes minus
// one: a rewrite never takes the heavy slot before a decoding of the same
// session.
func newRewriteRunner(sched *scheduler.Scheduler, sessionID string, decodePriority int) *rewriteRunner {
	priority := math.MinInt
	if decodePriority > math.MinInt+rewritePriorityGap {
		priority = decodePriority - rewritePriorityGap
	}
	return &rewriteRunner{
		sched:     sched,
		sessionID: sessionID,
		priority:  priority,
		queueWait: rewriteQueueWait,
		clk:       clock.New(),
	}
}

// taskID builds the identifier of the next task of the runner.
func (r *rewriteRunner) taskID() string {
	return fmt.Sprintf("%s#rewrite-%d", r.sessionID, rewriteSeq.Add(1))
}

// submit hands the post-processing to the heavy lane of the scheduler.
//
// The submission is synchronous: a refusal is known before the pipeline
// waits for the result, so a refused task never delays the transcript of
// the session. The task runs the whole post-processing and stores its
// outcome.
func (r *rewriteRunner) submit(ctx context.Context, proc *transcript.Processor, in transcript.Input) (*rewriteJob, error) {
	task := &rewriteTask{}
	handle, err := r.sched.Submit(ctx, scheduler.Task{
		ID:        r.taskID(),
		Lane:      scheduler.LaneHeavy,
		IdleOnly:  false,
		Priority:  r.priority,
		SessionID: r.sessionID,
		Run: func(runCtx context.Context) error {
			result, procErr := proc.Process(runCtx, in)
			return task.finish(result, procErr)
		},
	})
	if err != nil {
		return nil, err
	}
	return &rewriteJob{
		handle:   handle,
		task:     task,
		deadline: r.now().Add(r.queueWait),
	}, nil
}

// now returns the current time of the time source of the runner.
func (r *rewriteRunner) now() time.Time {
	if r.clk == nil {
		return time.Now()
	}
	return r.clk.Now()
}

// newTimer returns a timer of the time source of the runner.
func (r *rewriteRunner) newTimer(d time.Duration) clock.Timer {
	if r.clk == nil {
		return clock.New().NewTimer(d)
	}
	return r.clk.NewTimer(d)
}

// wait waits for the result of a post-processing.
//
// The wait is bounded twice: the context of the session bounds the whole
// wait and the queue wait bounds the time the task may spend in the heavy
// queue before it gets the heavy slot. A task that never got the slot is
// canceled: the language model is never called.
//
// The call must not happen in a task of the heavy lane: the lane has a
// single slot, so a task that waited for another heavy task would deadlock
// the lane. The pipeline therefore waits outside the lane.
func (r *rewriteRunner) wait(ctx context.Context, job *rewriteJob) rewriteOutcome {
	timer := r.newTimer(job.deadline.Sub(r.now()))
	defer timer.Stop()
	var queue <-chan time.Time = timer.C()
	for {
		select {
		case <-job.handle.Done():
			result, procErr, ran := job.task.outcome()
			if !ran {
				// The task never ran: it was canceled or it expired
				// in the queue before it got the heavy slot.
				return rewriteOutcome{skipped: true, warning: rewriteUnavailableWarning}
			}
			return rewriteOutcome{result: result, err: procErr}
		case <-ctx.Done():
			job.handle.Cancel()
			return rewriteOutcome{skipped: true, warning: rewriteCanceledWarning}
		case <-queue:
			if job.handle.Started() {
				// The task got the heavy slot: the inference itself is
				// bounded by the context of the session and by the
				// timeout of the rewriter.
				queue = nil
				continue
			}
			// The task never got the heavy slot: it is canceled and
			// the language model is never called.
			job.handle.Cancel()
			return rewriteOutcome{skipped: true, warning: rewriteTimeoutWarning}
		}
	}
}

// rewriteNeeded reports whether the mode and the purpose of a session need
// the language model.
//
// The raw mode, the fast mode and the assessment policy never call the
// rewriter: they stay inline and never submit a task to the scheduler.
func rewriteNeeded(mode speech.Mode, purpose speech.Purpose) bool {
	if purpose == speech.PurposeAssessment {
		return false
	}
	return mode == speech.ModeSmart || mode == speech.ModeRewrite
}

// rewriteSubmitWarning describes why the scheduler refused the task of a
// post-processing.
func rewriteSubmitWarning(err error) string {
	switch speech.CodeOf(err) {
	case speech.CodeCanceled:
		return rewriteCanceledWarning
	case speech.CodeUnavailable:
		return rewriteClosedWarning
	default:
		return rewriteUnavailableWarning
	}
}

// validateProcessed bounds the post-processing strings retained by a session.
func validateProcessed(result transcript.Result) error {
	const maxBytes = 4 << 20
	const maxWarnings = 256
	if len(result.Warnings) > maxWarnings {
		return speech.ErrResourceExhausted
	}
	remaining := maxBytes
	consume := func(value string) bool {
		if len(value) > remaining {
			return false
		}
		remaining -= len(value)
		return true
	}
	if !consume(result.Normalized) || !consume(result.Rewritten) || !consume(result.Selected) {
		return speech.ErrResourceExhausted
	}
	for _, warning := range result.Warnings {
		if !consume(warning) {
			return speech.ErrResourceExhausted
		}
	}
	return nil
}

// applyProcessed fills the transcript with the result of a post-processing
// and reports the corrected text of the session.
//
// The corrected text is only reported when the selected text differs from
// the raw text: the raw text is never overwritten and an assessment session
// never reports a corrected text.
func applyProcessed(sink session.Sink, result speech.Transcript, processed transcript.Result, raw string, mode speech.Mode) speech.Transcript {
	if err := validateProcessed(processed); err != nil {
		result.Warnings = append(result.Warnings, "post-processing failed: "+string(speech.CodeOf(err)))
		return result
	}
	result.NormalizedText = processed.Normalized
	result.RewrittenText = processed.Rewritten
	result.SelectedText = processed.Selected
	result.Warnings = append(result.Warnings, processed.Warnings...)
	if processed.Selected != "" && processed.Selected != raw {
		sink.Corrected(speech.TranscriptCorrectedPayload{
			Text:     processed.Selected,
			Mode:     mode,
			Warnings: processed.Warnings,
		})
	}
	return result
}

// finishScheduled applies the outcome of a scheduled post-processing to the
// transcript of the session.
//
// A post-processing that never ran never invalidates a successful
// recognition: the raw text stays the selected text and the warnings
// explain the degradation.
func finishScheduled(sink session.Sink, result speech.Transcript, outcome rewriteOutcome, raw string, mode speech.Mode) speech.Transcript {
	switch {
	case outcome.skipped:
		result.Warnings = append(result.Warnings, outcome.warning)
	case outcome.err != nil:
		result.Warnings = append(result.Warnings,
			"post-processing failed: "+string(speech.CodeOf(outcome.err)))
	default:
		result = applyProcessed(sink, result, outcome.result, raw, mode)
	}
	return result
}
