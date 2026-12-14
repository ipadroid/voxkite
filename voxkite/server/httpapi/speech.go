package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ipadroid/voxkite/internal/pipeline"
	"github.com/ipadroid/voxkite/pkg/audio"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/middleware"
)

// SpeechPath is the path of the speech synthesis endpoint.
const SpeechPath = "/v1/audio/speech"

const (
	openAISpeechPath    = "/openai/v1/audio/speech"
	openAIPCMSampleRate = 24000
)

// The defaults of the speech endpoint.
const (
	// defaultSpeechResponseFormat is the format of the answer of a request
	// that names none. Only WAV is supported.
	defaultSpeechResponseFormat = "wav"
	// defaultSpeechOutputBytes is the size limit of the buffered answer of
	// a request that names none.
	defaultSpeechOutputBytes  = 32 << 20
	defaultSpeechRequestBytes = 32 << 20
)

// The messages of the failures of the endpoint that need a text of their
// own. They are fixed texts: they never hold the text of the request, the
// voice, the model or the audio.
const (
	// speechMessageNoModel reports that the runtime has no synthesis model.
	speechMessageNoModel = "the runtime has no synthesis model"
	// speechMessageAmbiguousModel reports that the runtime holds several
	// synthesis models and that the request must name one of them.
	speechMessageAmbiguousModel = "the request must name one of the synthesis models of the runtime"
)

// speechRequest is the body of a synthesis request. It is the subset of the
// OpenAI Audio API: the unknown fields are ignored.
type speechRequest struct {
	// Input is the text to synthesize.
	Input string `json:"input"`
	// Model is the catalog id of the synthesis model. It may be empty.
	Model string `json:"model"`
	// Voice is the name of the voice.
	Voice string `json:"voice"`
	// Speed is the playback rate multiplier. Zero means 1.0.
	Speed *float64 `json:"speed"`
	// ResponseFormat is wav or, on the compatibility endpoint, pcm.
	ResponseFormat string `json:"response_format"`
}

type openAISpeechRequest struct {
	speechRequest
	StreamFormat string `json:"stream_format"`
	Instructions string `json:"instructions"`
}

// SpeechOptions configures the speech synthesis endpoint.
type SpeechOptions struct {
	// DefaultModel selects the configured synthesis model when more than one is available.
	DefaultModel string
	// Enabled reports whether the synthesis is turned on. It is the value of
	// tts.enabled. A server with the synthesis turned off answers every
	// request with UNSUPPORTED: the endpoint exists, it does not speak.
	Enabled bool
	// Runtime synthesizes the audio. The handler never reaches a provider or
	// a model: it only calls the runtime.
	Runtime speech.Runtime
	// MaxRequestBytes limits the entire request body. Zero or less means 32 MiB.
	MaxRequestBytes int64
	// MaxInputBytes is the largest text one request may carry. It is the
	// value of tts.max_input_bytes.
	MaxInputBytes int
	// MaxChunkBytes is the largest text handed to the provider at once. It
	// is the value of tts.max_chunk_bytes.
	MaxChunkBytes int
	// GapMS is the silence inserted between two synthesized chunks, in
	// milliseconds. It is the value of tts.gap_ms. Zero inserts no silence.
	GapMS int
	// MaxOutputBytes is the size limit of the buffered answer. A value of
	// zero or less means 32 MiB.
	MaxOutputBytes int64
	// MaxOutputDuration limits PCM duration; nonpositive values default to ten minutes.
	MaxOutputDuration time.Duration
	// ResponseWriteTimeout bounds successful response writes and flushes; non-positive disables it.
	ResponseWriteTimeout time.Duration
}

// SpeechHandler returns the handler of the speech synthesis endpoint.
//
// The handler serves POST /v1/audio/speech. It synthesizes the text in
// chunks, buffers the whole answer as a WAV file and writes it in one piece.
//
// The handler does not implement the checks of the middleware layer: the Host
// allowlist, the Origin policy, the bearer scopes and the
// request identifier belong to server/middleware. The handler answers the
// failures of its own work: a malformed request, a runtime without a
// synthesis model and the failure of the runtime.
func SpeechHandler(opts SpeechOptions) http.Handler {
	return newSpeechHandler(opts, SpeechPath)
}

func newSpeechHandler(opts SpeechOptions, path string) http.Handler {
	limit := opts.MaxRequestBytes
	if limit <= 0 {
		limit = defaultSpeechRequestBytes
	}
	return middleware.LimitBody(limit)(&speechHandler{opts: opts, path: path})
}

