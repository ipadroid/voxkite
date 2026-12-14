// Package micsmoke is the G00A-5 experiment that validates the microphone
// capture library selected for Voxkite.
//
// It enumerates the capture devices reported by the audio backend, records a
// short mono PCM16 stream through the library's device callback and writes the
// result as a standard RIFF/WAVE file into the model cache directory (never
// into the repository).
//
// The capture path needs real hardware and, on macOS, a microphone permission
// granted to the process that runs it. Tests therefore skip unless
// VOXKITE_MIC_SMOKE=1 is set; see mic_test.go.
package micsmoke
