// Package audio holds the pure Go audio primitives of Voxkite: PCM16 and
// float32 conversion, downmixing, a streaming WAV reader and writer, a
// streaming resampler and a bounded ring buffer.
//
// Nothing in this package allocates memory proportional to the length of a
// stream, and nothing here depends on a native library or the network.
package audio
