package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"mime"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ipadroid/voxkite/pkg/audio"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/middleware"
)

// TranscriptionsPath is the path of the transcription endpoint.
const TranscriptionsPath = "/v1/audio/transcriptions"

// The names of the fields of the multipart form.
const (
	// fieldFile holds the audio.
	fieldFile = "file"
	// fieldModel holds the identifier of the recognition model.
	fieldModel = "model"
	// fieldLanguage holds the language hint.
	fieldLanguage = "language"
	// fieldResponseFormat holds the format of the answer.
	fieldResponseFormat = "response_format"
	// fieldMode holds the text post-processing mode.
	fieldMode = "mode"
	// fieldPurpose holds the use of the transcript.
	fieldPurpose = "purpose"
)

// The response formats of the endpoint.
const (
	// formatJSON returns the selected text only, in the OpenAI subset.
	formatJSON = "json"
	// formatText returns the selected text as plain text.
	formatText = "text"
	// formatVerbose returns the whole transcript.
	formatVerbose = "voxkite_verbose"
	// formatVerboseJSON is the OpenAI verbose transcript with timeline.
	formatVerboseJSON = "verbose_json"
)

// The names of the timestamp granularity fields and values.
const (
	// granularityFieldBracketed is the form field name used by the OpenAI SDK.
	granularityFieldBracketed = "timestamp_granularities[]"
	// granularityFieldPlain is the bracketless spelling accepted as well.
	granularityFieldPlain = "timestamp_granularities"
	// granularityWord requests word times.
	granularityWord = "word"
	// granularitySegment requests segment times.
	granularitySegment = "segment"
	// segmentTimelineRate is the sample rate of the transcript timeline.
	segmentTimelineRate = 16000
)

// The defaults of the fields of the form.
const (
	// defaultLanguage is the language hint of a request that names none.
	defaultLanguage = "auto"
	// defaultMode is the text post-processing mode of a request that names
	// none. It is the default of the OpenAPI contract.
	defaultMode = "fast"
	// defaultResponseFormat is the format of the answer of a request that
	// names none.
	defaultResponseFormat = formatJSON
)

// The limits of the endpoint.
const (
	// maxFieldBytes is the maximum size of one text field of the form.
	maxFieldBytes = 4096
	// maxHeaderBytes is the maximum size of the WAV header the handler
	// buffers to hand it to the runtime.
	maxHeaderBytes = 1 << 20
	// maxParts is the maximum number of parts of the form.
	maxParts = 32
)

// errAudioTooLong reports that the audio is longer than the limit of the
// server.
var errAudioTooLong = speech.NewError(speech.CodeResourceExhausted,
	"httpapi: the audio is longer than the limit")

// errHeaderTooLarge reports that the header of the WAV stream is longer than
// the limit of the handler.
var errHeaderTooLarge = errors.New("httpapi: the WAV header is too large")

// TranscriptionsOptions configures the transcription endpoint.
type TranscriptionsOptions struct {
	// ResponseWriteTimeout bounds successful response writes and flushes; non-positive disables it.
	ResponseWriteTimeout time.Duration
	// MaxRequestBytes limits the entire request body. Zero or less means 32 MiB.
	MaxRequestBytes int64
	// Runtime transcribes the audio. The handler never reaches a provider
	// or a model: it only calls the runtime.
	Runtime speech.Runtime
	// MaxAudioDuration bounds the duration of the decoded audio. It is the
	// value of server.max_audio_duration. A value of zero or less disables
	// the check.
	MaxAudioDuration time.Duration
	// RetryAfter returns the delay a client should wait before it repeats a
	// request that failed with err.
	//
	// A nil function, a delay of zero or a negative delay means that the
	// server cannot determine a value: the handler omits the Retry-After
	// header, as the contract requires.
	RetryAfter func(err error) time.Duration
}

