// Package segmenter implements the custom segmentation state machine.
//
// The state machine turns a stream of per-frame VAD decisions into closed
// speech segments:
//
//	IDLE -> CANDIDATE -> SPEECH -> TAIL -> IDLE
//
// IDLE keeps only the most recent pre-roll audio, CANDIDATE holds speech
// that is not confirmed yet, SPEECH collects confirmed speech and TAIL
// accumulates the silence that closes the segment.
//
// The segmenter is the single segmentation authority of a session when the
// segmentation mode is custom. It is not safe for concurrent use: the caller
// must serialize Process, Flush and Reset.
package segmenter
