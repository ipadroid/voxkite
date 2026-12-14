package config

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// joinedErrors returns the individual errors of an errors.Join result.
func joinedErrors(t *testing.T, err error) []error {
	t.Helper()
	if err == nil {
		return nil
	}
	if j, ok := err.(interface{ Unwrap() []error }); ok {
		return j.Unwrap()
	}
	return []error{err}
}

type validateCase struct {
	name   string
	key    string
	mutate func(*Config)
}

func validateCases() []validateCase {
	return []validateCase{
		// runtime
		{"runtime mode", "runtime.mode", func(c *Config) { c.Runtime.Mode = "bogus" }},
		{"runtime transport", "runtime.transport", func(c *Config) { c.Runtime.Transport = "carrier-pigeon" }},
		{"runtime worker path", "runtime.worker_path", func(c *Config) { c.Runtime.WorkerPath = "" }},
		{"runtime handshake timeout", "runtime.handshake_timeout", func(c *Config) { c.Runtime.HandshakeTimeout = 0 }},
		{"runtime heartbeat interval", "runtime.heartbeat_interval", func(c *Config) { c.Runtime.HeartbeatInterval = 0 }},
		{"runtime cancel grace", "runtime.cancel_grace", func(c *Config) { c.Runtime.CancelGrace = 0 }},
		{"runtime shutdown grace", "runtime.shutdown_grace", func(c *Config) { c.Runtime.ShutdownGrace = 0 }},
		{"runtime heartbeat misses", "runtime.heartbeat_misses", func(c *Config) { c.Runtime.HeartbeatMisses = 0 }},

		// asr
		{"asr threads", "asr.threads", func(c *Config) { c.ASR.Threads = 0 }},
		{"asr device", "asr.device", func(c *Config) { c.ASR.Device = "gpu" }},
		{"asr provider", "asr.provider", func(c *Config) { c.ASR.Provider = "" }},
		{"asr model", "asr.model", func(c *Config) { c.ASR.Model = "" }},

		// vad
		{"vad provider", "vad.provider", func(c *Config) { c.VAD.Provider = "" }},
		{"vad segmentation", "vad.segmentation", func(c *Config) { c.VAD.Segmentation = "bogus" }},
		{"vad exit threshold zero", "vad.exit_threshold", func(c *Config) { c.VAD.ExitThreshold = 0 }},
		{"vad exit threshold above enter", "vad.exit_threshold", func(c *Config) { c.VAD.ExitThreshold = 0.9 }},
		{"vad enter threshold", "vad.enter_threshold", func(c *Config) { c.VAD.EnterThreshold = 1 }},
		{"vad min speech", "vad.min_speech", func(c *Config) { c.VAD.MinSpeech = 0 }},
		{"vad silence end", "vad.silence_end", func(c *Config) { c.VAD.SilenceEnd = 0 }},
		{"vad pre roll", "vad.pre_roll", func(c *Config) { c.VAD.PreRoll = 0 }},
		{"vad max segment", "vad.max_segment", func(c *Config) { c.VAD.MaxSegment = 0 }},
		{"vad pre roll above max segment", "vad.pre_roll", func(c *Config) { c.VAD.PreRoll = Duration(40 * time.Second) }},
		{"vad max segment above session buffer", "vad.max_segment", func(c *Config) { c.VAD.MaxSegment = Duration(60 * time.Second) }},

		// resources
		{"resources heavy slots", "resources.heavy_slots", func(c *Config) { c.Resources.HeavySlots = 2 }},
		{"resources max sessions", "resources.max_sessions", func(c *Config) { c.Resources.MaxSessions = 0 }},
		{"resources max session pending segments", "resources.max_session_pending_segments", func(c *Config) { c.Resources.MaxSessionPendingSegments = 0 }},
		{"resources pending segments", "resources.max_pending_segments", func(c *Config) { c.Resources.MaxSessionPendingSegments = 3 }},
		{"resources max session audio bytes zero", "resources.max_session_audio_bytes", func(c *Config) { c.Resources.MaxSessionAudioBytes = 0 }},
		{"resources max session audio bytes above budget", "resources.max_session_audio_bytes", func(c *Config) { c.Resources.MaxSessionAudioBytes = c.Resources.AudioBudgetBytes + 1 }},
		{"resources audio budget bytes", "resources.audio_budget_bytes", func(c *Config) { c.Resources.AudioBudgetBytes = 0 }},
		{"resources max session buffer", "resources.max_session_buffer", func(c *Config) { c.Resources.MaxSessionBuffer = 0 }},
		{"resources max session duration", "resources.max_session_duration", func(c *Config) { c.Resources.MaxSessionDuration = 0 }},
		{"resources session idle timeout", "resources.session_idle_timeout", func(c *Config) { c.Resources.SessionIdleTimeout = 0 }},
		{"resources model idle timeout", "resources.model_idle_timeout", func(c *Config) { c.Resources.ModelIdleTimeout = 0 }},
		{"resources slow consumer timeout", "resources.slow_consumer_timeout", func(c *Config) { c.Resources.SlowConsumerTimeout = 0 }},
		{"resources provider copy factor low", "resources.provider_copy_factor", func(c *Config) { c.Resources.ProviderCopyFactor = 0.5 }},
		{"resources provider copy factor high", "resources.provider_copy_factor", func(c *Config) { c.Resources.ProviderCopyFactor = 9 }},

		// timeouts
		{"queue wait base negative", "timeouts.queue_wait.base", func(c *Config) { c.Timeouts.QueueWait.Base = Duration(-time.Second) }},
		{"queue wait per negative", "timeouts.queue_wait.per_ahead_audio_second", func(c *Config) { c.Timeouts.QueueWait.PerAheadAudioSecond = Duration(-time.Second) }},
		{"queue wait max zero", "timeouts.queue_wait.max", func(c *Config) { c.Timeouts.QueueWait.Max = 0 }},
		{"queue wait max below base", "timeouts.queue_wait.max", func(c *Config) { c.Timeouts.QueueWait.Base = Duration(400 * time.Second) }},
		{"model load base negative", "timeouts.model_load.base", func(c *Config) { c.Timeouts.ModelLoad.Base = Duration(-time.Second) }},
		{"model load max zero", "timeouts.model_load.max", func(c *Config) { c.Timeouts.ModelLoad.Max = 0 }},
		{"model load max below base", "timeouts.model_load.max", func(c *Config) { c.Timeouts.ModelLoad.Base = Duration(90 * time.Second) }},
		{"decode base negative", "timeouts.decode.base", func(c *Config) { c.Timeouts.Decode.Base = Duration(-time.Second) }},
		{"decode per negative", "timeouts.decode.per_audio_second", func(c *Config) { c.Timeouts.Decode.PerAudioSecond = Duration(-time.Second) }},
		{"decode max zero", "timeouts.decode.max", func(c *Config) { c.Timeouts.Decode.Max = 0 }},
		{"decode max below base", "timeouts.decode.max", func(c *Config) { c.Timeouts.Decode.Base = Duration(90 * time.Second) }},
		{"finish drain base negative", "timeouts.finish_drain.base", func(c *Config) { c.Timeouts.FinishDrain.Base = Duration(-time.Second) }},
		{"finish drain per negative", "timeouts.finish_drain.per_audio_second", func(c *Config) { c.Timeouts.FinishDrain.PerAudioSecond = Duration(-time.Second) }},
		{"finish drain max zero", "timeouts.finish_drain.max", func(c *Config) { c.Timeouts.FinishDrain.Max = 0 }},
		{"finish drain max below base", "timeouts.finish_drain.max", func(c *Config) { c.Timeouts.FinishDrain.Base = Duration(20 * time.Minute) }},
		{"warmup", "timeouts.warmup", func(c *Config) { c.Timeouts.Warmup = 0 }},

		// adaptive
		{"adaptive rtf recover", "adaptive.rtf_recover", func(c *Config) { c.Adaptive.RTFRecover = 0 }},
		{"adaptive rtf degraded", "adaptive.rtf_degraded", func(c *Config) { c.Adaptive.RTFRecover = 0.9 }},
		{"adaptive rtf overloaded", "adaptive.rtf_overloaded", func(c *Config) { c.Adaptive.RTFDegraded = 1.5 }},
		{"adaptive pending audio degraded", "adaptive.pending_audio_degraded", func(c *Config) { c.Adaptive.PendingAudioRecoverDegraded = Duration(20 * time.Second) }},
		{"adaptive pending audio overloaded", "adaptive.pending_audio_overloaded", func(c *Config) { c.Adaptive.PendingAudioDegraded = Duration(40 * time.Second) }},
		{"adaptive pending audio recover degraded", "adaptive.pending_audio_recover_degraded", func(c *Config) { c.Adaptive.PendingAudioRecoverNormal = Duration(20 * time.Second) }},
		{"adaptive queue age degraded", "adaptive.queue_age_degraded", func(c *Config) { c.Adaptive.QueueAgeRecoverDegraded = Duration(5 * time.Second) }},
		{"adaptive queue age overloaded", "adaptive.queue_age_overloaded", func(c *Config) { c.Adaptive.QueueAgeDegraded = Duration(10 * time.Second) }},
		{"adaptive queue age recover degraded", "adaptive.queue_age_recover_degraded", func(c *Config) { c.Adaptive.QueueAgeRecoverNormal = Duration(5 * time.Second) }},
		{"adaptive buffer util degraded", "adaptive.buffer_util_degraded", func(c *Config) { c.Adaptive.BufferUtilRecoverDegraded = 0.7 }},
		{"adaptive buffer util overloaded", "adaptive.buffer_util_overloaded", func(c *Config) { c.Adaptive.BufferUtilDegraded = 0.9 }},
		{"adaptive buffer util recover degraded", "adaptive.buffer_util_recover_degraded", func(c *Config) { c.Adaptive.BufferUtilRecoverNormal = 0.7 }},
		{"adaptive min dwell", "adaptive.min_dwell", func(c *Config) { c.Adaptive.MinDwell = 0 }},
		{"adaptive recover consecutive", "adaptive.recover_consecutive", func(c *Config) { c.Adaptive.RecoverConsecutive = 0 }},

		// text
		{"text mode", "text.mode", func(c *Config) { c.Text.Mode = "bogus" }},
		{"text cleanup allow cloud", "text.cleanup.allow_cloud", func(c *Config) { c.Text.Cleanup.AllowCloud = true }},
		{"text cleanup provider", "text.cleanup.provider", func(c *Config) {
			c.Text.Cleanup.Enabled = true
			c.Text.Cleanup.Provider = "unknown"
		}},
		{"text cleanup agent hosts", "text.cleanup.allowed_hosts", func(c *Config) {
			c.Text.Cleanup.Enabled = true
			c.Text.Cleanup.Provider = "agent"
			c.Text.Cleanup.Endpoint = "https://agent.example.com/v1"
			c.Text.Cleanup.AllowedHosts = nil
		}},

		// tts
		{"tts provider", "tts.provider", func(c *Config) { c.TTS.Enabled = true; c.TTS.Provider = "" }},
		{"tts model", "tts.model", func(c *Config) { c.TTS.Enabled = true; c.TTS.Model = "" }},

		// server
		{"server port high", "server.port", func(c *Config) { c.Server.Port = 65536 }},
		{"server port negative", "server.port", func(c *Config) { c.Server.Port = -1 }},
		{"server allowed hosts", "server.allowed_hosts", func(c *Config) { c.Server.AllowedHosts = nil }},
		{"server max upload bytes", "server.max_upload_bytes", func(c *Config) { c.Server.MaxUploadBytes = 0 }},
		{"server max audio duration", "server.max_audio_duration", func(c *Config) { c.Server.MaxAudioDuration = 0 }},
		{"server auth", "server.auth", func(c *Config) { c.Server.Auth = "none" }},

		// models
		{"models catalog", "models.catalog", func(c *Config) { c.Models.Catalog = "" }},

		// privacy
		{"privacy persist audio", "privacy.persist_audio", func(c *Config) { c.Privacy.PersistAudio = true }},
		{"privacy persist transcript", "privacy.persist_transcript", func(c *Config) { c.Privacy.PersistTranscript = true }},
		{"privacy telemetry", "privacy.telemetry", func(c *Config) { c.Privacy.Telemetry = true }},
	}
}

