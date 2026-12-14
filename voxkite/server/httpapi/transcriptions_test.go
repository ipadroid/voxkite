package httpapi

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/mock"
	"github.com/ipadroid/voxkite/runtime/embedded"
	"github.com/ipadroid/voxkite/server/middleware"
)

// The identifiers of the mock models used by the end to end test.
const (
	mockASRModelID = "mock-asr"
	mockVADModelID = "mock-vad"
)

// stubRuntime is a speech.Runtime that answers with a canned transcript or a
// canned error. It records the request it received and the number of bytes it
// read from the audio.
type stubRuntime struct {
	// transcript is the answer of a successful transcription.
	transcript speech.Transcript
	// err is the answer of a failed transcription.
	err error
	// readLimit is the number of bytes the runtime reads before it stops. Zero
	// reads the whole stream.
	readLimit int
	// counter is the reader of the request body. It counts the bytes that
	// were read before the runtime was called.
	counter *countingReader
	// request is the last request the runtime received.
	request speech.TranscribeRequest
	// read is the number of bytes the runtime read from the audio.
	read int
	// readAtCall is the number of bytes that the body had delivered when the
	// runtime was called.
	readAtCall int64
}

// Start implements speech.Runtime.
func (s *stubRuntime) Start(context.Context) error { return nil }

// Transcribe implements speech.Runtime.
func (s *stubRuntime) Transcribe(ctx context.Context, req speech.TranscribeRequest) (speech.Transcript, error) {
	s.request = req
	if s.counter != nil {
		s.readAtCall = s.counter.read.Load()
	}
	if req.Audio == nil {
		return speech.Transcript{}, s.err
	}
	buf := make([]byte, 4096)
	for {
		n, err := req.Audio.Read(buf)
		s.read += n
		if s.readLimit > 0 && s.read >= s.readLimit {
			break
		}
		if err != nil {
			break
		}
		if n == 0 {
			break
		}
	}
	if s.err != nil {
		return speech.Transcript{}, s.err
	}
	return s.transcript, nil
}

// NewSession implements speech.Runtime.
func (s *stubRuntime) NewSession(context.Context, speech.SessionConfig) (speech.Session, error) {
	return nil, speech.ErrUnsupported
}

// Synthesize implements speech.Runtime.
func (s *stubRuntime) Synthesize(context.Context, speech.SynthesizeRequest) (speech.AudioStream, error) {
	return nil, speech.ErrUnsupported
}

// Capabilities implements speech.Runtime.
func (s *stubRuntime) Capabilities(context.Context) (speech.Capabilities, error) {
	return speech.Capabilities{}, nil
}

// Close implements speech.Runtime.
func (s *stubRuntime) Close() error { return nil }

// The runtime implements the public runtime contract of the SDK.
var _ speech.Runtime = (*stubRuntime)(nil)

// formPart is one part of a multipart form.
type formPart struct {
	// name is the name of the field.
	name string
	// value is the value of a text field.
	value string
	// file is the content of the file part.
	file []byte
	// contentType is the media type of the file part.
	contentType string
	// filename is the file name of the file part.
	filename string
}

// textField returns a text field of a form.
func textField(name, value string) formPart {
	return formPart{name: name, value: value}
}

// fileField returns the file part of a form.
func fileField(content []byte, contentType string) formPart {
	return formPart{name: fieldFile, file: content, contentType: contentType, filename: "audio.wav"}
}

