package sherpa

import (
	catalogmodel "github.com/ipadroid/voxkite/internal/model"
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
	return p.CapabilitiesForSpec(speech.ModelSpec{ID: modelID})
}

// CapabilitiesForSpec accepts a resolved catalog binding without constructing
// a recognizer. CapabilitiesFor remains compatible with ID-only SDK callers.
func (p *Provider) CapabilitiesForSpec(spec speech.ModelSpec) (speech.ModelCapabilities, error) {
	family, err := offlineFamilyFor(spec)
	if err != nil {
		return speech.ModelCapabilities{}, err
	}
	switch family {
	case parakeet:
		return speech.ModelCapabilities{ID: spec.ID, Task: "asr", Languages: []string{"en"}, Streaming: speech.StreamingOffline, Timestamps: speech.TimestampsToken, SampleRates: []int{ModelSampleRate}, Devices: []string{"cpu"}}, nil
	case zipformer2:
		return speech.ModelCapabilities{ID: spec.ID, Task: "asr", Languages: []string{"zh", "en"}, Streaming: speech.StreamingOffline, Timestamps: speech.TimestampsNone, SampleRates: []int{ModelSampleRate}, Devices: []string{"cpu"}}, nil
	default:
		return p.Capabilities(), nil
	}
}

type offlineFamily uint8

const (
	senseVoice offlineFamily = iota
	parakeet
	zipformer2
)

func offlineFamilyFor(spec speech.ModelSpec) (offlineFamily, error) {
	if family := spec.Options["asr_family"]; family != "" {
		if family == catalogmodel.ASRFamilyZipformer2 && spec.Options["asr_mode"] == string(speech.StreamingOffline) {
			return zipformer2, nil
		}
		return 0, speech.NewError(speech.CodeUnsupported, "sherpa: unsupported offline ASR family or mode")
	}
	// Compatibility for direct SDK callers and old catalogs only. New
	// transducer variants never need an ID in this switch.
	switch spec.ID {
	case SenseVoiceModelID:
		return senseVoice, nil
	case parakeetModelID:
		return parakeet, nil
	case XASRZipformerModelID:
		return zipformer2, nil
	default:
		return 0, speech.NewError(speech.CodeModelNotFound, "sherpa: this provider does not provide the model %q", spec.ID)
	}
}

// UsesNativePunctuation reports whether the adapter emits its own punctuation.
// The application's default ITN setting should not hide these models. This does
// not advertise ITN support for models without a separate normalisation pass.
func UsesNativePunctuation(spec speech.ModelSpec) bool {
	family, err := offlineFamilyFor(spec)
	return err == nil && family == zipformer2
}
