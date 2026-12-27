package speech

import "time"

// Encoding identifies the sample encoding of raw PCM bytes.
type Encoding string

const (
	// EncodingPCM16 is signed 16-bit little-endian PCM.
	EncodingPCM16 Encoding = "pcm_s16le"
	// EncodingFloat32 is 32-bit little-endian float PCM in [-1, 1].
	EncodingFloat32 Encoding = "pcm_f32le"
)

// AudioFormat describes raw PCM bytes. Frames are interleaved.
type AudioFormat struct {
	Encoding   Encoding `json:"encoding"`
	SampleRate int      `json:"sample_rate"`
	Channels   int      `json:"channels"`
}

// FormatPCM16Mono16k is the canonical external format: 16 kHz mono PCM16.
var FormatPCM16Mono16k = AudioFormat{Encoding: EncodingPCM16, SampleRate: 16000, Channels: 1}

// Validate reports whether f is a supported format. Supported: PCM16 or
// float32, 8 kHz to 96 kHz, 1 or 2 channels.
func (f AudioFormat) Validate() error {
	switch f.Encoding {
	case EncodingPCM16, EncodingFloat32:
	default:
		return NewError(CodeInvalidArgument, "unsupported audio encoding %q", f.Encoding)
	}
	if f.SampleRate < 8000 || f.SampleRate > 96000 {
		return NewError(CodeInvalidArgument, "unsupported sample rate %d", f.SampleRate)
	}
	if f.Channels < 1 || f.Channels > 2 {
		return NewError(CodeInvalidArgument, "unsupported channel count %d", f.Channels)
	}
	return nil
}

// BytesPerFrame returns the number of bytes in one interleaved sample frame.
func (f AudioFormat) BytesPerFrame() int {
	if f.Encoding == EncodingFloat32 {
		return 4 * f.Channels
	}
	return 2 * f.Channels
}

// BytesPerSecond returns the byte rate of the format, or 0 for an invalid one.
func (f AudioFormat) BytesPerSecond() int64 {
	bpf := f.BytesPerFrame()
	if f.SampleRate <= 0 || bpf <= 0 || f.Channels <= 0 {
		return 0
	}
	return int64(f.SampleRate) * int64(bpf)
}

// AudioFrame is a chunk of caller-owned raw PCM. The receiver copies Data
// before Feed returns, so the caller may reuse the slice afterwards.
//
// StartSample is the offset of the first sample from the start of the stream.
// A consumer that decodes a frame on its own, such as audio.DecodeFrame or a
// synthesis stream, uses it as it is.
//
// Session.Feed does not use it: a session owns its timeline and numbers the
// samples it admitted, so that a frame the caller numbered differently, or
// left at zero, cannot shift the offsets of the transcript. The authoritative
// count is AcceptedSamples of the audio.accepted event, and a caller that
// needs to detect a gap compares its own count with it. A transport that
// carries frames of several sessions validates the sequence and the offset
// itself before it calls Feed.
type AudioFrame struct {
	Format      AudioFormat
	Data        []byte
	StartSample int64
}

// AudioBuffer is mono float32 audio in [-1, 1]. A buffer handed to a provider
// is immutable: neither the provider nor the caller may modify Samples.
// Format.SampleRate is the rate the samples are encoded at.
type AudioBuffer struct {
	Format      AudioFormat
	Samples     []float32
	StartSample int64
}

// Duration returns the length of the buffer in wall-clock time.
func (b AudioBuffer) Duration() time.Duration {
	if b.Format.SampleRate <= 0 {
		return 0
	}
	return time.Duration(int64(len(b.Samples)) * int64(time.Second) / int64(b.Format.SampleRate))
}

// Mode selects the text post-processing applied to the raw transcript.
type Mode string

const (
	ModeRaw     Mode = "raw"
	ModeFast    Mode = "fast"
	ModeSmart   Mode = "smart"
	ModeRewrite Mode = "rewrite"
)

// AllModes lists every defined Mode.
var AllModes = []Mode{ModeRaw, ModeFast, ModeSmart, ModeRewrite}

// Valid reports whether m is a defined Mode.
func (m Mode) Valid() bool {
	for _, v := range AllModes {
		if v == m {
			return true
		}
	}
	return false
}

// Purpose declares what the transcript is used for.
type Purpose string

const (
	// PurposeGeneral is the default: all modes are allowed.
	PurposeGeneral Purpose = "general"
	// PurposeAssessment forces ModeRaw and forbids every post-processing step.
	PurposeAssessment Purpose = "assessment"
)

// AllPurposes lists every defined Purpose.
var AllPurposes = []Purpose{PurposeGeneral, PurposeAssessment}

// Valid reports whether p is a defined Purpose.
func (p Purpose) Valid() bool {
	for _, v := range AllPurposes {
		if v == p {
			return true
		}
	}
	return false
}

