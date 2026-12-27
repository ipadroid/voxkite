package config

import (
	"strings"
	"testing"
	"time"
)

// cleanupConfig returns an enabled cleanup configuration with valid values.
func cleanupConfig() TextCleanupConfig {
	return TextCleanupConfig{
		Enabled:     true,
		Provider:    "llamacpp",
		Endpoint:    "http://127.0.0.1:8088",
		Timeout:     Duration(3 * time.Second),
		Threads:     4,
		CtxSize:     2048,
		AllowCloud:  false,
		Model:       "qwen3-0.6b-q4-k-m",
		IdleUnload:  Duration(300 * time.Second),
		Temperature: 0.1,
		APIKeyEnv:   "",
	}
}

func TestDefaultCarriesTheFrozenCleanupKeys(t *testing.T) {
	cleanup := Default().Text.Cleanup
	if cleanup.Provider != CleanupProviderLlamacpp {
		t.Errorf("provider = %q, want %q", cleanup.Provider, CleanupProviderLlamacpp)
	}
	if cleanup.Endpoint != "" {
		t.Errorf("endpoint = %q, want an empty string (the managed mode)", cleanup.Endpoint)
	}
	if cleanup.AllowLocalEndpoint {
		t.Error("allow_local_endpoint = true, want false")
	}
	if len(cleanup.AllowedHosts) != 0 {
		t.Errorf("allowed_hosts = %v, want an empty list", cleanup.AllowedHosts)
	}
	if len(cleanup.AllowedPorts) != 0 {
		t.Errorf("allowed_ports = %v, want an empty list", cleanup.AllowedPorts)
	}
	if cleanup.Model != "qwen3-0.6b-q4-k-m" {
		t.Errorf("model = %q, want %q", cleanup.Model, "qwen3-0.6b-q4-k-m")
	}
	if cleanup.IdleUnload.Std() != 300*time.Second {
		t.Errorf("idle_unload = %v, want 300s", cleanup.IdleUnload.Std())
	}
	if cleanup.Temperature != 0.1 {
		t.Errorf("temperature = %v, want 0.1", cleanup.Temperature)
	}
	if cleanup.APIKeyEnv != "" {
		t.Errorf("api_key_env = %q, want an empty string", cleanup.APIKeyEnv)
	}
}

func TestTheDefaultCleanupSelectsTheManagedMode(t *testing.T) {
	cfg := Default()
	cfg.Text.Cleanup.Enabled = true
	if cfg.Text.Cleanup.Endpoint != "" {
		t.Fatalf("the default endpoint is %q, want an empty string", cfg.Text.Cleanup.Endpoint)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("the default cleanup configuration is invalid: %v", err)
	}
}

func TestDefaultCleanupStaysValid(t *testing.T) {
	cfg := Default()
	cfg.Text.Cleanup.Enabled = true
	if err := cfg.Validate(); err != nil {
		t.Fatalf("the default cleanup configuration is invalid: %v", err)
	}
}

func TestValidateRejectsTheInvalidCleanupValues(t *testing.T) {
	cases := []struct {
		name   string
		key    string
		mutate func(*TextCleanupConfig)
	}{
		{"provider", "text.cleanup.provider", func(c *TextCleanupConfig) { c.Provider = "unknown" }},
		{"empty provider", "text.cleanup.provider", func(c *TextCleanupConfig) { c.Provider = "" }},
		{"model", "text.cleanup.model", func(c *TextCleanupConfig) { c.Model = "" }},
		{"threads", "text.cleanup.threads", func(c *TextCleanupConfig) { c.Threads = 0 }},
		{"ctx size", "text.cleanup.ctx_size", func(c *TextCleanupConfig) { c.CtxSize = 0 }},
		{"idle unload", "text.cleanup.idle_unload", func(c *TextCleanupConfig) { c.IdleUnload = 0 }},
		{"temperature low", "text.cleanup.temperature", func(c *TextCleanupConfig) { c.Temperature = -0.1 }},
		{"temperature high", "text.cleanup.temperature", func(c *TextCleanupConfig) { c.Temperature = 2.5 }},
		{"endpoint", "text.cleanup.endpoint", func(c *TextCleanupConfig) { c.Endpoint = "http://example.com" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Default()
			cfg.Text.Cleanup = cleanupConfig()
			tc.mutate(&cfg.Text.Cleanup)
			err := cfg.Validate()
			if err == nil {
				t.Fatal("Validate succeeded, want an error")
			}
			want := "config: " + tc.key + ": "
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("error %q does not contain %q", err.Error(), want)
			}
		})
	}
}

