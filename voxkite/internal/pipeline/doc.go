// Package pipeline orchestrates the transcription pipeline of a session.
//
// It turns the admitted audio into closed speech segments, schedules their
// decoding on the heavy lane of the scheduler, commits the results in the
// order of the segments, assembles the raw text and drains the admitted work
// when the session finishes.
//
// The pipeline is the engine of a session: it implements session.Engine and
// is driven by the session actor. It never performs a native call itself:
// the decoding runs in a scheduler task and the result comes back through
// the sink of the session.
package pipeline