// TranscriptionsHandler returns the handler of the transcription endpoint.
//
// The handler serves POST /v1/audio/transcriptions. It parses the multipart
// form as a stream: the audio is handed to the runtime while it arrives, it
// never reaches the memory as a whole and it never reaches the disk.
//
// The handler does not implement the checks of the middleware layer: the Host
// allowlist, the Origin policy, the bearer scopes and the
// request identifier belong to server/middleware. The handler answers the
// failures of its own work: a malformed form, an invalid audio and the
// failure of the runtime.
func TranscriptionsHandler(opts TranscriptionsOptions) http.Handler {
	limit := opts.MaxRequestBytes
	if limit <= 0 {
		limit = 32 << 20
	}
	return middleware.LimitBody(limit)(&transcriptionsHandler{opts: opts})
}

// transcriptionsHandler serves the transcription endpoint.
type transcriptionsHandler struct {
	// opts holds the configuration of the endpoint.
	opts TranscriptionsOptions
}

// ServeHTTP implements http.Handler.
func (h *transcriptionsHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// The identifier of the request is echoed in every answer. The
	// middleware sets it too: setting it twice keeps the same value.
	if id := middleware.RequestIDFromContext(r.Context()); id != "" {
		w.Header().Set(middleware.RequestIDHeader, id)
	}
	if r.URL.Path != TranscriptionsPath {
		writeError(w, r, http.StatusNotFound, speech.CodeModelNotFound, "no such endpoint")
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeError(w, r, http.StatusMethodNotAllowed, speech.CodeInvalidArgument,
			"the method is not allowed")
		return
	}
	if !isMultipartForm(r) {
		writeError(w, r, http.StatusUnsupportedMediaType, speech.CodeUnsupported,
			"the request is not a multipart form")
		return
	}
	if h.opts.Runtime == nil {
		writeError(w, r, http.StatusServiceUnavailable, speech.CodeUnavailable,
			"the runtime is not available")
		return
	}

	reader, err := r.MultipartReader()
	if err != nil {
		writeError(w, r, http.StatusUnsupportedMediaType, speech.CodeUnsupported,
			"the request is not a multipart form")
		return
	}

	fields := make(map[string]string)
	var granularities []string
	for parts := 0; ; parts++ {
		if parts > maxParts {
			writeError(w, r, http.StatusBadRequest, speech.CodeInvalidArgument,
				"the form holds too many parts")
			return
		}
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			writeError(w, r, http.StatusBadRequest, speech.CodeInvalidArgument,
				"the request has no audio file")
			return
		}
		if err != nil {
			writeError(w, r, http.StatusBadRequest, speech.CodeInvalidArgument,
				"the multipart form is malformed")
			return
		}
		name := part.FormName()
		if name == fieldFile {
			h.serveFile(w, r, part, fields, granularities, reader)
			return
		}
		if isGranularityField(name) {
			value, err := readField(part, maxFieldBytes)
			if err != nil {
				writeError(w, r, http.StatusBadRequest, speech.CodeInvalidArgument,
					"a field of the form is too long")
				return
			}
			granularities = append(granularities, value)
			continue
		}
		if !knownField(name) {
			writeError(w, r, http.StatusBadRequest, speech.CodeInvalidArgument,
				"the form holds an unknown field")
			return
		}
		if _, twice := fields[name]; twice {
			writeError(w, r, http.StatusBadRequest, speech.CodeInvalidArgument,
				"the form holds a field twice")
			return
		}
		value, err := readField(part, maxFieldBytes)
		if err != nil {
			writeError(w, r, http.StatusBadRequest, speech.CodeInvalidArgument,
				"a field of the form is too long")
			return
		}
		fields[name] = value
	}
}

