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

// TestTheMockSwitchBuildsTheMockProviders checks that the mock switch builds
// the mock providers and marks the environment as synthetic.
func TestTheMockSwitchBuildsTheMockProviders(t *testing.T) {
	env, err := newEnvironment(options{Mock: true})
	if err != nil {
		t.Fatalf("newEnvironment: %v", err)
	}
	if env.asrProvider == nil || env.vadProvider == nil {
		t.Fatal("the environment holds no provider")
	}
	if env.asrProvider.Name() != providerMock {
		t.Errorf("the recognition provider is %q, want %q", env.asrProvider.Name(), providerMock)
	}
	if env.vadProvider.Name() != providerMock {
		t.Errorf("the detection provider is %q, want %q", env.vadProvider.Name(), providerMock)
	}
	if !env.synthetic {
		t.Error("the environment is not marked as synthetic")
	}
	if env.asrModelID != mockASRModelID || env.vadModelID != mockVADModelID {
		t.Errorf("the model identifiers are %q and %q, want %q and %q",
			env.asrModelID, env.vadModelID, mockASRModelID, mockVADModelID)
	}
}

// TestTheSyntheticCapabilityIsAdvertised checks that the peer of the handshake
// learns that the worker uses a mock provider.
//
// The capability is the marker of the synthetic output: a transcript of the
// worker must never be taken for a recognition result.
func TestTheSyntheticCapabilityIsAdvertised(t *testing.T) {
	env, err := newEnvironment(options{Mock: true})
	if err != nil {
		t.Fatalf("newEnvironment: %v", err)
	}
	capabilities := env.capabilities()
	found := false
	for _, capability := range capabilities {
		if capability == capabilitySynthetic {
			found = true
		}
	}
	if !found {
		t.Errorf("the capabilities are %v, want them to hold %q", capabilities, capabilitySynthetic)
	}
}

// TestTheSileroProviderIsTheSherpaProvider checks that the worker builds the
// detection provider of the sherpa runtime when the configuration names
// silero.
//
// The provider is the same with and without the "native" build tag: the stub
// of a build without native support exposes the same surface and refuses every
// load with UNSUPPORTED. The worker must not degrade to the mock detector
// either: the segments of a mock detector would pass for real ones.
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

// TestAnUnknownDetectionProviderIsRefused checks that an unknown name of the
// detection is a usage error and never a silent fallback.
func TestAnUnknownDetectionProviderIsRefused(t *testing.T) {
	provider, err := newVADProvider("nope", config.Default())
	if err == nil {
		t.Fatalf("the detection provider %q was accepted, want it to be refused", provider)
	}
	if speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Errorf("the code of the error is %s, want %s", speech.CodeOf(err), speech.CodeInvalidArgument)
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

// TestAnUnknownProviderIsRefused checks that the worker refuses a provider it
// does not know.
func TestAnUnknownProviderIsRefused(t *testing.T) {
	_, err := newEnvironment(options{ASRProvider: "nonsense"})
	if err == nil {
		t.Fatal("the provider was accepted, want it to be refused")
	}
	if speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Errorf("the code of the error is %s, want %s", speech.CodeOf(err), speech.CodeInvalidArgument)
	}
}

// TestTheSherpaProviderIsBuiltWithoutAModel checks that the recognition
// provider of the sherpa runtime is built without loading a model.
//
// The worker loads a model when a session asks for it, so the startup of the
// worker never touches a native library. The redirection of the native output
// happens before that.
func TestTheSherpaProviderIsBuiltWithoutAModel(t *testing.T) {
	asrProvider, err := newASRProvider(providerSherpa, config.Default())
	if err != nil {
		t.Fatalf("newASRProvider: %v", err)
	}
	if asrProvider.Name() != providerSherpa {
		t.Errorf("the recognition provider is %q, want %q", asrProvider.Name(), providerSherpa)
	}
}

// TestTheModelOfTheConfigurationIsChecked checks that the identifier of the
// model of the configuration is not a path.
//
// The identifier comes from the configuration or from the environment of the
// process, so a value that walks out of the store of the models is refused.
func TestTheModelOfTheConfigurationIsChecked(t *testing.T) {
	path := filepath.Join(t.TempDir(), "voxkite.yaml")
	document := "asr:\n  model: ../escape\n"
	if err := os.WriteFile(path, []byte(document), 0o600); err != nil {
		t.Fatalf("cannot write the configuration: %v", err)
	}
	_, err := newEnvironment(options{ConfigPath: path, VADProvider: providerMock})
	if err == nil {
		t.Fatal("the configuration was accepted, want it to be refused")
	}
	if speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Errorf("the code of the error is %s, want %s", speech.CodeOf(err), speech.CodeInvalidArgument)
	}
}

func TestMixedMockProviderUsesMockModel(t *testing.T) {
	for _, tc := range []struct{ asr, vad, want string }{{"mock", "silero", mockASRModelID}, {"sherpa", "mock", mockVADModelID}} {
		catalog, err := filepath.Abs(filepath.Join("..", "..", "models", "catalog.json"))
		if err != nil {
			t.Fatal(err)
		}
		env, err := newEnvironment(options{ASRProvider: tc.asr, VADProvider: tc.vad, CatalogPath: catalog, CacheDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		got := env.asrModelID
		if tc.vad == "mock" {
			got = env.vadModelID
		}
		if got != tc.want {
			t.Fatalf("model = %q, want %q", got, tc.want)
		}
		if _, err := env.resolver().Resolve(context.Background(), tc.want); err != nil {
			t.Fatal(err)
		}
	}
}

func TestResolverTracksSelectedProviders(t *testing.T) {
	native := (&environment{asrProviderName: providerSherpa, vadProviderName: providerSilero}).resolver()
	if _, ok := native.(embedded.CatalogResolver); !ok {
		t.Fatalf("native resolver = %T", native)
	}
	mixed := (&environment{asrProviderName: providerMock, vadProviderName: providerSilero}).resolver()
	r, ok := mixed.(embedded.CatalogStaticResolver)
	if !ok {
		t.Fatalf("mixed resolver = %T", mixed)
	}
	if _, ok := r.Static.Specs[mockVADModelID]; ok {
		t.Fatal("unselected VAD mock registered")
	}
}
