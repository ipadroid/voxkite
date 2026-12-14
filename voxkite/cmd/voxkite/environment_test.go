package main

import (
	"context"
	"github.com/ipadroid/voxkite/runtime/embedded"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/mock"
	"github.com/ipadroid/voxkite/providers/sherpa"
)

// TestTheSileroProviderIsTheSherpaProvider checks that the names that select
// the Silero detection build the provider of the sherpa runtime.
//
// The provider is the same with and without the "native" build tag: the stub
// of a build without native support exposes the same surface and refuses every
// load with UNSUPPORTED, so a binary without the native runtime never pretends
// to detect speech.
func TestTheSileroProviderIsTheSherpaProvider(t *testing.T) {
	for _, name := range []string{providerSilero, providerSherpa, "sherpa-onnx"} {
		provider, err := newVADProvider(name, config.Default())
		if err != nil {
			t.Fatalf("newVADProvider(%q): %v", name, err)
		}
		if provider == nil {
			t.Fatalf("newVADProvider(%q) returned no provider", name)
		}
		if _, ok := provider.(*sherpa.VADProvider); !ok {
			t.Errorf("the detection provider of %q is %T, want *sherpa.VADProvider", name, provider)
		}
		if provider.Name() != sherpa.VADProviderName {
			t.Errorf("the detection provider of %q is named %q, want %q",
				name, provider.Name(), sherpa.VADProviderName)
		}
	}
}

// TestTheMockDetectionProviderIsUnchanged checks that the mock detection
// provider is still the test double of the package.
func TestTheMockDetectionProviderIsUnchanged(t *testing.T) {
	provider, err := newVADProvider(providerMock, config.Default())
	if err != nil {
		t.Fatalf("newVADProvider: %v", err)
	}
	if provider == nil {
		t.Fatal("newVADProvider returned no provider")
	}
	if _, ok := provider.(*mock.VADProvider); !ok {
		t.Errorf("the detection provider is %T, want *mock.VADProvider", provider)
	}
	if provider.Name() != providerMock {
		t.Errorf("the detection provider is named %q, want %q", provider.Name(), providerMock)
	}
}

// TestAnUnknownDetectionProviderIsRefused checks that an unknown name is
// still a usage error and never a silent fallback.
func TestAnUnknownDetectionProviderIsRefused(t *testing.T) {
	provider, err := newVADProvider("nope", config.Default())
	if err == nil {
		t.Fatalf("the detection provider %q was accepted, want it to be refused", provider)
	}
	if speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Errorf("the code of the error is %s, want %s", speech.CodeOf(err), speech.CodeInvalidArgument)
	}
}

// TestTheMockSynthesisProviderIsTheTestDouble checks that the mock synthesis
// provider is the test double of the package.
func TestTheMockSynthesisProviderIsTheTestDouble(t *testing.T) {
	provider, err := newTTSProvider(providerMock, config.Default())
	if err != nil {
		t.Fatalf("newTTSProvider: %v", err)
	}
	if provider == nil {
		t.Fatal("newTTSProvider returned no provider")
	}
	if _, ok := provider.(*mock.TTSProvider); !ok {
		t.Errorf("the synthesis provider is %T, want *mock.TTSProvider", provider)
	}
	if provider.Name() != providerMock {
		t.Errorf("the synthesis provider is named %q, want %q", provider.Name(), providerMock)
	}
	caps := provider.Capabilities()
	if caps.ID != mockTTSModelID {
		t.Errorf("the synthesis model is %q, want %q", caps.ID, mockTTSModelID)
	}
	if caps.Task != "tts" {
		t.Errorf("the task of the synthesis model is %q, want tts", caps.Task)
	}
	if len(caps.SampleRates) != 1 || caps.SampleRates[0] != mockTTSSampleRate {
		t.Errorf("the sample rates are %v, want [%d]", caps.SampleRates, mockTTSSampleRate)
	}
}

// TestTheSherpaSynthesisProviderIsTheSherpaProvider checks that the names
// that select the sherpa runtime build the synthesis provider of sherpa.
//
// The provider is the same with and without the "native" build tag: the
// stub of a build without native support exposes the same surface and
// refuses every load with UNSUPPORTED.
func TestTheSherpaSynthesisProviderIsTheSherpaProvider(t *testing.T) {
	for _, name := range []string{providerSherpa, "sherpa-onnx"} {
		provider, err := newTTSProvider(name, config.Default())
		if err != nil {
			t.Fatalf("newTTSProvider(%q): %v", name, err)
		}
		if provider == nil {
			t.Fatalf("newTTSProvider(%q) returned no provider", name)
		}
		if _, ok := provider.(*sherpa.TTSProvider); !ok {
			t.Errorf("the synthesis provider of %q is %T, want *sherpa.TTSProvider", name, provider)
		}
		if provider.Name() != sherpa.ProviderName {
			t.Errorf("the synthesis provider of %q is named %q, want %q",
				name, provider.Name(), sherpa.ProviderName)
		}
	}
}

// TestAnUnknownSynthesisProviderIsRefused checks that an unknown name is
// still a usage error and never a silent fallback.
func TestAnUnknownSynthesisProviderIsRefused(t *testing.T) {
	provider, err := newTTSProvider("nope", config.Default())
	if err == nil {
		t.Fatalf("the synthesis provider %q was accepted, want it to be refused", provider)
	}
	if speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Errorf("the code of the error is %s, want %s", speech.CodeOf(err), speech.CodeInvalidArgument)
	}
}

