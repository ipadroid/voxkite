// Package session implements the session actor of Voxkite.
//
// A session owns the lifecycle state machine, the event sequence numbers and
// the atomic admission of the audio. The heavy work — the segmentation, the
// decoding and the text post-processing — lives in the engine, which the
// session drives through the Engine interface.
//
// The actor never performs a native call: the engine hands that work to the
// scheduler and reports its results through the Sink. The actor therefore
// never blocks on an inference and can always answer a Feed, a Finish or a
// Cancel.
package session
