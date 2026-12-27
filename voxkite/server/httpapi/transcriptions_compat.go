package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/ipadroid/voxkite/internal/transcript"
	"github.com/ipadroid/voxkite/pkg/audio"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/middleware"
)

const (
	openAITranscriptionsPath = "/openai/v1/audio/transcriptions"
	openAIUploadLimit        = 8 << 20
	openAIMaxParts           = 8
	openAIFieldStream        = "stream"

	// openAISSEFrameBytes 是 16 kHz 单声道 PCM16 的 200ms 分帧大小（3200 samples）。
	// openAISSEFramePace 按约 3.3 倍速（60ms/200ms 帧）有界发帧，并在末帧后留出消化间隔，
	// 避免打满 embedded 默认容量 8 的 heavy 队列。
	openAISSEFrameBytes   = 6400
	openAISSEFramePace    = 60 * time.Millisecond
	openAISSEMaxFeedRetry = 12
	openAISSEInitBackoff  = 25 * time.Millisecond
	openAISSEMaxBackoff   = 250 * time.Millisecond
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
		var granularityValues []string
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
			if isGranularityField(name) {
				value, readErr := readField(part, maxFieldBytes)
				if readErr != nil {
					writeError(w, r, http.StatusBadRequest, speech.CodeInvalidArgument, "a part of the form could not be read")
					return
				}
				granularityValues = append(granularityValues, value)
				continue
			}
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
		wordSelected, segmentSelected, hasGranularities, ok := parseTimestampGranularities(granularityValues)
		if !ok {
			writeError(w, r, http.StatusBadRequest, speech.CodeInvalidArgument, "the timestamp granularities are not valid")
			return
		}
		wantStream := false
		if stream, present := fields[openAIFieldStream]; present {
			switch strings.TrimSpace(stream) {
			case "false":
				wantStream = false
			case "true":
				wantStream = true
			default:
				writeError(w, r, http.StatusBadRequest, speech.CodeInvalidArgument, "stream must be true or false")
				return
			}
		}
		format := strings.TrimSpace(fields[fieldResponseFormat])
		if format == "" {
			format = formatJSON
		}
		if format != formatJSON && format != formatText && format != formatVerboseJSON {
			writeError(w, r, http.StatusBadRequest, speech.CodeInvalidArgument, "the response format is not supported")
			return
		}
		if hasGranularities && format != formatVerboseJSON {
			writeError(w, r, http.StatusBadRequest, speech.CodeInvalidArgument, "timestamp_granularities requires response_format=verbose_json")
			return
		}
		if wantStream && format != formatJSON {
			writeError(w, r, http.StatusBadRequest, speech.CodeInvalidArgument, "streaming is only supported with json response_format")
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
		pcm, err := extractOpenAIWAVPCM(file, opts.MaxAudioDuration)
		if err != nil {
			h.writeAudioError(w, r, err)
			return
		}
		if wantStream {
			h.serveOpenAITranscriptionSSE(w, r, model, language, pcm)
			return
		}
		tr, err := opts.Runtime.Transcribe(r.Context(), speech.TranscribeRequest{
			WordTimestamps: wordSelected, Model: model, Language: language, Mode: speech.ModeRaw,
			Purpose: speech.PurposeGeneral, Audio: bytes.NewReader(file),
		})
		if r.Context().Err() != nil {
			return
		}
		if err != nil {
			h.writeRuntimeError(w, r, err)
			return
		}
		if wordSelected && len(tr.Words) == 0 && strings.TrimSpace(tr.RawText) != "" {
			writeError(w, r, http.StatusUnprocessableEntity, speech.CodeUnsupported, "word timestamps are not available")
			return
		}
		tr.SelectedText = tr.RawText
		answer := transcriptAnswer{
			Format: format, Mode: speech.ModeRaw, Purpose: speech.PurposeGeneral,
			IncludeWords: wordSelected,
		}
		if format == formatVerboseJSON {
			duration := float64(len(pcm)) / float64(2*segmentTimelineRate)
			answer.Duration = &duration
			answer.Language = knownTranscriptLanguage(tr)
			answer.IncludeSegments = !hasGranularities || segmentSelected
		}
		h.writeTranscript(w, r, tr, answer)
	}))
}

type openAITranscriptionDeltaEvent struct {
	Type  string `json:"type"`
	Delta string `json:"delta"`
}

type openAITranscriptionDoneEvent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type openAITranscriptionSSEErrorEvent struct {
	Type  string                 `json:"type"`
	Error openAITranscriptionErr `json:"error"`
}

