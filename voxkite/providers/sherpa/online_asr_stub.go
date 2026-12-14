//go:build !native

package sherpa

// This file holds the stub of the online (transducer) provider for builds
// without native support. It exposes the same exported surface as
// online_asr_native.go, so that a program that uses the provider compiles
// with and without the "native" build tag. The two files must be kept in
// sync: same exported names, same semantics.
//
// The stub never loads a model: Load is rejected with speech.ErrUnsupported.
// The capabilities it reports are the structural capabilities of the online
// model family; they describe the family, not the availability of the native
// runtime. The provider does not claim a specific model ID or languages.

import (
	"context"

	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// OnlineProvider is the sherpa-onnx provider for online (transducer)
// recognizers.
//
// In a build without native support it cannot load any model.
type OnlineProvider struct{}

// The provider implements the public ASR SPI.
var _ asr.ASRProvider = (*OnlineProvider)(nil)

// NewOnlineProvider creates the provider of the online models.
func NewOnlineProvider() *OnlineProvider { return &OnlineProvider{} }

// Name returns the provider id.
func (p *OnlineProvider) Name() string { return ProviderName }

// Capabilities reports the capabilities of the online adapter.
//
// Streaming is true streaming: the adapter only loads online transducer
// models, which decode incrementally. This is a structural property of the
// model family, not a measured performance claim. Languages and ID are
// model-specific and stay empty.
func (p *OnlineProvider) Capabilities() speech.ModelCapabilities {
	return speech.ModelCapabilities{
		Task:          "asr",
		Unavailable:   true,
		Streaming:     speech.StreamingTrue,
		ITN:           false,
		ContextPrompt: false,
		Timestamps:    speech.TimestampsNone,
		Translation:   false,
		SampleRates:   []int{16000},
		Devices:       []string{"cpu"},
		Languages:     nil,
	}
}

// Load is not supported: this build has no native runtime.
//
// It always returns speech.ErrUnsupported, whatever the model spec is.
func (p *OnlineProvider) Load(context.Context, speech.ModelSpec) (asr.ASRModel, error) {
	return nil, speech.NewError(speech.CodeUnsupported,
		"sherpa: this build has no native support, rebuild with the native build tag")
}