// serveFile transcribes the audio of the file part and writes the answer.
//
// The fields of the form must be complete before the audio arrives: the
// runtime needs the model before it consumes the audio, and a streamed body
// cannot be read twice.
func (h *transcriptionsHandler) serveFile(w http.ResponseWriter, r *http.Request,
	part *multipart.Part, fields map[string]string, granularityValues []string, reader *multipart.Reader) {
	model := strings.TrimSpace(fields[fieldModel])
	if model == "" {
		writeError(w, r, http.StatusBadRequest, speech.CodeInvalidArgument,
			"the model field must come before the audio file")
		return
	}
	language := strings.TrimSpace(fields[fieldLanguage])
	if language == "" {
		language = defaultLanguage
	}
	format := strings.TrimSpace(fields[fieldResponseFormat])
	if format == "" {
		format = defaultResponseFormat
	}
	switch format {
	case formatJSON, formatText, formatVerbose, formatVerboseJSON:
	default:
		writeError(w, r, http.StatusBadRequest, speech.CodeInvalidArgument,
			"the response format is not supported")
		return
	}
	wordSelected, segmentSelected, hasGranularities, ok := parseTimestampGranularities(granularityValues)
	if !ok || (hasGranularities && format != formatVerbose && format != formatVerboseJSON) {
		writeError(w, r, http.StatusBadRequest, speech.CodeInvalidArgument,
			"the timestamp granularities are not valid for this response format")
		return
	}
	purposeValue := strings.TrimSpace(fields[fieldPurpose])
	modeValue := strings.TrimSpace(fields[fieldMode])
	timed := format == formatVerboseJSON || wordSelected
	var mode speech.Mode
	var purpose speech.Purpose
	if timed {
		if modeValue == "" {
			modeValue = string(speech.ModeRaw)
		}
		if purposeValue == "" {
			purposeValue = string(speech.PurposeGeneral)
		}
		if modeValue != string(speech.ModeRaw) || purposeValue != string(speech.PurposeGeneral) {
			writeError(w, r, http.StatusBadRequest, speech.CodeInvalidArgument,
				"timed transcripts require raw mode and general purpose")
			return
		}
		mode, purpose = speech.ModeRaw, speech.PurposeGeneral
	} else {
		if purposeValue == "" {
			purposeValue = string(speech.PurposeGeneral)
		}
		if modeValue == "" {
			modeValue = defaultMode
		}
		// The assessment policy is enforced at the boundary: an assessment
		// request may only use the raw mode, and the mode of the client is
		// never raised.
		if err := speech.ValidatePurposeMode(speech.Purpose(purposeValue), speech.Mode(modeValue)); err != nil {
			if speech.CodeOf(err) == speech.CodeAssessmentPolicy {
				writeError(w, r, http.StatusUnprocessableEntity, speech.CodeAssessmentPolicy,
					"an assessment request must use the raw mode")
				return
			}
			writeError(w, r, http.StatusBadRequest, speech.CodeInvalidArgument,
				"the purpose or the mode is not supported")
			return
		}
		mode, purpose = speech.Mode(modeValue), speech.Purpose(purposeValue)
	}
	if !acceptedAudioType(part.Header.Get("Content-Type")) {
		writeError(w, r, http.StatusUnsupportedMediaType, speech.CodeUnsupported,
			"the type of the audio is not supported")
		return
	}

	// The header of the WAV stream is checked before the runtime is called:
	// a file that is not a WAV stream never reaches a model.
	header, err := checkWAVHeader(part, h.opts.MaxAudioDuration)
	if err != nil {
		h.writeAudioError(w, r, err)
		return
	}

	// The audio is handed to the runtime while it arrives. The file part
	// follows the header that was checked, so the runtime reads the whole
	// stream again.
	counter := &durationReader{
		reader:         part,
		bytesPerSecond: bytesPerSecond(header.info),
		limit:          h.opts.MaxAudioDuration,
	}
	stream := io.MultiReader(bytes.NewReader(header.bytes), counter)
	var duration *float64
	if format == formatVerboseJSON {
		duration = wavDurationSeconds(header.info)
	}

	transcript, complete, err := h.transcribe(r.Context(), speech.TranscribeRequest{
		WordTimestamps: wordSelected,
		Model:          model,
		Language:       language,
		Mode:           mode,
		Purpose:        purpose,
	}, stream)
	if counter.exceeded {
		// The audio was longer than the limit of the server. The runtime
		// reports it as a resource that is exhausted; the HTTP answer is
		// 413.
		writeError(w, r, http.StatusRequestEntityTooLarge, speech.CodeResourceExhausted,
			"the audio is too long")
		return
	}
	if err != nil {
		h.writeRuntimeError(w, r, err)
		return
	}

	// The file must be the last part of the form: a field that comes after
	// the audio would be ignored. The check runs only when the whole audio
	// was handed to the runtime: the state of the form is unknown otherwise.
	if complete {
		next, err := reader.NextPart()
		switch {
		case err == nil && next != nil:
			writeError(w, r, http.StatusBadRequest, speech.CodeInvalidArgument,
				"the audio file must be the last part of the form")
			return
		case err != nil && !errors.Is(err, io.EOF):
			writeError(w, r, http.StatusBadRequest, speech.CodeInvalidArgument,
				"the multipart form is malformed")
			return
		}
	}

	if wordSelected && len(transcript.Words) == 0 && strings.TrimSpace(transcript.RawText) != "" {
		writeError(w, r, http.StatusUnprocessableEntity, speech.CodeUnsupported,
			"word timestamps are not available")
		return
	}

	answer := transcriptAnswer{
		Format:       format,
		Mode:         mode,
		Purpose:      purpose,
		IncludeWords: wordSelected,
	}
	if format == formatVerboseJSON {
		answer.Duration = duration
		answer.Language = knownTranscriptLanguage(transcript)
		answer.IncludeSegments = !hasGranularities || segmentSelected
	}
	h.writeTranscript(w, r, transcript, answer)
}

