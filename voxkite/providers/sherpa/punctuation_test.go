//go:build !native

package sherpa

import (
	"context"
	"errors"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestPunctuationStubRefusesLoad(t *testing.T) {
	p := NewPunctuationProvider(PunctuationOptions{})
	if p.Name() != ProviderName {
		t.Fatalf("Name() = %q, want %q", p.Name(), ProviderName)
	}
	m, err := p.Load(context.Background(), speech.ModelSpec{
		ID:      PunctuationModelID,
		Version: PunctuationModelVersion,
		Path:    t.TempDir(),
	})
	if m != nil {
		t.Fatalf("expected nil model in non-native build, got %v", m)
	}
	if !errors.Is(err, speech.ErrUnsupported) {
		t.Fatalf("Load() error = %v, want ErrUnsupported", err)
	}
}
