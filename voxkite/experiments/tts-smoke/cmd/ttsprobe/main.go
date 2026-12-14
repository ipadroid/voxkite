// Command ttsprobe synthesizes speech with the Kokoro model from the Voxkite
// model cache and writes the result as RIFF/WAVE files.
//
// It prints the sample rate, the voice count, the number of samples and the
// generation time of every utterance.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	ttssmoke "github.com/ipadroid/voxkite/experiments/tts-smoke"
)

func main() {
	threads := flag.Int("threads", 1, "number of threads the model uses")
	sid := flag.Int("sid", 0, "id of the voice to use")
	speed := flag.Float64("speed", 1.0, "speech speed, 1.0 is the normal speed")
	useDataDir := flag.Bool("data-dir", true, "pass the espeak-ng data directory to the model")
	outDir := flag.String("out-dir", "", "directory for the wave files, defaults to the model cache")
	listVoices := flag.Bool("list-voices", false, "print the voice list and exit")
	flag.Parse()

	if err := run(*threads, *sid, float32(*speed), *useDataDir, *outDir, *listVoices); err != nil {
		fmt.Fprintf(os.Stderr, "ttsprobe: %v\n", err)
		os.Exit(1)
	}
}

// run loads the model and synthesizes the probe sentences.
func run(threads int, sid int, speed float32, useDataDir bool, outDir string, listVoices bool) error {
	cacheRoot, err := ttssmoke.CacheRootFromEnv()
	if err != nil {
		return err
	}
	paths := ttssmoke.ResolvePaths(cacheRoot)
	if missing := paths.Missing(); len(missing) > 0 {
		return fmt.Errorf("the model cache %s is incomplete: %v", cacheRoot, missing)
	}

	options := ttssmoke.Options{
		Model:      paths.Model,
		Voices:     paths.Voices,
		Tokens:     paths.Tokens,
		Lexicon:    paths.Lexicon(),
		NumThreads: threads,
	}
	if useDataDir {
		options.DataDir = paths.ESpeakDataDir
	}

	synthesizer, err := ttssmoke.New(options)
	if err != nil {
		return err
	}
	defer synthesizer.Close()

	fmt.Printf("model: sample_rate=%d speakers=%d\n", synthesizer.SampleRate(), synthesizer.NumSpeakers())

	if listVoices {
		for id, name := range ttssmoke.VoiceNames {
			fmt.Printf("  %3d %-10s %s\n", id, name, ttssmoke.VoiceLanguage(name))
		}
		return nil
	}

	directory := outDir
	if directory == "" {
		directory = filepath.Join(cacheRoot, "tts-smoke")
	}

	utterances := []struct {
		name string
		text string
	}{
		{"en", "The Voxkite speech pipeline listens to the microphone and answers in a calm voice."},
		{"zh", "小米的核心价值观是什么？答案是真诚热爱！"},
	}

	for _, utterance := range utterances {
		result, err := synthesizer.Synthesize(context.Background(), utterance.text, sid, speed)
		if err != nil {
			return fmt.Errorf("synthesize %s: %w", utterance.name, err)
		}
		path := filepath.Join(directory, fmt.Sprintf("kokoro-%s.wav", utterance.name))
		if err := ttssmoke.WriteWAV(path, result.SampleRate, result.Samples); err != nil {
			return err
		}
		fmt.Printf("%s: sample_rate=%d samples=%d duration=%.3fs peak=%.6f elapsed=%s file=%s\n",
			utterance.name, result.SampleRate, result.NumSamples, result.Duration.Seconds(),
			result.Peak, result.Elapsed.Round(time.Millisecond), path)
	}
	return nil
}
