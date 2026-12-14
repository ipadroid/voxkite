// Package tts defines the text-to-speech provider SPI. It is pure Go: native
// adapters live under providers/ behind the "native" build tag.
package tts

import (
	"context"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// TTSProvider loads speech synthesis models of one family.
type TTSProvider interface {
	// Name is the stable provider id, e.g. "sherpa".
	Name() string
	// Capabilities reports voices, sample rates and other abilities. Values
	// that depend on native behaviour must be measured, not assumed.
	Capabilities() speech.ModelCapabilities
	// Load loads a model.
	Load(ctx context.Context, spec speech.ModelSpec) (TTSModel, error)
}

// TTSModel is a loaded synthesis model.
type TTSModel interface {
	// Synthesize starts synthesis and returns a stream of audio frames. An
	// unknown voice or an unsupported output format returns
	// speech.ErrUnsupported or speech.ErrInvalidArgument.
	Synthesize(ctx context.Context, req speech.SynthesizeRequest) (speech.AudioStream, error)
	// Close releases the native objects. It is idempotent.
	Close() error
}