// speechHandler serves the speech synthesis endpoint.
type speechHandler struct {
	// opts holds the configuration of the endpoint.
	opts SpeechOptions
	path string
}

// ServeHTTP implements http.Handler.
func (h *speechHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// The identifier of the request is echoed in every answer. The
	// middleware sets it too: setting it twice keeps the same value.
	if id := middleware.RequestIDFromContext(r.Context()); id != "" {
		w.Header().Set(middleware.RequestIDHeader, id)
	}
	if r.URL.Path != h.path {
		writeError(w, r, statusForCode(speech.CodeModelNotFound), speech.CodeModelNotFound,
			messageForCode(speech.CodeModelNotFound))
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		// The method is not allowed: the status is 405 even though the code
		// of the contract is INVALID_ARGUMENT.
		writeError(w, r, http.StatusMethodNotAllowed, speech.CodeInvalidArgument,
			messageForCode(speech.CodeInvalidArgument))
		return
	}
	if !h.opts.Enabled {
		// The synthesis is turned off in the configuration. Every branch of
		// the endpoint — the buffered answer and the selection of the model
		// — answers UNSUPPORTED: the server does not speak.
		writeError(w, r, statusForCode(speech.CodeUnsupported), speech.CodeUnsupported,
			messageForCode(speech.CodeUnsupported))
		return
	}
	if h.opts.Runtime == nil || nilSpeechRuntime(h.opts.Runtime) {
		writeError(w, r, statusForCode(speech.CodeUnavailable), speech.CodeUnavailable,
			messageForCode(speech.CodeUnavailable))
		return
	}
	if !isJSONContentType(r.Header.Get("Content-Type")) {
		// The type of the request is not supported: the status is 415 even
		// though the code of the contract is UNSUPPORTED.
		writeError(w, r, http.StatusUnsupportedMediaType, speech.CodeUnsupported,
			messageForCode(speech.CodeUnsupported))
		return
	}
	req, ok := h.decode(w, r)
	if !ok || !h.validate(w, r, req) {
		return
	}
	model, rate, ok := h.resolveModel(w, r, req)
	if !ok {
		return
	}
	data, ok := h.synthesize(w, r, req, model, rate)
	if !ok {
		return
	}
	contentType := "audio/wav"
	if req.ResponseFormat == "pcm" {
		contentType = "application/octet-stream"
	}
	h.writeAudio(w, r, data, contentType)
}

// decode reads the body of the request. It answers the request itself when
// the body is malformed.
func (h *speechHandler) decode(w http.ResponseWriter, r *http.Request) (speechRequest, bool) {
	var req openAISpeechRequest
	decoder := json.NewDecoder(r.Body)
	target := any(&req.speechRequest)
	if h.path == openAISpeechPath {
		decoder.DisallowUnknownFields()
		target = &req
	}
	if err := decoder.Decode(target); err != nil {
		writeError(w, r, statusForCode(speech.CodeInvalidArgument), speech.CodeInvalidArgument,
			messageForCode(speech.CodeInvalidArgument))
		return speechRequest{}, false
	}
	// The body holds exactly one object: a second value is a malformed
	// request.
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		writeError(w, r, statusForCode(speech.CodeInvalidArgument), speech.CodeInvalidArgument,
			messageForCode(speech.CodeInvalidArgument))
		return speechRequest{}, false
	}
	if req.StreamFormat != "" && req.StreamFormat != "audio" {
		return speechRequest{}, refuseSpeechOption(w, r, "only stream_format audio is supported")
	}
	if req.Instructions != "" {
		return speechRequest{}, refuseSpeechOption(w, r, "instructions are unsupported")
	}
	req.ResponseFormat = strings.TrimSpace(req.ResponseFormat)
	return req.speechRequest, true
}

// validate checks the fields of the request. It answers the request itself
// when a field is refused.
func (h *speechHandler) validate(w http.ResponseWriter, r *http.Request, req speechRequest) bool {
	compat := h.path == openAISpeechPath
	speedInvalid := req.Speed != nil && (*req.Speed < 0 || (compat && (*req.Speed < 0.5 || *req.Speed > 2)))
	if strings.TrimSpace(req.Input) == "" || strings.TrimSpace(req.Voice) == "" ||
		(compat && strings.TrimSpace(req.Model) == "") || speedInvalid {
		writeError(w, r, statusForCode(speech.CodeInvalidArgument), speech.CodeInvalidArgument,
			messageForCode(speech.CodeInvalidArgument))
		return false
	}
	if compat {
		if req.ResponseFormat != "wav" && req.ResponseFormat != "pcm" {
			return refuseSpeechOption(w, r, "specify response_format wav or pcm; MP3 is unavailable")
		}
	} else if req.ResponseFormat != "" && req.ResponseFormat != defaultSpeechResponseFormat {
		return refuseSpeechOption(w, r, messageForCode(speech.CodeUnsupported))
	}
	return true
}