// ValidatePurposeMode enforces the assessment policy, which is not
// configurable: an assessment request may only use ModeRaw. An empty purpose
// is treated as PurposeGeneral and an empty mode as ModeRaw.
func ValidatePurposeMode(p Purpose, m Mode) error {
	if p == "" {
		p = PurposeGeneral
	}
	if m == "" {
		m = ModeRaw
	}
	if !p.Valid() {
		return NewError(CodeInvalidArgument, "unknown purpose %q", p)
	}
	if !m.Valid() {
		return NewError(CodeInvalidArgument, "unknown mode %q", m)
	}
	if p == PurposeAssessment && m != ModeRaw {
		return NewError(CodeAssessmentPolicy, "assessment sessions must use mode=raw, got mode=%s", m)
	}
	return nil
}

// Streaming describes incremental result delivery. The same enum is used at
// two levels: a model capability (what the model can do) and a session
// property (what the session actually does).
type Streaming string

const (
	// StreamingOffline delivers results only after Finish.
	StreamingOffline Streaming = "offline"
	// StreamingSimulated delivers per-segment results from an offline model.
	StreamingSimulated Streaming = "simulated_streaming"
	// StreamingTrue delivers incremental results from a streaming model.
	StreamingTrue Streaming = "true_streaming"
)

// AllStreamings lists every defined Streaming value.
var AllStreamings = []Streaming{StreamingOffline, StreamingSimulated, StreamingTrue}

// Valid reports whether s is a defined Streaming value.
func (s Streaming) Valid() bool {
	for _, v := range AllStreamings {
		if v == s {
			return true
		}
	}
	return false
}

// Segmentation names the single authority that cuts a stream into segments.
// It is resolved when the session is created and never changes afterwards.
type Segmentation string

const (
	// SegmentationNative: the VAD provider emits closed segments.
	SegmentationNative Segmentation = "native"
	// SegmentationCustom: the segmenter cuts using per-frame VAD output.
	SegmentationCustom Segmentation = "custom"
)

// AllSegmentations lists every defined Segmentation value.
var AllSegmentations = []Segmentation{SegmentationNative, SegmentationCustom}

// Valid reports whether s is a defined Segmentation value.
func (s Segmentation) Valid() bool {
	for _, v := range AllSegmentations {
		if v == s {
			return true
		}
	}
	return false
}

// SessionState is the lifecycle state of a Session.
type SessionState string

const (
	StateNew       SessionState = "NEW"
	StateActive    SessionState = "ACTIVE"
	StateDraining  SessionState = "DRAINING"
	StateCompleted SessionState = "COMPLETED"
	StateCanceled  SessionState = "CANCELED"
	StateFailed    SessionState = "FAILED"
)

// Terminal reports whether s is a terminal state.
func (s SessionState) Terminal() bool {
	return s == StateCompleted || s == StateCanceled || s == StateFailed
}

// EventType identifies a session event.
type EventType string

const (
	EventSessionCreated      EventType = "session.created"
	EventAudioAccepted       EventType = "audio.accepted"
	EventVADSpeechStarted    EventType = "vad.speech_started"
	EventVADSpeechStopped    EventType = "vad.speech_stopped"
	EventTranscriptPartial   EventType = "transcript.partial"
	EventTranscriptFinal     EventType = "transcript.final"
	EventTranscriptCorrected EventType = "transcript.corrected"
	EventSessionCompleted    EventType = "session.completed"
	EventSessionCanceled     EventType = "session.canceled"
	EventError               EventType = "error"
)

// Event is a server-to-client session event. Seq starts at 1 and increases
// monotonically per session. Payload holds one of the typed payloads below:
//
//	EventSessionCreated      -> SessionCreatedPayload
//	EventAudioAccepted       -> AudioAcceptedPayload
//	EventVADSpeechStarted    -> VADSpeechPayload
//	EventVADSpeechStopped    -> VADSpeechPayload
//	EventTranscriptPartial   -> Segment
//	EventTranscriptFinal     -> Segment
//	EventTranscriptCorrected -> TranscriptCorrectedPayload
//	EventSessionCompleted    -> Transcript
//	EventSessionCanceled     -> SessionCanceledPayload
//	EventError               -> ErrorPayload
type Event struct {
	Type      EventType
	SessionID string
	Seq       uint64
	Payload   any
}

// SessionCreatedPayload is the payload of EventSessionCreated.
type SessionCreatedPayload struct {
	Streaming    Streaming    `json:"streaming"`
	Segmentation Segmentation `json:"segmentation"`
	SampleRate   int          `json:"sample_rate"`
}

// AudioAcceptedPayload is the payload of EventAudioAccepted. AcceptedSamples
// is the cumulative number of samples admitted since the session started.
type AudioAcceptedPayload struct {
	AcceptedSamples int64 `json:"accepted_samples"`
}

