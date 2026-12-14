// Command micprobe enumerates the capture devices of the audio backend,
// records a short mono PCM16 stream from the default microphone and writes it
// as a RIFF/WAVE file into the Voxkite cache directory.
//
// The microphone permission of the process that runs it has to be granted on
// macOS, otherwise the capture fails with the permission error reported by
// the audio backend.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/gen2brain/malgo"

	micsmoke "github.com/ipadroid/voxkite/experiments/mic-smoke"
)

func main() {
	duration := flag.Duration("duration", 2*time.Second, "length of the recording")
	sampleRate := flag.Uint("sample-rate", uint(micsmoke.DefaultSampleRate), "requested capture rate in Hz")
	channels := flag.Uint("channels", uint(micsmoke.DefaultChannels), "requested channel count")
	device := flag.Int("device", -1, "index of the capture device to use, -1 for the backend default")
	name := flag.String("name", "mic-smoke-capture.wav", "file name of the recording inside the cache directory")
	flag.Parse()

	if err := run(*duration, uint32(*sampleRate), uint32(*channels), *device, *name); err != nil {
		fmt.Fprintf(os.Stderr, "micprobe: %v\n", err)
		os.Exit(1)
	}
}

// run performs the device enumeration and the capture.
func run(duration time.Duration, sampleRate, channels uint32, deviceIndex int, name string) error {
	devices, err := micsmoke.ListCaptureDevices()
	if err != nil {
		return err
	}
	fmt.Printf("capture devices: %d\n", len(devices))
	for i, device := range devices {
		fmt.Printf("  [%d] %s (default=%v)\n", i, device.Name, device.IsDefault)
		for _, format := range device.Formats {
			fmt.Printf("      format=%v channels=%d sample_rate=%d\n", format.Format, format.Channels, format.SampleRate)
		}
	}
	if len(devices) == 0 {
		return fmt.Errorf("the audio backend reports no capture device")
	}

	var deviceID *malgo.DeviceID
	if deviceIndex >= 0 {
		if deviceIndex >= len(devices) {
			return fmt.Errorf("device index %d is out of range, the backend reports %d capture devices", deviceIndex, len(devices))
		}
		id := devices[deviceIndex].ID
		deviceID = &id
	}

	cacheRoot, err := micsmoke.CacheRootFromEnv()
	if err != nil {
		return err
	}
	output := micsmoke.OutputPath(cacheRoot, name)

	result, err := micsmoke.Capture(context.Background(), micsmoke.Options{
		SampleRate: sampleRate,
		Channels:   channels,
		Duration:   duration,
		DeviceID:   deviceID,
		OutputPath: output,
	})
	if err != nil {
		return err
	}

	fmt.Printf("capture: device=%q sample_rate=%d channels=%d internal_sample_rate=%d internal_channels=%d internal_format=%v\n",
		result.DeviceName, result.SampleRate, result.Channels, result.InternalSampleRate, result.InternalChannels, result.InternalFormat)
	fmt.Printf("capture: frames=%d samples=%d peak=%.6f dropped_frames=%d device_stopped=%v stop_callback=%v\n",
		result.NumFrames, result.NumSamples, result.Peak, result.DroppedFrames, result.DeviceStopped, result.StopCallbackFired)
	fmt.Printf("capture: wrote %s (%d bytes)\n", result.OutputPath, result.OutputBytes)
	return nil
}
