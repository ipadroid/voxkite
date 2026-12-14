// Package ttssmoke is the G00A-6 experiment that validates the Kokoro
// text-to-speech model with the sherpa-onnx Go binding.
//
// It loads the offline TTS model from the Voxkite model cache, synthesizes
// English and Chinese sentences and writes the result as a standard RIFF/WAVE
// file. The model files are never stored inside the repository.
//
// The tests need the real model and therefore skip unless VOXKITE_MODEL_CACHE
// names a cache that holds the Kokoro model; see tts_test.go.
package ttssmoke
