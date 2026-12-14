//go:build !native

package sherpa

import (
	"context"

	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/pkg/tts"
)

// TTSProvider reports Kokoro capabilities without loading a native model.
type TTSProvider struct{}

var _ tts.TTSProvider = (*TTSProvider)(nil)

// NewTTSProvider creates a provider for builds without native support.
func NewTTSProvider(_ TTSOptions) *TTSProvider { return &TTSProvider{} }

// Name returns the stable provider id.
func (p *TTSProvider) Name() string { return ProviderName }

// Capabilities reports the measured model family capabilities, independent of runtime availability.
func (p *TTSProvider) Capabilities() speech.ModelCapabilities { return kokoroCapabilities() }

// Load always returns unsupported without accessing model files.
func (p *TTSProvider) Load(_ context.Context, _ speech.ModelSpec) (tts.TTSModel, error) {
	return nil, speech.NewError(speech.CodeUnsupported, "sherpa: this build has no native support, rebuild with the native build tag")
}
