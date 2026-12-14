package micsmoke

import (
	"context"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/gen2brain/malgo"
)

// EnvMicSmoke enables the tests that need a real microphone. They are skipped
// by default because they need hardware and, on macOS, a microphone
// permission granted to the process that runs them.
const EnvMicSmoke = "VOXKITE_MIC_SMOKE"

// EnvMicSmokeDevice optionally selects the capture device by its index in the
// list the audio backend reports. When it is unset, the backend default
// device is used.
const EnvMicSmokeDevice = "VOXKITE_MIC_SMOKE_DEVICE"

// captureDuration is the length of the recording the real capture test
// performs.
const captureDuration = 2 * time.Second

// TestEncodeWAV checks the RIFF/WAVE header the capture writes.
func TestEncodeWAV(t *testing.T) {
	pcm := make([]byte, 2*16000*2) // 2 s of mono 16 bit audio.
	for i := 0; i < len(pcm); i += 2 {
		pcm[i] = 0x00
		pcm[i+1] = 0x10
	}

	data, err := EncodeWAV(16000, 1, pcm)
	if err != nil {
		t.Fatalf("EncodeWAV() error = %v", err)
	}
	if len(data) != 44+len(pcm) {
		t.Fatalf("EncodeWAV() length = %d, want %d", len(data), 44+len(pcm))
	}

	info, err := ParseWAV(data)
	if err != nil {
		t.Fatalf("ParseWAV() error = %v", err)
	}
	if info.SampleRate != 16000 {
		t.Errorf("sample rate = %d, want 16000", info.SampleRate)
	}
	if info.Channels != 1 {
		t.Errorf("channels = %d, want 1", info.Channels)
	}
	if info.BitsPerSample != 16 {
		t.Errorf("bits per sample = %d, want 16", info.BitsPerSample)
	}
	if info.DataBytes != len(pcm) {
		t.Errorf("data bytes = %d, want %d", info.DataBytes, len(pcm))
	}
}

// TestEncodeWAVRejectsBadInput checks the error paths of the encoder.
func TestEncodeWAVRejectsBadInput(t *testing.T) {
	if _, err := EncodeWAV(0, 1, nil); err == nil {
		t.Error("EncodeWAV() error = nil, want an error for a zero sample rate")
	}
	if _, err := EncodeWAV(16000, 0, nil); err == nil {
		t.Error("EncodeWAV() error = nil, want an error for a zero channel count")
	}
	if _, err := EncodeWAV(16000, 1, []byte{1, 2, 3}); err == nil {
		t.Error("EncodeWAV() error = nil, want an error for an odd sized buffer")
	}
}

// TestParseWAVRejectsBadInput checks that the parser rejects files that are
// not PCM wave files.
func TestParseWAVRejectsBadInput(t *testing.T) {
	if _, err := ParseWAV([]byte("RIFF")); err == nil {
		t.Error("ParseWAV() error = nil, want an error for a truncated file")
	}
	if _, err := ParseWAV([]byte("XXXX----WAVE")); err == nil {
		t.Error("ParseWAV() error = nil, want an error for a missing RIFF magic")
	}
	if _, err := ParseWAV([]byte("RIFF----XXXX")); err == nil {
		t.Error("ParseWAV() error = nil, want an error for a missing WAVE magic")
	}
}