// transcribe hands the audio to the runtime and waits for its answer.
//
// The audio is streamed through a pipe: the runtime consumes the file while
// it arrives and the file is never held as a whole. The runtime reads the
// pipe, the handler copies the source into it: the two never read the same
// reader.
func (h *transcriptionsHandler) transcribe(ctx context.Context,
	req speech.TranscribeRequest, source io.Reader) (speech.Transcript, bool, error) {
	pipeReader, pipeWriter := io.Pipe()
	type outcome struct {
		transcript speech.Transcript
		err        error
	}
	done := make(chan outcome, 1)
	go func() {
		req.Audio = pipeReader
		transcript, err := h.opts.Runtime.Transcribe(ctx, req)
		done <- outcome{transcript: transcript, err: err}
		// The runtime may stop reading before the whole file was copied.
		// Closing the reader unblocks the writer.
		_ = pipeReader.CloseWithError(errStreamClosed)
	}()

	_, copyErr := io.Copy(pipeWriter, source)
	_ = pipeWriter.CloseWithError(copyErr)

	result := <-done
	var maxErr *http.MaxBytesError
	if errors.As(copyErr, &maxErr) {
		return speech.Transcript{}, false, copyErr
	}
	if result.err != nil {
		return speech.Transcript{}, false, result.err
	}
	if copyErr != nil && !errors.Is(copyErr, errStreamClosed) {
		return speech.Transcript{}, false, speech.WrapError(speech.CodeInternal, copyErr,
			"httpapi: the request body could not be read")
	}
	return result.transcript, copyErr == nil, nil
}

// errStreamClosed reports that the runtime stopped reading the audio.
var errStreamClosed = errors.New("httpapi: the runtime stopped reading the audio")

// writeRuntimeError writes the answer of a failed transcription.
//
// The message is a fixed text: it never holds the error of the runtime, a
// credential, a transcript or a local path.
func (h *transcriptionsHandler) writeRuntimeError(w http.ResponseWriter, r *http.Request, err error) {
	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		writeError(w, r, http.StatusRequestEntityTooLarge, speech.CodeResourceExhausted, "request body too large")
		return
	}
	code := speech.CodeOf(err)
	if code == speech.CodeCanceled || r.Context().Err() != nil {
		// The client is gone: the contract forbids an answer.
		return
	}
	status := statusForCode(code)
	if status == http.StatusTooManyRequests && h.opts.RetryAfter != nil {
		if delay := h.opts.RetryAfter(err); delay > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(secondsOf(delay)))
		}
	}
	writeError(w, r, status, code, messageForCode(code))
}