type openAITranscriptionErr struct {
	Message string  `json:"message"`
	Type    string  `json:"type"`
	Param   *string `json:"param"`
	Code    string  `json:"code"`
}

type openAIStreamOutcome struct {
	transcript speech.Transcript
	err        error
}

func (h *transcriptionsHandler) serveOpenAITranscriptionSSE(
	w http.ResponseWriter, r *http.Request, model, language string, pcm []byte,
) {
	session, err := h.opts.Runtime.NewSession(r.Context(), speech.SessionConfig{
		Model:     model,
		Language:  language,
		Mode:      speech.ModeRaw,
		Purpose:   speech.PurposeGeneral,
		Format:    speech.FormatPCM16Mono16k,
		Streaming: speech.StreamingTrue,
	})
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		code := speech.CodeOf(err)
		if code == speech.CodeUnsupported || code == speech.CodeModelNotFound {
			writeError(w, r, http.StatusBadRequest, speech.CodeUnsupported,
				"streaming is not supported for this model or runtime; use stream=false")
			return
		}
		h.writeRuntimeError(w, r, err)
		return
	}

	completed := false
	defer func() {
		if !completed {
			_ = session.Cancel()
		}
		_ = session.Close()
	}()

	events := session.Events()
	if err := waitOpenAISessionNegotiation(r.Context(), events); err != nil {
		if r.Context().Err() != nil {
			return
		}
		code := speech.CodeOf(err)
		if code == speech.CodeUnsupported || code == speech.CodeModelNotFound {
			writeError(w, r, http.StatusBadRequest, speech.CodeUnsupported,
				"streaming is not supported for this model or runtime; use stream=false")
			return
		}
		h.writeRuntimeError(w, r, err)
		return
	}

	writerCtx, cancelWriter := context.WithCancel(r.Context())
	writerResult := make(chan openAIStreamOutcome, 1)
	writerExited := make(chan struct{})
	go func() {
		defer close(writerExited)
		tr, feedErr := feedAndFinishOpenAISession(writerCtx, session, pcm)
		writerResult <- openAIStreamOutcome{transcript: tr, err: feedErr}
	}()
	defer func() {
		cancelWriter()
		<-writerExited
	}()

	rc := http.NewResponseController(w)
	started := false
	writeSSE := func(payload any) error {
		raw, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		return middleware.WriteResponseWithin(w, h.opts.ResponseWriteTimeout, func() error {
			if !started {
				w.Header().Set("Content-Type", "text/event-stream")
				w.Header().Set("Cache-Control", "no-cache")
				w.Header().Set("Connection", "keep-alive")
				w.Header().Set("X-Content-Type-Options", "nosniff")
				w.WriteHeader(http.StatusOK)
				started = true
			}
			if _, err := fmt.Fprintf(w, "data: %s\n\n", raw); err != nil {
				return err
			}
			if h.opts.ResponseWriteTimeout <= 0 {
				return rc.Flush()
			}
			return nil
		})
	}

	var lastSeg speech.Segment
	hasLastSeg := false
	var sentBuilder strings.Builder
	var eventErr error
	var completedTranscript *speech.Transcript
	completedCount := 0

	handleEvent := func(ev speech.Event) bool {
		switch ev.Type {
		case speech.EventTranscriptFinal:
			seg, ok := extractSpeechSegment(ev.Payload)
			if !ok {
				if eventErr == nil {
					eventErr = speech.NewError(speech.CodeInternal, "malformed final segment")
				}
				return true
			}
			if strings.TrimSpace(seg.Text) == "" {
				return true
			}
			delta := seg.Text
			if hasLastSeg {
				pair := transcript.Assemble([]speech.Segment{lastSeg, seg})
				delta = strings.TrimPrefix(pair, lastSeg.Text)
			}
			lastSeg = seg
			hasLastSeg = true
			if delta == "" {
				return true
			}
			sentBuilder.WriteString(delta)
			if err := writeSSE(openAITranscriptionDeltaEvent{
				Type:  "transcript.text.delta",
				Delta: delta,
			}); err != nil {
				slog.Error("httpapi: openai sse delta write failed")
				_ = session.Cancel()
				cancelWriter()
				return false
			}
		case speech.EventTranscriptPartial:
			// 仅消费已确认 final 事件，不推送临时假设。
		case speech.EventSessionCompleted:
			completedCount++
			if tr, ok := extractSpeechTranscript(ev.Payload); ok {
				completedTranscript = &tr
			} else if eventErr == nil {
				eventErr = speech.NewError(speech.CodeInternal, "malformed session completed payload")
			}
		case speech.EventSessionCanceled:
			if eventErr == nil {
				eventErr = speech.NewError(speech.CodeCanceled, "session canceled")
			}
		case speech.EventError:
			if eventErr == nil {
				eventErr = errorFromSessionEvent(ev.Payload)
			}
		}
		return true
	}

	var outcome openAIStreamOutcome
	writerFinished := false
	for events != nil {
		if writerFinished && outcome.err != nil {
			select {
			case ev, ok := <-events:
				if !ok {
					events = nil
					continue
				}
				if !handleEvent(ev) {
					return
				}
			default:
				events = nil
			}
			continue
		}
		var resultCh <-chan openAIStreamOutcome
		if !writerFinished {
			resultCh = writerResult
		}
		select {
		case <-r.Context().Done():
			_ = session.Cancel()
			cancelWriter()
			return
		case outcome = <-resultCh:
			writerFinished = true
		case ev, ok := <-events:
			if !ok {
				events = nil
				continue
			}
			if !handleEvent(ev) {
				return
			}
		}
	}

	if !writerFinished {
		outcome = <-writerResult
	}
	if r.Context().Err() != nil {
		return
	}

	finalErr := outcome.err
	if finalErr == nil {
		finalErr = eventErr
	}
	if finalErr == nil {
		sent := sentBuilder.String()
		if completedCount != 1 || completedTranscript == nil ||
			sent != completedTranscript.RawText || completedTranscript.RawText != outcome.transcript.RawText {
			finalErr = speech.NewError(speech.CodeInternal, "inconsistent or missing terminal transcript")
		}
	}
	if finalErr != nil {
		if !started {
			code := speech.CodeOf(finalErr)
			if code == speech.CodeUnsupported || code == speech.CodeModelNotFound {
				writeError(w, r, http.StatusBadRequest, speech.CodeUnsupported,
					"streaming is not supported for this model or runtime; use stream=false")
				return
			}
			h.writeRuntimeError(w, r, finalErr)
			return
		}
		_ = writeSSE(sanitizedOpenAISSEError(finalErr))
		return
	}

	if err := writeSSE(openAITranscriptionDoneEvent{
		Type: "transcript.text.done",
		Text: outcome.transcript.RawText,
	}); err != nil {
		slog.Error("httpapi: openai sse done write failed")
		return
	}
	completed = true
}

