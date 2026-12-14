package micsmoke

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
	"unsafe"

	"github.com/gen2brain/malgo"
)

// DefaultSampleRate is the capture rate used by the Voxkite pipeline. It
// matches the 16 kHz rate the Silero VAD model requires.
const DefaultSampleRate uint32 = 16000

// DefaultChannels is the channel count requested for the capture. The Voxkite
// ASR path consumes mono audio.
const DefaultChannels uint32 = 1

// Options configures a single capture.
//
// The zero value is not usable: SampleRate and Channels must be set.
type Options struct {
	// SampleRate is the requested capture rate in Hz.
	SampleRate uint32
	// Channels is the requested number of channels.
	Channels uint32
	// Duration is the wall-clock length of the recording.
	Duration time.Duration
	// DeviceID selects the capture device. A nil value selects the backend
	// default device.
	DeviceID *malgo.DeviceID
	// OutputPath is the file the recording is written to as a RIFF/WAVE file.
	// It is required.
	OutputPath string
}

// Device describes one capture device reported by the audio backend.
type Device struct {
	// ID is the backend identifier of the device.
	ID malgo.DeviceID
	// Name is the human readable device name.
	Name string
	// IsDefault reports whether the backend marks this device as its default
	// capture device.
	IsDefault bool
	// Formats lists the native formats the backend reports for the device.
	Formats []Format
}

// Format describes one native sample format of a capture device.
type Format struct {
	// Format is the sample format code of the backend.
	Format malgo.FormatType
	// Channels is the channel count of the format.
	Channels uint32
	// SampleRate is the sample rate in Hz of the format.
	SampleRate uint32
}

// Result reports what a capture produced.
type Result struct {
	// SampleRate is the rate the backend actually delivered, in Hz.
	SampleRate uint32
	// Channels is the channel count the backend actually delivered.
	Channels uint32
	// RequestedSampleRate is the rate that was asked for.
	RequestedSampleRate uint32
	// RequestedChannels is the channel count that was asked for.
	RequestedChannels uint32
	// InternalSampleRate is the rate the backend used natively, before any
	// conversion the library performed.
	InternalSampleRate uint32
	// InternalChannels is the channel count the backend used natively.
	InternalChannels uint32
	// InternalFormat is the sample format the backend used natively.
	InternalFormat malgo.FormatType
	// NumSamples is the number of 16 bit samples captured.
	NumSamples int
	// NumFrames is the number of sample frames captured.
	NumFrames int
	// Peak is the largest absolute sample value, normalized to [0, 1].
	Peak float64
	// DroppedFrames is the number of frames that were expected from the
	// elapsed capture time but never delivered by the backend.
	DroppedFrames int
	// DeviceStopped reports whether the backend stopped the device on its own
	// during the capture, which happens when the device is unplugged. It is
	// false when the capture was stopped by this package.
	DeviceStopped bool
	// StopCallbackFired reports whether the library invoked the stop callback
	// at all. The callback also runs for an explicit stop, so it does not by
	// itself indicate a device failure.
	StopCallbackFired bool
	// OutputPath is the file the recording was written to.
	OutputPath string
	// OutputBytes is the size of the written RIFF/WAVE file.
	OutputBytes int
	// DeviceName is the name of the capture device that was used. It is
	// "<backend default>" when the backend default device was used.
	DeviceName string
}

// ListCaptureDevices returns the capture devices the audio backend reports.
// It returns an error when the backend cannot be initialized or the device
// list cannot be read.
func ListCaptureDevices() ([]Device, error) {
	allocated, err := malgo.InitContext(nil, malgo.ContextConfig{}, nil)
	if err != nil {
		return nil, fmt.Errorf("micsmoke: init audio context: %w", err)
	}
	defer func() {
		_ = allocated.Uninit()
		allocated.Free()
	}()

	infos, err := allocated.Devices(malgo.Capture)
	if err != nil {
		return nil, fmt.Errorf("micsmoke: list capture devices: %w", err)
	}

	devices := make([]Device, 0, len(infos))
	for i := range infos {
		info := infos[i]
		formats := make([]Format, 0, len(info.Formats))
		for _, f := range info.Formats {
			formats = append(formats, Format{Format: f.Format, Channels: f.Channels, SampleRate: f.SampleRate})
		}
		devices = append(devices, Device{
			ID:        info.ID,
			Name:      info.Name(),
			IsDefault: info.IsDefault != 0,
			Formats:   formats,
		})
	}
	return devices, nil
}