func refuseSpeechOption(w http.ResponseWriter, r *http.Request, message string) bool {
	writeError(w, r, statusForCode(speech.CodeUnsupported), speech.CodeUnsupported, message)
	return false
}

// resolveModel returns the synthesis model of the request and its sample
// rate. It answers the request itself when no model fits.
func (h *speechHandler) resolveModel(w http.ResponseWriter, r *http.Request,
	req speechRequest) (string, int, bool) {
	caps, err := h.opts.Runtime.Capabilities(r.Context())
	if err != nil {
		writeSpeechRuntimeError(w, r, err)
		return "", 0, false
	}
	models := ttsModels(caps)
	name := strings.TrimSpace(req.Model)
	if name == "" && len(models) > 1 && h.path == SpeechPath {
		name = h.opts.DefaultModel
	}
	compat := h.path == openAISpeechPath
	if compat && len(models) == 0 {
		return "", 0, refuseSpeechOption(w, r, speechMessageNoModel)
	}
	switch {
	case name != "":
		for _, model := range models {
			if model.ID != name {
				continue
			}
			if compat {
				if model.Unavailable {
					return "", 0, refuseSpeechOption(w, r, speechMessageNoModel)
				}
				if !slices.ContainsFunc(model.Voices, func(voice speech.Voice) bool {
					return voice.ID == strings.TrimSpace(req.Voice)
				}) {
					return "", 0, refuseSpeechOption(w, r, "voice is unsupported for the selected model")
				}
				if req.ResponseFormat == "pcm" && (len(model.SampleRates) != 1 || model.SampleRates[0] != openAIPCMSampleRate) {
					return "", 0, refuseSpeechOption(w, r, "PCM requires a 24 kHz mono synthesis model")
				}
			}
			return resolveSampleRate(w, r, model)
		}
		writeError(w, r, statusForCode(speech.CodeModelNotFound), speech.CodeModelNotFound,
			messageForCode(speech.CodeModelNotFound))
		return "", 0, false
	case len(models) == 0:
		writeError(w, r, statusForCode(speech.CodeUnsupported), speech.CodeUnsupported,
			speechMessageNoModel)
		return "", 0, false
	case len(models) > 1:
		writeError(w, r, statusForCode(speech.CodeInvalidArgument), speech.CodeInvalidArgument,
			speechMessageAmbiguousModel)
		return "", 0, false
	default:
		return resolveSampleRate(w, r, models[0])
	}
}

// resolveSampleRate returns the sample rate of a model. A model with no rate
// or with several rates cannot be used: the answer of the endpoint must have
// one rate.
func resolveSampleRate(w http.ResponseWriter, r *http.Request,
	model speech.ModelCapabilities) (string, int, bool) {
	if len(model.SampleRates) != 1 || model.SampleRates[0] <= 0 {
		writeError(w, r, statusForCode(speech.CodeUnsupported), speech.CodeUnsupported,
			messageForCode(speech.CodeUnsupported))
		return "", 0, false
	}
	return model.ID, model.SampleRates[0], true
}

// ttsModels returns the synthesis models of a capability report.
func ttsModels(caps speech.Capabilities) []speech.ModelCapabilities {
	var out []speech.ModelCapabilities
	for _, model := range caps.Models {
		if model.Task == "tts" {
			out = append(out, model)
		}
	}
	return out
}

// limits returns the limits of the synthesis.
//
// The limits come from the configuration of the server: a request is never
// at fault when they are wrong.
func (h *speechHandler) limits(w http.ResponseWriter, r *http.Request) (int, int, bool) {
	maxInput := h.opts.MaxInputBytes
	maxChunk := h.opts.MaxChunkBytes
	if maxInput <= 0 || maxChunk <= 0 || maxChunk > maxInput {
		writeError(w, r, statusForCode(speech.CodeInternal), speech.CodeInternal,
			messageForCode(speech.CodeInternal))
		return 0, 0, false
	}
	return maxInput, maxChunk, true
}

