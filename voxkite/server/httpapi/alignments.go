package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"strings"

	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/middleware"
)

// AlignmentsPath is the path of the article alignment endpoint.
const AlignmentsPath = "/v1/audio/alignments"

// fieldReference holds the English article to align.
const fieldReference = "text"

// AlignmentsHandler returns the handler of the article alignment endpoint.
//
// The handler serves POST /v1/audio/alignments. It streams the audio to the
// runtime like the native transcription endpoint, aligns the fixed article to
// the recognized word timeline locally, and never sends the article to a
// model. The form fields are strictly model, text and language, and the audio
// file must be the last part.
func AlignmentsHandler(opts TranscriptionsOptions) http.Handler {
	limit := opts.MaxRequestBytes
	if limit <= 0 {
		limit = 32 << 20
	}
	return middleware.LimitBody(limit)(&alignmentsHandler{opts: opts, base: &transcriptionsHandler{opts: opts}})
}

type alignmentsHandler struct {
	opts TranscriptionsOptions
	base *transcriptionsHandler
}

func (h *alignmentsHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if id := middleware.RequestIDFromContext(r.Context()); id != "" {
		w.Header().Set(middleware.RequestIDHeader, id)
	}
	if r.URL.Path != AlignmentsPath {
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
			h.serveFile(w, r, part, fields, reader)
			return
		}
		if !alignmentField(name) {
			writeError(w, r, http.StatusBadRequest, speech.CodeInvalidArgument,
				"the form holds an unknown field")
			return
		}
		if _, twice := fields[name]; twice {
			writeError(w, r, http.StatusBadRequest, speech.CodeInvalidArgument,
				"the form holds a field twice")
			return
		}
		limit := int64(maxFieldBytes)
		if name == fieldReference {
			limit = speech.MaxReferenceBytes
		}
		value, err := readField(part, limit)
		if err != nil {
			writeError(w, r, http.StatusBadRequest, speech.CodeInvalidArgument,
				"a field of the form is too long")
			return
		}
		fields[name] = value
	}
}

func (h *alignmentsHandler) serveFile(w http.ResponseWriter, r *http.Request,
	part *multipart.Part, fields map[string]string, reader *multipart.Reader) {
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
	if language != "auto" && language != "en" {
		writeError(w, r, http.StatusBadRequest, speech.CodeInvalidArgument,
			"the language must be en or auto")
		return
	}
	text := fields[fieldReference]
	// The article is validated before any audio is decoded and never becomes
	// a prompt for the model.
	if err := speech.ValidateReference(text); err != nil {
		writeError(w, r, http.StatusBadRequest, speech.CodeInvalidArgument,
			"the reference text is not a valid English article")
		return
	}
	if !acceptedAudioType(part.Header.Get("Content-Type")) {
		writeError(w, r, http.StatusUnsupportedMediaType, speech.CodeUnsupported,
			"the type of the audio is not supported")
		return
	}
	header, err := checkWAVHeader(part, h.opts.MaxAudioDuration)
	if err != nil {
		h.base.writeAudioError(w, r, err)
		return
	}
	counter := &durationReader{
		reader:         part,
		bytesPerSecond: bytesPerSecond(header.info),
		limit:          h.opts.MaxAudioDuration,
	}
	stream := io.MultiReader(bytes.NewReader(header.bytes), counter)
	transcript, complete, err := h.base.transcribe(r.Context(), speech.TranscribeRequest{
		WordTimestamps: true,
		Model:          model,
		Language:       language,
		Mode:           speech.ModeRaw,
		Purpose:        speech.PurposeGeneral,
	}, stream)
	if counter.exceeded {
		writeError(w, r, http.StatusRequestEntityTooLarge, speech.CodeResourceExhausted,
			"the audio is too long")
		return
	}
	if err != nil {
		h.base.writeRuntimeError(w, r, err)
		return
	}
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
	alignment, err := speech.AlignReference(r.Context(), text, transcript)
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		code := speech.CodeOf(err)
		if code == speech.CodeCanceled {
			return
		}
		writeError(w, r, statusForCode(code), code, messageForCode(code))
		return
	}
	h.writeAlignment(w, r, alignment)
}

func (h *alignmentsHandler) writeAlignment(w http.ResponseWriter, r *http.Request, alignment speech.Alignment) {
	body, err := json.Marshal(alignment)
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, speech.CodeInternal, "internal error")
		return
	}
	committed := false
	err = middleware.WriteResponseWithin(w, h.opts.ResponseWriteTimeout, func() error {
		w.Header().Set("Content-Type", "application/json")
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
		slog.Error("httpapi: alignment response write failed")
	}
}

func alignmentField(name string) bool {
	switch name {
	case fieldModel, fieldReference, fieldLanguage:
		return true
	default:
		return false
	}
}
