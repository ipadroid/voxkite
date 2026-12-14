//go:build native

package main

// This file covers the wiring of the Silero detection in a build with the
// native runtime. It is compiled only with the "native" build tag. The test
// skips itself when the model is not in the model cache; a skipped test does
// not count as native acceptance (see Voxkite-design/docs/TESTING.md).

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/sherpa"
)

// sileroVADModelFile is the name of the Silero VAD model file inside the
// directory of the model in the model cache.
const sileroVADModelFile = "silero_vad.onnx"

// TestTheWiredProviderLoadsTheSileroModel checks that the provider the
// command-line interface builds is the one that loads the real Silero model.
//
// The test skips itself when the model is not in the model cache of the
// machine: a skipped test does not count as native acceptance.
func TestTheWiredProviderLoadsTheSileroModel(t *testing.T) {
	root := defaultCacheDir()
	dir := filepath.Join(root, sherpa.SileroVADModelID)
	if _, err := os.Stat(filepath.Join(dir, sileroVADModelFile)); err != nil {
		t.Skipf("the Silero VAD model is not in the model cache (%q); native acceptance needs it", root)
	}
	provider, err := newVADProvider(providerSilero, config.Default())
	if err != nil {
		t.Fatalf("newVADProvider: %v", err)
	}
	model, err := provider.Load(context.Background(), speech.ModelSpec{
		ID:      sherpa.SileroVADModelID,
		Version: "v4",
		Path:    dir,
	})
	if err != nil {
		t.Fatalf("the wired provider cannot load the Silero model: %v", err)
	}
	if model == nil {
		t.Fatal("the wired provider loaded no model")
	}
	if err := model.Close(); err != nil {
		t.Errorf("the model was not closed: %v", err)
	}
}
