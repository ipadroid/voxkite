package pipeline

import (
	"context"
	"math"

	"github.com/ipadroid/voxkite/internal/resource"
	"github.com/ipadroid/voxkite/internal/scheduler"
	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/speech"
)

type previewJob struct {
	done   chan struct{}
	cancel context.CancelFunc
	result asr.SegmentResult
	err    error
}

// Done closes after Decode has stopped and the job has released its budgets.
func (j *previewJob) Done() <-chan struct{} { return j.done }

func (j *previewJob) Cancel() { j.cancel() }

// Result is available after Done closes.
func (j *previewJob) Result() (asr.SegmentResult, error) { return j.result, j.err }

func submitPreview(ctx context.Context, opts Options, budget *resource.SessionBudget, taskID, sessionID string, audio speech.AudioBuffer) (*previewJob, error) {
	if ctx == nil || budget == nil || opts.Scheduler == nil || opts.ASR == nil {
		return nil, speech.NewError(speech.CodeInvalidArgument, "pipeline: missing preview dependency")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	samples := len(audio.Samples)
	if audio.Format.Validate() != nil || audio.Format.Encoding != speech.EncodingFloat32 || audio.Format.Channels != 1 ||
		samples == 0 || samples > audio.Format.SampleRate || audio.StartSample < 0 || audio.StartSample > math.MaxInt64-int64(samples) {
		return nil, speech.NewError(speech.CodeInvalidArgument, "pipeline: invalid preview audio")
	}
	bytes := int64(samples) * 4
	lease, err := budget.Reserve(bytes, resource.CategoryPending)
	if err != nil {
		return nil, err
	}
	owned := make([]float32, samples)
	copy(owned, audio.Samples)
	audio.Samples = owned
	jobCtx, cancel := context.WithCancel(ctx)
	j := &previewJob{done: make(chan struct{}), cancel: cancel}
	seconds := float64(samples) / float64(audio.Format.SampleRate)
	run := func(runCtx context.Context) error {
		if err := jobCtx.Err(); err != nil {
			return err
		}
		flight, err := budget.ReserveInFlight(bytes)
		if err != nil {
			return err
		}
		defer flight.Release()
		decodeCtx, stopDecode := context.WithTimeout(jobCtx, scheduler.DecodeDeadline(opts.decodeTimeout(), seconds))
		defer stopDecode()
		stop := context.AfterFunc(runCtx, stopDecode)
		defer stop()
		if err := runCtx.Err(); err != nil {
			return err
		}
		if err := decodeCtx.Err(); err != nil {
			return err
		}
		result, err := opts.ASR.Decode(decodeCtx, audio, asr.DecodeOptions{Language: opts.Language})
		if cancelErr := runCtx.Err(); cancelErr != nil {
			return cancelErr
		}
		if cancelErr := decodeCtx.Err(); cancelErr != nil {
			return cancelErr
		}
		if err != nil {
			return err
		}
		var resultBudget asrResultBudget
		if err := resultBudget.add([]asr.SegmentResult{result}); err != nil {
			return err
		}
		j.result = result
		return nil
	}
	h, err := opts.Scheduler.Submit(jobCtx, scheduler.Task{
		ID:           taskID,
		SessionID:    sessionID,
		Lane:         scheduler.LaneHeavy,
		IdleOnly:     true,
		Priority:     math.MinInt,
		AudioSeconds: seconds,
		Run:          run,
	})
	if err != nil {
		cancel()
		lease.Release()
		return nil, err
	}
	go func() {
		// The scheduler signals only after Run returns or is skipped.
		<-h.Done()
		j.err = h.Err()
		if j.err == nil {
			j.err = jobCtx.Err()
		}
		if j.err != nil {
			j.result = asr.SegmentResult{}
		}
		audio.Samples = nil
		lease.Release()
		cancel()
		close(j.done)
	}()
	return j, nil
}
