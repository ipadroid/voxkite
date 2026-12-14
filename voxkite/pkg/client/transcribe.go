package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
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
	if in.Audio == nil || strings.TrimSpace(in.Model) == "" || len(in.Model) > 4096 || len(in.Language) > 4096 || len(in.Mode) > 4096 || len(in.Purpose) > 4096 {
		return zero, speech.NewError(speech.CodeInvalidArgument, "invalid transcription request")
	}
	if err := speech.ValidatePurposeMode(in.Purpose, in.Mode); err != nil {
		return zero, err
	}
	if in.Mode == "" {
		in.Mode = speech.ModeRaw
	}
	if in.Purpose == "" {
		in.Purpose = speech.PurposeGeneral
	}
	var prefix bytes.Buffer
	mw := multipart.NewWriter(&prefix)
	fields := [][2]string{{"model", in.Model}}
	if in.Language != "" {
		fields = append(fields, [2]string{"language", in.Language})
	}
	fields = append(fields, [2]string{"mode", string(in.Mode)}, [2]string{"purpose", string(in.Purpose)}, [2]string{"response_format", "voxkite_verbose"})
	for _, f := range fields {
		if err := mw.WriteField(f[0], f[1]); err != nil {
			return zero, speech.NewError(speech.CodeInternal, "request failed")
		}
	}
	if _, err := mw.CreateFormFile("file", "audio.wav"); err != nil {
		return zero, speech.NewError(speech.CodeInternal, "request failed")
	}
	contentType := mw.FormDataContentType()
	// Copy the prefix before closing the writer, which emits the trailing boundary.
	head := append([]byte(nil), prefix.Bytes()...)
	prefix.Reset()
	if err := mw.Close(); err != nil {
		return zero, speech.NewError(speech.CodeInternal, "request failed")
	}
	body := &transcribeBody{ctx: ctx, reader: io.MultiReader(bytes.NewReader(head), in.Audio, bytes.NewReader(prefix.Bytes()))}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpointURL("v1/audio/transcriptions").String(), body)
	if err != nil {
		return zero, speech.NewError(speech.CodeInternal, "request failed")
	}
	req.Header.Set("Content-Type", contentType)
	if err = c.authorize(req); err != nil {
		return zero, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return zero, ctx.Err()
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return zero, context.DeadlineExceeded
		}
		if errors.Is(err, context.Canceled) {
			return zero, context.Canceled
		}
		return zero, speech.NewError(speech.CodeUnavailable, "connection failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		err = decodeHTTPError(resp)
		if ctx.Err() != nil {
			return zero, ctx.Err()
		}
		return zero, err
	}
	var raw json.RawMessage
	err = readJSON(resp.Body, &raw)
	if ctx.Err() != nil {
		return zero, ctx.Err()
	}
	var fieldsJSON map[string]json.RawMessage
	var result speech.Transcript
	if err != nil || json.Unmarshal(raw, &fieldsJSON) != nil || json.Unmarshal(raw, &result) != nil || !body.complete.Load() {
		return zero, speech.NewError(speech.CodeInternal, "invalid response")
	}
	for _, key := range []string{"raw_text", "selected_text", "mode", "purpose", "segments", "warnings"} {
		if len(fieldsJSON[key]) == 0 || string(fieldsJSON[key]) == "null" {
			return zero, speech.NewError(speech.CodeInternal, "invalid response")
		}
	}
	if result.Mode != in.Mode || result.Purpose != in.Purpose || result.Segments == nil || result.Warnings == nil {
		return zero, speech.NewError(speech.CodeInternal, "invalid response")
	}
	if result.Mode == speech.ModeRaw && (result.RawText != result.SelectedText || result.NormalizedText != "" || result.RewrittenText != "") {
		return zero, speech.NewError(speech.CodeInternal, "invalid response")
	}
	return result, nil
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
