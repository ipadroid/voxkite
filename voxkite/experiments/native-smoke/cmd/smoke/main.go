// Command smoke decodes a WAV file with the offline SenseVoice recognizer of
// the locked sherpa-onnx-go version and prints the recognized text.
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
	log.SetPrefix("smoke: ")

	cache := flag.String("cache", os.Getenv(nativesmoke.EnvModelCache), "model cache root directory")
	wav := flag.String("wav", "", "WAV file to decode (default: the upstream SenseVoice sample recordings)")
	threads := flag.Int("threads", 1, "number of ONNX Runtime threads")
	itn := flag.Int("itn", 1, "enable inverse text normalization (1 or 0)")
	flag.Parse()

	if *cache == "" {
		log.Fatalf("%s is not set; run voxkite/scripts/fetch-models.sh first", nativesmoke.EnvModelCache)
	}

	paths := nativesmoke.ResolvePaths(*cache)
	if missing := paths.Missing(); len(missing) > 0 {
		log.Fatalf("model cache %s is incomplete: %s", *cache, strings.Join(missing, ", "))
	}

	opts := nativesmoke.SenseVoiceOptions{
		Model:      paths.SenseVoiceModel,
		Tokens:     paths.SenseVoiceTokens,
		NumThreads: *threads,
		UseITN:     *itn,
	}

	wavs := []string{*wav}
	if *wav == "" {
		wavs = nil
		for _, name := range []string{"en", "zh", "ja", "ko", "yue"} {
			wavs = append(wavs, paths.SenseVoiceFixtureWAV(name))
		}
	}

	failed := false
	for _, path := range wavs {
		result, err := nativesmoke.RecognizeSenseVoice(opts, path)
		if err != nil {
			log.Printf("%s: %v", path, err)
			failed = true
			continue
		}
		fmt.Printf("%s\n  text:    %q\n  lang:    %q\n  emotion: %q\n  event:   %q\n",
			path, result.Text, result.Lang, result.Emotion, result.Event)
	}

	if failed {
		os.Exit(1)
	}
}
