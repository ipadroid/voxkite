package config

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// ecoYAMLPath points at the authoritative sample configuration. The path is
// relative to the package directory so that the test does not depend on the
// working directory of the test binary.
const ecoYAMLPath = "../../configs/eco.yaml"

func TestDefaultMatchesEcoYAML(t *testing.T) {
	def := Default()
	if err := def.Validate(); err != nil {
		t.Fatalf("Default() failed validation: %v", err)
	}
	parsed, err := Load(ecoYAMLPath)
	if err != nil {
		t.Fatalf("Load(%s) returned error: %v", ecoYAMLPath, err)
	}
	if !reflect.DeepEqual(def, parsed) {
		t.Fatalf("Default() and %s differ:\ndefault: %#v\nparsed:  %#v", ecoYAMLPath, def, parsed)
	}
}

// TestDefaultModelIdleTimeout pins the factory default of
// resources.model_idle_timeout to 30 minutes. The previous 180s default was
// shorter than every idle benchmark window, so the model was unloaded in the
// middle of a measurement (see evidence/G00B-2J.md).
func TestDefaultModelIdleTimeout(t *testing.T) {
	const want = 30 * time.Minute
	if got := Default().Resources.ModelIdleTimeout.Std(); got != want {
		t.Fatalf("Default().Resources.ModelIdleTimeout = %v, want %v", got, want)
	}
	parsed, err := Load(ecoYAMLPath)
	if err != nil {
		t.Fatalf("Load(%s) returned error: %v", ecoYAMLPath, err)
	}
	if got := parsed.Resources.ModelIdleTimeout.Std(); got != want {
		t.Fatalf("%s resources.model_idle_timeout = %v, want %v", ecoYAMLPath, got, want)
	}
}

func TestParseEmptyFileEqualsDefault(t *testing.T) {
	for _, in := range []string{"", "\n", "# only a comment\n", "---\n"} {
		got, err := Parse(strings.NewReader(in))
		if err != nil {
			t.Fatalf("Parse(%q) returned error: %v", in, err)
		}
		if !reflect.DeepEqual(got, Default()) {
			t.Fatalf("Parse(%q) = %#v, want Default()", in, got)
		}
	}
}

func TestParseKeepsDefaultsForOmittedKeys(t *testing.T) {
	in := "runtime:\n  mode: embedded\nserver:\n  port: 9999\n"
	got, err := Parse(strings.NewReader(in))
	if err != nil {
		t.Fatalf("Parse returned error: %v", err)
	}
	if got.Runtime.Mode != "embedded" {
		t.Fatalf("runtime.mode = %q, want embedded", got.Runtime.Mode)
	}
	if got.Server.Port != 9999 {
		t.Fatalf("server.port = %d, want 9999", got.Server.Port)
	}
	def := Default()
	if got.Runtime.Transport != def.Runtime.Transport {
		t.Fatalf("runtime.transport = %q, want default %q", got.Runtime.Transport, def.Runtime.Transport)
	}
	if got.Server.Auth != def.Server.Auth {
		t.Fatalf("server.auth = %q, want default %q", got.Server.Auth, def.Server.Auth)
	}
	if got.Resources.MaxSessions != def.Resources.MaxSessions {
		t.Fatalf("resources.max_sessions = %d, want default %d", got.Resources.MaxSessions, def.Resources.MaxSessions)
	}
}

func TestParseRejectsUnknownKeys(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"top level", "bogus: 1\n", "bogus"},
		{"nested", "runtime:\n  bogus: 1\n", "runtime.bogus"},
		{"deeply nested", "timeouts:\n  queue_wait:\n    bogus: 1s\n", "timeouts.queue_wait.bogus"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse(strings.NewReader(tc.in))
			if err == nil {
				t.Fatal("Parse succeeded, want error")
			}
			if code := speech.CodeOf(err); code != speech.CodeInvalidArgument {
				t.Fatalf("code = %v, want %v", code, speech.CodeInvalidArgument)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not mention key %q", err.Error(), tc.want)
			}
		})
	}
}

func TestParseRejectsInvalidYAML(t *testing.T) {
	_, err := Parse(strings.NewReader("runtime:\n  mode: [unterminated\n"))
	if err == nil {
		t.Fatal("Parse succeeded, want error")
	}
	if code := speech.CodeOf(err); code != speech.CodeInvalidArgument {
		t.Fatalf("code = %v, want %v", code, speech.CodeInvalidArgument)
	}
}

func TestParseRejectsInvalidValues(t *testing.T) {
	_, err := Parse(strings.NewReader("server:\n  port: not-a-number\n"))
	if err == nil {
		t.Fatal("Parse succeeded, want error")
	}
	if code := speech.CodeOf(err); code != speech.CodeInvalidArgument {
		t.Fatalf("code = %v, want %v", code, speech.CodeInvalidArgument)
	}
}

func TestConfigRoundTrip(t *testing.T) {
	original := Default()
	out, err := yaml.Marshal(original)
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	back, err := Parse(bytes.NewReader(out))
	if err != nil {
		t.Fatalf("parse marshalled config: %v", err)
	}
	if !reflect.DeepEqual(original, back) {
		t.Fatalf("round trip changed config:\noriginal: %#v\nback:     %#v", original, back)
	}
}

func TestLoad(t *testing.T) {
	t.Run("missing file", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "does-not-exist.yaml")
		_, err := Load(missing)
		if err == nil {
			t.Fatal("Load succeeded, want error")
		}
		if code := speech.CodeOf(err); code != speech.CodeInvalidArgument {
			t.Fatalf("code = %v, want %v", code, speech.CodeInvalidArgument)
		}
	})

	t.Run("invalid yaml", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "broken.yaml")
		if err := os.WriteFile(path, []byte("runtime:\n  mode: [unterminated\n"), 0o600); err != nil {
			t.Fatalf("write file: %v", err)
		}
		_, err := Load(path)
		if err == nil {
			t.Fatal("Load succeeded, want error")
		}
		if code := speech.CodeOf(err); code != speech.CodeInvalidArgument {
			t.Fatalf("code = %v, want %v", code, speech.CodeInvalidArgument)
		}
	})

	t.Run("valid file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(path, []byte("runtime:\n  mode: embedded\n"), 0o600); err != nil {
			t.Fatalf("write file: %v", err)
		}
		got, err := Load(path)
		if err != nil {
			t.Fatalf("Load returned error: %v", err)
		}
		if got.Runtime.Mode != "embedded" {
			t.Fatalf("runtime.mode = %q, want embedded", got.Runtime.Mode)
		}
	})
}