func TestValidateRejectsEachViolation(t *testing.T) {
	for _, tc := range validateCases() {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Default()
			tc.mutate(&cfg)
			err := cfg.Validate()
			if err == nil {
				t.Fatal("Validate succeeded, want error")
			}
			if code := speech.CodeOf(err); code != speech.CodeInvalidArgument {
				t.Fatalf("code = %v, want %v", code, speech.CodeInvalidArgument)
			}
			want := "config: " + tc.key + ": "
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("error %q does not contain %q", err.Error(), want)
			}
		})
	}
}

func TestValidateReportsEveryProblem(t *testing.T) {
	cfg := Default()
	cfg.Runtime.Mode = "bogus"
	cfg.ASR.Threads = 0
	cfg.Server.Port = 70000
	cfg.Privacy.Telemetry = true
	cfg.Models.Catalog = ""

	err := cfg.Validate()
	if err == nil {
		t.Fatal("Validate succeeded, want error")
	}
	problems := joinedErrors(t, err)
	if len(problems) != 5 {
		t.Fatalf("got %d problems, want 5: %v", len(problems), problems)
	}
	for _, want := range []string{
		"config: runtime.mode: ",
		"config: asr.threads: ",
		"config: server.port: ",
		"config: privacy.telemetry: ",
		"config: models.catalog: ",
	} {
		found := false
		for _, p := range problems {
			if strings.Contains(p.Error(), want) {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("problem list %v does not contain %q", problems, want)
		}
	}
}

func TestValidateAcceptsDefault(t *testing.T) {
	if err := Default().Validate(); err != nil {
		t.Fatalf("Default() failed validation: %v", err)
	}
}

func TestValidateAcceptsDisabledAdaptive(t *testing.T) {
	cfg := Default()
	cfg.Adaptive.Enabled = false
	// Thresholds that would be rejected while adaptive is enabled are ignored
	// when the state machine is off.
	cfg.Adaptive.RTFRecover = 0
	cfg.Adaptive.RTFDegraded = 0
	cfg.Adaptive.RTFOverloaded = 0
	cfg.Adaptive.RecoverConsecutive = 0
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate returned error for disabled adaptive: %v", err)
	}
}

