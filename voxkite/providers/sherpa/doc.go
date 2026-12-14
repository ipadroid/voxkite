// Package sherpa holds the adapters of the sherpa-onnx native runtime.
//
// The native code is isolated behind the "native" build tag: a build without
// the tag must compile and run without CGO and without the native libraries.
//
//   - With the tag, asr_native.go provides the SenseVoice offline ASR
//     adapter: it loads model.int8.onnx and tokens.txt, decodes 16 kHz mono
//     audio offline, warms the recognizer up on load and reports the
//     provider copy factor through a CopyFactorObserver.
//   - Without the tag, asr_stub.go provides the same exported surface and
//     fails every load with speech.ErrUnsupported, so a non-native binary
//     never pretends to recognise speech.
//
// The exported surface of the two files is intentionally duplicated because
// the build tags are mutually exclusive: a change to one must be mirrored in
// the other. The capabilities both files report are the ones frozen by
// docs/native-contract.md; whether a model can actually be used is decided by
// Load, never by the capability table.
//
//   - With the tag, vad_native.go provides the Silero VAD adapter: it loads
//     silero_vad.onnx, hands the samples to the native detector window by
//     window and maps Feed, Process, Flush, NextSegment and Reset onto it.
//   - Without the tag, vad_stub.go provides the same exported surface and
//     fails every load with speech.ErrUnsupported.
//
// The TTS adapter of the same runtime is added by a later task.
package sherpa