// writeAudioError writes the answer of a refused audio.
//
// A malformed header is an invalid argument, a format the server cannot
// decode is an unsupported media type and an audio that is too long exceeds
// the limit of the server.
func (h *transcriptionsHandler) writeAudioError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, errAudioTooLong), errors.Is(err, audio.ErrLimitExceeded):
		writeError(w, r, http.StatusRequestEntityTooLarge, speech.CodeResourceExhausted,
			"the audio is too long")
	case errors.Is(err, audio.ErrUnsupportedWAV):
		writeError(w, r, http.StatusUnsupportedMediaType, speech.CodeUnsupported,
			"the format of the audio is not supported")
	default:
		writeError(w, r, http.StatusBadRequest, speech.CodeInvalidArgument,
			"the audio is not a valid WAV stream")
	}
}

// transcriptAnswer describes the shape of a successful transcription answer.
type transcriptAnswer struct {
	// Format is the requested response format.
	Format string
	// Mode is the requested post-processing mode.
	Mode speech.Mode
	// Purpose is the declared use of the answer.
	Purpose speech.Purpose
	// Duration is the actual audio length; nil omits it.
	Duration *float64
	// Language is the language reported by the recognition; empty omits it.
	Language string
	// IncludeWords adds the word timeline when requested.
	IncludeWords bool
	// IncludeSegments controls the segment list of verbose_json.
	IncludeSegments bool
}

// writeTranscript writes the answer of a successful transcription.
//
// The policy of the request decides the shape of the answer: an assessment
// request never returns a post-processed text, even when the runtime returns
// one.
func (h *transcriptionsHandler) writeTranscript(w http.ResponseWriter, r *http.Request,
	transcript speech.Transcript, answer transcriptAnswer) {
	format := answer.Format
	mode := answer.Mode
	purpose := answer.Purpose
	raw := transcript.RawText
	selected := transcript.SelectedText
	normalized := transcript.NormalizedText
	rewritten := transcript.RewrittenText
	if purpose == speech.PurposeAssessment {
		// The assessment policy: the selected text is the raw text and no
		// post-processed text is returned.
		selected = raw
		normalized = ""
		rewritten = ""
	}
	var body []byte
	var err error
	contentType := "application/json"
	switch format {
	case formatText:
		contentType = "text/plain; charset=utf-8"
		body = []byte(selected)
	case formatVerbose:
		response := verboseResponse{
			RawText: raw, SelectedText: selected, NormalizedText: normalized,
			RewrittenText: rewritten, Mode: mode, Purpose: purpose,
			Segments: segmentsOf(transcript), Warnings: warningsOf(transcript),
		}
		if answer.IncludeWords {
			words := wordsOf(transcript)
			response.Words = &words
		}
		body, err = json.Marshal(response)
	case formatVerboseJSON:
		response := verboseJSONResponse{
			Text:     raw,
			Duration: answer.Duration,
			Language: answer.Language,
		}
		if answer.IncludeSegments {
			segments := verboseSegmentsOf(transcript)
			response.Segments = &segments
		}
		if answer.IncludeWords {
			words := wordsOf(transcript)
			response.Words = &words
		}
		body, err = json.Marshal(response)
	default:
		body, err = json.Marshal(textResponse{Text: selected})
	}
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, speech.CodeInternal, "internal error")
		return
	}
	committed := false
	err = middleware.WriteResponseWithin(w, h.opts.ResponseWriteTimeout, func() error {
		w.Header().Set("Content-Type", contentType)
		w.WriteHeader(http.StatusOK)
		committed = true
		_, err := w.Write(body)
		return err
	})
	if err != nil {
		if !committed {
			writeError(w, r, http.StatusInternalServerError, speech.CodeInternal, "internal error")
			return
		}
		slog.Error("httpapi: transcription response write failed")
	}
}

