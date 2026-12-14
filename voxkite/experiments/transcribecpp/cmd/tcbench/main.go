// Command tcbench measures the upstream transcribe.cpp command line tool on
// a fixed corpus and prints the result as JSON. It is an experiment of the
// feasibility task G26-1. It is never part of the product build.
//
// Usage:
//
//	tcbench -binary <transcribe-cli> -model <model.gguf> -wav <audio.wav> [flags]
//
// The tool is run as an external process, so the measurement covers the
// same boundary a future adapter would cross: process start, model load,
// decode and exit.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"

	transcribecpp "github.com/ipadroid/voxkite/experiments/transcribecpp"
)

func main() {
	binary := flag.String("binary", "", "path of the transcribe-cli executable")
	model := flag.String("model", "", "path of the GGUF model file")
	wav := flag.String("wav", "", "path of the 16 kHz mono PCM WAV file")
	threads := flag.Int("threads", 1, "CPU thread count")
	language := flag.String("language", "", "language hint, empty means auto detect")
	itn := flag.Bool("itn", false, "enable inverse text normalisation")
	repeat := flag.Int("repeat", 1, "decode repetitions inside one process")
	runs := flag.Int("runs", 1, "number of processes to run")
	flag.Parse()

	if *binary == "" || *model == "" || *wav == "" {
		fmt.Fprintln(os.Stderr, "tcbench: -binary, -model and -wav are required")
		os.Exit(2)
	}
	if *runs < 1 {
		fmt.Fprintln(os.Stderr, "tcbench: -runs must be at least one")
		os.Exit(2)
	}

	type report struct {
		Results []transcribecpp.Result `json:"results"`
	}
	rep := report{Results: make([]transcribecpp.Result, 0, *runs)}
	for i := 0; i < *runs; i++ {
		res, err := transcribecpp.Run(context.Background(), transcribecpp.Config{
			Binary:   *binary,
			Model:    *model,
			WAV:      *wav,
			Threads:  *threads,
			Language: *language,
			ITN:      *itn,
			Repeat:   *repeat,
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "tcbench: run %d: %v\n", i+1, err)
			os.Exit(1)
		}
		rep.Results = append(rep.Results, res)
	}

	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(rep); err != nil {
		fmt.Fprintf(os.Stderr, "tcbench: encode the report: %v\n", err)
		os.Exit(1)
	}
}