// buildBody builds a multipart body and returns it with its content type.
func buildBody(t *testing.T, parts ...formPart) (io.Reader, string) {
	t.Helper()
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	for _, part := range parts {
		var (
			out io.Writer
			err error
		)
		if part.file == nil {
			out, err = writer.CreateFormField(part.name)
		} else {
			header := make(textproto.MIMEHeader)
			header.Set("Content-Disposition", fmt.Sprintf(`form-data; name="%s"; filename="%s"`,
				part.name, part.filename))
			if part.contentType != "" {
				header.Set("Content-Type", part.contentType)
			}
			out, err = writer.CreatePart(header)
		}
		if err != nil {
			t.Fatalf("CreatePart: %v", err)
		}
		if part.file == nil {
			_, err = io.WriteString(out, part.value)
		} else {
			_, err = out.Write(part.file)
		}
		if err != nil {
			t.Fatalf("write part: %v", err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close the form: %v", err)
	}
	return &buf, writer.FormDataContentType()
}

// wavBytes builds a RIFF/WAVE stream with 16 bit PCM samples.
//
// The sizes of the header are exact, so that the reader knows the length of
// the audio.
func wavBytes(t *testing.T, rate, channels, frames int) []byte {
	t.Helper()
	dataBytes := frames * channels * 2
	buf := &bytes.Buffer{}
	buf.WriteString("RIFF")
	writeU32(t, buf, uint32(36+dataBytes))
	buf.WriteString("WAVEfmt ")
	writeU32(t, buf, 16)
	writeU16(t, buf, 1)
	writeU16(t, buf, uint16(channels))
	writeU32(t, buf, uint32(rate))
	writeU32(t, buf, uint32(rate*channels*2))
	writeU16(t, buf, uint16(channels*2))
	writeU16(t, buf, 16)
	buf.WriteString("data")
	writeU32(t, buf, uint32(dataBytes))
	for i := 0; i < frames*channels; i++ {
		writeU16(t, buf, uint16(1000+i%1000))
	}
	return buf.Bytes()
}

// writeU16 writes a little endian 16 bit value.
func writeU16(t *testing.T, buf *bytes.Buffer, value uint16) {
	t.Helper()
	if err := binary.Write(buf, binary.LittleEndian, value); err != nil {
		t.Fatalf("write the value: %v", err)
	}
}

// writeU32 writes a little endian 32 bit value.
func writeU32(t *testing.T, buf *bytes.Buffer, value uint32) {
	t.Helper()
	if err := binary.Write(buf, binary.LittleEndian, value); err != nil {
		t.Fatalf("write the value: %v", err)
	}
}

// do sends a request to the handler and returns the recorder.
func do(t *testing.T, handler http.Handler, req *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

// post builds a multipart request for the transcription endpoint.
func post(t *testing.T, parts ...formPart) *http.Request {
	t.Helper()
	body, contentType := buildBody(t, parts...)
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18080"+TranscriptionsPath, body)
	req.Header.Set("Content-Type", contentType)
	return req
}

// errorBody is the body of a failed request.
type errorBody struct {
	Error struct {
		Code      string `json:"code"`
		Message   string `json:"message"`
		Retryable bool   `json:"retryable"`
		RequestID string `json:"request_id"`
	} `json:"error"`
}

// decodeError decodes the body of a failed request.
func decodeError(t *testing.T, rec *httptest.ResponseRecorder) errorBody {
	t.Helper()
	var body errorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("the error body is not JSON: %v (%q)", err, rec.Body.String())
	}
	return body
}

// transcriptJSON is the body of a verbose response.
type transcriptJSON struct {
	RawText        string `json:"raw_text"`
	SelectedText   string `json:"selected_text"`
	NormalizedText string `json:"normalized_text"`
	RewrittenText  string `json:"rewritten_text"`
	Mode           string `json:"mode"`
	Purpose        string `json:"purpose"`
	Segments       []struct {
		SegmentID   int    `json:"segment_id"`
		Revision    int    `json:"revision"`
		StartSample int64  `json:"start_sample"`
		EndSample   int64  `json:"end_sample"`
		Text        string `json:"text"`
	} `json:"segments"`
	Warnings []string `json:"warnings"`
}

// The stub answers with a transcript that holds every field of the contract.
func stubTranscript() speech.Transcript {
	return speech.Transcript{
		RawText:        "raw text",
		NormalizedText: "normalized text",
		RewrittenText:  "rewritten text",
		SelectedText:   "selected text",
		Mode:           speech.ModeFast,
		Purpose:        speech.PurposeGeneral,
		Segments: []speech.Segment{{
			SegmentID:   1,
			Revision:    1,
			StartSample: 0,
			EndSample:   16000,
			Text:        "raw text",
			Language:    "zh",
		}},
		Warnings: []string{},
	}
}

// newHandler returns a handler backed by the given runtime.
func newHandler(rt speech.Runtime, mutate func(*TranscriptionsOptions)) http.Handler {
	opts := TranscriptionsOptions{Runtime: rt}
	if mutate != nil {
		mutate(&opts)
	}
	return TranscriptionsHandler(opts)
}

func TestTheJSONFormatReturnsTheSelectedText(t *testing.T) {
	rt := &stubRuntime{transcript: stubTranscript()}
	rec := do(t, newHandler(rt, nil), post(t,
		textField(fieldModel, "sensevoice-int8"),
		textField(fieldResponseFormat, "json"),
		fileField(wavBytes(t, 16000, 1, 1600), "audio/wav"),
	))
	if rec.Code != http.StatusOK {
		t.Fatalf("the status is %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("the content type is %q, want application/json", got)
	}
	var body struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("the body is not JSON: %v (%q)", err, rec.Body.String())
	}
	if body.Text != "selected text" {
		t.Fatalf("the text is %q, want %q", body.Text, "selected text")
	}
	// The OpenAI subset holds the text only.
	if strings.Contains(rec.Body.String(), "raw_text") {
		t.Fatalf("the body of the json format holds more than the text: %q", rec.Body.String())
	}
}

func TestTheTextFormatReturnsThePlainText(t *testing.T) {
	rt := &stubRuntime{transcript: stubTranscript()}
	rec := do(t, newHandler(rt, nil), post(t,
		textField(fieldModel, "sensevoice-int8"),
		textField(fieldResponseFormat, "text"),
		fileField(wavBytes(t, 16000, 1, 1600), "audio/wav"),
	))
	if rec.Code != http.StatusOK {
		t.Fatalf("the status is %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != "text/plain; charset=utf-8" {
		t.Fatalf("the content type is %q, want text/plain; charset=utf-8", got)
	}
	if rec.Body.String() != "selected text" {
		t.Fatalf("the body is %q, want %q", rec.Body.String(), "selected text")
	}
}

func TestTheVerboseFormatReturnsTheWholeTranscript(t *testing.T) {
	rt := &stubRuntime{transcript: stubTranscript()}
	rec := do(t, newHandler(rt, nil), post(t,
		textField(fieldModel, "sensevoice-int8"),
		textField(fieldResponseFormat, "voxkite_verbose"),
		fileField(wavBytes(t, 16000, 1, 1600), "audio/wav"),
	))
	if rec.Code != http.StatusOK {
		t.Fatalf("the status is %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	var body transcriptJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("the body is not JSON: %v (%q)", err, rec.Body.String())
	}
	if body.RawText != "raw text" || body.SelectedText != "selected text" {
		t.Fatalf("the transcript is %+v, want the raw and the selected text", body)
	}
	if body.NormalizedText != "normalized text" || body.RewrittenText != "rewritten text" {
		t.Fatalf("the transcript is %+v, want the normalized and the rewritten text", body)
	}
	if body.Mode != "fast" || body.Purpose != "general" {
		t.Fatalf("the transcript is %+v, want the mode and the purpose", body)
	}
	if len(body.Segments) != 1 || body.Segments[0].Text != "raw text" {
		t.Fatalf("the segments are %+v, want one segment", body.Segments)
	}
	if body.Warnings == nil {
		t.Fatal("the warnings are null, want an array")
	}
}

func TestTheUnknownResponseFormatIsRefused(t *testing.T) {
	rt := &stubRuntime{transcript: stubTranscript()}
	rec := do(t, newHandler(rt, nil), post(t,
		textField(fieldModel, "sensevoice-int8"),
		textField(fieldResponseFormat, "srt"),
		fileField(wavBytes(t, 16000, 1, 1600), "audio/wav"),
	))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("the status is %d, want 400 (%s)", rec.Code, rec.Body.String())
	}
	body := decodeError(t, rec)
	if body.Error.Code != string(speech.CodeInvalidArgument) {
		t.Fatalf("the code is %q, want INVALID_ARGUMENT", body.Error.Code)
	}
	if rt.read != 0 {
		t.Fatal("the runtime was called for a refused request")
	}
}

func TestTheUnknownFieldIsRefused(t *testing.T) {
	rt := &stubRuntime{transcript: stubTranscript()}
	rec := do(t, newHandler(rt, nil), post(t,
		textField(fieldModel, "sensevoice-int8"),
		textField("temperature", "0.5"),
		fileField(wavBytes(t, 16000, 1, 1600), "audio/wav"),
	))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("the status is %d, want 400 (%s)", rec.Code, rec.Body.String())
	}
	body := decodeError(t, rec)
	if body.Error.Code != string(speech.CodeInvalidArgument) {
		t.Fatalf("the code is %q, want INVALID_ARGUMENT", body.Error.Code)
	}
	// The refused field never reaches the answer.
	if strings.Contains(rec.Body.String(), "temperature") {
		t.Fatalf("the answer echoes the refused field: %q", rec.Body.String())
	}
}

func TestTheUnknownModeIsRefused(t *testing.T) {
	rt := &stubRuntime{transcript: stubTranscript()}
	rec := do(t, newHandler(rt, nil), post(t,
		textField(fieldModel, "sensevoice-int8"),
		textField(fieldMode, "turbo"),
		fileField(wavBytes(t, 16000, 1, 1600), "audio/wav"),
	))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("the status is %d, want 400 (%s)", rec.Code, rec.Body.String())
	}
	if code := decodeError(t, rec).Error.Code; code != string(speech.CodeInvalidArgument) {
		t.Fatalf("the code is %q, want INVALID_ARGUMENT", code)
	}
}

func TestTheUnknownPurposeIsRefused(t *testing.T) {
	rt := &stubRuntime{transcript: stubTranscript()}
	rec := do(t, newHandler(rt, nil), post(t,
		textField(fieldModel, "sensevoice-int8"),
		textField(fieldPurpose, "exam"),
		fileField(wavBytes(t, 16000, 1, 1600), "audio/wav"),
	))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("the status is %d, want 400 (%s)", rec.Code, rec.Body.String())
	}
	if code := decodeError(t, rec).Error.Code; code != string(speech.CodeInvalidArgument) {
		t.Fatalf("the code is %q, want INVALID_ARGUMENT", code)
	}
}

