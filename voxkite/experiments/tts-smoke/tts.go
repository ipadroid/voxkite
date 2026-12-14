package ttssmoke

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"time"

	sherpa "github.com/k2-fsa/sherpa-onnx-go/v2/sherpa_onnx"
)

// Options configures the offline TTS instance.
type Options struct {
	// Model is the path of the Kokoro ONNX model.
	Model string
	// Voices is the path of the Kokoro voices file.
	Voices string
	// Tokens is the path of the Kokoro tokens file.
	Tokens string
	// Lexicon is the comma separated list of pronunciation lexicons.
	Lexicon string
	// DataDir is the path of the espeak-ng data directory. It is optional.
	DataDir string
	// NumThreads is the number of threads the model uses.
	NumThreads int
}

// Synthesizer is an offline Kokoro text-to-speech instance.
//
// The instance owns the native object and releases it in Close. It is not safe
// for concurrent use.
type Synthesizer struct {
	tts *sherpa.OfflineTts
}

// New loads the Kokoro model and returns a synthesizer for it.
//
// It fails when a required path is missing or when the native library cannot
// load the model.
func New(opts Options) (*Synthesizer, error) {
	if opts.Model == "" || opts.Voices == "" || opts.Tokens == "" {
		return nil, errors.New("ttssmoke: Model, Voices and Tokens must be set")
	}
	for _, path := range []string{opts.Model, opts.Voices, opts.Tokens} {
		if _, err := os.Stat(path); err != nil {
			return nil, fmt.Errorf("ttssmoke: %w", err)
		}
	}
	if opts.NumThreads <= 0 {
		opts.NumThreads = 1
	}

	config := &sherpa.OfflineTtsConfig{
		Model: sherpa.OfflineTtsModelConfig{
			Kokoro: sherpa.OfflineTtsKokoroModelConfig{
				Model:       opts.Model,
				Voices:      opts.Voices,
				Tokens:      opts.Tokens,
				Lexicon:     opts.Lexicon,
				DataDir:     opts.DataDir,
				LengthScale: 1.0,
			},
			NumThreads: opts.NumThreads,
		},
		MaxNumSentences: 1,
	}

	tts := sherpa.NewOfflineTts(config)
	if tts == nil {
		return nil, fmt.Errorf("ttssmoke: the native library could not load the Kokoro model from %s", opts.Model)
	}
	return &Synthesizer{tts: tts}, nil
}

// Close releases the native object. It is safe to call Close more than once.
func (s *Synthesizer) Close() {
	if s == nil || s.tts == nil {
		return
	}
	sherpa.DeleteOfflineTts(s.tts)
	s.tts = nil
}

// NumSpeakers returns the number of voices the loaded model provides.
func (s *Synthesizer) NumSpeakers() int {
	return s.tts.NumSpeakers()
}

// SampleRate returns the sample rate of the generated audio in Hz.
func (s *Synthesizer) SampleRate() int {
	return s.tts.SampleRate()
}

// Result describes one synthesized utterance.
type Result struct {
	// SampleRate is the sample rate of the audio in Hz.
	SampleRate int
	// NumSamples is the number of samples of the audio.
	NumSamples int
	// Duration is the length of the audio.
	Duration time.Duration
	// Peak is the largest absolute sample value of the audio.
	Peak float64
	// Elapsed is the wall-clock time the synthesis took.
	Elapsed time.Duration
	// Cancelled reports whether the synthesis was stopped by the progress
	// callback.
	Cancelled bool
	// Samples holds the generated audio, normalized to [-1, 1].
	Samples []float32
}

// Synthesize generates speech for text with the voice sid.
//
// A speed of zero or less means the normal speed of the model. The generation
// is stopped early when ctx is cancelled; the Kokoro generation reports its
// progress once per sentence, so a single sentence cannot be shortened.
func (s *Synthesizer) Synthesize(ctx context.Context, text string, sid int, speed float32) (Result, error) {
	if text == "" {
		return Result{}, errors.New("ttssmoke: the text must not be empty")
	}
	if sid < 0 || sid >= s.NumSpeakers() {
		return Result{}, fmt.Errorf("ttssmoke: voice %d is out of range, the model has %d voices", sid, s.NumSpeakers())
	}
	if speed <= 0 {
		speed = 1.0
	}

	config := &sherpa.GenerationConfig{
		Sid:   sid,
		Speed: speed,
	}

	var cancelled bool
	callback := func(samples []float32, _ float32) bool {
		select {
		case <-ctx.Done():
			cancelled = true
			return false
		default:
			return true
		}
	}

	start := time.Now()
	audio := s.tts.GenerateWithConfig(text, config, callback)
	elapsed := time.Since(start)

	if audio == nil {
		return Result{}, errors.New("ttssmoke: the native library returned no audio")
	}

	result := Result{
		SampleRate: audio.SampleRate,
		NumSamples: len(audio.Samples),
		Elapsed:    elapsed,
		Cancelled:  cancelled,
		Samples:    audio.Samples,
	}
	if audio.SampleRate > 0 {
		result.Duration = time.Duration(float64(len(audio.Samples)) / float64(audio.SampleRate) * float64(time.Second))
	}
	for _, sample := range audio.Samples {
		if math.Abs(float64(sample)) > result.Peak {
			result.Peak = math.Abs(float64(sample))
		}
	}
	return result, nil
}

// WriteWAV writes the float samples as a 16 bit PCM RIFF/WAVE file.
//
// Samples outside of [-1, 1] are clipped.
func WriteWAV(path string, sampleRate int, samples []float32) error {
	if sampleRate <= 0 {
		return fmt.Errorf("ttssmoke: invalid sample rate %d", sampleRate)
	}

	pcm := make([]byte, len(samples)*2)
	for i, sample := range samples {
		value := sample
		if value > 1 {
			value = 1
		}
		if value < -1 {
			value = -1
		}
		binary.LittleEndian.PutUint16(pcm[i*2:i*2+2], uint16(int16(math.Round(float64(value)*32767))))
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("ttssmoke: create output directory: %w", err)
	}

	const headerSize = 44
	out := make([]byte, headerSize+len(pcm))
	copy(out[0:4], "RIFF")
	binary.LittleEndian.PutUint32(out[4:8], uint32(36+len(pcm)))
	copy(out[8:12], "WAVE")
	copy(out[12:16], "fmt ")
	binary.LittleEndian.PutUint32(out[16:20], 16)
	binary.LittleEndian.PutUint16(out[20:22], 1) // PCM
	binary.LittleEndian.PutUint16(out[22:24], 1) // mono
	binary.LittleEndian.PutUint32(out[24:28], uint32(sampleRate))
	binary.LittleEndian.PutUint32(out[28:32], uint32(sampleRate*2))
	binary.LittleEndian.PutUint16(out[32:34], 2)
	binary.LittleEndian.PutUint16(out[34:36], 16)
	copy(out[36:40], "data")
	binary.LittleEndian.PutUint32(out[40:44], uint32(len(pcm)))
	copy(out[44:], pcm)

	if err := os.WriteFile(path, out, 0o644); err != nil {
		return fmt.Errorf("ttssmoke: write wave file: %w", err)
	}
	return nil
}