// TestCapture records from the real microphone and checks that the result is
// a standard wave file of the expected length.
//
// The test is skipped unless VOXKITE_MIC_SMOKE=1 is set, because it needs
// audio hardware and a granted microphone permission.
func TestCapture(t *testing.T) {
	requireMicSmoke(t)

	cacheRoot, err := CacheRootFromEnv()
	if err != nil {
		t.Fatalf("CacheRootFromEnv() error = %v", err)
	}

	output := OutputPath(cacheRoot, "mic-smoke-capture.wav")
	opts := Options{
		SampleRate: DefaultSampleRate,
		Channels:   DefaultChannels,
		Duration:   captureDuration,
		OutputPath: output,
	}
	if deviceID := selectDevice(t); deviceID != nil {
		opts.DeviceID = deviceID
	}

	result, err := Capture(context.Background(), opts)
	if err != nil {
		t.Fatalf("Capture() error = %v", err)
	}

	t.Logf("sample rate = %d, channels = %d, internal rate = %d, internal channels = %d",
		result.SampleRate, result.Channels, result.InternalSampleRate, result.InternalChannels)
	t.Logf("frames = %d, samples = %d, peak = %.6f, dropped frames = %d",
		result.NumFrames, result.NumSamples, result.Peak, result.DroppedFrames)

	if result.SampleRate != DefaultSampleRate {
		t.Errorf("sample rate = %d, want %d", result.SampleRate, DefaultSampleRate)
	}
	if result.Channels != DefaultChannels {
		t.Errorf("channels = %d, want %d", result.Channels, DefaultChannels)
	}

	wantSamples := int(DefaultSampleRate) * int(captureDuration.Seconds())
	// The backend delivers the audio in periods, so the exact number of
	// frames varies slightly around the requested duration.
	tolerance := wantSamples / 10
	if result.NumSamples < wantSamples-tolerance || result.NumSamples > wantSamples+tolerance {
		t.Errorf("captured %d samples, want %d within %d", result.NumSamples, wantSamples, tolerance)
	}

	data, err := os.ReadFile(output)
	if err != nil {
		t.Fatalf("read recording: %v", err)
	}
	info, err := ParseWAV(data)
	if err != nil {
		t.Fatalf("ParseWAV() error = %v", err)
	}
	if info.SampleRate != int(result.SampleRate) {
		t.Errorf("wav sample rate = %d, want %d", info.SampleRate, result.SampleRate)
	}
	if info.Channels != int(result.Channels) {
		t.Errorf("wav channels = %d, want %d", info.Channels, result.Channels)
	}
	if info.DataBytes != result.NumSamples*2 {
		t.Errorf("wav data bytes = %d, want %d", info.DataBytes, result.NumSamples*2)
	}
}

// TestListCaptureDevices enumerates the capture devices of the audio
// backend. It is skipped unless VOXKITE_MIC_SMOKE=1 is set.
func TestListCaptureDevices(t *testing.T) {
	requireMicSmoke(t)

	devices, err := ListCaptureDevices()
	if err != nil {
		t.Fatalf("ListCaptureDevices() error = %v", err)
	}
	if len(devices) == 0 {
		t.Fatal("ListCaptureDevices() returned no capture devices")
	}
	for _, device := range devices {
		t.Logf("device %q default=%v formats=%v", device.Name, device.IsDefault, device.Formats)
	}
}

// TestCaptureRejectsBadOptions checks the error paths of Capture.
func TestCaptureRejectsBadOptions(t *testing.T) {
	cases := []struct {
		name string
		opts Options
	}{
		{"no sample rate", Options{Channels: 1, Duration: time.Second, OutputPath: "x.wav"}},
		{"no channels", Options{SampleRate: 16000, Duration: time.Second, OutputPath: "x.wav"}},
		{"no duration", Options{SampleRate: 16000, Channels: 1, OutputPath: "x.wav"}},
		{"no output path", Options{SampleRate: 16000, Channels: 1, Duration: time.Second}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Capture(context.Background(), tc.opts); err == nil {
				t.Error("Capture() error = nil, want an error")
			}
		})
	}
}

// selectDevice returns the capture device selected by
// VOXKITE_MIC_SMOKE_DEVICE, or nil when the variable is unset.
func selectDevice(t *testing.T) *malgo.DeviceID {
	t.Helper()

	raw := os.Getenv(EnvMicSmokeDevice)
	if raw == "" {
		return nil
	}
	index, err := strconv.Atoi(raw)
	if err != nil {
		t.Fatalf("%s = %q is not a device index: %v", EnvMicSmokeDevice, raw, err)
	}

	devices, err := ListCaptureDevices()
	if err != nil {
		t.Fatalf("ListCaptureDevices() error = %v", err)
	}
	if index < 0 || index >= len(devices) {
		t.Fatalf("%s = %d is out of range, the backend reports %d capture devices", EnvMicSmokeDevice, index, len(devices))
	}
	t.Logf("using capture device %d (%q)", index, devices[index].Name)

	id := devices[index].ID
	return &id
}

// requireMicSmoke skips the test when the real microphone is not enabled.
func requireMicSmoke(t *testing.T) {
	t.Helper()

	if os.Getenv(EnvMicSmoke) != "1" {
		t.Skipf("skipping: %s is not set to 1, so no real microphone is used", EnvMicSmoke)
	}
}
