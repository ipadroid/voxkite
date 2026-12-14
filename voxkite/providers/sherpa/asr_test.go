//go:build !native

package sherpa

// This file covers the stub of the sherpa provider, the one that is compiled
// without the "native" build tag. The tests of the native adapter live in
// asr_native_test.go.

import (
	"context"
	"errors"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestStubProviderName(t *testing.T) {
	if got := NewProvider(Options{}).Name(); got != ProviderName {
		t.Fatalf("Name() = %q, want %q", got, ProviderName)
	}
}

func TestStubCapabilitiesMatchTheFrozenContract(t *testing.T) {
	caps := NewProvider(Options{}).Capabilities()
	if caps.ID != SenseVoiceModelID {
		t.Errorf("ID = %q, want %q", caps.ID, SenseVoiceModelID)
	}
	if caps.Task != "asr" {
		t.Errorf("Task = %q, want %q", caps.Task, "asr")
	}
	if caps.Streaming != speech.StreamingOffline {
		t.Errorf("Streaming = %q, want %q", caps.Streaming, speech.StreamingOffline)
	}
	if !caps.ITN {
		t.Error("ITN = false, want true")
	}
	if caps.ContextPrompt {
		t.Error("ContextPrompt = true, want false")
	}
	if caps.Timestamps != speech.TimestampsNone {
		t.Errorf("Timestamps = %q, want %q", caps.Timestamps, speech.TimestampsNone)
	}
	if caps.Translation {
		t.Error("Translation = true, want false")
	}
	if len(caps.SampleRates) != 1 || caps.SampleRates[0] != ModelSampleRate {
		t.Errorf("SampleRates = %v, want [%d]", caps.SampleRates, ModelSampleRate)
	}
	if len(caps.Devices) != 1 || caps.Devices[0] != "cpu" {
		t.Errorf("Devices = %v, want [cpu]", caps.Devices)
	}
	if len(caps.Languages) != len(SenseVoiceLanguages) {
		t.Fatalf("Languages = %v, want %v", caps.Languages, SenseVoiceLanguages)
	}
	for i, want := range SenseVoiceLanguages {
		if caps.Languages[i] != want {
			t.Fatalf("Languages = %v, want %v", caps.Languages, SenseVoiceLanguages)
		}
	}
}

func TestStubCapabilitiesAreIndependentOfTheProvider(t *testing.T) {
	first := NewProvider(Options{}).Capabilities()
	first.Languages[0] = "mutated"
	second := NewProvider(Options{}).Capabilities()
	if second.Languages[0] != "auto" {
		t.Fatalf("Languages[0] = %q, want %q: the capability report must not be shared", second.Languages[0], "auto")
	}
}

func TestStubLoadIsUnsupported(t *testing.T) {
	specs := []struct {
		name string
		spec speech.ModelSpec
	}{
		{name: "empty spec"},
		{
			name: "known model",
			spec: speech.ModelSpec{ID: SenseVoiceModelID, Version: "2024-07-17", Path: "/nonexistent/sensevoice-int8"},
		},
		{
			name: "unknown model",
			spec: speech.ModelSpec{ID: "paraformer", Path: "/nonexistent/paraformer"},
		},
	}
	for _, tc := range specs {
		t.Run(tc.name, func(t *testing.T) {
			model, err := NewProvider(Options{}).Load(context.Background(), tc.spec)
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

func TestStubNormalisesTheOptions(t *testing.T) {
	p := NewProvider(Options{})
	if p.opts.NumThreads != 1 {
		t.Errorf("NumThreads = %d, want 1", p.opts.NumThreads)
	}
	if p.opts.Language != "auto" {
		t.Errorf("Language = %q, want %q", p.opts.Language, "auto")
	}
	if p.opts.Device != "cpu" {
		t.Errorf("Device = %q, want %q", p.opts.Device, "cpu")
	}
	if p.opts.MaxSegmentSeconds != DefaultMaxSegmentSeconds {
		t.Errorf("MaxSegmentSeconds = %d, want %d", p.opts.MaxSegmentSeconds, DefaultMaxSegmentSeconds)
	}
}

func TestStubLoadIgnoresACancelledContext(t *testing.T) {
	// The stub has no native work, so the context is not observed: the stub
	// always answers UNSUPPORTED, never CANCELED.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := NewProvider(Options{}).Load(ctx, speech.ModelSpec{ID: SenseVoiceModelID})
	if got := speech.CodeOf(err); got != speech.CodeUnsupported {
		t.Fatalf("Load error code = %q, want %q", got, speech.CodeUnsupported)
	}
}