func waitOpenAISessionNegotiation(ctx context.Context, events <-chan speech.Event) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case ev, ok := <-events:
			if !ok {
				return speech.NewError(speech.CodeUnavailable, "session closed before negotiation")
			}
			switch ev.Type {
			case speech.EventSessionCreated:
				payload, ok := ev.Payload.(speech.SessionCreatedPayload)
				if !ok {
					if ptr, okPtr := ev.Payload.(*speech.SessionCreatedPayload); okPtr && ptr != nil {
						payload = *ptr
						ok = true
					}
				}
				if !ok || payload.Streaming != speech.StreamingTrue || payload.SampleRate != 16000 {
					return speech.ErrUnsupported
				}
				return nil
			case speech.EventError:
				return errorFromSessionEvent(ev.Payload)
			default:
				return speech.NewError(speech.CodeInternal, "unexpected event before session creation")
			}
		}
	}
}

func feedAndFinishOpenAISession(ctx context.Context, session speech.Session, pcm []byte) (speech.Transcript, error) {
	var startSample int64
	for offset := 0; offset < len(pcm); offset += openAISSEFrameBytes {
		if offset > 0 {
			if err := sleepCancelable(ctx, openAISSEFramePace); err != nil {
				_ = session.Cancel()
				return speech.Transcript{}, err
			}
		}
		end := offset + openAISSEFrameBytes
		if end > len(pcm) {
			end = len(pcm)
		}
		frame := speech.AudioFrame{
			Format:      speech.FormatPCM16Mono16k,
			Data:        append([]byte(nil), pcm[offset:end]...),
			StartSample: startSample,
		}
		if err := feedWithBoundedRetry(ctx, session, frame); err != nil {
			_ = session.Cancel()
			return speech.Transcript{}, err
		}
		startSample += int64((end - offset) / 2)
	}
	if len(pcm) > 0 {
		if err := sleepCancelable(ctx, openAISSEFramePace); err != nil {
			_ = session.Cancel()
			return speech.Transcript{}, err
		}
	}
	// Finish 一旦报错不可重试。
	return session.Finish(ctx)
}

