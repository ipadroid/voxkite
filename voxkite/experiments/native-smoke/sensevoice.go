package nativesmoke

import (
	"errors"
	"fmt"

	sherpa "github.com/k2-fsa/sherpa-onnx-go/v2/sherpa_onnx"
)

// SenseVoiceOptions configures the offline SenseVoice recognizer.
type SenseVoiceOptions struct {
	// Model is the path of the SenseVoice ONNX model.
	Model string
	// Tokens is the path of the SenseVoice tokens file.
	Tokens string
	// NumThreads is the number of ONNX Runtime worker threads.
	NumThreads int
	// UseITN enables inverse text normalization. It is 1 or 0.
	UseITN int
}

// Recognition is the outcome of one offline decoding pass.
type Recognition struct {
	// Text is the transcript as returned by the model. For SenseVoice it
	// carries the leading language/emotion/event tags.
	Text string
	// Lang is the detected language, empty when the model reports none.
	Lang string
	// Emotion is the detected emotion, empty when the model reports none.
	Emotion string
	// Event is the detected audio event, empty when the model reports none.
	Event string
	// Tokens are the recognized tokens.
	Tokens []string
	// Timestamps are the per-token timestamps in seconds.
	Timestamps []float32
	// SampleRate is the sample rate of the decoded waveform.
	SampleRate int
	// NumSamples is the number of samples fed to the recognizer.
	NumSamples int
}

// RecognizeSenseVoice decodes wavPath with an offline SenseVoice recognizer.
//
// The recognizer is created, used and destroyed inside this call so that the
// caller never owns a native handle.
func RecognizeSenseVoice(opts SenseVoiceOptions, wavPath string) (Recognition, error) {
	if opts.Model == "" || opts.Tokens == "" {
		return Recognition{}, errors.New("sensevoice: model and tokens paths are required")
	}
	if opts.NumThreads <= 0 {
		opts.NumThreads = 1
	}
	if opts.UseITN != 0 {
		opts.UseITN = 1
	}

	wave := sherpa.ReadWave(wavPath)
	if wave == nil {
		return Recognition{}, fmt.Errorf("sensevoice: cannot read wave %q", wavPath)
	}
	if len(wave.Samples) == 0 {
		return Recognition{}, fmt.Errorf("sensevoice: wave %q has no samples", wavPath)
	}

	config := sherpa.OfflineRecognizerConfig{}
	config.FeatConfig.SampleRate = wave.SampleRate
	config.FeatConfig.FeatureDim = 80
	config.ModelConfig.SenseVoice.Model = opts.Model
	config.ModelConfig.SenseVoice.UseInverseTextNormalization = opts.UseITN
	config.ModelConfig.Tokens = opts.Tokens
	config.ModelConfig.NumThreads = opts.NumThreads
	config.ModelConfig.Provider = "cpu"
	config.ModelConfig.ModelingUnit = "cjkchar"
	config.DecodingMethod = "greedy_search"

	recognizer := sherpa.NewOfflineRecognizer(&config)
	if recognizer == nil {
		return Recognition{}, fmt.Errorf("sensevoice: cannot create recognizer for model %q", opts.Model)
	}
	defer sherpa.DeleteOfflineRecognizer(recognizer)

	stream := sherpa.NewOfflineStream(recognizer)
	if stream == nil {
		return Recognition{}, errors.New("sensevoice: cannot create offline stream")
	}
	defer sherpa.DeleteOfflineStream(stream)

	stream.AcceptWaveform(wave.SampleRate, wave.Samples)
	recognizer.Decode(stream)

	result := stream.GetResult()
	if result == nil {
		return Recognition{}, errors.New("sensevoice: recognizer returned no result")
	}

	return Recognition{
		Text:       result.Text,
		Lang:       result.Lang,
		Emotion:    result.Emotion,
		Event:      result.Event,
		Tokens:     result.Tokens,
		Timestamps: result.Timestamps,
		SampleRate: wave.SampleRate,
		NumSamples: len(wave.Samples),
	}, nil
}
