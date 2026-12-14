// Command vadprobe feeds a WAV file through the native Silero voice activity
// detector of the locked sherpa-onnx-go version and prints what the API
// actually exposes.
//
// The model files are looked up in the directory named by VOXKITE_MODEL_CACHE
// unless -cache is given.
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"strings"

	nativesmoke "github.com/ipadroid/voxkite/experiments/native-smoke"
)

func main() {
	log.SetFlags(0)
	log.SetPrefix("vadprobe: ")

	cache := flag.String("cache", os.Getenv(nativesmoke.EnvModelCache), "model cache root directory")
	wav := flag.String("wav", "", "WAV file to probe (default: the upstream VAD sample recording)")
	window := flag.Int("window", 512, "inference window size in samples")
	sampleRate := flag.Int("sample-rate", 16000, "sample rate of the input in Hz")
	threshold := flag.Float64("threshold", 0.5, "speech probability threshold")
	flag.Parse()

	if *cache == "" {
		log.Fatalf("%s is not set; run voxkite/scripts/fetch-models.sh first", nativesmoke.EnvModelCache)
	}

	paths := nativesmoke.ResolvePaths(*cache)
	if missing := paths.Missing(); len(missing) > 0 {
		log.Fatalf("model cache %s is incomplete: %s", *cache, strings.Join(missing, ", "))
	}

	wavPath := *wav
	if wavPath == "" {
		wavPath = paths.VADFixtureWAV
	}

	cfg := nativesmoke.DefaultSileroVADConfig(paths.SileroVADModel)
	cfg.WindowSize = *window
	cfg.SampleRate = *sampleRate
	cfg.Threshold = float32(*threshold)

	probe, err := nativesmoke.ProbeVAD(cfg, wavPath)
	if err != nil {
		log.Fatalf("%v", err)
	}

	fmt.Printf("wave:              %s\n", wavPath)
	fmt.Printf("window size:       %d samples\n", probe.Config.WindowSize)
	fmt.Printf("sample rate:       %d Hz\n", probe.Config.SampleRate)
	fmt.Printf("threshold:         %v\n", probe.Config.Threshold)
	fmt.Printf("windows fed:       %d\n", probe.NumWindows)
	fmt.Printf("speech windows:    %d\n", probe.NumSpeechWindows)
	fmt.Printf("segments (pre):    %d\n", len(probe.SegmentsBeforeFlush))
	fmt.Printf("segments (flush):  %d\n", len(probe.SegmentsAfterFlush))
	for i, segment := range probe.SegmentsAfterFlush {
		fmt.Printf("  segment %d: start=%d samples=%d duration=%.3fs\n",
			i, segment.Start, segment.NumSamples, segment.DurationSeconds)
	}
	fmt.Printf("detector methods:  %s\n", strings.Join(probe.DetectorMethods, ", "))
	fmt.Printf("config fields:     %s\n", strings.Join(probe.ConfigFields, ", "))
	fmt.Printf("threshold fields:  %s\n", strings.Join(probe.ThresholdFields, ", "))
}
