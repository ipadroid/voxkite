package main

import (
	"bytes"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/pkg/audio"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/mock"
	"github.com/ipadroid/voxkite/providers/sherpa"
)

// writeWAV writes a WAV file that holds one second of silence, one second of
// tone and one second of silence.
func writeWAV(t *testing.T, dir string) string {
	t.Helper()
	const rate = 16000
	const second = 16000
	samples := make([]float32, 0, 3*second)
	for i := 0; i < second; i++ {
		samples = append(samples, 0)
	}
	for i := 0; i < second; i++ {
		samples = append(samples, float32(0.5*math.Sin(2*math.Pi*440*float64(i)/float64(rate))))
	}
	for i := 0; i < second; i++ {
		samples = append(samples, 0)
	}
	path := filepath.Join(dir, "demo.wav")
	file, err := os.Create(path)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	defer file.Close()
	writer, err := audio.NewWAVWriter(file, rate, 1)
	if err != nil {
		t.Fatalf("NewWAVWriter: %v", err)
	}
	if err := writer.WriteFloat32(samples); err != nil {
		t.Fatalf("WriteFloat32: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	return path
}

func TestRunTranscribesTheFile(t *testing.T) {
	dir := t.TempDir()
	path := writeWAV(t, dir)
	var stdout, stderr bytes.Buffer
	if code := run([]string{"--file", path}, &stdout, &stderr); code != exitOK {
		t.Fatalf("exit code = %d, want %d (stderr=%q)", code, exitOK, stderr.String())
	}
	if strings.TrimSpace(stdout.String()) == "" {
		t.Fatal("the example wrote no transcript")
	}
	if !strings.Contains(stderr.String(), "synthetic") {
		t.Errorf("stderr = %q, want it to warn that the transcript is synthetic", stderr.String())
	}
}

func TestRunPrintsTheSegments(t *testing.T) {
	dir := t.TempDir()
	path := writeWAV(t, dir)
	var stdout, stderr bytes.Buffer
	if code := run([]string{"--file", path, "--segments"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("exit code = %d, want %d (stderr=%q)", code, exitOK, stderr.String())
	}
	if !strings.Contains(stdout.String(), "[1]") {
		t.Errorf("stdout = %q, want it to hold the first segment", stdout.String())
	}
}

func TestRunNeedsAFile(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run(nil, &stdout, &stderr); code != exitUsage {
		t.Fatalf("exit code = %d, want %d", code, exitUsage)
	}
}

func TestRunRefusesAnUnknownProvider(t *testing.T) {
	dir := t.TempDir()
	path := writeWAV(t, dir)
	var stdout, stderr bytes.Buffer
	if code := run([]string{"--file", path, "--provider", "nope"}, &stdout, &stderr); code != exitUsage {
		t.Fatalf("exit code = %d, want %d", code, exitUsage)
	}
}

// TestBuildProvidersSelectsTheSherpaDetector checks that the sherpa provider
// of the example builds the detection provider of the sherpa runtime.
//
// The provider is the same with and without the "native" build tag: the stub
// of a build without native support exposes the same surface and refuses every
// load with UNSUPPORTED, so the example never pretends to detect speech.
func TestBuildProvidersSelectsTheSherpaDetector(t *testing.T) {
	_, detector, err := buildProviders("sherpa", config.Default())
	if err != nil {
		t.Fatalf("buildProviders: %v", err)
	}
	if detector == nil {
		t.Fatal("the example built no detection provider")
	}
	if _, ok := detector.(*sherpa.VADProvider); !ok {
		t.Errorf("the detection provider is %T, want *sherpa.VADProvider", detector)
	}
	if detector.Name() != sherpa.VADProviderName {
		t.Errorf("the detection provider is named %q, want %q", detector.Name(), sherpa.VADProviderName)
	}
}

// TestBuildProvidersSelectsTheMockProviders checks that the mock provider of
// the example is still the test double of the package.
func TestBuildProvidersSelectsTheMockProviders(t *testing.T) {
	_, detector, err := buildProviders("mock", config.Default())
	if err != nil {
		t.Fatalf("buildProviders: %v", err)
	}
	if detector == nil {
		t.Fatal("the example built no detection provider")
	}
	if _, ok := detector.(*mock.VADProvider); !ok {
		t.Errorf("the detection provider is %T, want *mock.VADProvider", detector)
	}
	if detector.Name() != "mock" {
		t.Errorf("the detection provider is named %q, want %q", detector.Name(), "mock")
	}
}

// TestBuildProvidersRefusesAnUnknownProvider checks that an unknown name is a
// usage error and never a silent fallback.
func TestBuildProvidersRefusesAnUnknownProvider(t *testing.T) {
	_, _, err := buildProviders("nope", config.Default())
	if err == nil {
		t.Fatal("the provider was accepted, want it to be refused")
	}
	if speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Errorf("the code of the error is %s, want %s", speech.CodeOf(err), speech.CodeInvalidArgument)
	}
}

// TestTheSherpaRunNeverPrintsATranscript checks that the example never
// pretends to have transcribed with the sherpa providers.
//
// The sherpa providers are not test doubles: they need the native runtime and
// the models of the catalog. The run therefore fails, and it must fail
// without printing a transcript.
func TestTheSherpaRunNeverPrintsATranscript(t *testing.T) {
	dir := t.TempDir()
	path := writeWAV(t, dir)
	var stdout, stderr bytes.Buffer
	code := run([]string{"--file", path, "--provider", "sherpa",
		"--catalog", filepath.Join(dir, "catalog.json"),
		"--model-cache", filepath.Join(dir, "cache")}, &stdout, &stderr)
	if code == exitOK {
		t.Fatalf("the example transcribed the file with the sherpa providers, want it to fail (stderr=%q)", stderr.String())
	}
	if strings.TrimSpace(stdout.String()) != "" {
		t.Errorf("stdout = %q, want it to stay empty", stdout.String())
	}
}
