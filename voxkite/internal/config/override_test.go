package config

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestSetOverridesValues(t *testing.T) {
	cfg := Default()

	if err := cfg.Set("server.port", "19090"); err != nil {
		t.Fatalf("Set(server.port) returned error: %v", err)
	}
	if cfg.Server.Port != 19090 {
		t.Fatalf("server.port = %d, want 19090", cfg.Server.Port)
	}

	if err := cfg.Set("privacy.telemetry", "true"); err != nil {
		t.Fatalf("Set(privacy.telemetry) returned error: %v", err)
	}
	if !cfg.Privacy.Telemetry {
		t.Fatal("privacy.telemetry = false, want true")
	}

	if err := cfg.Set("runtime.handshake_timeout", "12s"); err != nil {
		t.Fatalf("Set(runtime.handshake_timeout) returned error: %v", err)
	}
	if cfg.Runtime.HandshakeTimeout.Std() != 12*time.Second {
		t.Fatalf("runtime.handshake_timeout = %v, want 12s", cfg.Runtime.HandshakeTimeout.Std())
	}

	if err := cfg.Set("resources.provider_copy_factor", "1.5"); err != nil {
		t.Fatalf("Set(resources.provider_copy_factor) returned error: %v", err)
	}
	if cfg.Resources.ProviderCopyFactor != 1.5 {
		t.Fatalf("resources.provider_copy_factor = %v, want 1.5", cfg.Resources.ProviderCopyFactor)
	}

	if err := cfg.Set("runtime.mode", "embedded"); err != nil {
		t.Fatalf("Set(runtime.mode) returned error: %v", err)
	}
	if cfg.Runtime.Mode != "embedded" {
		t.Fatalf("runtime.mode = %q, want embedded", cfg.Runtime.Mode)
	}

	if err := cfg.Set("text.vocabulary", "voxkite,测试,hello"); err != nil {
		t.Fatalf("Set(text.vocabulary) returned error: %v", err)
	}
	want := []string{"voxkite", "测试", "hello"}
	if !reflect.DeepEqual(cfg.Text.Vocabulary, want) {
		t.Fatalf("text.vocabulary = %#v, want %#v", cfg.Text.Vocabulary, want)
	}
}

func TestSetEmptyStringClearsList(t *testing.T) {
	cfg := Default()
	cfg.Text.Vocabulary = []string{"a", "b"}
	if err := cfg.Set("text.vocabulary", ""); err != nil {
		t.Fatalf("Set(text.vocabulary) returned error: %v", err)
	}
	if len(cfg.Text.Vocabulary) != 0 {
		t.Fatalf("text.vocabulary = %#v, want empty", cfg.Text.Vocabulary)
	}
}

func TestSetNestedSectionKey(t *testing.T) {
	cfg := Default()
	if err := cfg.Set("timeouts.queue_wait.base", "7s"); err != nil {
		t.Fatalf("Set(timeouts.queue_wait.base) returned error: %v", err)
	}
	if cfg.Timeouts.QueueWait.Base.Std() != 7*time.Second {
		t.Fatalf("timeouts.queue_wait.base = %v, want 7s", cfg.Timeouts.QueueWait.Base.Std())
	}
}

func TestSetRejectsUnknownKey(t *testing.T) {
	cfg := Default()
	err := cfg.Set("server.bogus", "1")
	if err == nil {
		t.Fatal("Set succeeded, want error")
	}
	if code := speech.CodeOf(err); code != speech.CodeInvalidArgument {
		t.Fatalf("code = %v, want %v", code, speech.CodeInvalidArgument)
	}
	if !strings.Contains(err.Error(), "server.bogus") {
		t.Fatalf("error %q does not mention server.bogus", err.Error())
	}
}

func TestSetRejectsInvalidValues(t *testing.T) {
	cases := []struct {
		key   string
		value string
	}{
		{"server.port", "not-a-number"},
		{"privacy.telemetry", "maybe"},
		{"runtime.handshake_timeout", "12"},
		{"runtime.handshake_timeout", "-3s"},
		{"resources.provider_copy_factor", "abc"},
	}
	for _, tc := range cases {
		cfg := Default()
		err := cfg.Set(tc.key, tc.value)
		if err == nil {
			t.Fatalf("Set(%q, %q) succeeded, want error", tc.key, tc.value)
		}
		if code := speech.CodeOf(err); code != speech.CodeInvalidArgument {
			t.Fatalf("Set(%q, %q) code = %v, want %v", tc.key, tc.value, code, speech.CodeInvalidArgument)
		}
	}
}

func TestSetDoesNotValidate(t *testing.T) {
	cfg := Default()
	// runtime.mode = "bogus" is invalid but Set must not run the validator.
	if err := cfg.Set("runtime.mode", "bogus"); err != nil {
		t.Fatalf("Set returned error: %v", err)
	}
	if cfg.Runtime.Mode != "bogus" {
		t.Fatalf("runtime.mode = %q, want bogus", cfg.Runtime.Mode)
	}
}

func TestSetDoesNotMutateDefaults(t *testing.T) {
	before := Default()
	cfg := Default()
	if err := cfg.Set("server.port", "1"); err != nil {
		t.Fatalf("Set returned error: %v", err)
	}
	if err := cfg.Set("text.vocabulary", "x"); err != nil {
		t.Fatalf("Set returned error: %v", err)
	}
	after := Default()
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("Default() changed: %#v -> %#v", before, after)
	}
	if cfg.Server.Port == after.Server.Port {
		t.Fatal("Set did not change the copy")
	}
}