func feedWithBoundedRetry(ctx context.Context, session speech.Session, frame speech.AudioFrame) error {
	backoff := openAISSEInitBackoff
	for attempt := 0; ; attempt++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err := session.Feed(ctx, frame)
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, speech.ErrAudioAdmissionUnknown) || !isRetryableFeedError(err) || attempt >= openAISSEMaxFeedRetry {
			return err
		}
		if sleepErr := sleepCancelable(ctx, backoff); sleepErr != nil {
			return sleepErr
		}
		backoff *= 2
		if backoff > openAISSEMaxBackoff {
			backoff = openAISSEMaxBackoff
		}
	}
}

func isRetryableFeedError(err error) bool {
	code := speech.CodeOf(err)
	return code == speech.CodeBackpressure || code == speech.CodeResourceExhausted
}

func sleepCancelable(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func extractSpeechSegment(payload any) (speech.Segment, bool) {
	if seg, ok := payload.(speech.Segment); ok {
		return seg, true
	}
	if segPtr, ok := payload.(*speech.Segment); ok && segPtr != nil {
		return *segPtr, true
	}
	return speech.Segment{}, false
}

func errorFromSessionEvent(payload any) error {
	if ep, ok := payload.(speech.ErrorPayload); ok {
		return speech.NewError(ep.Error.Code, "%s", ep.Error.Message)
	}
	if epPtr, ok := payload.(*speech.ErrorPayload); ok && epPtr != nil {
		return speech.NewError(epPtr.Error.Code, "%s", epPtr.Error.Message)
	}
	return speech.NewError(speech.CodeInternal, "session failed")
}

func sanitizedOpenAISSEError(err error) openAITranscriptionSSEErrorEvent {
	code := speech.CodeOf(err)
	if !code.Valid() {
		code = speech.CodeInternal
	}
	status := statusForCode(code)
	errType, errCode := openAIErrorFields(status, code)
	return openAITranscriptionSSEErrorEvent{
		Type: "error",
		Error: openAITranscriptionErr{
			Message: messageForCode(code),
			Type:    errType,
			Param:   nil,
			Code:    errCode,
		},
	}
}

func openAIErrorFields(status int, code speech.Code) (string, string) {
	switch status {
	case http.StatusUnauthorized:
		return "authentication_error", "invalid_api_key"
	case http.StatusForbidden:
		return "permission_error", "permission_denied"
	case http.StatusNotFound:
		return "invalid_request_error", "model_not_found"
	case http.StatusConflict:
		return "invalid_request_error", "model_not_ready"
	case http.StatusRequestEntityTooLarge:
		return "invalid_request_error", "request_too_large"
	case http.StatusTooManyRequests:
		return "rate_limit_error", "rate_limit_exceeded"
	case http.StatusRequestTimeout, http.StatusGatewayTimeout:
		return "server_error", "timeout"
	case http.StatusServiceUnavailable:
		return "server_error", "service_unavailable"
	default:
		if status >= 500 {
			return "server_error", "internal_error"
		}
		if code == speech.CodeUnsupported {
			return "invalid_request_error", "unsupported_parameter"
		}
		return "invalid_request_error", "invalid_parameter"
	}
}

func extractSpeechTranscript(payload any) (speech.Transcript, bool) {
	if tr, ok := payload.(speech.Transcript); ok {
		return tr, true
	}
	if trPtr, ok := payload.(*speech.Transcript); ok && trPtr != nil {
		return *trPtr, true
	}
	return speech.Transcript{}, false
}

func extractOpenAIWAVPCM(file []byte, maxDuration time.Duration) ([]byte, error) {
	header, err := checkWAVHeader(bytes.NewReader(file), maxDuration)
	if errors.Is(err, audio.ErrLimitExceeded) {
		return nil, errAudioTooLong
	}
	if err != nil {
		return nil, err
	}
	info := header.info
	if info.Channels != 1 || info.SampleRate != 16000 {
		return nil, audio.ErrUnsupportedWAV
	}
	available := int64(len(file) - len(header.bytes))
	size := info.DataBytes
	if size < 0 {
		size = available
	}
	if size == 0 || size > available || size%2 != 0 {
		return nil, audio.ErrBadHeader
	}
	if maxDuration > 0 && size/2 > int64(maxDuration)*16000/int64(time.Second) {
		return nil, errAudioTooLong
	}
	start := len(header.bytes)
	return file[start : start+int(size)], nil
}