// textResponse is the body of the json response format. It is the subset of
// the OpenAI Audio API: the text only.
type textResponse struct {
	Text string `json:"text"`
}

// verboseResponse is the body of the verbose response format.
type verboseResponse struct {
	RawText        string           `json:"raw_text"`
	SelectedText   string           `json:"selected_text"`
	NormalizedText string           `json:"normalized_text,omitempty"`
	RewrittenText  string           `json:"rewritten_text,omitempty"`
	Mode           speech.Mode      `json:"mode"`
	Purpose        speech.Purpose   `json:"purpose"`
	Segments       []speech.Segment `json:"segments"`
	Words          *[]speech.Word   `json:"words,omitempty"`
	Warnings       []string         `json:"warnings"`
}

// verboseJSONSegment is one segment of the verbose_json response.
type verboseJSONSegment struct {
	ID    int     `json:"id"`
	Start float64 `json:"start"`
	End   float64 `json:"end"`
	Text  string  `json:"text"`
}

// verboseJSONResponse is the OpenAI verbose_json body with optional timeline.
type verboseJSONResponse struct {
	Text     string                `json:"text"`
	Duration *float64              `json:"duration,omitempty"`
	Language string                `json:"language,omitempty"`
	Segments *[]verboseJSONSegment `json:"segments,omitempty"`
	Words    *[]speech.Word        `json:"words,omitempty"`
}

// wordsOf returns the word timeline of a transcript. The list is never null.
func wordsOf(transcript speech.Transcript) []speech.Word {
	if transcript.Words == nil {
		return []speech.Word{}
	}
	return transcript.Words
}

// verboseSegmentsOf converts segment sample offsets to seconds from the
// start of the audio. The list is never null.
func verboseSegmentsOf(transcript speech.Transcript) []verboseJSONSegment {
	segments := segmentsOf(transcript)
	out := make([]verboseJSONSegment, 0, len(segments))
	for _, segment := range segments {
		out = append(out, verboseJSONSegment{
			ID:    segment.SegmentID,
			Start: float64(segment.StartSample) / float64(segmentTimelineRate),
			End:   float64(segment.EndSample) / float64(segmentTimelineRate),
			Text:  segment.Text,
		})
	}
	return out
}

// knownTranscriptLanguage reports the language reported by the recognition,
// or an empty string when it is unknown.
func knownTranscriptLanguage(transcript speech.Transcript) string {
	for _, segment := range transcript.Segments {
		if language := strings.TrimSpace(segment.Language); language != "" && language != defaultLanguage {
			return language
		}
	}
	return ""
}

// wavDurationSeconds returns the duration of the PCM data of a declared WAV
// header. A streaming WAV with an unknown length returns nil.
func wavDurationSeconds(info audio.WAVInfo) *float64 {
	if info.DataBytes < 0 || info.SampleRate <= 0 || info.Channels <= 0 {
		return nil
	}
	frames := info.DataBytes / int64(2*info.Channels)
	seconds := float64(frames) / float64(info.SampleRate)
	return &seconds
}

// parseTimestampGranularities validates the requested granularities. The
// bracketed and bracketless field names share the same request.
func parseTimestampGranularities(values []string) (word, segment, explicit, ok bool) {
	if len(values) == 0 {
		return false, false, false, true
	}
	for _, value := range values {
		switch strings.TrimSpace(value) {
		case granularityWord:
			if word {
				return false, false, false, false
			}
			word = true
		case granularitySegment:
			if segment {
				return false, false, false, false
			}
			segment = true
		default:
			return false, false, false, false
		}
	}
	return word, segment, true, true
}

// isGranularityField reports whether name is either spelling of the
// timestamp granularity field.
func isGranularityField(name string) bool {
	return name == granularityFieldBracketed || name == granularityFieldPlain
}

