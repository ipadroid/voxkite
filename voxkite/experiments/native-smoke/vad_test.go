package nativesmoke

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	sherpa "github.com/k2-fsa/sherpa-onnx-go/v2/sherpa_onnx"
)

// TestProbeVADRunsOnRealAudio feeds the upstream sample recording through the
// native Silero VAD and records what the API exposes. It skips when the model
// cache is absent.
func TestProbeVADRunsOnRealAudio(t *testing.T) {
	paths := requireModelCache(t)

	cfg := DefaultSileroVADConfig(paths.SileroVADModel)
	probe, err := ProbeVAD(cfg, paths.VADFixtureWAV)
	if err != nil {
		t.Fatalf("ProbeVAD() error = %v", err)
	}

	if probe.NumWindows == 0 {
		t.Fatal("ProbeVAD() fed 0 windows")
	}
	if len(probe.SpeechFlags) != probe.NumWindows {
		t.Errorf("ProbeVAD() recorded %d speech flags for %d windows", len(probe.SpeechFlags), probe.NumWindows)
	}
	if probe.NumSpeechWindows == 0 {
		t.Error("ProbeVAD() never reported speech on the sample recording")
	}
	if len(probe.SegmentsBeforeFlush)+len(probe.SegmentsAfterFlush) == 0 {
		t.Error("ProbeVAD() produced no segment at all")
	}
	t.Logf("windows=%d speechWindows=%d segmentsBeforeFlush=%d segmentsAfterFlush=%d",
		probe.NumWindows, probe.NumSpeechWindows, len(probe.SegmentsBeforeFlush), len(probe.SegmentsAfterFlush))
	t.Logf("detector methods: %v", probe.DetectorMethods)
	t.Logf("config fields: %v", probe.ConfigFields)
	t.Logf("threshold fields: %v", probe.ThresholdFields)
}

// TestProbeVADFlushYieldsTailSegment shows that the final segment is only
// available after Flush was called. The Mandarin sample recording ends inside
// a speech segment, so the detector has not closed it while streaming.
func TestProbeVADFlushYieldsTailSegment(t *testing.T) {
	paths := requireModelCache(t)

	wav := paths.SenseVoiceFixtureWAV("zh")
	if _, err := os.Stat(wav); err != nil {
		t.Skipf("sample recording %s is absent: %v", wav, err)
	}

	cfg := DefaultSileroVADConfig(paths.SileroVADModel)
	probe, err := ProbeVAD(cfg, wav)
	if err != nil {
		t.Fatalf("ProbeVAD() error = %v", err)
	}

	if len(probe.SegmentsBeforeFlush) != 0 {
		t.Errorf("ProbeVAD() closed %d segments while streaming, want 0 for this recording",
			len(probe.SegmentsBeforeFlush))
	}
	if len(probe.SegmentsAfterFlush) == 0 {
		t.Fatal("ProbeVAD() produced no segment after Flush")
	}

	tail := probe.SegmentsAfterFlush[len(probe.SegmentsAfterFlush)-1]
	if tail.NumSamples == 0 {
		t.Errorf("tail segment has %d samples, want > 0", tail.NumSamples)
	}
	if tail.DurationSeconds <= 0 {
		t.Errorf("tail segment duration = %v, want > 0", tail.DurationSeconds)
	}
	t.Logf("tail segment: start=%d samples=%d duration=%.3fs",
		tail.Start, tail.NumSamples, tail.DurationSeconds)
}

