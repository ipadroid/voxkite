//go:build !native

package sherpa

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/pkg/tts"
)

func TestTTSStub(t *testing.T) {
	var p tts.TTSProvider = NewTTSProvider(TTSOptions{NumThreads: -1})
	if p.Name() != ProviderName || !reflect.DeepEqual(p.Capabilities(), kokoroCapabilities()) {
		t.Fatal("incorrect provider identity or capabilities")
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	for _, tc := range []struct {
		ctx  context.Context
		spec speech.ModelSpec
	}{{context.Background(), speech.ModelSpec{}}, {canceled, speech.ModelSpec{ID: "anything", Path: "/missing/model"}}} {
		model, err := p.Load(tc.ctx, tc.spec)
		if model != nil || !errors.Is(err, speech.ErrUnsupported) {
			t.Fatalf("Load = %v, %v", model, err)
		}
	}
}
