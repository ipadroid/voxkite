package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"strings"
	"sync/atomic"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// Transcribe sends a WAV stream without buffering or closing the caller's reader.
// Cancellation prevents subsequent reads but cannot interrupt a reader already blocked in Read.
func (c *Client) Transcribe(ctx context.Context, in speech.TranscribeRequest) (speech.Transcript, error) {
	var zero speech.Transcript
	ctx, cancel := c.requestContext(ctx)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	if err := normalizeTranscribeRequest(&in); err != nil {
		return zero, err
	}
	fields := [][2]string{{"model", in.Model}}
	if in.Language != "" {
		fields = append(fields, [2]string{"language", in.Language})
	}
	fields = append(fields,
		[2]string{"mode", string(in.Mode)},
		[2]string{"purpose", string(in.Purpose)},
		[2]string{"response_format", "voxkite_verbose"},
	)
	if in.WordTimestamps {
		fields = append(fields, [2]string{"timestamp_granularities[]", "word"})
	}
	resp, body, err := c.sendAudioUpload(ctx, "v1/audio/transcriptions", fields, in.Audio)
	if err != nil {
		return zero, err
	}
	raw, fieldsJSON, err := c.readAudioResponse(ctx, resp, body)
	if err != nil {
		return zero, err
	}
	for _, key := range []string{"raw_text", "selected_text", "mode", "purpose", "segments", "warnings"} {
		if missingJSONField(fieldsJSON, key) {
			return zero, speech.NewError(speech.CodeInternal, "invalid response")
		}
	}
	var result speech.Transcript
	if json.Unmarshal(raw, &result) != nil || result.Segments == nil || result.Warnings == nil {
		return zero, speech.NewError(speech.CodeInternal, "invalid response")
	}
	if result.Mode != in.Mode || result.Purpose != in.Purpose {
		return zero, speech.NewError(speech.CodeInternal, "invalid response")
	}
	if result.Mode == speech.ModeRaw && (result.RawText != result.SelectedText || result.NormalizedText != "" || result.RewrittenText != "") {
		return zero, speech.NewError(speech.CodeInternal, "invalid response")
	}
	if in.WordTimestamps {
		if missingJSONField(fieldsJSON, "words") || result.Words == nil {
			return zero, speech.NewError(speech.CodeUnsupported, "word timestamps are not supported")
		}
		if !validTranscriptWords(result.RawText, result.Words) {
			return zero, speech.NewError(speech.CodeInternal, "invalid response")
		}
	}
	return result, nil
}

func validTranscriptWords(rawText string, words []speech.Word) bool {
	if len(words) > speech.MaxTimedWords {
		return false
	}
	if strings.TrimSpace(rawText) != "" && len(words) == 0 {
		return false
	}
	previousEnd := 0.0
	for i, word := range words {
		if strings.TrimSpace(word.Word) == "" {
			return false
		}
		if math.IsNaN(word.Start) || math.IsInf(word.Start, 0) || math.IsNaN(word.End) || math.IsInf(word.End, 0) {
			return false
		}
		if word.Start < 0 || word.End <= word.Start {
			return false
		}
		if i > 0 && word.Start < previousEnd {
			return false
		}
		previousEnd = word.End
	}
	return true
}

func normalizeTranscribeRequest(in *speech.TranscribeRequest) error {
	if in.Audio == nil || strings.TrimSpace(in.Model) == "" || len(in.Model) > 4096 || len(in.Language) > 4096 || len(in.Mode) > 4096 || len(in.Purpose) > 4096 {
		return speech.NewError(speech.CodeInvalidArgument, "invalid transcription request")
	}
	if err := speech.ValidatePurposeMode(in.Purpose, in.Mode); err != nil {
		return err
	}
	if in.Mode == "" {
		in.Mode = speech.ModeRaw
	}
	if in.Purpose == "" {
		in.Purpose = speech.PurposeGeneral
	}
	if in.WordTimestamps && (in.Mode != speech.ModeRaw || in.Purpose != speech.PurposeGeneral) {
		return speech.NewError(speech.CodeInvalidArgument, "word timestamps require raw mode and general purpose")
	}
	return nil
}

func missingJSONField(fields map[string]json.RawMessage, key string) bool {
	value, ok := fields[key]
	return !ok || len(value) == 0 || string(value) == "null"
}

// sendAudioUpload streams multipart fields followed by the audio file. It
// reuses the authorization and transport error mapping of the client.
func (c *Client) sendAudioUpload(ctx context.Context, route string, fields [][2]string, audio io.Reader) (*http.Response, *transcribeBody, error) {
	var prefix bytes.Buffer
	mw := multipart.NewWriter(&prefix)
	for _, f := range fields {
		if err := mw.WriteField(f[0], f[1]); err != nil {
			return nil, nil, speech.NewError(speech.CodeInternal, "request failed")
		}
	}
	if _, err := mw.CreateFormFile("file", "audio.wav"); err != nil {
		return nil, nil, speech.NewError(speech.CodeInternal, "request failed")
	}
	contentType := mw.FormDataContentType()
	// Copy the prefix before closing the writer, which emits the trailing boundary.
	head := append([]byte(nil), prefix.Bytes()...)
	prefix.Reset()
	if err := mw.Close(); err != nil {
		return nil, nil, speech.NewError(speech.CodeInternal, "request failed")
	}
	body := &transcribeBody{ctx: ctx, reader: io.MultiReader(bytes.NewReader(head), audio, bytes.NewReader(prefix.Bytes()))}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpointURL(route).String(), body)
	if err != nil {
		return nil, nil, speech.NewError(speech.CodeInternal, "request failed")
	}
	req.Header.Set("Content-Type", contentType)
	if err = c.authorize(req); err != nil {
		return nil, nil, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, nil, context.DeadlineExceeded
		}
		if errors.Is(err, context.Canceled) {
			return nil, nil, context.Canceled
		}
		return nil, nil, speech.NewError(speech.CodeUnavailable, "connection failed")
	}
	return resp, body, nil
}

func (c *Client) readAudioResponse(ctx context.Context, resp *http.Response, body *transcribeBody) (json.RawMessage, map[string]json.RawMessage, error) {
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		err := decodeHTTPError(resp)
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		return nil, nil, err
	}
	var raw json.RawMessage
	err := readJSON(resp.Body, &raw)
	if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	var fieldsJSON map[string]json.RawMessage
	if err != nil || json.Unmarshal(raw, &fieldsJSON) != nil || !body.complete.Load() {
		return nil, nil, speech.NewError(speech.CodeInternal, "invalid response")
	}
	return raw, fieldsJSON, nil
}

type transcribeBody struct {
	ctx      context.Context
	reader   io.Reader
	complete atomic.Bool
}

func (b *transcribeBody) Read(p []byte) (int, error) {
	if err := b.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := b.reader.Read(p)
	if err == io.EOF {
		b.complete.Store(true)
	}
	return n, err
}
