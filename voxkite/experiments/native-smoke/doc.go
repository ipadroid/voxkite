// Package nativesmoke contains the G00A native smoke checks for Voxkite.
//
// The package pins the upstream sherpa-onnx-go API surface that the rest of
// the project depends on: an offline SenseVoice recognizer and a Silero voice
// activity detector. Both checks read their models from the directory named by
// the VOXKITE_MODEL_CACHE environment variable.
//
// Every check skips itself when the model cache is absent or incomplete, so the
// default (network-free) test run of this module stays green on machines that
// never downloaded the models. A skipped check proves nothing; only a run that
// actually decoded audio counts as evidence.
package nativesmoke
