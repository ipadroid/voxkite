// Package residentprofile converts internal resident memory profiles into runtime options.
package residentprofile

import (
	"context"

	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/internal/resource"
	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/pkg/vad"
	"github.com/ipadroid/voxkite/runtime/embedded"
)

// Profile specifies a resident limit and estimates for resolved model versions.
type Profile = config.ResidentMemoryConfig

// Model specifies resident model and operation workspace estimates in bytes.
type Model = config.ResidentMemoryModel

type modelKey struct{ id, version string }

// Build validates and snapshots a profile for use by an embedded runtime.
// A zero profile disables resident admission. Embedding workspace is not
// estimated: callers must not treat this as full coverage for embedding.
func Build(profile Profile) (*embedded.ResidentMemoryOptions, error) {
	if profile.LimitBytes == 0 && len(profile.Models) == 0 {
		return nil, nil
	}
	if err := profile.Validate(); err != nil {
		return nil, err
	}
	models := make(map[modelKey]Model, len(profile.Models))
	for _, m := range profile.Models {
		models[modelKey{m.ID, m.Version}] = m
	}
	lookup := func(ctx context.Context, spec speech.ModelSpec) (Model, error) {
		if err := ctx.Err(); err != nil {
			return Model{}, err
		}
		m, ok := models[modelKey{spec.ID, spec.Version}]
		if !ok {
			return Model{}, speech.NewError(speech.CodeModelNotReady, "resident estimate unavailable")
		}
		return m, nil
	}
	workspace := func(ctx context.Context, spec speech.ModelSpec, selectBytes func(Model) int64) (int64, error) {
		m, err := lookup(ctx, spec)
		if err != nil {
			return 0, err
		}
		n := selectBytes(m)
		if n == 0 {
			return 0, speech.NewError(speech.CodeModelNotReady, "resident workspace estimate unavailable")
		}
		return n, nil
	}
	return &embedded.ResidentMemoryOptions{
		LimitBytes: profile.LimitBytes,
		EstimateModel: func(ctx context.Context, spec speech.ModelSpec) (resource.ResidentEstimate, error) {
			m, err := lookup(ctx, spec)
			if err != nil {
				return resource.ResidentEstimate{}, err
			}
			return resource.ResidentEstimate{ModelBytes: m.ModelBytes}, nil
		},
		EstimateASRDecode: func(ctx context.Context, spec speech.ModelSpec, _ speech.AudioFormat, _ int) (int64, error) {
			return workspace(ctx, spec, func(m Model) int64 { return m.OfflineDecodeBytes })
		},
		EstimateOnlineASRStream: func(ctx context.Context, spec speech.ModelSpec, _ asr.DecodeOptions) (int64, error) {
			return workspace(ctx, spec, func(m Model) int64 { return m.OnlineStreamBytes })
		},
		EstimateVADSession: func(ctx context.Context, spec speech.ModelSpec, _ vad.VADConfig) (int64, error) {
			return workspace(ctx, spec, func(m Model) int64 { return m.VADSessionBytes })
		},
		EstimateSynthesis: func(ctx context.Context, spec speech.ModelSpec, _ speech.SynthesizeRequest) (int64, error) {
			return workspace(ctx, spec, func(m Model) int64 { return m.SynthesisBytes })
		},
	}, nil
}