func TestValidateDisabledAdaptiveStillChecksMinDwell(t *testing.T) {
	cfg := Default()
	cfg.Adaptive.Enabled = false
	cfg.Adaptive.MinDwell = 0
	err := cfg.Validate()
	if err == nil {
		t.Fatal("Validate succeeded, want error")
	}
	if !strings.Contains(err.Error(), "config: adaptive.min_dwell: ") {
		t.Fatalf("error %q does not mention adaptive.min_dwell", err.Error())
	}
}

func TestValidateErrorsAreSpeechErrors(t *testing.T) {
	cfg := Default()
	cfg.Runtime.Mode = "bogus"
	err := cfg.Validate()
	if err == nil {
		t.Fatal("Validate succeeded, want error")
	}
	var target *speech.Error
	if !errors.As(err, &target) {
		t.Fatalf("error %v is not a *speech.Error", err)
	}
	if target.Code != speech.CodeInvalidArgument {
		t.Fatalf("code = %v, want %v", target.Code, speech.CodeInvalidArgument)
	}
}

func TestAudioUploadReadTimeoutConfig(t *testing.T) {
	for _, tc := range []struct {
		name, yaml string
		want       time.Duration
		invalid    bool
	}{
		{"omitted", "server:\n  port: 18080\n", 5 * time.Minute, false},
		{"override", "server:\n  audio_upload_read_timeout: 17s\n", 17 * time.Second, false},
		{"disabled", "server:\n  audio_upload_read_timeout: 0s\n", 0, false},
		{"negative", "server:\n  audio_upload_read_timeout: -1s\n", 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := Parse(strings.NewReader(tc.yaml))
			if tc.invalid {
				if err == nil {
					t.Fatalf("error = %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := cfg.Server.AudioUploadReadTimeout.Std(); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestAudioUploadReadTimeoutNegativeValidation(t *testing.T) {
	cfg := Default()
	cfg.Server.AudioUploadReadTimeout = Duration(-time.Second)
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "server.audio_upload_read_timeout") {
		t.Fatalf("error = %v", err)
	}
}

func TestAudioResponseWriteTimeoutConfig(t *testing.T) {
	for _, tc := range []struct {
		name, yaml string
		want       time.Duration
		invalid    bool
	}{
		{"omitted", "server:\n  port: 18080\n", 5 * time.Minute, false},
		{"override", "server:\n  audio_response_write_timeout: 17s\n", 17 * time.Second, false},
		{"disabled", "server:\n  audio_response_write_timeout: 0s\n", 0, false},
		{"negative", "server:\n  audio_response_write_timeout: -1s\n", 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := Parse(strings.NewReader(tc.yaml))
			if tc.invalid {
				if err == nil {
					t.Fatalf("error = %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := cfg.Server.AudioResponseWriteTimeout.Std(); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestAudioResponseWriteTimeoutNegativeValidation(t *testing.T) {
	cfg := Default()
	cfg.Server.AudioResponseWriteTimeout = Duration(-time.Second)
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "server.audio_response_write_timeout") {
		t.Fatalf("error = %v", err)
	}
}
