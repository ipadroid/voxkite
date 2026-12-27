// Package asr defines the speech recognition provider SPI. It is pure Go:
// native adapters live under providers/ behind the "native" build tag.
package asr

import (
	"context"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// DecodeOptions are the per-decode knobs a provider understands.
type DecodeOptions struct {
	// WordTimestamps opts into model-derived absolute word times.
	WordTimestamps bool
	// Language is a hint; "" or "auto" lets the model decide.
	Language string
	// ITN enables inverse text normalisation when the model supports it.
	ITN bool
	// ContextPrompt is a provider-specific prompt. Providers that do not
	// support it must return speech.ErrUnsupported rather than ignore it.
	ContextPrompt string
}

// WordTimings keeps SegmentResult comparable and is immutable after decode.
type WordTimings struct{ Words []speech.Word }

// SegmentResult is the raw result of decoding one audio buffer. Only fields
// the model actually produces may be set; never invent confidence or emotion.
type SegmentResult struct {
	// Words contains absolute word timings only when requested.
	Words       *WordTimings
	Text        string
	Language    string // empty when the model does not report it
	StartSample int64  // offset of the first sample on the session timeline
	EndSample   int64  // exclusive offset of the last sample
}

// ASRProvider loads recognition models of one family.
type ASRProvider interface {
	// Name is the stable provider id, e.g. "sherpa".
	Name() string
	// Capabilities reports what the provider's models can do. Values that
	// depend on native behaviour must be measured, not assumed.
	Capabilities() speech.ModelCapabilities
	// Load loads a model. It returns speech.ErrModelNotFound or
	// speech.ErrModelNotReady when the model cannot be loaded.
	Load(ctx context.Context, spec speech.ModelSpec) (ASRModel, error)
}

// ModelCapabilityResolver is an optional provider interface for capabilities
// of an explicit model ID. The result describes the family independently of
// installation and readiness, which the runtime tracks separately.
type ModelCapabilityResolver interface {
	CapabilitiesFor(modelID string) (speech.ModelCapabilities, error)
}

// ASRModel is a loaded recognition model. It is safe for sequential use; the
// scheduler serialises access to it.
type ASRModel interface {
	// Decode recognises one immutable buffer. Decoding is synchronous: a
	// cancelled context is observed before and after the native call but the
	// native call itself cannot be interrupted.
	Decode(ctx context.Context, buf speech.AudioBuffer, opts DecodeOptions) (SegmentResult, error)
	// NewStream opens an incremental decoder. Offline models return
	// speech.ErrUnsupported.
	NewStream(ctx context.Context, opts DecodeOptions) (ASRStream, error)
	// Close releases the native objects. It is idempotent.
	Close() error
}

// ASRStream is an incremental decoder for streaming models.
type ASRStream interface {
	// Feed appends audio to the stream state.
	Feed(ctx context.Context, buf speech.AudioBuffer) error
	// DecodeAvailable returns the results that are ready without blocking on
	// more audio. It may return an empty slice.
	DecodeAvailable(ctx context.Context) ([]SegmentResult, error)
	// Finish flushes the stream and returns the final result.
	Finish(ctx context.Context) (SegmentResult, error)
	// Close releases the stream. It is idempotent.
	Close() error
}

// PartialStream is an optional extension of ASRStream for models that can
// report the provisional text of the segment that is still open. A stream
// that does not implement it simply has no partials; callers must type-assert
// for it and must treat its absence as "no partial support", never as an
// error.
//
// DecodeAvailable keeps its meaning: it returns the results of segments that
// are closed. Partial covers the segment that is still open.
type PartialStream interface {
	ASRStream
	// Partial returns the provisional result of the open segment. Text is
	// empty when there is nothing provisional yet. It never closes a segment,
	// never consumes audio and never replaces a result of DecodeAvailable or
	// Finish.
	Partial(ctx context.Context) (SegmentResult, error)
}
