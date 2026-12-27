package sherpa

import (
	"errors"
	"reflect"
	"testing"

	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestCapabilitiesForModelFamily(t *testing.T) {
	var resolver asr.ModelCapabilityResolver = NewProvider(Options{})
	for _, tc := range []struct {
		id   string
		want error
	}{
		{"", speech.ErrInvalidArgument},
		{"sensevoice", speech.ErrModelNotFound},
		{"sensevoice-int8-extra", speech.ErrModelNotFound},

		{"parakeet-tdt-0.6b-v3-int8-extra", speech.ErrModelNotFound},
	} {
		t.Run(tc.id, func(t *testing.T) {
			_, err := resolver.CapabilitiesFor(tc.id)
			if !errors.Is(err, tc.want) {
				t.Fatalf("CapabilitiesFor(%q) = %v, want %v", tc.id, err, tc.want)
			}
		})
	}
	p := NewProvider(Options{})
	got, err := p.CapabilitiesFor(SenseVoiceModelID)
	if err != nil || !reflect.DeepEqual(got, p.Capabilities()) {
		t.Fatalf("SenseVoice capabilities = %+v, %v", got, err)
	}
	got.Languages[0] = "changed"
	if p.Capabilities().Languages[0] == "changed" {
		t.Fatal("capabilities share language storage")
	}
}

func TestParakeetCapabilitiesWordTimestamps(t *testing.T) {
	p := NewProvider(Options{})
	c, err := p.CapabilitiesFor(parakeetModelID)
	if err != nil || c.ID != parakeetModelID || !reflect.DeepEqual(c.Languages, []string{"en"}) || c.ITN || c.ContextPrompt || c.Streaming != speech.StreamingOffline || c.Timestamps != speech.TimestampsToken || c.Translation {
		t.Fatalf("unexpected capabilities: %+v, %v", c, err)
	}
}

func TestXASRZipformerCapabilities(t *testing.T) {
	p := NewProvider(Options{})
	c, err := p.CapabilitiesFor(XASRZipformerModelID)
	if err != nil || c.ID != XASRZipformerModelID || !reflect.DeepEqual(c.Languages, []string{"zh", "en"}) || c.ITN || c.ContextPrompt || c.Streaming != speech.StreamingOffline || c.Timestamps != speech.TimestampsNone || c.Translation {
		t.Fatalf("unexpected capabilities: %+v, %v", c, err)
	}
}
