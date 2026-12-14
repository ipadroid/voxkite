package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// TestTheCommandLineIsParsed checks that the flags of the worker reach the
// options.
func TestTheCommandLineIsParsed(t *testing.T) {
	var stderr bytes.Buffer
	opts, err := parseOptions([]string{
		"--mock",
		"--config", "/tmp/voxkite.yaml",
		"--catalog", "/tmp/catalog.json",
		"--model-cache", "/tmp/models",
		"--asr-provider", "mock",
		"--vad-provider", "mock",
		"--model", "mock-asr",
		"--vad-model", "mock-vad",
	}, &stderr)
	if err != nil {
		t.Fatalf("parseOptions: %v: %s", err, stderr.String())
	}
	if !opts.Mock {
		t.Error("the mock switch was not parsed")
	}
	if opts.ConfigPath != "/tmp/voxkite.yaml" {
		t.Errorf("the configuration path is %q, want /tmp/voxkite.yaml", opts.ConfigPath)
	}
	if opts.CatalogPath != "/tmp/catalog.json" {
		t.Errorf("the catalog path is %q, want /tmp/catalog.json", opts.CatalogPath)
	}
	if opts.CacheDir != "/tmp/models" {
		t.Errorf("the model cache is %q, want /tmp/models", opts.CacheDir)
	}
	if opts.ASRProvider != "mock" || opts.VADProvider != "mock" {
		t.Errorf("the providers are %q and %q, want mock and mock", opts.ASRProvider, opts.VADProvider)
	}
	if opts.ModelID != "mock-asr" || opts.VADModelID != "mock-vad" {
		t.Errorf("the model identifiers are %q and %q, want mock-asr and mock-vad", opts.ModelID, opts.VADModelID)
	}
}

// TestTheVersionAndTheUsageAreNotOptions checks that the two command lines
// that do not serve a connection are reported apart.
func TestTheVersionAndTheUsageAreNotOptions(t *testing.T) {
	var stderr bytes.Buffer
	if _, err := parseOptions([]string{"--version"}, &stderr); err != errVersionRequested {
		t.Errorf("the error of --version is %v, want %v", err, errVersionRequested)
	}
	if _, err := parseOptions([]string{"--help"}, &stderr); err != errHelpRequested {
		t.Errorf("the error of --help is %v, want %v", err, errHelpRequested)
	}
}

// TestTheMockSwitchAndAProviderContradictEachOther checks that the worker
// refuses a command line that asks for the mock providers and for a real
// provider at the same time.
func TestTheMockSwitchAndAProviderContradictEachOther(t *testing.T) {
	var stderr bytes.Buffer
	_, err := parseOptions([]string{"--mock", "--asr-provider", "sherpa"}, &stderr)
	if err == nil {
		t.Fatal("the command line was accepted, want it to be refused")
	}
	if speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Errorf("the code of the error is %s, want %s", speech.CodeOf(err), speech.CodeInvalidArgument)
	}
}

// TestAPathThatWalksOutIsRefused checks that the worker refuses a path that
// escapes the directory the operator named.
//
// The paths come from the configuration or from the environment of the
// process, so a value that walks out of its directory must never be read.
func TestAPathThatWalksOutIsRefused(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{name: "the catalog", args: []string{"--catalog", "../models/catalog.json"}},
		{name: "the model cache", args: []string{"--model-cache", "/tmp/models/../../etc"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var stderr bytes.Buffer
			_, err := parseOptions(test.args, &stderr)
			if err == nil {
				t.Fatalf("the path %q was accepted, want it to be refused", test.args[1])
			}
			if speech.CodeOf(err) != speech.CodeInvalidArgument {
				t.Errorf("the code of the error is %s, want %s", speech.CodeOf(err), speech.CodeInvalidArgument)
			}
		})
	}
}

// TestAModelIdentifierThatIsNoNameIsRefused checks that the worker refuses an
// identifier of a model that is not a single name.
func TestAModelIdentifierThatIsNoNameIsRefused(t *testing.T) {
	tests := []struct {
		flag  string
		value string
	}{
		{flag: "--model", value: "../escape"},
		{flag: "--model", value: "a/b"},
		{flag: "--vad-model", value: ".."},
	}
	for _, test := range tests {
		var stderr bytes.Buffer
		_, err := parseOptions([]string{test.flag, test.value}, &stderr)
		if err == nil {
			t.Fatalf("the identifier %q of %s was accepted, want it to be refused", test.value, test.flag)
		}
		if speech.CodeOf(err) != speech.CodeInvalidArgument {
			t.Errorf("the code of the error is %s, want %s", speech.CodeOf(err), speech.CodeInvalidArgument)
		}
	}
}

// TestTheConfigurationOfAMockProviderNeedsTheSwitch checks that a
// configuration that names a mock provider is refused without the mock
// switch.
//
// The mock providers are test doubles: their output is not a recognition
// result, so it must never be used silently.
func TestTheConfigurationOfAMockProviderNeedsTheSwitch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "voxkite.yaml")
	document := "asr:\n  provider: mock\nvad:\n  provider: mock\n"
	if err := os.WriteFile(path, []byte(document), 0o600); err != nil {
		t.Fatalf("cannot write the configuration: %v", err)
	}

	var stderr bytes.Buffer
	_, err := parseOptions([]string{"--config", path}, &stderr)
	if err != nil {
		t.Fatalf("parseOptions: %v", err)
	}
	_, err = newEnvironment(options{ConfigPath: path})
	if err == nil {
		t.Fatal("the configuration was accepted, want it to be refused")
	}
	if speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Errorf("the code of the error is %s, want %s", speech.CodeOf(err), speech.CodeInvalidArgument)
	}
	if !strings.Contains(err.Error(), "mock switch") {
		t.Errorf("the error is %q, want it to name the missing switch", err.Error())
	}
}
