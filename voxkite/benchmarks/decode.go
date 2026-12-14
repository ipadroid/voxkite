// Package benchmarks provides measurement helpers for Voxkite benchmarks.
package benchmarks

import (
	"context"
	"reflect"
	"time"

	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// DecodeSample contains the audio duration, synchronous decode wall duration,
// and their ratio for one successful Decode call.
type DecodeSample struct {
	AudioDuration  time.Duration
	DecodeDuration time.Duration
	RTFDecode      float64
}

// MeasureDecode measures one synchronous Decode call on a model already loaded
// and warmed by the caller. The caller owns and closes the model. The measured
// interval includes all work performed inside Decode, but excludes validation,
// scheduling, loading, warmup and transport outside the call. The metric applies
// only to this supplied model and actual call; it is not a performance claim.
// On failure or cancellation the sample is zero. Provider results and errors
// are preserved. A cancelled context without a provider error is returned as
// a context error.
func MeasureDecode(ctx context.Context, model asr.ASRModel, buf speech.AudioBuffer, opts asr.DecodeOptions) (asr.SegmentResult, DecodeSample, error) {
	return measureDecode(ctx, model, buf, opts, time.Now)
}

func measureDecode(ctx context.Context, model asr.ASRModel, buf speech.AudioBuffer, opts asr.DecodeOptions, now func() time.Time) (asr.SegmentResult, DecodeSample, error) {
	if model == nil || (reflect.ValueOf(model).Kind() == reflect.Ptr && reflect.ValueOf(model).IsNil()) {
		return asr.SegmentResult{}, DecodeSample{}, speech.NewError(speech.CodeInvalidArgument, "nil ASR model")
	}
	if err := buf.Format.Validate(); err != nil {
		return asr.SegmentResult{}, DecodeSample{}, err
	}
	duration := buf.Duration()
	if buf.Format.Channels != 1 || duration <= 0 {
		return asr.SegmentResult{}, DecodeSample{}, speech.NewError(speech.CodeInvalidArgument, "audio buffer must contain mono samples")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return asr.SegmentResult{}, DecodeSample{}, err
	}
	start := now()
	result, err := model.Decode(ctx, buf, opts)
	elapsed := now().Sub(start)
	if err != nil {
		return result, DecodeSample{}, err
	}
	if err := ctx.Err(); err != nil {
		return result, DecodeSample{}, err
	}
	return result, DecodeSample{AudioDuration: duration, DecodeDuration: elapsed, RTFDecode: float64(elapsed) / float64(duration)}, nil
}