// VADSpeechPayload is the payload of the vad.speech_started/stopped events.
// Sample is the offset of the transition from the start of the session.
type VADSpeechPayload struct {
	Sample int64 `json:"sample"`
}

// TranscriptCorrectedPayload is the payload of EventTranscriptCorrected. It
// never replaces the raw transcript and is never emitted for assessment
// sessions.
type TranscriptCorrectedPayload struct {
	Text     string   `json:"text"`
	Mode     Mode     `json:"mode"`
	Warnings []string `json:"warnings,omitempty"`
}

// SessionCanceledPayload is the payload of EventSessionCanceled.
type SessionCanceledPayload struct {
	Reason string `json:"reason,omitempty"`
}

// ErrorBody is the wire form of an error.
type ErrorBody struct {
	Code      Code   `json:"code"`
	Message   string `json:"message"`
	Retryable bool   `json:"retryable"`
	RequestID string `json:"request_id,omitempty"`
}

// ErrorPayload is the payload of EventError. Terminal marks the single fatal
// error that ends the session.
type ErrorPayload struct {
	Error    ErrorBody `json:"error"`
	Terminal bool      `json:"terminal"`
}

// Segment is one closed speech segment. StartSample and EndSample are offsets
// on the session's 16 kHz sample timeline, not word-level alignment.
type Segment struct {
	SegmentID   int    `json:"segment_id"`
	Revision    int    `json:"revision"`
	StartSample int64  `json:"start_sample"`
	EndSample   int64  `json:"end_sample"`
	Text        string `json:"text"`
	Language    string `json:"language,omitempty"`
}

// Transcript is the result of a transcription or of Session.Finish. RawText
// is assembled from committed segment raw text and is never overwritten.
// NormalizedText and RewrittenText are empty unless the corresponding step
// ran; for assessment they are always empty and SelectedText == RawText.
type Transcript struct {
	Words          []Word    `json:"words,omitempty"`
	RawText        string    `json:"raw_text"`
	NormalizedText string    `json:"normalized_text,omitempty"`
	RewrittenText  string    `json:"rewritten_text,omitempty"`
	SelectedText   string    `json:"selected_text"`
	Mode           Mode      `json:"mode"`
	Purpose        Purpose   `json:"purpose"`
	Segments       []Segment `json:"segments"`
	Warnings       []string  `json:"warnings"`
}

// Voice describes a TTS voice.
type Voice struct {
	ID         string `json:"id"`
	Language   string `json:"language,omitempty"`
	SampleRate int    `json:"sample_rate,omitempty"`
}

// Timestamps describes the time alignment a model can produce.
type Timestamps string

const (
	TimestampsNone    Timestamps = "none"
	TimestampsSegment Timestamps = "segment"
	TimestampsToken   Timestamps = "token"
)

// ModelCapabilities declares what a loaded model can do. Unknown abilities
// must be false/none; a provider must never claim an ability it has not
// verified.
type ModelCapabilities struct {
	ID            string     `json:"id"`
	Task          string     `json:"task"` // asr | vad | tts | rewrite
	Languages     []string   `json:"languages"`
	Streaming     Streaming  `json:"streaming"`
	ITN           bool       `json:"itn"`
	ContextPrompt bool       `json:"context_prompt"`
	Timestamps    Timestamps `json:"timestamps"`
	Translation   bool       `json:"translation"`
	SampleRates   []int      `json:"sample_rates"`
	Voices        []Voice    `json:"voices,omitempty"`
	Devices       []string   `json:"devices"`
	// Unavailable reports that this runtime cannot execute the advertised family.
	Unavailable bool `json:"unavailable,omitempty"`
}

// ModelSpec identifies a model to load through a provider.
type ModelSpec struct {
	ID      string            // catalog id, e.g. "sensevoice-int8"
	Version string            // catalog version, empty if unpinned
	Path    string            // absolute path to the model directory or file
	Options map[string]string // provider-specific, opaque
}

// VADCapabilities declares what a VAD provider's sessions can do. The shape
// is frozen; the values for a given provider are only frozen once they have
// been measured against the real API.
type VADCapabilities struct {
	FrameProbability          bool // per-frame speech probability is available
	SpeechDetection           bool // per-frame speech bool is available
	NativeSegmentation        bool // the provider itself emits closed segments
	ConfigurableExitThreshold bool // independent enter/exit thresholds are supported
	WindowSamples             int  // samples per model window at SampleRate
	SampleRate                int  // rate the model operates at
}

// VADFrame is the result of processing one model window. StartSample is the
// offset of the window's first sample from the start of the VAD session.
type VADFrame struct {
	StartSample int64
	NumSamples  int
	Speech      bool
	Probability *float32 // non-nil only when FrameProbability is true
}

// VADSegment is a closed segment reported by a native-segmentation provider.
// A segment with Speech == false is a silence span.
type VADSegment struct {
	StartSample int64
	EndSample   int64
	Speech      bool
}
