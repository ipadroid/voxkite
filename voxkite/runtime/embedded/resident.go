package embedded

import (
	"context"
	"errors"
	"sync"

	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/internal/resource"
	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/pkg/vad"
)

type residentASRModel struct {
	asr.ASRModel
	lease    *model.Lease
	budget   *resource.ResidentBudget
	estimate func(context.Context, speech.ModelSpec, speech.AudioFormat, int) (int64, error)
}

func (m *residentASRModel) Decode(ctx context.Context, buf speech.AudioBuffer, opts asr.DecodeOptions) (asr.SegmentResult, error) {
	if err := ctx.Err(); err != nil {
		return asr.SegmentResult{}, err
	}
	size, err := m.estimate(ctx, m.lease.Spec(), buf.Format, len(buf.Samples))
	if err != nil {
		return asr.SegmentResult{}, err
	}
	if err = ctx.Err(); err != nil {
		return asr.SegmentResult{}, err
	}
	workspace, err := m.budget.Reserve(resource.ResidentEstimate{WorkspaceBytes: size})
	if err != nil {
		return asr.SegmentResult{}, err
	}
	defer workspace.Release()
	if err = ctx.Err(); err != nil {
		return asr.SegmentResult{}, err
	}
	return m.ASRModel.Decode(ctx, buf, opts)
}

func residentLoadGuard(prior func(context.Context, speech.ModelSpec) (func(), error), budget *resource.ResidentBudget, estimate func(context.Context, speech.ModelSpec) (resource.ResidentEstimate, error), evict func(context.Context) (bool, error)) func(context.Context, speech.ModelSpec) (func(), error) {
	return func(ctx context.Context, spec speech.ModelSpec) (func(), error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var release func()
		if prior != nil {
			var err error
			release, err = prior(ctx, spec)
			if err != nil {
				return nil, err
			}
		}
		if release == nil {
			release = func() {}
		}
		value, err := estimate(ctx, spec)
		if err != nil {
			release()
			return nil, err
		}
		if err = ctx.Err(); err != nil {
			release()
			return nil, err
		}
		lease, err := budget.Reserve(value)
		if speech.CodeOf(err) == speech.CodeResourceExhausted && evict != nil {
			exhausted := err
			snapshot := budget.Snapshot()
			// Reserve has already validated positivity and overflow of the estimate.
			if value.ModelBytes+value.WorkspaceBytes+value.KVBytes <= snapshot.LimitBytes {
				for remaining := snapshot.Active; remaining > 0; remaining-- {
					if ctxErr := ctx.Err(); ctxErr != nil {
						err = ctxErr
						break
					}
					if budget.Snapshot().Closed {
						_, err = budget.Reserve(value)
						break
					}
					var evicted bool
					evicted, err = evict(ctx)
					if err != nil {
						break
					}
					if !evicted {
						err = exhausted
						break
					}
					if ctxErr := ctx.Err(); ctxErr != nil {
						err = ctxErr
						break
					}
					lease, err = budget.Reserve(value)
					if speech.CodeOf(err) != speech.CodeResourceExhausted {
						break
					}
				}
			}
		}
		if err != nil {
			release()
			return nil, err
		}
		if err = ctx.Err(); err != nil {
			lease.Release()
			release()
			return nil, err
		}
		return func() { lease.Release(); release() }, nil
	}
}

// residentOnlineASRModel reserves workspace for the entire native stream lifetime.
type residentOnlineASRModel struct {
	asr.ASRModel
	lease    *model.Lease
	budget   *resource.ResidentBudget
	estimate func(context.Context, speech.ModelSpec, asr.DecodeOptions) (int64, error)
}

func (m *residentOnlineASRModel) NewStream(ctx context.Context, opts asr.DecodeOptions) (asr.ASRStream, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	size, err := m.estimate(ctx, m.lease.Spec(), opts)
	if err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	workspace, err := m.budget.Reserve(resource.ResidentEstimate{WorkspaceBytes: size})
	if err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		workspace.Release()
		return nil, err
	}
	stream, err := m.ASRModel.NewStream(ctx, opts)
	if err == nil {
		err = ctx.Err()
	}
	if isNilModel(stream) {
		workspace.Release()
		if err != nil {
			return nil, err
		}
		return nil, speech.NewError(speech.CodeModelNotReady, "embedded: the ASR model did not open a decoder")
	}
	wrapped := &residentOnlineStream{ASRStream: stream, release: workspace.Release}
	if err != nil {
		return nil, errors.Join(err, wrapped.Close())
	}
	if partial, ok := stream.(asr.PartialStream); ok {
		return &residentOnlinePartialStream{residentOnlineStream: wrapped, partial: partial}, nil
	}
	return wrapped, nil
}

type residentOnlineStream struct {
	asr.ASRStream
	release func()
	once    sync.Once
	err     error
}

func (s *residentOnlineStream) Close() error {
	s.once.Do(func() { s.err = s.ASRStream.Close(); s.release() })
	return s.err
}

type residentOnlinePartialStream struct {
	*residentOnlineStream
	partial asr.PartialStream
}

func (s *residentOnlinePartialStream) Partial(ctx context.Context) (asr.SegmentResult, error) {
	return s.partial.Partial(ctx)
}

// residentVADModel holds workspace until the underlying session has closed.
type residentVADModel struct {
	vad.VADModel
	lease    *model.Lease
	budget   *resource.ResidentBudget
	estimate func(context.Context, speech.ModelSpec, vad.VADConfig) (int64, error)
}

func (m *residentVADModel) NewSession(ctx context.Context, cfg vad.VADConfig) (vad.VADSession, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	size, err := m.estimate(ctx, m.lease.Spec(), cfg)
	if err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	workspace, err := m.budget.Reserve(resource.ResidentEstimate{WorkspaceBytes: size})
	if err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		workspace.Release()
		return nil, err
	}
	session, err := m.VADModel.NewSession(ctx, cfg)
	if err == nil {
		err = ctx.Err()
	}
	if isNilModel(session) {
		workspace.Release()
		if err != nil {
			return nil, err
		}
		return nil, speech.NewError(speech.CodeModelNotReady, "embedded: the VAD model did not open a session")
	}
	wrapped := &residentVADSession{VADSession: session, release: workspace.Release}
	if err != nil {
		return nil, errors.Join(err, wrapped.Close())
	}
	return wrapped, nil
}

type residentVADSession struct {
	vad.VADSession
	release func()
	once    sync.Once
	err     error
}

func (s *residentVADSession) Close() error {
	s.once.Do(func() { s.err = s.VADSession.Close(); s.release() })
	return s.err
}
