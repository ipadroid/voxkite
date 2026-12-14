//go:build !native

package sherpa

import (
	"context"
	"errors"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestOnlineProviderStub(t *testing.T) {
	provider := NewOnlineProvider()
	if provider.Name() != ProviderName {
		t.Fatalf("unexpected name: %s", provider.Name())
	}
	caps := provider.Capabilities()
	if caps.Task != "asr" || caps.Streaming != speech.StreamingTrue || caps.ITN || caps.ContextPrompt ||
		caps.Timestamps != speech.TimestampsNone || caps.Translation ||
		len(caps.SampleRates) != 1 || caps.SampleRates[0] != 16000 ||
		len(caps.Devices) != 1 || caps.Devices[0] != "cpu" ||
		caps.Languages != nil || caps.ID != "" {
		t.Fatalf("unexpected capabilities: %+v", caps)
	}
	model, err := provider.Load(context.Background(), speech.ModelSpec{Path: t.TempDir()})
	if model != nil {
		t.Fatalf("the stub returned a model: %+v", model)
	}
	if !errors.Is(err, speech.ErrUnsupported) {
		t.Fatalf("error = %v, want UNSUPPORTED", err)
	}
}