// segmentsOf returns the segments of a transcript. The list is never null.
func segmentsOf(transcript speech.Transcript) []speech.Segment {
	if transcript.Segments == nil {
		return []speech.Segment{}
	}
	return transcript.Segments
}

// warningsOf returns the warnings of a transcript. The list is never null.
func warningsOf(transcript speech.Transcript) []string {
	if transcript.Warnings == nil {
		return []string{}
	}
	return transcript.Warnings
}

// writeError writes the body of a failed request.
//
// The body always holds the identifier of the request and a fixed message:
// it never holds the value that the server refused.
func writeError(w http.ResponseWriter, r *http.Request, status int, code speech.Code, message string) {
	middleware.WriteError(w, r, status, code, message)
}

// statusForCode maps an error code to the HTTP status of the contract.
//
// The table is the one of Voxkite-design/docs/API.md. The middleware layer
// holds the same table for its own answers; it is not exported, so the
// endpoint keeps its own copy.
func statusForCode(code speech.Code) int {
	switch code {
	case speech.CodeInvalidArgument:
		return http.StatusBadRequest
	case speech.CodeUnauthenticated:
		return http.StatusUnauthorized
	case speech.CodeForbidden:
		return http.StatusForbidden
	case speech.CodeModelNotFound:
		return http.StatusNotFound
	case speech.CodeModelNotReady:
		return http.StatusConflict
	case speech.CodeUnsupported:
		return http.StatusUnprocessableEntity
	case speech.CodeAssessmentPolicy:
		return http.StatusUnprocessableEntity
	case speech.CodeResourceExhausted:
		return http.StatusTooManyRequests
	case speech.CodeBackpressure:
		return http.StatusTooManyRequests
	case speech.CodeDeadlineExceeded:
		return http.StatusGatewayTimeout
	case speech.CodeWorkerLost:
		return http.StatusServiceUnavailable
	case speech.CodeUnavailable:
		return http.StatusServiceUnavailable
	default:
		return http.StatusInternalServerError
	}
}

// messageForCode returns the fixed message of an error code.
//
// The text never holds the value that the server refused, a credential, a
// transcript, an audio or a local path.
func messageForCode(code speech.Code) string {
	switch code {
	case speech.CodeInvalidArgument:
		return "the request is invalid"
	case speech.CodeUnauthenticated:
		return "missing or invalid credentials"
	case speech.CodeForbidden:
		return "insufficient scope"
	case speech.CodeModelNotFound:
		return "the model was not found"
	case speech.CodeModelNotReady:
		return "the model is not ready"
	case speech.CodeUnsupported:
		return "the request asks for an unsupported capability"
	case speech.CodeAssessmentPolicy:
		return "an assessment request must use the raw mode"
	case speech.CodeResourceExhausted:
		return "the server is out of resources"
	case speech.CodeBackpressure:
		return "the server is busy"
	case speech.CodeDeadlineExceeded:
		return "the request deadline was exceeded"
	case speech.CodeWorkerLost:
		return "the worker was lost"
	case speech.CodeUnavailable:
		return "the runtime is not available"
	default:
		return "internal error"
	}
}

// secondsOf returns the number of seconds of a delay, rounded up. A delay
// that is shorter than a second is one second.
func secondsOf(delay time.Duration) int {
	seconds := int(math.Ceil(delay.Seconds()))
	if seconds < 1 {
		seconds = 1
	}
	return seconds
}

// knownField reports whether name is a field of the form of the endpoint.
func knownField(name string) bool {
	switch name {
	case fieldModel, fieldLanguage, fieldResponseFormat, fieldMode, fieldPurpose:
		return true
	default:
		return false
	}
}

// isMultipartForm reports whether the request carries a multipart form with a
// boundary.
func isMultipartForm(r *http.Request) bool {
	mediaType, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil {
		return false
	}
	if !strings.EqualFold(mediaType, "multipart/form-data") {
		return false
	}
	_, ok := params["boundary"]
	return ok
}

