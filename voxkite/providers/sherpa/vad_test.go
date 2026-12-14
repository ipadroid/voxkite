//go:build !native

package sherpa

// This file covers the stub of the sherpa detection provider, the one that
// is compiled without the "native" build tag. The tests of the native adapter
// live in vad_native_test.go.

import (
	"context"
	"errors"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestStubVADProviderName(t *testing.T) {
	if got := NewVADProvider(VADOptions{}).Name(); got != VADProviderName {
		t.Fatalf("Name() = %q, want %q", got, VADProviderName)
	}
	if VADProviderName != "silero" {
		t.Fatalf("VADProviderName = %q, want %q", VADProviderName, "silero")
	}
}

func TestStubVADCapabilitiesMatchTheFrozenContract(t *testing.T) {
	caps := NewVADProvider(VADOptions{}).Capabilities()
	if caps.FrameProbability {
		t.Error("FrameProbability = true, want false")
	}
	if !caps.SpeechDetection {
		t.Error("SpeechDetection = false, want true")
	}
	if !caps.NativeSegmentation {
		t.Error("NativeSegmentation = false, want true")
	}
	if caps.ConfigurableExitThreshold {
		t.Error("ConfigurableExitThreshold = true, want false")
	}
	if caps.WindowSamples != VADWindowSamples {
		t.Errorf("WindowSamples = %d, want %d", caps.WindowSamples, VADWindowSamples)
	}
	if caps.WindowSamples != 512 {
		t.Errorf("WindowSamples = %d, want 512", caps.WindowSamples)
	}
	if caps.SampleRate != VADSampleRate {
		t.Errorf("SampleRate = %d, want %d", caps.SampleRate, VADSampleRate)
	}
	if caps.SampleRate != 16000 {
		t.Errorf("SampleRate = %d, want 16000", caps.SampleRate)
	}
}

func TestStubVADLoadIsUnsupported(t *testing.T) {
	specs := []struct {
		name string
		spec speech.ModelSpec
	}{
		{name: "empty spec"},
		{
			name: "known model",
			spec: speech.ModelSpec{ID: SileroVADModelID, Version: "v4", Path: "/nonexistent/silero-vad"},
		},
		{
			name: "unknown model",
			spec: speech.ModelSpec{ID: "ten-vad", Path: "/nonexistent/ten-vad"},
		},
	}
	for _, tc := range specs {
		t.Run(tc.name, func(t *testing.T) {
			model, err := NewVADProvider(VADOptions{}).Load(context.Background(), tc.spec)
			if err == nil {
				t.Fatal("Load returned no error, want an UNSUPPORTED error")
			}
			if model != nil {
				t.Fatalf("Load returned a model %v, want nil", model)
			}
			if !errors.Is(err, speech.ErrUnsupported) {
				t.Fatalf("Load error = %v, want an UNSUPPORTED error", err)
			}
			if got := speech.CodeOf(err); got != speech.CodeUnsupported {
				t.Fatalf("Load error code = %q, want %q", got, speech.CodeUnsupported)
			}
		})
	}
}

// TestStubVADLoadDoesNotTouchTheFileSystem checks that the stub refuses a
// load without looking at the model path: a path that does not exist is
// reported as an unsupported build and not as a missing model.
func TestStubVADLoadDoesNotTouchTheFileSystem(t *testing.T) {
	_, err := NewVADProvider(VADOptions{}).Load(context.Background(), speech.ModelSpec{
		ID:   SileroVADModelID,
		Path: t.TempDir() + "/does-not-exist",
	})
	if got := speech.CodeOf(err); got != speech.CodeUnsupported {
		t.Fatalf("Load error code = %q, want %q: the stub must not read the file system", got, speech.CodeUnsupported)
	}
	if got := speech.CodeOf(err); got == speech.CodeModelNotFound {
		t.Fatal("Load reported a missing model, want an UNSUPPORTED error")
	}
}

func TestStubVADLoadIgnoresACancelledContext(t *testing.T) {
	// The stub has no native work, so the context is not observed: the stub
	// always answers UNSUPPORTED, never CANCELED.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := NewVADProvider(VADOptions{}).Load(ctx, speech.ModelSpec{ID: SileroVADModelID})
	if got := speech.CodeOf(err); got != speech.CodeUnsupported {
		t.Fatalf("Load error code = %q, want %q", got, speech.CodeUnsupported)
	}
}

func TestStubVADNormalisesTheOptions(t *testing.T) {
	p := NewVADProvider(VADOptions{})
	if p.opts.NumThreads != 1 {
		t.Errorf("NumThreads = %d, want 1", p.opts.NumThreads)
	}
	if p.opts.Device != "cpu" {
		t.Errorf("Device = %q, want %q", p.opts.Device, "cpu")
	}
	if p.opts.MaxSegmentSeconds != DefaultVADMaxSegmentSeconds {
		t.Errorf("MaxSegmentSeconds = %d, want %d", p.opts.MaxSegmentSeconds, DefaultVADMaxSegmentSeconds)
	}
	if DefaultVADMaxSegmentSeconds != 30 {
		t.Errorf("DefaultVADMaxSegmentSeconds = %d, want 30", DefaultVADMaxSegmentSeconds)
	}
	if DefaultVADEnterThreshold != 0.5 {
		t.Errorf("DefaultVADEnterThreshold = %v, want 0.5", DefaultVADEnterThreshold)
	}
}