// TestProbeVADExposesSingleThreshold records the exported config fields so the
// absence of a separate enter/exit threshold is an observation.
func TestProbeVADExposesSingleThreshold(t *testing.T) {
	paths := requireModelCache(t)

	cfg := DefaultSileroVADConfig(paths.SileroVADModel)
	probe, err := ProbeVAD(cfg, paths.VADFixtureWAV)
	if err != nil {
		t.Fatalf("ProbeVAD() error = %v", err)
	}

	// Every exported method of the native detector, observed at runtime.
	wantMethods := []string{
		"AcceptWaveform",
		"Clear",
		"Flush",
		"Front",
		"IsEmpty",
		"IsSpeech",
		"Pop",
		"Reset",
	}
	for _, name := range wantMethods {
		found := false
		for _, got := range probe.DetectorMethods {
			if got == name {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("native detector does not expose %q; observed methods: %v", name, probe.DetectorMethods)
		}
	}

	// A per-frame probability getter would have to be one of the methods
	// above. None of them returns a float, so the binding exposes the speech
	// decision as a boolean only.
	for _, name := range probe.DetectorMethods {
		t.Logf("detector method %q", name)
	}

	// The two threshold entries come from the Silero and the Ten model
	// configuration, one threshold each. There is no separate enter/exit
	// threshold field.
	if len(probe.ThresholdFields) != 2 {
		t.Errorf("ProbeVAD() observed %d threshold fields (%v), want one per model family",
			len(probe.ThresholdFields), probe.ThresholdFields)
	}
}

// TestProbeVADRejectsBadInput checks the error paths.
func TestProbeVADRejectsBadInput(t *testing.T) {
	if _, err := ProbeVAD(VADConfig{}, "x.wav"); err == nil {
		t.Fatal("ProbeVAD() error = nil, want an error for an empty config")
	}
	if _, err := ProbeVAD(VADConfig{Model: "m", WindowSize: 512, SampleRate: 16000}, "does-not-exist.wav"); err == nil {
		t.Fatal("ProbeVAD() error = nil, want an error for a missing wave file")
	}
}

// TestProbeVADOnSilence feeds pure silence through the detector and checks
// that no speech is reported.
func TestProbeVADOnSilence(t *testing.T) {
	paths := requireModelCache(t)

	silence := filepath.Join(t.TempDir(), "silence.wav")
	writeSilenceWAV(t, silence, 16000, 10)

	cfg := DefaultSileroVADConfig(paths.SileroVADModel)
	probe, err := ProbeVAD(cfg, silence)
	if err != nil {
		t.Fatalf("ProbeVAD() error = %v", err)
	}

	if probe.NumWindows != 313 {
		t.Errorf("ProbeVAD() fed %d windows for 10 s of silence, want 313", probe.NumWindows)
	}
	if probe.NumSpeechWindows != 0 {
		t.Errorf("ProbeVAD() reported %d speech windows on silence, want 0", probe.NumSpeechWindows)
	}
	if len(probe.SegmentsBeforeFlush)+len(probe.SegmentsAfterFlush) != 0 {
		t.Errorf("ProbeVAD() produced %d+%d segments on silence, want 0",
			len(probe.SegmentsBeforeFlush), len(probe.SegmentsAfterFlush))
	}
}

// TestVADFixtureIsOneMinute checks the length of the upstream sample
// recording that the probe feeds.
func TestVADFixtureIsOneMinute(t *testing.T) {
	paths := requireModelCache(t)

	wave := sherpa.ReadWave(paths.VADFixtureWAV)
	if wave == nil {
		t.Fatalf("cannot read %s", paths.VADFixtureWAV)
	}
	if wave.SampleRate != 16000 {
		t.Errorf("sample rate = %d, want 16000", wave.SampleRate)
	}
	seconds := float64(len(wave.Samples)) / float64(wave.SampleRate)
	if seconds < 59.0 || seconds > 61.0 {
		t.Errorf("recording length = %.3f s, want about 60 s", seconds)
	}
	t.Logf("recording length: %.3f s (%d samples)", seconds, len(wave.Samples))
}

// writeSilenceWAV writes a mono PCM16 WAV file that contains only zeros.
func writeSilenceWAV(t *testing.T, path string, sampleRate int, seconds float64) {
	t.Helper()

	numSamples := int(float64(sampleRate) * seconds)
	dataLen := numSamples * 2

	var buf bytes.Buffer
	buf.WriteString("RIFF")
	writeUint32(&buf, uint32(36+dataLen))
	buf.WriteString("WAVE")
	buf.WriteString("fmt ")
	writeUint32(&buf, 16)
	writeUint16(&buf, 1) // PCM
	writeUint16(&buf, 1) // mono
	writeUint32(&buf, uint32(sampleRate))
	writeUint32(&buf, uint32(sampleRate*2))
	writeUint16(&buf, 2)
	writeUint16(&buf, 16)
	buf.WriteString("data")
	writeUint32(&buf, uint32(dataLen))
	buf.Write(make([]byte, dataLen))

	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatalf("cannot write %s: %v", path, err)
	}
}

// writeUint32 writes a little endian uint32.
func writeUint32(buf *bytes.Buffer, value uint32) {
	buf.WriteByte(byte(value))
	buf.WriteByte(byte(value >> 8))
	buf.WriteByte(byte(value >> 16))
	buf.WriteByte(byte(value >> 24))
}

// writeUint16 writes a little endian uint16.
func writeUint16(buf *bytes.Buffer, value uint16) {
	buf.WriteByte(byte(value))
	buf.WriteByte(byte(value >> 8))
}