// Capture records from the microphone and writes the result to
// opts.OutputPath as a mono PCM16 RIFF/WAVE file.
//
// The recording stops when the requested duration elapsed or when ctx is
// cancelled, whichever happens first. A cancelled context is not an error:
// the partial recording is still written and returned.
func Capture(ctx context.Context, opts Options) (Result, error) {
	if opts.SampleRate == 0 {
		return Result{}, errors.New("micsmoke: SampleRate must be set")
	}
	if opts.Channels == 0 {
		return Result{}, errors.New("micsmoke: Channels must be set")
	}
	if opts.Duration <= 0 {
		return Result{}, errors.New("micsmoke: Duration must be positive")
	}
	if opts.OutputPath == "" {
		return Result{}, errors.New("micsmoke: OutputPath must be set")
	}

	allocated, err := malgo.InitContext(nil, malgo.ContextConfig{}, nil)
	if err != nil {
		return Result{}, fmt.Errorf("micsmoke: init audio context: %w", err)
	}
	defer func() {
		_ = allocated.Uninit()
		allocated.Free()
	}()

	config := malgo.DefaultDeviceConfig(malgo.Capture)
	config.SampleRate = opts.SampleRate
	config.Capture.Format = malgo.FormatS16
	config.Capture.Channels = opts.Channels
	config.PeriodSizeInMilliseconds = 20
	config.Periods = 3
	config.Alsa.NoMMap = 1
	deviceName := "<backend default>"
	var deviceIDPointer unsafe.Pointer
	if opts.DeviceID != nil {
		deviceIDPointer = opts.DeviceID.Pointer()
		config.Capture.DeviceID = deviceIDPointer
		deviceName = lookupDeviceName(allocated.Context, *opts.DeviceID)
	}

	var (
		mu                sync.Mutex
		pcm               []byte
		frames            int
		peak              int
		deviceStopped     bool
		stopCallbackFired bool
		stopRequested     bool
	)

	onData := func(_, input []byte, frameCount uint32) {
		if len(input) == 0 {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		pcm = append(pcm, input...)
		frames += int(frameCount)
		if p := int16Peak(input); p > peak {
			peak = p
		}
	}
	onStop := func() {
		mu.Lock()
		defer mu.Unlock()
		stopCallbackFired = true
		if !stopRequested {
			deviceStopped = true
		}
	}

	device, err := malgo.InitDevice(allocated.Context, config, malgo.DeviceCallbacks{
		Data: onData,
		Stop: onStop,
	})
	// The library copied the device identifier into its own configuration, so
	// the allocation made by DeviceID.Pointer() can be released now.
	freeDeviceID(deviceIDPointer)
	if err != nil {
		return Result{}, fmt.Errorf("micsmoke: init capture device: %w", err)
	}

	if err := device.Start(); err != nil {
		device.Uninit()
		return Result{}, fmt.Errorf("micsmoke: start capture device: %w", err)
	}

	timer := time.NewTimer(opts.Duration)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
	}

	mu.Lock()
	stopRequested = true
	mu.Unlock()

	if err := device.Stop(); err != nil {
		device.Uninit()
		return Result{}, fmt.Errorf("micsmoke: stop capture device: %w", err)
	}

	// The negotiated format has to be read before Uninit releases the
	// underlying device.
	result := Result{
		SampleRate:          device.SampleRate(),
		Channels:            device.CaptureChannels(),
		InternalSampleRate:  device.CaptureInternalSampleRate(),
		InternalChannels:    device.CaptureInternalChannels(),
		InternalFormat:      device.CaptureInternalFormat(),
		RequestedSampleRate: opts.SampleRate,
		RequestedChannels:   opts.Channels,
		DeviceName:          deviceName,
	}
	device.Uninit()

	mu.Lock()
	result.NumFrames = frames
	result.NumSamples = len(pcm) / 2
	result.Peak = float64(peak) / 32768.0
	result.DeviceStopped = deviceStopped
	result.StopCallbackFired = stopCallbackFired
	audio := pcm
	mu.Unlock()

	expectedFrames := int(opts.Duration.Seconds() * float64(opts.SampleRate))
	if expectedFrames > result.NumFrames {
		result.DroppedFrames = expectedFrames - result.NumFrames
	}

	if err := writeWAVFile(opts.OutputPath, int(result.SampleRate), int(result.Channels), audio); err != nil {
		return result, err
	}
	info, err := os.Stat(opts.OutputPath)
	if err != nil {
		return result, fmt.Errorf("micsmoke: stat recording: %w", err)
	}
	result.OutputPath = opts.OutputPath
	result.OutputBytes = int(info.Size())

	return result, nil
}

// lookupDeviceName returns the name of the capture device with the given
// identifier. It returns an empty string when the device is unknown.
func lookupDeviceName(ctx malgo.Context, id malgo.DeviceID) string {
	infos, err := ctx.Devices(malgo.Capture)
	if err != nil {
		return ""
	}
	for i := range infos {
		if infos[i].ID == id {
			return infos[i].Name()
		}
	}
	return ""
}

// int16Peak returns the largest absolute value of a little-endian PCM16
// buffer. It assumes the buffer holds a whole number of samples.
func int16Peak(pcm []byte) int {
	peak := 0
	for i := 0; i+1 < len(pcm); i += 2 {
		// The conversion to int happens before the negation so that the
		// most negative sample (-32768) does not overflow.
		sample := int(int16(uint16(pcm[i]) | uint16(pcm[i+1])<<8))
		if sample < 0 {
			sample = -sample
		}
		if sample > peak {
			peak = sample
		}
	}
	return peak
}

// writeWAVFile writes a PCM16 RIFF/WAVE file to path, creating the parent
// directory when needed.
func writeWAVFile(path string, sampleRate, channels int, pcm []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("micsmoke: create output directory: %w", err)
	}
	data, err := EncodeWAV(sampleRate, channels, pcm)
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("micsmoke: write recording: %w", err)
	}
	return nil
}