// synthesize runs the chunked synthesis and buffers the whole answer.
//
// It answers the request itself when the synthesis fails.
func (h *speechHandler) synthesize(w http.ResponseWriter, r *http.Request,
	req speechRequest, model string, rate int) ([]byte, bool) {
	maxInput, maxChunk, ok := h.limits(w, r)
	if !ok {
		return nil, false
	}
	format := speech.AudioFormat{
		Encoding:   speech.EncodingPCM16,
		SampleRate: rate,
		Channels:   1,
	}
	options := pipeline.SynthesisOptions{
		Limits: pipeline.SynthesisLimits{
			MaxInputBytes:  maxInput,
			MaxChunkBytes:  maxChunk,
			MaxChunkTokens: 0,
		},
	}
	if h.opts.GapMS > 0 {
		// The gap is expressed in milliseconds and the output rate is only
		// known once the first chunk is open: the pipeline resolves it from
		// the format of the first chunk (ADR 0001-AI).
		gapMS := h.opts.GapMS
		options.Gap = func(f speech.AudioFormat) int {
			return f.SampleRate * gapMS / 1000
		}
		frame := rate / 10
		if frame < 1 {
			frame = 1
		}
		options.FrameSamples = frame
	}
	var speed float64
	if req.Speed != nil {
		speed = *req.Speed
	}
	stream, err := pipeline.SynthesizeChunked(r.Context(),
		pipeline.NewRuntimeSynthesizer(h.opts.Runtime),
		speech.SynthesizeRequest{
			Model:  model,
			Voice:  strings.TrimSpace(req.Voice),
			Speed:  speed,
			Text:   req.Input,
			Format: format,
		}, options)
	if err != nil {
		writeSpeechRuntimeError(w, r, err)
		return nil, false
	}
	// The stream is always closed, on every path.
	defer func() { _ = stream.Close() }()

	return h.buffer(w, r, stream, req.ResponseFormat == "pcm")
}

// buffer reads the whole stream into a bounded WAV or raw PCM response.
//
// The audio never reaches the disk: the answer is buffered in memory and
// written in one piece, so a failure never leaves a partial answer behind.
func (h *speechHandler) buffer(w http.ResponseWriter, r *http.Request,
	stream speech.AudioStream, rawPCM bool) ([]byte, bool) {
	// The format of the stream is read once: the call may open the first
	// chunk, so it must not be repeated (ADR 0001-AH).
	out := stream.Format()
	if out.Encoding == "" && out.SampleRate == 0 {
		// The first chunk failed: the error is reported by the first read.
		if _, err := stream.ReadFrame(r.Context()); err != nil && !errors.Is(err, io.EOF) {
			writeSpeechRuntimeError(w, r, err)
			return nil, false
		}
	}
	if out.Encoding != speech.EncodingPCM16 {
		writeError(w, r, statusForCode(speech.CodeUnsupported), speech.CodeUnsupported,
			messageForCode(speech.CodeUnsupported))
		return nil, false
	}
	if rawPCM && (out.SampleRate != openAIPCMSampleRate || out.Channels != 1) {
		return nil, refuseSpeechOption(w, r, "PCM requires a 24 kHz mono synthesis model")
	}
	frameSize := out.BytesPerFrame()
	if frameSize <= 0 {
		writeError(w, r, statusForCode(speech.CodeUnsupported), speech.CodeUnsupported,
			messageForCode(speech.CodeUnsupported))
		return nil, false
	}
	limit := h.opts.MaxOutputBytes
	if limit <= 0 {
		limit = defaultSpeechOutputBytes
	}
	buffer := &wavBuffer{}
	writePCM := func(data []byte) error {
		_, err := buffer.Write(data)
		return err
	}
	var finish func() error
	if !rawPCM {
		writer, err := audio.NewWAVWriter(buffer, out.SampleRate, out.Channels)
		if err != nil {
			return nil, refuseSpeechOption(w, r, messageForCode(speech.CodeUnsupported))
		}
		writePCM = writer.WritePCM16
		finish = writer.Close
	}
	duration := h.opts.MaxOutputDuration
	if duration <= 0 {
		duration = 10 * time.Minute
	}
	rate := int64(out.SampleRate)
	maxFrames := int64(duration/time.Second)*rate + int64(duration%time.Second)*rate/int64(time.Second)
	total := int64(0)
	var totalFrames int64
	for {
		frame, err := stream.ReadFrame(r.Context())
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			writeSpeechRuntimeError(w, r, err)
			return nil, false
		}
		if len(frame.Data)%frameSize != 0 {
			// The frame does not hold whole samples: the runtime does not
			// return PCM16 audio.
			writeError(w, r, statusForCode(speech.CodeUnsupported), speech.CodeUnsupported,
				messageForCode(speech.CodeUnsupported))
			return nil, false
		}
		frameBytes := int64(len(frame.Data))
		frameCount := frameBytes / int64(frameSize)
		if frameBytes > limit-total {
			// The answer would be too large: nothing is written to the
			// client.
			writeError(w, r, statusForCode(speech.CodeResourceExhausted),
				speech.CodeResourceExhausted, messageForCode(speech.CodeResourceExhausted))
			return nil, false
		}
		if frameCount > maxFrames-totalFrames {
			writeError(w, r, http.StatusRequestEntityTooLarge, speech.CodeResourceExhausted, messageForCode(speech.CodeResourceExhausted))
			return nil, false
		}
		total += frameBytes
		totalFrames += frameCount
		if err := writePCM(frame.Data); err != nil {
			writeSpeechRuntimeError(w, r, err)
			return nil, false
		}
	}
	if finish != nil {
		if err := finish(); err != nil {
			writeSpeechRuntimeError(w, r, err)
			return nil, false
		}
	}
	return buffer.Bytes(), true
}

