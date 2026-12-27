package config

import (
	"errors"
	"net"
	"net/url"
	"runtime"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// Validate checks the configuration against the v0.2-design rules.
//
// Every problem is reported as a *speech.Error carrying
// speech.CodeInvalidArgument whose message starts with "config: <key>: ".
// All problems are joined into a single error, so a user sees every issue at
// once. A configuration is either fully valid or Validate returns a non-nil
// error.
func (c Config) Validate() error {
	var problems []error
	report := func(key, format string, args ...any) {
		problems = append(problems, speech.NewError(speech.CodeInvalidArgument,
			"config: "+key+": "+format, args...))
	}

	c.validateRuntime(report)
	c.validateASR(report)
	c.validateVAD(report)
	c.validateResources(report)
	if err := c.Resources.ResidentMemory.Validate(); err != nil {
		problems = append(problems, err)
	}
	c.validateTimeouts(report)
	c.validateAdaptive(report)
	c.validateText(report)
	c.validateTTS(report)
	if c.Embedding.Enabled && c.Runtime.Mode == "worker" && runtime.GOOS != "darwin" {
		report("embedding.enabled", "requires Embedded or a macOS Worker")
	}
	c.validateServer(report)
	c.validateModels(report)
	c.validatePrivacy(report)

	return errors.Join(problems...)
}

// validateRuntime checks the process topology and the handshake parameters.
func (c Config) validateRuntime(report func(string, string, ...any)) {
	switch c.Runtime.Mode {
	case "embedded", "worker", "remote":
	default:
		report("runtime.mode", "must be one of embedded, worker, remote (got %q)", c.Runtime.Mode)
	}
	switch c.Runtime.Transport {
	case "uds", "namedpipe", "stdio":
	default:
		report("runtime.transport", "must be one of uds, namedpipe, stdio (got %q)", c.Runtime.Transport)
	}
	if c.Runtime.Mode == "worker" && c.Runtime.WorkerPath == "" {
		report("runtime.worker_path", "must not be empty when runtime.mode is worker")
	}
	for _, timeout := range []struct {
		key   string
		value Duration
	}{
		{"runtime.handshake_timeout", c.Runtime.HandshakeTimeout},
		{"runtime.heartbeat_interval", c.Runtime.HeartbeatInterval},
		{"runtime.cancel_grace", c.Runtime.CancelGrace},
		{"runtime.shutdown_grace", c.Runtime.ShutdownGrace},
	} {
		if timeout.value.Std() <= 0 {
			report(timeout.key, "must be greater than zero")
		}
	}
	if c.Runtime.HeartbeatMisses < 1 {
		report("runtime.heartbeat_misses", "must be at least 1")
	}
}

// validateASR checks the recognition parameters.
func (c Config) validateASR(report func(string, string, ...any)) {
	if c.ASR.Threads < 1 {
		report("asr.threads", "must be at least 1")
	}
	if c.ASR.Device != "cpu" {
		report("asr.device", "must be \"cpu\" in v1 (got %q)", c.ASR.Device)
	}
	if c.ASR.Provider == "" {
		report("asr.provider", "must not be empty")
	}
	if c.ASR.Model == "" {
		report("asr.model", "must not be empty")
	}
}

// validateVAD checks the segmentation parameters.
func (c Config) validateVAD(report func(string, string, ...any)) {
	if c.VAD.Provider == "" {
		report("vad.provider", "must not be empty")
	}
	switch c.VAD.Segmentation {
	case "auto", "native", "custom":
	default:
		report("vad.segmentation", "must be one of auto, native, custom (got %q)", c.VAD.Segmentation)
	}
	if c.VAD.ExitThreshold <= 0 {
		report("vad.exit_threshold", "must be greater than zero")
	}
	if c.VAD.EnterThreshold <= 0 || c.VAD.EnterThreshold >= 1 {
		report("vad.enter_threshold", "must be greater than zero and less than one")
	}
	if c.VAD.ExitThreshold > c.VAD.EnterThreshold {
		report("vad.exit_threshold", "must not be greater than vad.enter_threshold")
	}
	for _, duration := range []struct {
		key   string
		value Duration
	}{
		{"vad.min_speech", c.VAD.MinSpeech},
		{"vad.silence_end", c.VAD.SilenceEnd},
		{"vad.pre_roll", c.VAD.PreRoll},
		{"vad.max_segment", c.VAD.MaxSegment},
	} {
		if duration.value.Std() <= 0 {
			report(duration.key, "must be greater than zero")
		}
	}
	if c.VAD.PreRoll.Std() > c.VAD.MaxSegment.Std() {
		report("vad.pre_roll", "must not be greater than vad.max_segment")
	}
	if c.VAD.MaxSegment.Std() > c.Resources.MaxSessionBuffer.Std() {
		report("vad.max_segment", "must not be greater than resources.max_session_buffer")
	}
}

// validateResources checks the capacity bounds.
func (c Config) validateResources(report func(string, string, ...any)) {
	if c.Resources.HeavySlots != 1 {
		report("resources.heavy_slots", "must be exactly 1 in v1 (got %d)", c.Resources.HeavySlots)
	}
	if c.Resources.MaxSessions < 1 {
		report("resources.max_sessions", "must be at least 1")
	}
	if c.Resources.MaxSessionPendingSegments < 1 {
		report("resources.max_session_pending_segments", "must be at least 1")
	}
	if c.Resources.MaxSessionPendingSegments*c.Resources.MaxSessions > c.Resources.MaxPendingSegments {
		report("resources.max_pending_segments",
			"must be at least max_session_pending_segments * max_sessions (%d)",
			c.Resources.MaxSessionPendingSegments*c.Resources.MaxSessions)
	}
	if c.Resources.AudioBudgetBytes <= 0 {
		report("resources.audio_budget_bytes", "must be greater than zero")
	}
	if c.Resources.MaxSessionAudioBytes <= 0 {
		report("resources.max_session_audio_bytes", "must be greater than zero")
	} else if c.Resources.MaxSessionAudioBytes > c.Resources.AudioBudgetBytes {
		report("resources.max_session_audio_bytes",
			"must not be greater than resources.audio_budget_bytes (%d)", c.Resources.AudioBudgetBytes)
	}
	for _, duration := range []struct {
		key   string
		value Duration
	}{
		{"resources.max_session_buffer", c.Resources.MaxSessionBuffer},
		{"resources.max_session_duration", c.Resources.MaxSessionDuration},
		{"resources.session_idle_timeout", c.Resources.SessionIdleTimeout},
		{"resources.model_idle_timeout", c.Resources.ModelIdleTimeout},
		{"resources.slow_consumer_timeout", c.Resources.SlowConsumerTimeout},
	} {
		if duration.value.Std() <= 0 {
			report(duration.key, "must be greater than zero")
		}
	}
	if c.Resources.ProviderCopyFactor < 1.0 || c.Resources.ProviderCopyFactor > 8.0 {
		report("resources.provider_copy_factor", "must be between 1.0 and 8.0")
	}
}

// validateTimeouts checks the dynamic and the fixed deadlines.
func (c Config) validateTimeouts(report func(string, string, ...any)) {
	check := func(section, perKey string, base, max Duration, per Duration, hasPer bool) {
		if base.Std() < 0 {
			report(section+".base", "must not be negative")
		}
		if hasPer && per.Std() < 0 {
			report(section+"."+perKey, "must not be negative")
		}
		if max.Std() <= 0 {
			report(section+".max", "must be greater than zero")
		}
		if max.Std() < base.Std() {
			report(section+".max", "must not be less than "+section+".base")
		}
	}
	check("timeouts.queue_wait", "per_ahead_audio_second",
		c.Timeouts.QueueWait.Base, c.Timeouts.QueueWait.Max, c.Timeouts.QueueWait.PerAheadAudioSecond, true)
	check("timeouts.model_load", "", c.Timeouts.ModelLoad.Base, c.Timeouts.ModelLoad.Max, 0, false)
	check("timeouts.decode", "per_audio_second",
		c.Timeouts.Decode.Base, c.Timeouts.Decode.Max, c.Timeouts.Decode.PerAudioSecond, true)
	check("timeouts.finish_drain", "per_audio_second",
		c.Timeouts.FinishDrain.Base, c.Timeouts.FinishDrain.Max, c.Timeouts.FinishDrain.PerAudioSecond, true)
	if c.Timeouts.Warmup.Std() <= 0 {
		report("timeouts.warmup", "must be greater than zero")
	}
}

// validateAdaptive checks the thresholds of the adaptive slicing state machine.
//
// The thresholds are only checked while the state machine is enabled; a
// disabled machine only needs a positive minimum dwell time.
func (c Config) validateAdaptive(report func(string, string, ...any)) {
	if c.Adaptive.MinDwell.Std() <= 0 {
		report("adaptive.min_dwell", "must be greater than zero")
	}
	if !c.Adaptive.Enabled {
		return
	}
	switch {
	case c.Adaptive.RTFRecover <= 0:
		report("adaptive.rtf_recover", "must be greater than zero")
	case c.Adaptive.RTFRecover >= c.Adaptive.RTFDegraded:
		report("adaptive.rtf_degraded", "must be greater than adaptive.rtf_recover")
	case c.Adaptive.RTFDegraded >= c.Adaptive.RTFOverloaded:
		report("adaptive.rtf_overloaded", "must be greater than adaptive.rtf_degraded")
	}
	switch {
	case c.Adaptive.PendingAudioRecoverNormal.Std() > c.Adaptive.PendingAudioRecoverDegraded.Std():
		report("adaptive.pending_audio_recover_degraded", "must not be less than adaptive.pending_audio_recover_normal")
	case c.Adaptive.PendingAudioRecoverDegraded.Std() >= c.Adaptive.PendingAudioDegraded.Std():
		report("adaptive.pending_audio_degraded", "must be greater than adaptive.pending_audio_recover_degraded")
	case c.Adaptive.PendingAudioDegraded.Std() >= c.Adaptive.PendingAudioOverloaded.Std():
		report("adaptive.pending_audio_overloaded", "must be greater than adaptive.pending_audio_degraded")
	}
	switch {
	case c.Adaptive.QueueAgeRecoverNormal.Std() > c.Adaptive.QueueAgeRecoverDegraded.Std():
		report("adaptive.queue_age_recover_degraded", "must not be less than adaptive.queue_age_recover_normal")
	case c.Adaptive.QueueAgeRecoverDegraded.Std() >= c.Adaptive.QueueAgeDegraded.Std():
		report("adaptive.queue_age_degraded", "must be greater than adaptive.queue_age_recover_degraded")
	case c.Adaptive.QueueAgeDegraded.Std() >= c.Adaptive.QueueAgeOverloaded.Std():
		report("adaptive.queue_age_overloaded", "must be greater than adaptive.queue_age_degraded")
	}
	switch {
	case c.Adaptive.BufferUtilRecoverNormal > c.Adaptive.BufferUtilRecoverDegraded:
		report("adaptive.buffer_util_recover_degraded", "must not be less than adaptive.buffer_util_recover_normal")
	case c.Adaptive.BufferUtilRecoverDegraded >= c.Adaptive.BufferUtilDegraded:
		report("adaptive.buffer_util_degraded", "must be greater than adaptive.buffer_util_recover_degraded")
	case c.Adaptive.BufferUtilDegraded >= c.Adaptive.BufferUtilOverloaded:
		report("adaptive.buffer_util_overloaded", "must be greater than adaptive.buffer_util_degraded")
	}
	if c.Adaptive.RecoverConsecutive < 1 {
		report("adaptive.recover_consecutive", "must be at least 1")
	}
}

// validateText checks the text pipeline settings.
func (c Config) validateText(report func(string, string, ...any)) {
	switch c.Text.Mode {
	case "raw", "fast", "smart", "rewrite":
	default:
		report("text.mode", "must be one of raw, fast, smart, rewrite (got %q)", c.Text.Mode)
	}
	if c.Text.Cleanup.AllowCloud && !c.Text.Cleanup.Enabled {
		report("text.cleanup.allow_cloud", "requires text.cleanup.enabled to be true")
	}
	c.Text.Cleanup.validateProtection(report)
	if !c.Text.Cleanup.Enabled {
		return
	}
	c.Text.Cleanup.validateTextCleanup(report)
}

// isLoopbackEndpoint reports whether the endpoint addresses the loopback
// interface.
//
// The endpoint is the address of a cleanup server that receives the
// transcript. A routable address therefore sends the voice content to
// another host, which is only allowed when the operator opted in.
func isLoopbackEndpoint(endpoint string) bool {
	parsed, err := url.Parse(endpoint)
	if err != nil {
		return false
	}
	switch parsed.Scheme {
	case "http", "https":
	default:
		return false
	}
	host := parsed.Hostname()
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// validateTTS checks the optional speech synthesis settings.
func (c Config) validateTTS(report func(string, string, ...any)) {
	if !c.TTS.Enabled {
		return
	}
	if c.TTS.Provider == "" {
		report("tts.provider", "must not be empty when tts.enabled is true")
	}
	if c.TTS.Model == "" {
		report("tts.model", "must not be empty when tts.enabled is true")
	}
	if c.TTS.MaxInputBytes < 1 {
		report("tts.max_input_bytes", "must be at least 1")
	}
	if c.TTS.MaxChunkBytes < 1 {
		report("tts.max_chunk_bytes", "must be at least 1")
	}
	if c.TTS.MaxChunkBytes > c.TTS.MaxInputBytes {
		report("tts.max_chunk_bytes", "must not exceed tts.max_input_bytes")
	}
	if c.TTS.GapMS < 0 {
		report("tts.gap_ms", "must not be negative")
	}
}

// validateServer checks the server settings.
func (c Config) validateServer(report func(string, string, ...any)) {
	if c.Server.Port < 0 || c.Server.Port > 65535 {
		report("server.port", "must be between 0 and 65535")
	}
	if len(c.Server.AllowedHosts) == 0 {
		report("server.allowed_hosts", "must not be empty")
	}
	if c.Server.MaxUploadBytes <= 0 {
		report("server.max_upload_bytes", "must be greater than zero")
	}
	if c.Server.MaxAudioDuration.Std() <= 0 {
		report("server.max_audio_duration", "must be greater than zero")
	}
	if c.Server.AudioResponseWriteTimeout.Std() < 0 {
		report("server.audio_response_write_timeout", "must not be negative")
	}
	if c.Server.AudioUploadReadTimeout.Std() < 0 {
		report("server.audio_upload_read_timeout", "must not be negative")
	}
	if c.Server.Auth != "required" {
		report("server.auth", "must be \"required\" in v1 (got %q)", c.Server.Auth)
	}
}

// validateModels checks the model catalog settings.
func (c Config) validateModels(report func(string, string, ...any)) {
	if c.Models.Catalog == "" {
		report("models.catalog", "must not be empty")
	}
}

// validatePrivacy checks the privacy switches, which v1 fixes to false.
func (c Config) validatePrivacy(report func(string, string, ...any)) {
	if c.Privacy.PersistAudio {
		report("privacy.persist_audio", "must be false in v1")
	}
	if c.Privacy.PersistTranscript {
		report("privacy.persist_transcript", "must be false in v1")
	}
	if c.Privacy.Telemetry {
		report("privacy.telemetry", "must be false in v1")
	}
}
