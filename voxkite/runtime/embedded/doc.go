// Package embedded implements the in-process speech runtime of Voxkite.
//
// The runtime composes the four building blocks of the design into one
// speech.Runtime:
//
//   - the provider SPIs (asr, vad and, optionally, tts), which are injected
//     by the caller, never by the runtime itself;
//   - the model lifecycle manager, which loads a model on demand, hands out
//     reference counted leases and unloads the models that are not used any
//     more;
//   - the scheduler, which owns the single heavy inference slot of v1;
//   - the session actor and the pipeline, which turn admitted audio into
//     transcript segments.
//
// The package never imports a native library: the providers that do live
// behind the "native" build tag and are injected by the caller. A build
// without the tag therefore runs everywhere, it simply cannot load the
// models of a native provider.
//
// The capability table of a provider describes the model family, not the
// availability of the runtime. Whether a model can actually be used is
// decided by the Load call of the provider: a provider that cannot load a
// model fails with speech.ErrUnsupported and the runtime reports that error
// unchanged. The runtime never claims that a model works because a
// capability table says so.
//
// The runtime is safe for concurrent use. Start is idempotent, Close is
// idempotent and a closed runtime must not be reused.
//
// # The size of the frames
//
// A caller of NewSession may hand frames of any size to a session: the
// pipeline keeps the samples that no detection frame has covered yet, so a
// detection frame may reach back into an earlier frame. The runtime reads
// its own streams in chunks that are a whole number of detection windows
// long, which keeps the detection in step with the chunk boundaries, but
// that is an optimization and not a requirement of the session.
package embedded
