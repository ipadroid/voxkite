package sherpa

import (
	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/speech"
)

const (
	parakeetModelID      = "parakeet-tdt-0.6b-v3-int8"
	XASRZipformerModelID = "x-asr-zipformer-zh-en-punct-int8"
)

var _ asr.ModelCapabilityResolver = (*Provider)(nil)

// CapabilitiesFor reports capabilities for an explicit, supported catalog model.
func (p *Provider) CapabilitiesFor(modelID string) (speech.ModelCapabilities, error) {
	if modelID == "" {
		return speech.ModelCapabilities{}, speech.NewError(speech.CodeInvalidArgument, "sherpa: model ID is required")
	}
	if err := selectOfflineFamily(modelID); err != nil {
		return speech.ModelCapabilities{}, err
	}
	switch modelID {
	case parakeetModelID:
		return speech.ModelCapabilities{ID: parakeetModelID, Task: "asr", Languages: []string{"en"}, Streaming: speech.StreamingOffline, Timestamps: speech.TimestampsNone, SampleRates: []int{ModelSampleRate}, Devices: []string{"cpu"}}, nil
	case XASRZipformerModelID:
		return speech.ModelCapabilities{ID: XASRZipformerModelID, Task: "asr", Languages: []string{"zh", "en"}, Streaming: speech.StreamingOffline, Timestamps: speech.TimestampsNone, SampleRates: []int{ModelSampleRate}, Devices: []string{"cpu"}}, nil
	default:
		return p.Capabilities(), nil
	}
}

// selectOfflineFamily recognizes catalog IDs without inferring a family from options.
func selectOfflineFamily(modelID string) error {
	switch modelID {
	case SenseVoiceModelID, parakeetModelID, XASRZipformerModelID:
		return nil
	default:
		return speech.NewError(speech.CodeModelNotFound, "sherpa: this provider does not provide the model %q", modelID)
	}
}
