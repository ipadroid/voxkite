package embedded

import (
	"context"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/ipadroid/voxkite/internal/resource"
	"github.com/ipadroid/voxkite/internal/scheduler"
	"github.com/ipadroid/voxkite/pkg/rewrite"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// PunctuationModel 对已确认的文本段执行本地标点推理，并支持幂等关闭。
type PunctuationModel interface {
	io.Closer
	AddPunct(ctx context.Context, text string) (string, error)
}

// PunctuationProvider 加载本地标点模型。
type PunctuationProvider interface {
	Name() string
	Load(ctx context.Context, spec speech.ModelSpec) (PunctuationModel, error)
}

// Punctuate 在共享 heavy lane 上执行受管本地标点推理，并仅将安全投影后的标点写回原文。
func (r *Runtime) Punctuate(ctx context.Context, req speech.PunctuationRequest) (speech.PunctuationResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return speech.PunctuationResponse{}, err
	}
	switch req.Purpose {
	case "", speech.PurposeGeneral:
	case speech.PurposeAssessment:
		return speech.PunctuationResponse{}, speech.NewError(speech.CodeAssessmentPolicy, "embedded: assessment policy prohibits punctuation")
	default:
		return speech.PunctuationResponse{}, speech.NewError(speech.CodeInvalidArgument, "embedded: invalid punctuation purpose")
	}
	if !utf8.ValidString(req.Text) || strings.ContainsRune(req.Text, '\x00') || strings.TrimSpace(req.Text) == "" || utf8.RuneCountInString(req.Text) > speech.MaxPunctuationRunes {
		return speech.PunctuationResponse{}, speech.NewError(speech.CodeInvalidArgument, "embedded: invalid punctuation input")
	}
	source := strings.Clone(req.Text)

	r.mu.Lock()
	if r.closed || !r.started || r.sched == nil {
		r.mu.Unlock()
		return speech.PunctuationResponse{}, speech.NewError(speech.CodeUnavailable, "embedded: punctuation is unavailable")
	}
	if r.opts.Loader == nil && isNilModel(r.opts.Punctuation) {
		r.mu.Unlock()
		return speech.PunctuationResponse{}, speech.NewError(speech.CodeUnsupported, "embedded: this runtime has no punctuation provider")
	}
	sched, budget, resident := r.sched, r.residentBudget, r.opts.ResidentMemory
	lifetime, finish, err := r.beginInferenceLocked()
	r.mu.Unlock()
	if err != nil {
		return speech.PunctuationResponse{}, err
	}
	defer finish()

	loadCtx, stopLoadWait := combineTaskContext(ctx, lifetime)
	punctModel, lease, err := r.acquirePunctuation(loadCtx, speech.PunctuationModelID)
	stopLoadWait()
	if err != nil {
		if ctx.Err() != nil {
			return speech.PunctuationResponse{}, ctx.Err()
		}
		return speech.PunctuationResponse{}, err
	}

	var result speech.PunctuationResponse
	h, err := sched.Submit(ctx, scheduler.Task{
		ID:   fmt.Sprintf("punctuation-%d", r.seq.Add(1)),
		Lane: scheduler.LaneHeavy,
		Run: func(runCtx context.Context) error {
			defer lease.Release()
			combined, stop := combineTaskContext(ctx, runCtx)
			defer stop()
			if err := combined.Err(); err != nil {
				return err
			}
			if resident != nil && resident.EstimatePunctuation != nil {
				size, err := resident.EstimatePunctuation(combined, lease.Spec(), speech.PunctuationRequest{
					Text:    source,
					Purpose: req.Purpose,
				})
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
			suggestion, err := punctModel.AddPunct(combined, source)
			if err != nil {
				return err
			}
			projected, ok := rewrite.ProjectPunctuation(source, suggestion)
			if !ok {
				return speech.NewError(speech.CodeInternal, "embedded: punctuation projection rejected model output")
			}
			result = speech.PunctuationResponse{Text: projected}
			return nil
		},
	})
	// 若任务从未开始执行，由调用方负责归还租约；已启动的任务在其 Run 内归还。
	defer func() {
		if h == nil || !h.Started() {
			lease.Release()
		}
	}()
	if err != nil {
		if ctx.Err() != nil {
			return speech.PunctuationResponse{}, ctx.Err()
		}
		return speech.PunctuationResponse{}, err
	}
	select {
	case <-ctx.Done():
		h.Cancel()
		return speech.PunctuationResponse{}, ctx.Err()
	case <-h.Done():
		if ctx.Err() != nil {
			return speech.PunctuationResponse{}, ctx.Err()
		}
		if err := h.Err(); err != nil {
			return speech.PunctuationResponse{}, err
		}
		return result, nil
	}
}
