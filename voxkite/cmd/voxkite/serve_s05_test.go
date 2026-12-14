package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestServeRejectsImplicitMockFromConfig(t *testing.T) {
	for _, section := range []string{"asr", "vad", "tts"} {
		t.Run(section, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte(section+":\n  provider: mock\n"), 0600); err != nil {
				t.Fatal(err)
			}
			_, err := newServeRuntime(serveRuntimeOptions{Mode: "embedded", Environment: environmentOptions{ConfigPath: path, CacheDir: t.TempDir()}})
			if speech.CodeOf(err) != speech.CodeInvalidArgument || !strings.Contains(err.Error(), "mock provider must be explicitly selected") {
				t.Fatalf("implicit %s mock: got %v", section, err)
			}
		})
	}
}