// writeAudio writes the buffered answer.
func (h *speechHandler) writeAudio(w http.ResponseWriter, r *http.Request, data []byte, contentType string) {
	length := strconv.Itoa(len(data))
	committed := false
	err := middleware.WriteResponseWithin(w, h.opts.ResponseWriteTimeout, func() error {
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Content-Length", length)
		w.WriteHeader(http.StatusOK)
		committed = true
		n, err := w.Write(data)
		if err == nil && n != len(data) {
			return io.ErrShortWrite
		}
		return err
	})
	if err != nil {
		if !committed {
			writeError(w, r, http.StatusInternalServerError, speech.CodeInternal, "internal error")
			return
		}
		slog.Error("httpapi: speech response write failed")
	}
}

// writeSpeechRuntimeError writes the answer of a failed request of the
// runtime.
//
// The message is a fixed text: it never holds the error of the runtime, the
// text of the request, the voice, the model or the audio.
func writeSpeechRuntimeError(w http.ResponseWriter, r *http.Request, err error) {
	code := speech.CodeOf(err)
	if code == speech.CodeCanceled || r.Context().Err() != nil {
		// The client is gone: the contract forbids an answer.
		return
	}
	writeError(w, r, statusForCode(code), code, messageForCode(code))
}

// nilSpeechRuntime reports whether rt is nil or a nil pointer held in the
// interface. Such a runtime cannot serve a request.
func nilSpeechRuntime(rt speech.Runtime) bool {
	if rt == nil {
		return true
	}
	value := reflect.ValueOf(rt)
	switch value.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan, reflect.UnsafePointer:
		return value.IsNil()
	default:
		return false
	}
}

// isJSONContentType reports whether the type of the request is JSON. The
// parameters of the type, such as the charset, are ignored.
func isJSONContentType(value string) bool {
	if strings.TrimSpace(value) == "" {
		return false
	}
	media, _, err := mime.ParseMediaType(value)
	if err != nil {
		return false
	}
	return media == "application/json"
}

// wavBuffer is the in-memory answer of the endpoint.
//
// It implements io.WriteSeeker, so the WAV writer can backfill the size of
// the RIFF chunk and of the data chunk when it is closed.
type wavBuffer struct {
	// data holds the bytes of the file.
	data []byte
	// pos is the offset of the next write.
	pos int64
}

// Write writes p at the current offset. The bytes after the write are kept.
//
// The buffer grows geometrically: a long synthesis writes thousands of
// frames, and reallocating the whole file for every frame would copy the
// answer once per frame.
func (b *wavBuffer) Write(p []byte) (int, error) {
	end := b.pos + int64(len(p))
	if end > int64(len(b.data)) {
		if end > int64(cap(b.data)) {
			grown := make([]byte, end, max(end, 2*int64(cap(b.data))))
			copy(grown, b.data)
			b.data = grown
		} else {
			b.data = b.data[:end]
		}
	}
	copy(b.data[b.pos:end], p)
	b.pos = end
	return len(p), nil
}

// Seek moves the offset of the next write.
func (b *wavBuffer) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekStart:
		b.pos = offset
	case io.SeekCurrent:
		b.pos += offset
	case io.SeekEnd:
		b.pos = int64(len(b.data)) + offset
	default:
		return 0, errors.New("httpapi: unknown whence")
	}
	if b.pos < 0 {
		return 0, errors.New("httpapi: negative offset")
	}
	return b.pos, nil
}

// Bytes returns the bytes of the file.
func (b *wavBuffer) Bytes() []byte {
	return b.data
}
