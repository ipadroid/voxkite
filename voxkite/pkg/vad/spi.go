// Package vad defines the voice activity detection provider SPI. It is pure
// Go: native adapters live under providers/ behind the "native" build tag.
package vad

import (
	"context"
	"errors"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// ErrNoSegment is returned by VADSession.NextSegment when no closed segment is
// available yet and the input has not ended. It is not a failure: the caller
// should feed more audio or flush.
var ErrNoSegment = errors.New("vad: no segment available")

// VADConfig is the configuration handed to a VAD session.
type VADConfig struct {
	// EnterThreshold and ExitThreshold are speech probability thresholds in
	// (0, 1). They are only honoured when the session's capabilities allow
	// the corresponding per-frame output.
	EnterThreshold float32
	ExitThreshold  float32
	// MinSpeech is the shortest span accepted as speech.
	MinSpeech time.Duration
	// SilenceEnd is the silence that closes a speech segment.
	SilenceEnd time.Duration
	// PreRoll is the audio kept before speech onset.
	PreRoll time.Duration
	// MaxSegment is the longest segment the segmenter may emit. It is
	// enforced by the segmenter for both native and custom segmentation.
	MaxSegment time.Duration
	// WindowSamples overrides the model window; 0 means the capability value.
	WindowSamples int
}

// VADProvider loads voice activity models of one family.
type VADProvider interface {
	// Name is the stable provider id, e.g. "silero".
	Name() string
	// Capabilities reports the abilities of this provider's sessions.
	Capabilities() speech.VADCapabilities
	// Load loads a model.
	Load(ctx context.Context, spec speech.ModelSpec) (VADModel, error)
}

// VADModel is a loaded VAD model. Each session owns its own model state.
type VADModel interface {
	// NewSession creates an independent detection session.
	NewSession(ctx context.Context, cfg VADConfig) (VADSession, error)
	// Close releases the model. It is idempotent.
	Close() error
}

// VADSession is one detection session. Exactly one input path is used,
// decided by speech.VADCapabilities.NativeSegmentation: custom segmentation
// uses Process, native segmentation uses Feed, Flush and NextSegment.
//
// A session must implement the path its capabilities select. It may implement
// both: the Silero VAD adapter does, because the custom mode of that model
// family needs Process on the same session (docs/native-contract.md §3 and
// §4). Calling a method of a path the session does not implement returns
// speech.ErrUnsupported.
//
// A session tracks the cumulative sample offset: every frame and segment it
// reports is offset from the first sample the session received.
type VADSession interface {
	// Capabilities reports this session's abilities.
	Capabilities() speech.VADCapabilities
	// Process consumes mono float32 samples at Capabilities().SampleRate and
	// returns one VADFrame per model window. Used when NativeSegmentation is
	// false.
	Process(ctx context.Context, samples []float32) ([]speech.VADFrame, error)
	// Feed appends mono float32 samples to the detector when
	// NativeSegmentation is true.
	Feed(ctx context.Context, samples []float32) error
	// NextSegment returns the next closed segment when NativeSegmentation is
	// true. It never blocks waiting for audio: it returns ErrNoSegment when
	// nothing is closed yet, and io.EOF once Flush has been called and no
	// segment remains.
	NextSegment(ctx context.Context) (speech.VADSegment, error)
	// Flush signals that no more audio will be fed, so the detector can close
	// a trailing segment. It is idempotent. Used when NativeSegmentation is
	// true.
	Flush(ctx context.Context) error
	// Reset clears the detection state and the sample counter.
	Reset() error
	// Close releases the session. It is idempotent.
	Close() error
}