func TestTheAssessmentPolicyRefusesAModeThatIsNotRaw(t *testing.T) {
	for _, mode := range []string{"fast", "smart", "rewrite"} {
		t.Run(mode, func(t *testing.T) {
			rt := &stubRuntime{transcript: stubTranscript()}
			rec := do(t, newHandler(rt, nil), post(t,
				textField(fieldModel, "sensevoice-int8"),
				textField(fieldPurpose, "assessment"),
				textField(fieldMode, mode),
				fileField(wavBytes(t, 16000, 1, 1600), "audio/wav"),
			))
			if rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("the status is %d, want 422 (%s)", rec.Code, rec.Body.String())
			}
			body := decodeError(t, rec)
			if body.Error.Code != string(speech.CodeAssessmentPolicy) {
				t.Fatalf("the code is %q, want ASSESSMENT_POLICY", body.Error.Code)
			}
			if body.Error.Retryable {
				t.Fatal("the assessment policy is retryable, want false")
			}
			if rt.read != 0 {
				t.Fatal("the runtime was called for a refused request")
			}
		})
	}
}

func TestTheAssessmentPolicyAcceptsTheRawMode(t *testing.T) {
	rt := &stubRuntime{transcript: stubTranscript()}
	rec := do(t, newHandler(rt, nil), post(t,
		textField(fieldModel, "sensevoice-int8"),
		textField(fieldPurpose, "assessment"),
		textField(fieldMode, "raw"),
		fileField(wavBytes(t, 16000, 1, 1600), "audio/wav"),
	))
	if rec.Code != http.StatusOK {
		t.Fatalf("the status is %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	if rt.request.Mode != speech.ModeRaw {
		t.Fatalf("the mode is %q, want raw", rt.request.Mode)
	}
	if rt.request.Purpose != speech.PurposeAssessment {
		t.Fatalf("the purpose is %q, want assessment", rt.request.Purpose)
	}
}

func TestTheAssessmentAnswerHoldsTheRawTextOnly(t *testing.T) {
	rt := &stubRuntime{transcript: stubTranscript()}
	rec := do(t, newHandler(rt, nil), post(t,
		textField(fieldModel, "sensevoice-int8"),
		textField(fieldPurpose, "assessment"),
		textField(fieldMode, "raw"),
		textField(fieldResponseFormat, "voxkite_verbose"),
		fileField(wavBytes(t, 16000, 1, 1600), "audio/wav"),
	))
	if rec.Code != http.StatusOK {
		t.Fatalf("the status is %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	var body transcriptJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("the body is not JSON: %v (%q)", err, rec.Body.String())
	}
	if body.SelectedText != body.RawText {
		t.Fatalf("the selected text is %q, want the raw text %q", body.SelectedText, body.RawText)
	}
	if body.NormalizedText != "" || body.RewrittenText != "" {
		t.Fatalf("the answer holds the post-processed text: %+v", body)
	}
	if body.Mode != "raw" || body.Purpose != "assessment" {
		t.Fatalf("the transcript is %+v, want the raw mode and the assessment purpose", body)
	}
}

func TestTheAssessmentAnswerOfTheJSONFormatHoldsTheRawText(t *testing.T) {
	rt := &stubRuntime{transcript: stubTranscript()}
	rec := do(t, newHandler(rt, nil), post(t,
		textField(fieldModel, "sensevoice-int8"),
		textField(fieldPurpose, "assessment"),
		textField(fieldMode, "raw"),
		textField(fieldResponseFormat, "json"),
		fileField(wavBytes(t, 16000, 1, 1600), "audio/wav"),
	))
	if rec.Code != http.StatusOK {
		t.Fatalf("the status is %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	var body struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("the body is not JSON: %v (%q)", err, rec.Body.String())
	}
	if body.Text != "raw text" {
		t.Fatalf("the text is %q, want the raw text", body.Text)
	}
}

func TestTheModeIsNeverRaised(t *testing.T) {
	cases := map[string]speech.Mode{
		"raw":  speech.ModeRaw,
		"fast": speech.ModeFast,
	}
	for value, want := range cases {
		t.Run(value, func(t *testing.T) {
			rt := &stubRuntime{transcript: stubTranscript()}
			rec := do(t, newHandler(rt, nil), post(t,
				textField(fieldModel, "sensevoice-int8"),
				textField(fieldMode, value),
				fileField(wavBytes(t, 16000, 1, 1600), "audio/wav"),
			))
			if rec.Code != http.StatusOK {
				t.Fatalf("the status is %d, want 200 (%s)", rec.Code, rec.Body.String())
			}
			if rt.request.Mode != want {
				t.Fatalf("the mode is %q, want %q", rt.request.Mode, want)
			}
		})
	}
}

func TestTheMissingModelIsRefused(t *testing.T) {
	rt := &stubRuntime{transcript: stubTranscript()}
	rec := do(t, newHandler(rt, nil), post(t,
		textField(fieldResponseFormat, "json"),
		fileField(wavBytes(t, 16000, 1, 1600), "audio/wav"),
	))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("the status is %d, want 400 (%s)", rec.Code, rec.Body.String())
	}
	if code := decodeError(t, rec).Error.Code; code != string(speech.CodeInvalidArgument) {
		t.Fatalf("the code is %q, want INVALID_ARGUMENT", code)
	}
}

func TestTheMissingFileIsRefused(t *testing.T) {
	rt := &stubRuntime{transcript: stubTranscript()}
	rec := do(t, newHandler(rt, nil), post(t,
		textField(fieldModel, "sensevoice-int8"),
		textField(fieldResponseFormat, "json"),
	))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("the status is %d, want 400 (%s)", rec.Code, rec.Body.String())
	}
	if code := decodeError(t, rec).Error.Code; code != string(speech.CodeInvalidArgument) {
		t.Fatalf("the code is %q, want INVALID_ARGUMENT", code)
	}
}

func TestTheWrongMethodIsRefused(t *testing.T) {
	rt := &stubRuntime{transcript: stubTranscript()}
	body, contentType := buildBody(t, textField(fieldModel, "sensevoice-int8"))
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:18080"+TranscriptionsPath, body)
	req.Header.Set("Content-Type", contentType)
	rec := do(t, newHandler(rt, nil), req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("the status is %d, want 405 (%s)", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Allow"); got != http.MethodPost {
		t.Fatalf("the Allow header is %q, want POST", got)
	}
}

func TestTheWrongPathIsRefused(t *testing.T) {
	rt := &stubRuntime{transcript: stubTranscript()}
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18080/v1/audio/transcription", nil)
	rec := do(t, newHandler(rt, nil), req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("the status is %d, want 404 (%s)", rec.Code, rec.Body.String())
	}
	if code := decodeError(t, rec).Error.Code; code != string(speech.CodeModelNotFound) {
		t.Fatalf("the code is %q, want MODEL_NOT_FOUND", code)
	}
}

func TestTheRequestThatIsNotAMultipartFormIsRefused(t *testing.T) {
	rt := &stubRuntime{transcript: stubTranscript()}
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18080"+TranscriptionsPath,
		strings.NewReader(`{"model":"sensevoice-int8"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := do(t, newHandler(rt, nil), req)
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("the status is %d, want 415 (%s)", rec.Code, rec.Body.String())
	}
	body := decodeError(t, rec)
	if body.Error.Code != string(speech.CodeUnsupported) {
		t.Fatalf("the code is %q, want UNSUPPORTED", body.Error.Code)
	}
}

func TestTheInvalidMediaTypeOfTheFileIsRefused(t *testing.T) {
	rt := &stubRuntime{transcript: stubTranscript()}
	rec := do(t, newHandler(rt, nil), post(t,
		textField(fieldModel, "sensevoice-int8"),
		fileField(wavBytes(t, 16000, 1, 1600), "text/plain"),
	))
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("the status is %d, want 415 (%s)", rec.Code, rec.Body.String())
	}
	if code := decodeError(t, rec).Error.Code; code != string(speech.CodeUnsupported) {
		t.Fatalf("the code is %q, want UNSUPPORTED", code)
	}
}

func TestTheMalformedWAVIsRefused(t *testing.T) {
	rt := &stubRuntime{transcript: stubTranscript()}
	broken := []byte("RIFF----WAVEfmt ")
	rec := do(t, newHandler(rt, nil), post(t,
		textField(fieldModel, "sensevoice-int8"),
		fileField(broken, "audio/wav"),
	))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("the status is %d, want 400 (%s)", rec.Code, rec.Body.String())
	}
	if code := decodeError(t, rec).Error.Code; code != string(speech.CodeInvalidArgument) {
		t.Fatalf("the code is %q, want INVALID_ARGUMENT", code)
	}
}

func TestTheUnsupportedWAVFormatIsRefused(t *testing.T) {
	rt := &stubRuntime{transcript: stubTranscript()}
	// A RIFF/WAVE stream of 8 bit samples: the format is not supported.
	buf := &bytes.Buffer{}
	buf.WriteString("RIFF")
	writeU32(t, buf, 36)
	buf.WriteString("WAVEfmt ")
	writeU32(t, buf, 16)
	writeU16(t, buf, 1)
	writeU16(t, buf, 1)
	writeU32(t, buf, 16000)
	writeU32(t, buf, 16000)
	writeU16(t, buf, 1)
	writeU16(t, buf, 8)
	buf.WriteString("data")
	writeU32(t, buf, 16)
	buf.Write(make([]byte, 16))

	rec := do(t, newHandler(rt, nil), post(t,
		textField(fieldModel, "sensevoice-int8"),
		fileField(buf.Bytes(), "audio/wav"),
	))
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("the status is %d, want 415 (%s)", rec.Code, rec.Body.String())
	}
	if code := decodeError(t, rec).Error.Code; code != string(speech.CodeUnsupported) {
		t.Fatalf("the code is %q, want UNSUPPORTED", code)
	}
}

func TestTheAudioThatIsTooLongIsRefused(t *testing.T) {
	rt := &stubRuntime{transcript: stubTranscript()}
	// Two seconds of audio with a limit of one second.
	wav := wavBytes(t, 16000, 1, 32000)
	rec := do(t, newHandler(rt, func(o *TranscriptionsOptions) {
		o.MaxAudioDuration = time.Second
	}), post(t,
		textField(fieldModel, "sensevoice-int8"),
		fileField(wav, "audio/wav"),
	))
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("the status is %d, want 413 (%s)", rec.Code, rec.Body.String())
	}
	body := decodeError(t, rec)
	if body.Error.Code != string(speech.CodeResourceExhausted) {
		t.Fatalf("the code is %q, want RESOURCE_EXHAUSTED", body.Error.Code)
	}
	if rt.read != 0 {
		t.Fatal("the runtime was called for a refused request")
	}
}

func TestTheRuntimeErrorsAreMappedToTheContract(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		status int
		code   speech.Code
	}{
		{"invalid argument", speech.NewError(speech.CodeInvalidArgument, "boom"), http.StatusBadRequest, speech.CodeInvalidArgument},
		{"unauthenticated", speech.NewError(speech.CodeUnauthenticated, "boom"), http.StatusUnauthorized, speech.CodeUnauthenticated},
		{"forbidden", speech.NewError(speech.CodeForbidden, "boom"), http.StatusForbidden, speech.CodeForbidden},
		{"model not found", speech.NewError(speech.CodeModelNotFound, "boom"), http.StatusNotFound, speech.CodeModelNotFound},
		{"model not ready", speech.NewError(speech.CodeModelNotReady, "boom"), http.StatusConflict, speech.CodeModelNotReady},
		{"unsupported", speech.NewError(speech.CodeUnsupported, "boom"), http.StatusUnprocessableEntity, speech.CodeUnsupported},
		{"resource exhausted", speech.NewError(speech.CodeResourceExhausted, "boom"), http.StatusTooManyRequests, speech.CodeResourceExhausted},
		{"backpressure", speech.NewError(speech.CodeBackpressure, "boom"), http.StatusTooManyRequests, speech.CodeBackpressure},
		{"deadline exceeded", speech.NewError(speech.CodeDeadlineExceeded, "boom"), http.StatusGatewayTimeout, speech.CodeDeadlineExceeded},
		{"worker lost", speech.NewError(speech.CodeWorkerLost, "boom"), http.StatusServiceUnavailable, speech.CodeWorkerLost},
		{"unavailable", speech.NewError(speech.CodeUnavailable, "boom"), http.StatusServiceUnavailable, speech.CodeUnavailable},
		{"internal", errors.New("boom"), http.StatusInternalServerError, speech.CodeInternal},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rt := &stubRuntime{err: tc.err}
			rec := do(t, newHandler(rt, nil), post(t,
				textField(fieldModel, "sensevoice-int8"),
				fileField(wavBytes(t, 16000, 1, 1600), "audio/wav"),
			))
			if rec.Code != tc.status {
				t.Fatalf("the status is %d, want %d (%s)", rec.Code, tc.status, rec.Body.String())
			}
			body := decodeError(t, rec)
			if body.Error.Code != string(tc.code) {
				t.Fatalf("the code is %q, want %q", body.Error.Code, tc.code)
			}
			// The message of the runtime never reaches the client.
			if strings.Contains(rec.Body.String(), "boom") {
				t.Fatalf("the answer echoes the error of the runtime: %q", rec.Body.String())
			}
		})
	}
}

func TestTheRetryAfterIsSetWhenTheServerKnowsTheDelay(t *testing.T) {
	rt := &stubRuntime{err: speech.NewError(speech.CodeBackpressure, "boom")}
	rec := do(t, newHandler(rt, func(o *TranscriptionsOptions) {
		o.RetryAfter = func(error) time.Duration { return 3 * time.Second }
	}), post(t,
		textField(fieldModel, "sensevoice-int8"),
		fileField(wavBytes(t, 16000, 1, 1600), "audio/wav"),
	))
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("the status is %d, want 429 (%s)", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Retry-After"); got != "3" {
		t.Fatalf("the Retry-After header is %q, want 3", got)
	}
}

func TestTheRetryAfterIsOmittedWhenTheServerCannotTell(t *testing.T) {
	rt := &stubRuntime{err: speech.NewError(speech.CodeBackpressure, "boom")}
	rec := do(t, newHandler(rt, nil), post(t,
		textField(fieldModel, "sensevoice-int8"),
		fileField(wavBytes(t, 16000, 1, 1600), "audio/wav"),
	))
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("the status is %d, want 429 (%s)", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Retry-After"); got != "" {
		t.Fatalf("the Retry-After header is %q, want none", got)
	}
}

func TestTheErrorBodyHoldsTheIdentifierOfTheRequest(t *testing.T) {
	rt := &stubRuntime{err: speech.NewError(speech.CodeModelNotFound, "boom")}
	handler := middleware.Chain(newHandler(rt, nil), middleware.RequestID())
	req := post(t,
		textField(fieldModel, "sensevoice-int8"),
		fileField(wavBytes(t, 16000, 1, 1600), "audio/wav"),
	)
	req.Header.Set(middleware.RequestIDHeader, "req-test-1")
	rec := do(t, handler, req)
	body := decodeError(t, rec)
	if body.Error.RequestID != "req-test-1" {
		t.Fatalf("the request id is %q, want req-test-1", body.Error.RequestID)
	}
	if got := rec.Header().Get(middleware.RequestIDHeader); got != "req-test-1" {
		t.Fatalf("the request id header is %q, want req-test-1", got)
	}
}

func TestTheAudioIsNotMaterialized(t *testing.T) {
	// The runtime reads the first bytes only: the handler must have handed
	// it a stream, not the whole file.
	rt := &stubRuntime{transcript: stubTranscript(), readLimit: 512}
	wav := wavBytes(t, 16000, 1, 16000*60)
	body, contentType := buildBody(t,
		textField(fieldModel, "sensevoice-int8"),
		fileField(wav, "audio/wav"),
	)
	counter := &countingReader{reader: body, total: len(wav)}
	rt.counter = counter
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18080"+TranscriptionsPath, counter)
	req.Header.Set("Content-Type", contentType)
	rec := do(t, newHandler(rt, nil), req)
	if rec.Code != http.StatusOK {
		t.Fatalf("the status is %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	// The runtime was called before the body was read: the handler streams
	// the audio instead of materializing it.
	if rt.readAtCall > 64*1024 {
		t.Fatalf("the handler read %d bytes before it called the runtime, want a bounded amount",
			rt.readAtCall)
	}
	if rt.read > len(wav) {
		t.Fatalf("the runtime read %d bytes, want at most %d", rt.read, len(wav))
	}
}

// countingReader counts the bytes that were read from a reader.
type countingReader struct {
	reader io.Reader
	read   atomic.Int64
	total  int
}

// Read reads from the reader and counts the bytes.
func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.reader.Read(p)
	c.read.Add(int64(n))
	return n, err
}

// Close closes the reader.
func (c *countingReader) Close() error { return nil }

func TestTheFileThatIsNotTheLastPartIsRefused(t *testing.T) {
	rt := &stubRuntime{transcript: stubTranscript()}
	rec := do(t, newHandler(rt, nil), post(t,
		fileField(wavBytes(t, 16000, 1, 1600), "audio/wav"),
		textField(fieldModel, "sensevoice-int8"),
	))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("the status is %d, want 400 (%s)", rec.Code, rec.Body.String())
	}
	if code := decodeError(t, rec).Error.Code; code != string(speech.CodeInvalidArgument) {
		t.Fatalf("the code is %q, want INVALID_ARGUMENT", code)
	}
}

func TestTheFieldThatComesAfterTheFileIsRefused(t *testing.T) {
	rt := &stubRuntime{transcript: stubTranscript()}
	rec := do(t, newHandler(rt, nil), post(t,
		textField(fieldModel, "sensevoice-int8"),
		fileField(wavBytes(t, 16000, 1, 1600), "audio/wav"),
		textField(fieldResponseFormat, "text"),
	))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("the status is %d, want 400 (%s)", rec.Code, rec.Body.String())
	}
	if code := decodeError(t, rec).Error.Code; code != string(speech.CodeInvalidArgument) {
		t.Fatalf("the code is %q, want INVALID_ARGUMENT", code)
	}
}

func TestTheDuplicatedFieldIsRefused(t *testing.T) {
	rt := &stubRuntime{transcript: stubTranscript()}
	rec := do(t, newHandler(rt, nil), post(t,
		textField(fieldModel, "sensevoice-int8"),
		textField(fieldModel, "other-model"),
		fileField(wavBytes(t, 16000, 1, 1600), "audio/wav"),
	))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("the status is %d, want 400 (%s)", rec.Code, rec.Body.String())
	}
}

func TestTheLongFieldIsRefused(t *testing.T) {
	rt := &stubRuntime{transcript: stubTranscript()}
	rec := do(t, newHandler(rt, nil), post(t,
		textField(fieldModel, "sensevoice-int8"),
		textField(fieldLanguage, strings.Repeat("x", 8192)),
		fileField(wavBytes(t, 16000, 1, 1600), "audio/wav"),
	))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("the status is %d, want 400 (%s)", rec.Code, rec.Body.String())
	}
}

func TestTheEndpointRunsWithTheMiddlewareChain(t *testing.T) {
	rt := &stubRuntime{transcript: stubTranscript()}
	handler := middleware.Chain(newHandler(rt, nil),
		middleware.RequestID(),
		middleware.HostAllowlist([]string{"127.0.0.1:18080"}),
		middleware.RequireScopes(func(context.Context, string) (middleware.Scopes, error) {
			return middleware.NewScopes(middleware.ScopeInference), nil
		}, middleware.ScopeInference),
		middleware.LimitBody(32*1024*1024),
	)

	t.Run("the allowed host and the right scope pass", func(t *testing.T) {
		req := post(t,
			textField(fieldModel, "sensevoice-int8"),
			fileField(wavBytes(t, 16000, 1, 1600), "audio/wav"),
		)
		req.Host = "127.0.0.1:18080"
		req.Header.Set("Authorization", "Bearer token")
		rec := do(t, handler, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("the status is %d, want 200 (%s)", rec.Code, rec.Body.String())
		}
	})

	t.Run("an unknown host is refused with 421", func(t *testing.T) {
		req := post(t,
			textField(fieldModel, "sensevoice-int8"),
			fileField(wavBytes(t, 16000, 1, 1600), "audio/wav"),
		)
		req.Host = "attacker.example"
		req.Header.Set("Authorization", "Bearer token")
		rec := do(t, handler, req)
		if rec.Code != http.StatusMisdirectedRequest {
			t.Fatalf("the status is %d, want 421 (%s)", rec.Code, rec.Body.String())
		}
	})

	t.Run("a request without a credential is refused with 401", func(t *testing.T) {
		req := post(t,
			textField(fieldModel, "sensevoice-int8"),
			fileField(wavBytes(t, 16000, 1, 1600), "audio/wav"),
		)
		req.Host = "127.0.0.1:18080"
		rec := do(t, handler, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("the status is %d, want 401 (%s)", rec.Code, rec.Body.String())
		}
	})

	t.Run("a body that is too large is refused with 413", func(t *testing.T) {
		req := post(t,
			textField(fieldModel, "sensevoice-int8"),
			fileField(wavBytes(t, 16000, 1, 1600), "audio/wav"),
		)
		req.Host = "127.0.0.1:18080"
		req.Header.Set("Authorization", "Bearer token")
		req.ContentLength = 64 * 1024 * 1024
		rec := do(t, handler, req)
		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("the status is %d, want 413 (%s)", rec.Code, rec.Body.String())
		}
	})
}

func TestTheEndpointTranscribesWithTheEmbeddedRuntime(t *testing.T) {
	cfg := config.Default()
	cfg.Runtime.Mode = "embedded"
	cfg.ASR.Provider = "mock"
	cfg.ASR.Model = mockASRModelID
	cfg.ASR.Language = ""
	cfg.VAD.Provider = "mock"

	rt, err := embedded.New(embedded.Options{
		Config: &cfg,
		ASR: mock.NewASRProvider(mock.ASROptions{
			Capabilities: speech.ModelCapabilities{ID: mockASRModelID, Task: "asr", Streaming: speech.StreamingOffline},
		}),
		VAD:        mock.NewVADProvider(mock.VADOptions{Mode: mock.VADFrameProbability}),
		VADModelID: mockVADModelID,
		Resolver: embedded.StaticResolver{Specs: map[string]speech.ModelSpec{
			mockASRModelID: {ID: mockASRModelID, Version: "v1", Path: "/models/mock-asr"},
			mockVADModelID: {ID: mockVADModelID, Version: "v1", Path: "/models/mock-vad"},
		}},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := rt.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = rt.Close() })

	// One second of silence, one second of tone and one second of silence.
	const rate = 16000
	frames := make([]float32, 0, 3*rate)
	for i := 0; i < rate; i++ {
		frames = append(frames, 0)
	}
	for i := 0; i < rate; i++ {
		frames = append(frames, float32(0.5*math.Sin(2*math.Pi*440*float64(i)/float64(rate))))
	}
	for i := 0; i < rate; i++ {
		frames = append(frames, 0)
	}
	wav := pcm16WAV(t, rate, frames)

	rec := do(t, newHandler(rt, nil), post(t,
		textField(fieldModel, mockASRModelID),
		textField(fieldMode, "raw"),
		fileField(wav, "audio/wav"),
	))
	if rec.Code != http.StatusOK {
		t.Fatalf("the status is %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	var body struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("the body is not JSON: %v (%q)", err, rec.Body.String())
	}
	if body.Text == "" {
		t.Fatal("the transcript is empty, want the text of the mock model")
	}
}

// pcm16WAV builds a RIFF/WAVE stream of 16 bit PCM samples.
func pcm16WAV(t *testing.T, rate int, samples []float32) []byte {
	t.Helper()
	data := make([]byte, 0, len(samples)*2)
	for _, sample := range samples {
		value := int16(sample * 32767)
		data = append(data, byte(value&0xFF), byte((value>>8)&0xFF))
	}
	buf := &bytes.Buffer{}
	buf.WriteString("RIFF")
	writeU32(t, buf, uint32(36+len(data)))
	buf.WriteString("WAVEfmt ")
	writeU32(t, buf, 16)
	writeU16(t, buf, 1)
	writeU16(t, buf, 1)
	writeU32(t, buf, uint32(rate))
	writeU32(t, buf, uint32(rate*2))
	writeU16(t, buf, 2)
	writeU16(t, buf, 16)
	buf.WriteString("data")
	writeU32(t, buf, uint32(len(data)))
	buf.Write(data)
	return buf.Bytes()
}

func TestTheDefaultsOfTheFormAreTheOnesOfTheContract(t *testing.T) {
	rt := &stubRuntime{transcript: stubTranscript()}
	rec := do(t, newHandler(rt, nil), post(t,
		textField(fieldModel, "sensevoice-int8"),
		fileField(wavBytes(t, 16000, 1, 1600), "audio/wav"),
	))
	if rec.Code != http.StatusOK {
		t.Fatalf("the status is %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	if rt.request.Mode != speech.ModeFast {
		t.Fatalf("the mode is %q, want the default fast", rt.request.Mode)
	}
	if rt.request.Purpose != speech.PurposeGeneral {
		t.Fatalf("the purpose is %q, want the default general", rt.request.Purpose)
	}
	if rt.request.Language != "auto" {
		t.Fatalf("the language is %q, want the default auto", rt.request.Language)
	}
	// The default format is json.
	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("the content type is %q, want application/json", got)
	}
}

func TestTheAssessmentRequestWithoutAModeIsRefused(t *testing.T) {
	// The default mode of the contract is fast: an assessment request that
	// names no mode asks for a mode that the assessment policy forbids.
	rt := &stubRuntime{transcript: stubTranscript()}
	rec := do(t, newHandler(rt, nil), post(t,
		textField(fieldModel, "sensevoice-int8"),
		textField(fieldPurpose, "assessment"),
		fileField(wavBytes(t, 16000, 1, 1600), "audio/wav"),
	))
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("the status is %d, want 422 (%s)", rec.Code, rec.Body.String())
	}
	if code := decodeError(t, rec).Error.Code; code != string(speech.CodeAssessmentPolicy) {
		t.Fatalf("the code is %q, want ASSESSMENT_POLICY", code)
	}
}

func TestTheAnswerHoldsNoNameAndNoLocalPath(t *testing.T) {
	rt := &stubRuntime{err: speech.NewError(speech.CodeModelNotFound,
		"the model /Users/someone/models/secret is missing")}
	rec := do(t, newHandler(rt, nil), post(t,
		textField(fieldModel, "sensevoice-int8"),
		fileField(wavBytes(t, 16000, 1, 1600), "audio/wav"),
	))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("the status is %d, want 404 (%s)", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, forbidden := range []string{"/Users/", "someone", "models/secret", "sensevoice-int8"} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("the answer holds %q: %q", forbidden, body)
		}
	}
}

func TestTheStatusOfTheUnknownRouteUsesTheContractCode(t *testing.T) {
	// The closed set of the codes of the SDK has no NOT_FOUND code: the
	// contract uses MODEL_NOT_FOUND for every 404.
	if got := statusForCode(speech.CodeModelNotFound); got != http.StatusNotFound {
		t.Fatalf("the status of MODEL_NOT_FOUND is %d, want 404", got)
	}
}

func TestTheRetryAfterIsRoundedUpToASecond(t *testing.T) {
	rt := &stubRuntime{err: speech.NewError(speech.CodeBackpressure, "boom")}
	rec := do(t, newHandler(rt, func(o *TranscriptionsOptions) {
		o.RetryAfter = func(error) time.Duration { return 1500 * time.Millisecond }
	}), post(t,
		textField(fieldModel, "sensevoice-int8"),
		fileField(wavBytes(t, 16000, 1, 1600), "audio/wav"),
	))
	if got := rec.Header().Get("Retry-After"); got != "2" {
		t.Fatalf("the Retry-After header is %q, want 2", got)
	}
}

func TestTheIdentifierOfTheRequestIsEchoed(t *testing.T) {
	rt := &stubRuntime{transcript: stubTranscript()}
	handler := middleware.Chain(newHandler(rt, nil), middleware.RequestID())
	req := post(t,
		textField(fieldModel, "sensevoice-int8"),
		fileField(wavBytes(t, 16000, 1, 1600), "audio/wav"),
	)
	req.Header.Set(middleware.RequestIDHeader, "req-abc")
	rec := do(t, handler, req)
	if got := rec.Header().Get(middleware.RequestIDHeader); got != "req-abc" {
		t.Fatalf("the request id header is %q, want req-abc", got)
	}
}

func TestTheStatusOfTheCanceledRequestIsNotWritten(t *testing.T) {
	rt := &stubRuntime{err: speech.NewError(speech.CodeCanceled, "boom")}
	rec := do(t, newHandler(rt, nil), post(t,
		textField(fieldModel, "sensevoice-int8"),
		fileField(wavBytes(t, 16000, 1, 1600), "audio/wav"),
	))
	if rec.Body.Len() != 0 {
		t.Fatalf("the answer holds a body, want none (%q)", rec.Body.String())
	}
}

func TestTheSecondsOfTheRetryAfterAreValid(t *testing.T) {
	// The header of the contract holds an integer number of seconds.
	rt := &stubRuntime{err: speech.NewError(speech.CodeResourceExhausted, "boom")}
	rec := do(t, newHandler(rt, func(o *TranscriptionsOptions) {
		o.RetryAfter = func(error) time.Duration { return 30 * time.Second }
	}), post(t,
		textField(fieldModel, "sensevoice-int8"),
		fileField(wavBytes(t, 16000, 1, 1600), "audio/wav"),
	))
	value := rec.Header().Get("Retry-After")
	if value == "" {
		t.Fatal("the Retry-After header is missing")
	}
	seconds, err := strconv.Atoi(value)
	if err != nil {
		t.Fatalf("the Retry-After header is %q, want a number of seconds", value)
	}
	if seconds < 0 {
		t.Fatalf("the Retry-After header is %q, want a positive number", value)
	}
}

func TestTranscriptionsRequestLimits(t *testing.T) {
	body, contentType := buildBody(t, textField(fieldModel, "model"), fileField(wavBytes(t, 16000, 1, 8000), "audio/wav"))
	data, err := io.ReadAll(body)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name       string
		limit      int64
		unknown    bool
		want       int
		runtimeErr error
	}{
		{"declared", int64(len(data) - 1), false, 413, nil},
		{"unknown before runtime", 8, true, 413, nil},
		{"unknown inside audio", int64(len(data) / 2), true, 413, nil},
		{"overflow with canceled runtime", int64(len(data) / 2), true, 413, speech.ErrCanceled},
		{"boundary", int64(len(data)), true, 200, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var responses []*httptest.ResponseRecorder
			for _, service := range []bool{false, true} {
				rt := &stubRuntime{transcript: stubTranscript(), err: tc.runtimeErr}
				opts := TranscriptionsOptions{Runtime: rt, MaxRequestBytes: tc.limit}
				var h http.Handler = TranscriptionsHandler(opts)
				if service {
					h = ServiceHandler(ServiceOptions{AllowedHosts: []string{"example.test"}, Auth: func(context.Context, string) (middleware.Scopes, error) {
						return middleware.NewScopes(middleware.ScopeInference), nil
					}, MaxUploadBytes: tc.limit * 2, Transcriptions: opts})
				}
				r := httptest.NewRequest("POST", "http://example.test"+TranscriptionsPath, bytes.NewReader(data))
				r.Header.Set("Content-Type", contentType)
				r.Header.Set("Authorization", "Bearer good")
				if tc.unknown {
					r.ContentLength = -1
				}
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)
				if w.Code != tc.want {
					t.Fatalf("service=%v status=%d body=%s", service, w.Code, w.Body.String())
				}
				if tc.want == 413 && errorBodyOf(t, w).Code != speech.CodeResourceExhausted {
					t.Fatalf("wrong error: %s", w.Body.String())
				}
				if (tc.name == "declared" || tc.name == "unknown before runtime") && rt.request.Audio != nil {
					t.Fatal("runtime invoked")
				}
				responses = append(responses, w)
			}
			if tc.want == 200 && responses[0].Body.String() != responses[1].Body.String() {
				t.Fatal("responses differ")
			}
			if tc.want != 200 {
				a, b := errorBodyOf(t, responses[0]), errorBodyOf(t, responses[1])
				a.RequestID, b.RequestID = "", ""
				if a != b {
					t.Fatalf("errors differ: %+v / %+v", a, b)
				}
			}
		})
	}
}

func TestTranscriptionsEffectiveRequestLimit(t *testing.T) {
	for _, tc := range []struct {
		name                       string
		global, endpoint, declared int64
		want                       int
	}{
		{"global wins", 64, 128, 65, 413}, {"endpoint wins", 128, 64, 65, 413},
		{"unset retains larger global", 33 << 20, 0, (32 << 20) + 1, 200}, {"negative retains larger global", 33 << 20, -1, (32 << 20) + 1, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt := &stubRuntime{transcript: stubTranscript()}
			opts := TranscriptionsOptions{Runtime: rt, MaxRequestBytes: tc.endpoint}
			h := ServiceHandler(ServiceOptions{AllowedHosts: []string{"example.test"}, Auth: func(context.Context, string) (middleware.Scopes, error) {
				return middleware.NewScopes(middleware.ScopeInference), nil
			}, MaxUploadBytes: tc.global, Transcriptions: opts})
			r := post(t, textField(fieldModel, "model"), fileField(wavBytes(t, 16000, 1, 100), "audio/wav"))
			r.Host = "example.test"
			r.ContentLength = tc.declared
			r.Header.Set("Authorization", "Bearer good")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.want {
				t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
			}
			if tc.want == 413 && rt.request.Audio != nil {
				t.Fatal("runtime invoked")
			}
		})
	}
	for _, limit := range []int64{0, -1} {
		rt := &stubRuntime{}
		h := TranscriptionsHandler(TranscriptionsOptions{Runtime: rt, MaxRequestBytes: limit})
		r := post(t, textField(fieldModel, "model"), fileField(wavBytes(t, 16000, 1, 100), "audio/wav"))
		r.ContentLength = (32 << 20) + 1
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 413 || errorBodyOf(t, w).Code != speech.CodeResourceExhausted || rt.request.Audio != nil {
			t.Fatalf("limit=%d status=%d body=%s", limit, w.Code, w.Body.String())
		}
	}
}

type transcriptionDeadlineWriter struct {
	*httptest.ResponseRecorder
	events                     []string
	setErr, writeErr, flushErr error
	onSet                      func()
}

func (w *transcriptionDeadlineWriter) SetWriteDeadline(deadline time.Time) error {
	if deadline.IsZero() {
		w.events = append(w.events, "clear")
		return nil
	}
	w.events = append(w.events, "set")
	if w.onSet != nil {
		w.onSet()
	}
	return w.setErr
}
func (w *transcriptionDeadlineWriter) WriteHeader(code int) {
	w.events = append(w.events, "header")
	w.ResponseRecorder.WriteHeader(code)
}
func (w *transcriptionDeadlineWriter) Write(p []byte) (int, error) {
	w.events = append(w.events, "write")
	if w.writeErr != nil {
		return 0, w.writeErr
	}
	return w.ResponseRecorder.Write(p)
}
func (w *transcriptionDeadlineWriter) FlushError() error {
	w.events = append(w.events, "flush")
	return w.flushErr
}

func TestTranscriptionResponseDeadline(t *testing.T) {
	for _, format := range []string{formatText, formatJSON, formatVerbose} {
		for _, timeout := range []time.Duration{time.Second, 0, -time.Second} {
			t.Run(fmt.Sprintf("%s/%s", format, timeout), func(t *testing.T) {
				rt := &stubRuntime{transcript: stubTranscript()}
				w := &transcriptionDeadlineWriter{ResponseRecorder: httptest.NewRecorder()}
				w.onSet = func() {
					if rt.read == 0 {
						t.Error("deadline set before audio was consumed")
					}
				}
				req := post(t, textField(fieldModel, "model"), textField(fieldResponseFormat, format), fileField(wavBytes(t, 16000, 1, 1600), "audio/wav"))
				newHandler(rt, func(o *TranscriptionsOptions) { o.ResponseWriteTimeout = timeout }).ServeHTTP(w, req)
				want := "header,write"
				if timeout > 0 {
					want = "set,header,write,flush,clear"
				}
				if got := strings.Join(w.events, ","); got != want {
					t.Fatalf("events %s, want %s", got, want)
				}
				if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "selected text") {
					t.Fatalf("response %d %q", w.Code, w.Body.String())
				}
			})
		}
	}
}

func TestTranscriptionResponseDeadlineFailures(t *testing.T) {
	var logs bytes.Buffer
	oldLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(oldLogger)
	for _, failure := range []string{"set", "write", "flush"} {
		t.Run(failure, func(t *testing.T) {
			logs.Reset()
			secret := errors.New("private transcript token /sensitive/path")
			w := &transcriptionDeadlineWriter{ResponseRecorder: httptest.NewRecorder()}
			switch failure {
			case "set":
				w.setErr = secret
			case "write":
				w.writeErr = secret
			case "flush":
				w.flushErr = secret
			}
			req := post(t, textField(fieldModel, "model"), fileField(wavBytes(t, 16000, 1, 1600), "audio/wav"))
			newHandler(&stubRuntime{transcript: stubTranscript()}, func(o *TranscriptionsOptions) { o.ResponseWriteTimeout = time.Second }).ServeHTTP(w, req)
			if failure == "set" {
				if w.Code != 500 || !strings.Contains(w.Body.String(), "INTERNAL") {
					t.Fatalf("response %d %q", w.Code, w.Body.String())
				}
			} else if w.Code != 200 || strings.Count(strings.Join(w.events, ","), "header") != 1 {
				t.Fatalf("response %d events %v", w.Code, w.events)
			}
			wantEvents := map[string]string{"set": "set,header,write", "write": "set,header,write,clear", "flush": "set,header,write,flush,clear"}[failure]
			if got := strings.Join(w.events, ","); got != wantEvents {
				t.Fatalf("events %s, want %s", got, wantEvents)
			}
			if failure != "set" && !strings.Contains(logs.String(), "httpapi: transcription response write failed") {
				t.Fatal("missing fixed diagnostic")
			}
			if strings.Contains(logs.String(), secret.Error()) || strings.Contains(logs.String(), "selected text") {
				t.Fatalf("private diagnostic: %q", logs.String())
			}
			if strings.Contains(w.Body.String(), secret.Error()) {
				t.Fatalf("leaked error: %q", w.Body.String())
			}
		})
	}
}

func TestTranscriptionDeadlineAfterInputValidation(t *testing.T) {
	parts := []formPart{textField(fieldModel, "model"), fileField(wavBytes(t, 16000, 1, 1600), "audio/wav"), textField(fieldLanguage, "en")}
	w := &transcriptionDeadlineWriter{ResponseRecorder: httptest.NewRecorder()}
	newHandler(&stubRuntime{transcript: stubTranscript()}, func(o *TranscriptionsOptions) { o.ResponseWriteTimeout = time.Second }).ServeHTTP(w, post(t, parts...))
	if strings.Contains(strings.Join(w.events, ","), "set") || w.Code != http.StatusBadRequest {
		t.Fatalf("events %v status %d", w.events, w.Code)
	}
}