// acceptedAudioType reports whether the media type of the file part is one
// the endpoint accepts.
//
// The endpoint accepts the media types of a WAV stream and the generic binary
// type that many clients send. A part without a media type is accepted too:
// the header of the stream decides then.
func acceptedAudioType(value string) bool {
	if strings.TrimSpace(value) == "" {
		return true
	}
	mediaType, _, err := mime.ParseMediaType(value)
	if err != nil {
		return false
	}
	switch strings.ToLower(mediaType) {
	case "audio/wav", "audio/x-wav", "audio/wave", "audio/vnd.wave", "application/octet-stream":
		return true
	default:
		return false
	}
}

// readField reads the value of a text field of the form.
//
// The value is bounded: a field that is longer than the limit is refused
// instead of being read.
func readField(r io.Reader, limit int64) (string, error) {
	value, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return "", err
	}
	if int64(len(value)) > limit {
		return "", errFieldTooLong
	}
	return string(value), nil
}

// errFieldTooLong reports that a field of the form is longer than the limit.
var errFieldTooLong = errors.New("httpapi: the field is too long")

// wavHeader is the parsed header of an uploaded WAV stream.
type wavHeader struct {
	// bytes holds the header, so that the runtime reads the whole stream.
	bytes []byte
	// info describes the audio of the stream.
	info audio.WAVInfo
}

// checkWAVHeader parses the header of a WAV stream.
//
// The header is read through a tee: the bytes that were consumed are kept, so
// that the runtime receives the whole stream again. The header is never
// longer than maxHeaderBytes: a longer one is refused.
//
// A malformed header is an invalid argument, a format the server cannot
// decode is an unsupported media type and an audio that is longer than the
// limit exceeds the limit of the server.
func checkWAVHeader(r io.Reader, maxDuration time.Duration) (wavHeader, error) {
	buffer := &cappedBuffer{limit: maxHeaderBytes}
	reader, err := audio.NewWAVReader(io.TeeReader(r, buffer), maxDuration)
	if err != nil {
		return wavHeader{}, err
	}
	return wavHeader{bytes: buffer.data(), info: reader.Info()}, nil
}

// bytesPerSecond returns the number of bytes of one second of the audio.
func bytesPerSecond(info audio.WAVInfo) int64 {
	if info.SampleRate <= 0 || info.Channels <= 0 {
		return 0
	}
	return int64(info.SampleRate) * int64(info.Channels) * 2
}

// cappedBuffer collects the bytes of a WAV header and refuses to grow past
// its limit.
type cappedBuffer struct {
	// buffer holds the collected bytes.
	buffer bytes.Buffer
	// limit is the maximum number of bytes the buffer holds.
	limit int
}

// Write appends the bytes to the buffer.
func (c *cappedBuffer) Write(p []byte) (int, error) {
	if c.limit > 0 && c.buffer.Len()+len(p) > c.limit {
		return 0, errHeaderTooLarge
	}
	return c.buffer.Write(p)
}

// data returns the collected bytes.
func (c *cappedBuffer) data() []byte {
	return c.buffer.Bytes()
}

// durationReader counts the bytes of an audio stream and refuses the audio
// that is longer than the limit of the server.
type durationReader struct {
	// reader holds the stream of the audio.
	reader io.Reader
	// bytesPerSecond is the number of bytes of one second of the audio.
	bytesPerSecond int64
	// limit is the maximum duration of the audio.
	limit time.Duration
	// read is the number of bytes that were read.
	read int64
	// exceeded reports that the audio was longer than the limit.
	exceeded bool
}

// Read reads from the stream and counts the bytes.
func (d *durationReader) Read(p []byte) (int, error) {
	n, err := d.reader.Read(p)
	d.read += int64(n)
	if !d.exceeded && d.limit > 0 && d.bytesPerSecond > 0 {
		max := int64(d.limit) * d.bytesPerSecond / int64(time.Second)
		if d.read > max {
			d.exceeded = true
			return n, errAudioTooLong
		}
	}
	return n, err
}