func TestValidateAcceptsTheLoopbackEndpoints(t *testing.T) {
	for _, endpoint := range []string{
		"http://127.0.0.1:8088",
		"http://localhost:8088",
		"https://127.0.0.1:8443",
		"http://[::1]:8088",
	} {
		cfg := Default()
		cfg.Text.Cleanup = cleanupConfig()
		cfg.Text.Cleanup.Endpoint = endpoint
		if err := cfg.Validate(); err != nil {
			t.Errorf("the endpoint %q was refused: %v", endpoint, err)
		}
	}
}

func TestValidateAcceptsARemoteEndpointWithAllowCloud(t *testing.T) {
	cfg := Default()
	cfg.Text.Cleanup = cleanupConfig()
	cfg.Text.Cleanup.Endpoint = "https://api.example.com"
	cfg.Text.Cleanup.AllowCloud = true
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

func TestValidateAcceptsAnEmptyEndpointForTheManagedMode(t *testing.T) {
	cfg := Default()
	cfg.Text.Cleanup = cleanupConfig()
	cfg.Text.Cleanup.Endpoint = ""
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

func TestValidateIgnoresTheCleanupValuesWhileItIsDisabled(t *testing.T) {
	cfg := Default()
	cfg.Text.Cleanup = cleanupConfig()
	cfg.Text.Cleanup.Enabled = false
	cfg.Text.Cleanup.Provider = "openai"
	cfg.Text.Cleanup.Model = ""
	cfg.Text.Cleanup.Threads = 0
	cfg.Text.Cleanup.Endpoint = "https://api.example.com"
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

// remoteCleanupConfig returns an enabled cleanup configuration that names
// a remote provider.
func remoteCleanupConfig(provider string) TextCleanupConfig {
	cleanup := cleanupConfig()
	cleanup.Provider = provider
	cleanup.Endpoint = "https://cleanup.example.com/v1"
	cleanup.AllowCloud = true
	return cleanup
}

func TestValidateAcceptsTheRemoteCleanupProviders(t *testing.T) {
	cases := []struct {
		provider string
		hosts    []string
	}{
		{CleanupProviderOpenAI, nil},
		{CleanupProviderAgent, []string{"cleanup.example.com"}},
	}
	for _, tc := range cases {
		t.Run(tc.provider, func(t *testing.T) {
			cfg := Default()
			cfg.Text.Cleanup = remoteCleanupConfig(tc.provider)
			cfg.Text.Cleanup.AllowedHosts = tc.hosts
			if err := cfg.Validate(); err != nil {
				t.Fatalf("Validate: %v", err)
			}
		})
	}
}

func TestValidateRejectsTheInvalidRemoteCleanupValues(t *testing.T) {
	cases := []struct {
		name   string
		key    string
		mutate func(*TextCleanupConfig)
	}{
		{"empty endpoint", "text.cleanup.endpoint", func(c *TextCleanupConfig) { c.Endpoint = "" }},
		{"empty model", "text.cleanup.model", func(c *TextCleanupConfig) { c.Model = "" }},
		{"empty allowed hosts", "text.cleanup.allowed_hosts", func(c *TextCleanupConfig) { c.AllowedHosts = nil }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Default()
			cfg.Text.Cleanup = remoteCleanupConfig(CleanupProviderAgent)
			cfg.Text.Cleanup.AllowedHosts = []string{"cleanup.example.com"}
			tc.mutate(&cfg.Text.Cleanup)
			err := cfg.Validate()
			if err == nil {
				t.Fatal("Validate succeeded, want an error")
			}
			want := "config: " + tc.key + ": "
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("error %q does not contain %q", err.Error(), want)
			}
		})
	}
}

func TestParseReadsTheFrozenCleanupKeys(t *testing.T) {
	in := "text:\n  cleanup:\n    enabled: true\n    model: qwen3-0.6b-q4-k-m\n" +
		"    idle_unload: 600s\n    temperature: 0.2\n    api_key_env: VOXKITE_KEY\n"
	got, err := Parse(strings.NewReader(in))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	cleanup := got.Text.Cleanup
	if !cleanup.Enabled {
		t.Error("the cleanup is not enabled")
	}
	if cleanup.IdleUnload.Std() != 600*time.Second {
		t.Errorf("idle_unload = %v, want 600s", cleanup.IdleUnload.Std())
	}
	if cleanup.Temperature != 0.2 {
		t.Errorf("temperature = %v, want 0.2", cleanup.Temperature)
	}
	if cleanup.APIKeyEnv != "VOXKITE_KEY" {
		t.Errorf("api_key_env = %q, want VOXKITE_KEY", cleanup.APIKeyEnv)
	}
}

func TestParseReadsTheRemoteCleanupKeys(t *testing.T) {
	in := "text:\n  cleanup:\n    enabled: true\n    provider: agent\n" +
		"    endpoint: https://agent.example.com/v1\n    model: remote-model\n" +
		"    allow_cloud: true\n    allow_local_endpoint: true\n" +
		"    allowed_hosts: [agent.example.com]\n    allowed_ports: [8443]\n" +
		"    api_key_env: VOXKITE_AGENT_KEY\n"
	got, err := Parse(strings.NewReader(in))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	cleanup := got.Text.Cleanup
	if cleanup.Provider != CleanupProviderAgent {
		t.Errorf("provider = %q, want %q", cleanup.Provider, CleanupProviderAgent)
	}
	if !cleanup.AllowCloud {
		t.Error("allow_cloud = false, want true")
	}
	if !cleanup.AllowLocalEndpoint {
		t.Error("allow_local_endpoint = false, want true")
	}
	if len(cleanup.AllowedHosts) != 1 || cleanup.AllowedHosts[0] != "agent.example.com" {
		t.Errorf("allowed_hosts = %v, want [agent.example.com]", cleanup.AllowedHosts)
	}
	if len(cleanup.AllowedPorts) != 1 || cleanup.AllowedPorts[0] != 8443 {
		t.Errorf("allowed_ports = %v, want [8443]", cleanup.AllowedPorts)
	}
	if cleanup.APIKeyEnv != "VOXKITE_AGENT_KEY" {
		t.Errorf("api_key_env = %q, want VOXKITE_AGENT_KEY", cleanup.APIKeyEnv)
	}
}

func TestParseRejectsAnUnknownCleanupKey(t *testing.T) {
	_, err := Parse(strings.NewReader("text:\n  cleanup:\n    api_key: secret\n"))
	if err == nil {
		t.Fatal("Parse succeeded, want an error")
	}
	if !strings.Contains(err.Error(), "text.cleanup.api_key") {
		t.Errorf("error %q does not name the offending key", err.Error())
	}
}

func TestCleanupProtectionValidationAndYAMLCompatibility(t *testing.T) {
	for _, valid := range []string{"", "strict", "balanced", "off"} {
		cfg := Default()
		cfg.Text.Cleanup = cleanupConfig()
		cfg.Text.Cleanup.Protection = valid
		if err := cfg.Validate(); err != nil {
			t.Errorf("Protection=%q was rejected: %v", valid, err)
		}
	}

	for _, invalid := range []string{"relaxed", "disabled", "STRICT", "BALANCED", "OFF", "none"} {
		cfg := Default()
		cfg.Text.Cleanup = cleanupConfig()
		cfg.Text.Cleanup.Protection = invalid
		err := cfg.Validate()
		if err == nil {
			t.Errorf("Protection=%q succeeded, want error", invalid)
			continue
		}
		if !strings.Contains(err.Error(), "config: text.cleanup.protection: ") {
			t.Errorf("Protection=%q error = %q, want prefix %q", invalid, err.Error(), "config: text.cleanup.protection: ")
		}
		if gotCount := strings.Count(err.Error(), "config: text.cleanup.protection: "); gotCount != 1 {
			t.Errorf("Protection=%q reported %d times, want 1 (%q)", invalid, gotCount, err.Error())
		}
	}

	// 旧配置不含 protection 字段时应保持兼容，缺省为空。
	legacyYAML := "text:\n  cleanup:\n    enabled: true\n    provider: llamacpp\n"
	legacyCfg, err := Parse(strings.NewReader(legacyYAML))
	if err != nil {
		t.Fatalf("Parse legacy YAML: %v", err)
	}
	if legacyCfg.Text.Cleanup.Protection != "" {
		t.Errorf("legacy Protection = %q, want empty", legacyCfg.Text.Cleanup.Protection)
	}

	// 显式指定 protection: balanced 可被正常解析。
	balancedYAML := "text:\n  cleanup:\n    enabled: true\n    provider: llamacpp\n    protection: balanced\n"
	balancedCfg, err := Parse(strings.NewReader(balancedYAML))
	if err != nil {
		t.Fatalf("Parse balanced YAML: %v", err)
	}
	if balancedCfg.Text.Cleanup.Protection != "balanced" {
		t.Errorf("balanced Protection = %q, want %q", balancedCfg.Text.Cleanup.Protection, "balanced")
	}

	// 显式指定 protection: "off" 可被正常解析并通过校验。
	offYAML := "text:\n  cleanup:\n    enabled: true\n    provider: llamacpp\n    protection: \"off\"\n"
	offCfg, err := Parse(strings.NewReader(offYAML))
	if err != nil {
		t.Fatalf("Parse off YAML: %v", err)
	}
	if offCfg.Text.Cleanup.Protection != "off" {
		t.Errorf("off Protection = %q, want %q", offCfg.Text.Cleanup.Protection, "off")
	}

	// 未知策略值仍应在 YAML 解析时被拒绝。
	invalidYAML := "text:\n  cleanup:\n    enabled: true\n    provider: llamacpp\n    protection: relaxed\n"
	if _, err := Parse(strings.NewReader(invalidYAML)); err == nil {
		t.Fatal("Parse invalid protection YAML succeeded, want error")
	}
}