// TestTheSynthesisModelComesFromTheConfiguration checks that the
// identifier of the synthesis model is the one of the configuration.
func TestTheSynthesisModelComesFromTheConfiguration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	body := "tts:\n  provider: sherpa\n  model: kokoro-test-model\n"
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatalf("write the configuration: %v", err)
	}
	env, err := newEnvironment(environmentOptions{ConfigPath: path,
		ASRProvider: providerSherpa, VADProvider: providerSilero})
	if err != nil {
		t.Fatalf("newEnvironment: %v", err)
	}
	if env.ttsProviderName != providerSherpa {
		t.Errorf("the synthesis provider is %q, want %q", env.ttsProviderName, providerSherpa)
	}
	if env.ttsModelID != "kokoro-test-model" {
		t.Errorf("the synthesis model is %q, want %q", env.ttsModelID, "kokoro-test-model")
	}
	if env.ttsProvider == nil {
		t.Fatal("the environment holds no synthesis provider")
	}
}

// TestTheSyntheticEnvironmentUsesTheMockSynthesisProvider checks that the
// mock environment speaks with the mock provider, like it recognises and
// detects with the mock ones.
func TestTheSyntheticEnvironmentUsesTheMockSynthesisProvider(t *testing.T) {
	env, err := newEnvironment(environmentOptions{ASRProvider: providerMock, VADProvider: providerMock})
	if err != nil {
		t.Fatalf("newEnvironment: %v", err)
	}
	if !env.synthetic {
		t.Fatal("the environment of the mock providers is not synthetic")
	}
	if env.ttsProviderName != providerMock {
		t.Errorf("the synthesis provider is %q, want %q", env.ttsProviderName, providerMock)
	}
	if env.ttsModelID != mockTTSModelID {
		t.Errorf("the synthesis model is %q, want %q", env.ttsModelID, mockTTSModelID)
	}
	spec, err := env.resolver().Resolve(context.Background(), mockTTSModelID)
	if err != nil {
		t.Fatalf("resolve the mock synthesis model: %v", err)
	}
	if spec.ID != mockTTSModelID {
		t.Errorf("the resolved model is %q, want %q", spec.ID, mockTTSModelID)
	}
}

// TestTheDetectionOptionsComeFromTheConfiguration checks that the options of
// the sherpa detection provider are taken from the VAD section of the
// configuration.
func TestTheDetectionOptionsComeFromTheConfiguration(t *testing.T) {
	cfg := config.Default()
	cfg.VAD.Threads = 3
	cfg.VAD.MaxSegment = config.Duration(45 * time.Second)

	opts := sherpaVADOptions(cfg)
	if opts.NumThreads != 3 {
		t.Errorf("the number of threads is %d, want %d", opts.NumThreads, 3)
	}
	if opts.MaxSegmentSeconds != 45 {
		t.Errorf("the longest segment is %d seconds, want %d", opts.MaxSegmentSeconds, 45)
	}
}

// TestTheLongestSegmentIsRoundedUp checks that a segment that is not a whole
// number of seconds is never shortened.
//
// The option of the provider counts seconds, so the conversion rounds up: the
// limit of the provider is never shorter than the one the configuration asks
// for.
func TestTheLongestSegmentIsRoundedUp(t *testing.T) {
	cases := []struct {
		maxSegment config.Duration
		want       int
	}{
		{maxSegment: config.Duration(30 * time.Second), want: 30},
		{maxSegment: config.Duration(1500 * time.Millisecond), want: 2},
		{maxSegment: config.Duration(250 * time.Millisecond), want: 1},
		{maxSegment: config.Duration(0), want: 0},
	}
	for _, tc := range cases {
		cfg := config.Default()
		cfg.VAD.MaxSegment = tc.maxSegment
		got := sherpaVADOptions(cfg).MaxSegmentSeconds
		if got != tc.want {
			t.Errorf("the longest segment of %s is %d seconds, want %d", tc.maxSegment.Std(), got, tc.want)
		}
	}
}

func TestResolverTracksSelectedProviders(t *testing.T) {
	for _, tc := range []struct {
		asr, vad, tts string
		wantType      string
		missing       string
	}{
		{providerSherpa, providerSilero, providerSherpa, "catalog", mockASRModelID},
		{providerMock, providerSilero, providerSherpa, "mixed", mockVADModelID},
		{providerMock, providerMock, providerSherpa, "mixed", mockTTSModelID},
		{providerMock, providerMock, providerMock, "static", "unknown"},
	} {
		env := &environment{asrProviderName: tc.asr, vadProviderName: tc.vad, ttsProviderName: tc.tts, synthetic: tc.asr == providerMock && tc.vad == providerMock}
		r := env.resolver()
		switch tc.wantType {
		case "catalog":
			if _, ok := r.(embedded.CatalogResolver); !ok {
				t.Fatalf("got %T", r)
			}
		case "mixed":
			if _, ok := r.(embedded.CatalogStaticResolver); !ok {
				t.Fatalf("got %T", r)
			}
		case "static":
			if _, ok := r.(embedded.StaticResolver); !ok {
				t.Fatalf("got %T", r)
			}
		}
		if mixed, ok := r.(embedded.CatalogStaticResolver); ok {
			if _, exists := mixed.Static.Specs[tc.missing]; exists {
				t.Fatalf("unselected mock %s registered", tc.missing)
			}
		}
	}
}
