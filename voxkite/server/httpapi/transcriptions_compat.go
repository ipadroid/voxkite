package httpapi

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/ipadroid/voxkite/pkg/audio"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/middleware"
)

const (
	openAITranscriptionsPath = "/openai/v1/audio/transcriptions"
	openAIUploadLimit        = 8 << 20
	openAIMaxParts           = 5
	openAIFieldStream        = "stream"
)

func openAITranscriptionsHandler(opts TranscriptionsOptions) http.Handler {
	// Keep the slot through runtime completion, when the audio buffer is no
	// longer reachable by the request. The native streaming route has its own
	// admission path.
	slot := make(chan struct{}, 1)
	h := &transcriptionsHandler{opts: opts}
	return middleware.LimitBody(opts.MaxRequestBytes)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			writeError(w, r, http.StatusMethodNotAllowed, speech.CodeInvalidArgument, "the method is not allowed")
			return
		}
		if !isMultipartForm(r) {
			writeError(w, r, http.StatusUnsupportedMediaType, speech.CodeUnsupported, "the request is not a multipart form")
			return
		}
		reader, err := r.MultipartReader()
		if err != nil {
			writeError(w, r, http.StatusUnsupportedMediaType, speech.CodeUnsupported, "the request is not a multipart form")
			return
		}
		if opts.Runtime == nil {
			writeError(w, r, http.StatusServiceUnavailable, speech.CodeUnavailable, "the runtime is not available")
			return
		}
		select {
		case slot <- struct{}{}:
			defer func() { <-slot }()
		default:
			h.writeRuntimeError(w, r, speech.ErrBackpressure)
			return
		}

		fields := make(map[string]string, openAIMaxParts)
		var file []byte
		for parts := 0; ; parts++ {
			if r.Context().Err() != nil {
				return
			}
			part, err := reader.NextPart()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil || parts >= openAIMaxParts {
				writeError(w, r, http.StatusBadRequest, speech.CodeInvalidArgument, "the multipart form is malformed or has too many parts")
				return
			}
			name := part.FormName()
			if _, exists := fields[name]; exists {
				writeError(w, r, http.StatusBadRequest, speech.CodeInvalidArgument, "the form holds a field twice")
				return
			}
			switch name {
			case fieldFile:
				file, err = io.ReadAll(io.LimitReader(part, openAIUploadLimit+1))
				if len(file) > openAIUploadLimit {
					writeError(w, r, http.StatusRequestEntityTooLarge, speech.CodeResourceExhausted, "the audio file is too large")
					return
				}
				fields[name] = ""
			case fieldModel, fieldLanguage, fieldResponseFormat, openAIFieldStream:
				fields[name], err = readField(part, maxFieldBytes)
			default:
				writeError(w, r, http.StatusBadRequest, speech.CodeInvalidArgument, "the form holds an unsupported field")
				return
			}
			if err != nil {
				writeError(w, r, http.StatusBadRequest, speech.CodeInvalidArgument, "a part of the form could not be read")
				return
			}
		}

		model := strings.TrimSpace(fields[fieldModel])
		if len(file) == 0 || model == "" {
			writeError(w, r, http.StatusBadRequest, speech.CodeInvalidArgument, "file and model are required")
			return
		}
		if stream, present := fields[openAIFieldStream]; present {
			switch strings.TrimSpace(stream) {
			case "false":
			case "true":
				writeError(w, r, http.StatusBadRequest, speech.CodeUnsupported, "streaming is not supported for this endpoint; use stream=false")
				return
			default:
				writeError(w, r, http.StatusBadRequest, speech.CodeInvalidArgument, "stream must be true or false")
				return
			}
		}
		format := strings.TrimSpace(fields[fieldResponseFormat])
		if format == "" {
			format = formatJSON
		}
		if format != formatJSON && format != formatText {
			writeError(w, r, http.StatusBadRequest, speech.CodeInvalidArgument, "the response format is not supported")
			return
		}
		language := strings.TrimSpace(fields[fieldLanguage])
		if language == "" {
			language = defaultLanguage
		}

		// Count any multipart epilogue toward the request body limit as well.
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			writeError(w, r, http.StatusBadRequest, speech.CodeInvalidArgument, "the request body could not be read")
			return
		}
		if r.Context().Err() != nil {
			return
		}
		if err := validateOpenAIWAV(file, opts.MaxAudioDuration); err != nil {
			h.writeAudioError(w, r, err)
			return
		}
		transcript, err := opts.Runtime.Transcribe(r.Context(), speech.TranscribeRequest{
			Model: model, Language: language, Mode: speech.ModeRaw,
			Purpose: speech.PurposeGeneral, Audio: bytes.NewReader(file),
		})
		if r.Context().Err() != nil {
			return
		}
		if err != nil {
			h.writeRuntimeError(w, r, err)
			return
		}
		transcript.SelectedText = transcript.RawText
		h.writeTranscript(w, r, transcript, format, speech.ModeRaw, speech.PurposeGeneral)
	}))
}

func validateOpenAIWAV(file []byte, maxDuration time.Duration) error {
	header, err := checkWAVHeader(bytes.NewReader(file), maxDuration)
	if errors.Is(err, audio.ErrLimitExceeded) {
		return errAudioTooLong
	}
	if err != nil {
		return err
	}
	info := header.info
	if info.Channels != 1 || info.SampleRate != 16000 {
		return audio.ErrUnsupportedWAV
	}
	available := int64(len(file) - len(header.bytes))
	size := info.DataBytes
	if size < 0 {
		size = available
	}
	if size == 0 || size > available || size%2 != 0 {
		return audio.ErrBadHeader
	}
	if maxDuration > 0 && size/2 > int64(maxDuration)*16000/int64(time.Second) {
		return errAudioTooLong
	}
	return nil
}
