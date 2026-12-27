package speech

import (
	"context"
	"io"
)

// Runtime is the top-level entry point. Implementations: embedded, worker and
// remote. Start must be called before any other method and is idempotent;
// Close is idempotent and a closed Runtime must not be reused.
type Runtime interface {
	// Start prepares the runtime. It returns an error if the runtime cannot
	// serve requests; calling Start twice is a no-op.
	Start(context.Context) error
	// Transcribe transcribes a complete audio stream.
	Transcribe(context.Context, TranscribeRequest) (Transcript, error)
	// NewSession opens a streaming session.
	NewSession(context.Context, SessionConfig) (Session, error)
	// Synthesize converts text to speech. Runtimes without TTS return
	// ErrUnsupported.
	Synthesize(context.Context, SynthesizeRequest) (AudioStream, error)
	// Capabilities reports what the runtime can currently do.
	Capabilities(context.Context) (Capabilities, error)
	// Close stops the runtime, draining or cancelling outstanding work.
	Close() error
}

// Session is a single streaming transcription. There is one writer (Feed and
// Finish are serialised by the session; Cancel may be called concurrently),
// one event consumer and one terminal outcome.
type Session interface {
	// Feed admits a frame and returns ownership of the caller's buffer.
	// A successful return confirms admission at the session's negotiated
	// boundary. A failed return means the frame was not consumed unless the
	// error matches ErrAudioAdmissionUnknown.
	Feed(ctx context.Context, frame AudioFrame) error
	// Events returns the event channel. It is closed after the terminal
	// event. The consumer must keep reading; only provisional partials and
	// optional statistics may be dropped or coalesced.
	Events() <-chan Event
	// Finish stops admission, flushes the segmenter, drains admitted work
	// and returns the final transcript. Calling Finish again returns the
	// same result. A context expiry stops the wait, it does not cancel.
	Finish(ctx context.Context) (Transcript, error)
	// Cancel discards uncommitted audio and pending results.
	Cancel() error
	// Close cancels an unfinished session and releases its resources.
	Close() error
}

// TranscribeRequest is the input of Runtime.Transcribe.
type TranscribeRequest struct {
	// WordTimestamps requests the offline English raw word timeline.
	WordTimestamps bool
	// Model is the catalog id of the model to use.
	Model string
	// Language is a language hint; "" or "auto" lets the provider decide.
	Language string
	// Mode selects post-processing. Empty means ModeRaw.
	Mode Mode
	// Purpose declares the use of the transcript. Empty means PurposeGeneral.
	Purpose Purpose
	// Audio is a WAV (RIFF, PCM16) stream. It is parsed incrementally and is
	// never buffered in full. When Audio is nil the caller must set Format
	// and use a session instead; a nil Audio returns INVALID_ARGUMENT.
	Audio io.Reader
	// Format describes Audio when it is not a WAV container.
	Format AudioFormat
}

// SessionConfig is the input of Runtime.NewSession.
type SessionConfig struct {
	// WordTimestamps requests the offline English raw word timeline.
	WordTimestamps bool
	Model          string
	Language       string
	Mode           Mode
	Purpose        Purpose
	// Format is the format of every frame passed to Feed.
	Format AudioFormat
	// Segmentation selects the segmentation authority. Empty means "auto":
	// resolve from the VAD provider's capabilities.
	Segmentation Segmentation
	// Streaming selects the recognition pipeline. An empty value means the
	// offline pipeline: the results are delivered after Finish. StreamingTrue
	// asks for an incremental decoder, which a runtime serves only when it
	// holds a provider of online models; every other runtime answers
	// UNSUPPORTED.
	Streaming Streaming
	// Preview enables provisional partial events. It never changes finals.
	Preview bool
}

// SynthesizeRequest is the input of Runtime.Synthesize and TTSModel.Synthesize.
type SynthesizeRequest struct {
	Model string
	Voice string
	// Speed is a playback rate multiplier; 0 means 1.0.
	Speed float64
	Text  string
	// Format is the requested output format. Providers that cannot produce it
	// return ErrUnsupported.
	Format AudioFormat
}

// AudioStream yields synthesized audio frames in order.
type AudioStream interface {
	// ReadFrame returns the next frame. It returns io.EOF when the stream is
	// complete.
	ReadFrame(context.Context) (AudioFrame, error)
	// Format returns the format of every frame.
	Format() AudioFormat
	// Close releases the stream. It is idempotent.
	Close() error
}

// Capabilities is the runtime-level capability report.
type Capabilities struct {
	// Mode is "embedded", "worker" or "remote".
	Mode          string              `json:"mode"`
	Models        []ModelCapabilities `json:"models"`
	VAD           VADCapabilities     `json:"vad"`
	MaxSessions   int                 `json:"max_sessions"`
	MaxAudioBytes int64               `json:"max_audio_bytes"`
}
