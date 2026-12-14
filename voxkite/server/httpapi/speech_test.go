package httpapi

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/middleware"
)

// speechRuntime is a speech.Runtime that answers with a fake TTS model. It
// records the synthesis requests it received.
type speechRuntime struct {
	mu sync.Mutex
	// models are the models the runtime reports.
	models []speech.ModelCapabilities
	// capsErr is the error of the capability report.
	capsErr  error
	capCalls int
	// synthErr is the error of a failed synthesis.
	synthErr error
	// samples is the number of samples every chunk returns.
	samples int
	// requests holds the synthesis requests the runtime received.
	requests []speech.SynthesizeRequest
	// formats holds the format every chunk returns.
	formats []speech.AudioFormat
	// oddFrames makes the runtime return a frame with an odd number of
	// bytes.
	oddFrames bool
	// created counts the streams the runtime opened.
	created int
	// opened counts the streams that are still open.
	opened int
	// closed counts the streams that were closed.
	closed int
}

// Start implements speech.Runtime.
func (r *speechRuntime) Start(context.Context) error { return nil }

// Transcribe implements speech.Runtime.
func (r *speechRuntime) Transcribe(context.Context, speech.TranscribeRequest) (speech.Transcript, error) {
	return speech.Transcript{}, speech.ErrUnsupported
}

// NewSession implements speech.Runtime.
func (r *speechRuntime) NewSession(context.Context, speech.SessionConfig) (speech.Session, error) {
	return nil, speech.ErrUnsupported
}

// Synthesize implements speech.Runtime.
func (r *speechRuntime) Synthesize(_ context.Context, req speech.SynthesizeRequest) (speech.AudioStream, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.requests = append(r.requests, req)
	if r.synthErr != nil {
		return nil, r.synthErr
	}
	format := req.Format
	if len(r.formats) > 0 {
		format = r.formats[0]
	}
	samples := r.samples
	if samples <= 0 {
		samples = 8
	}
	data := make([]byte, samples*2)
	// Every chunk carries a different marker, so a test can tell the order
	// of the chunks in the answer.
	marker := byte(len(r.requests))
	for i := range data {
		data[i] = marker
	}
	frames := [][]byte{data}
	if r.oddFrames {
		// A frame that holds an odd number of bytes is not PCM16.
		frames = [][]byte{data[:len(data)-1]}
	}
	r.opened++
	r.created++
	return &speechStream{runtime: r, format: format, frames: frames}, nil
}

// Capabilities implements speech.Runtime.
func (r *speechRuntime) Capabilities(context.Context) (speech.Capabilities, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.capCalls++
	if r.capsErr != nil {
		return speech.Capabilities{}, r.capsErr
	}
	return speech.Capabilities{Models: r.models}, nil
}

// Close implements speech.Runtime.
func (r *speechRuntime) Close() error { return nil }

// The runtime implements the public runtime contract of the SDK.
var _ speech.Runtime = (*speechRuntime)(nil)

// speechStream is the audio stream of one chunk.
type speechStream struct {
	runtime *speechRuntime
	format  speech.AudioFormat
	frames  [][]byte
	pos     int
	closed  bool
}

// ReadFrame implements speech.AudioStream.
func (s *speechStream) ReadFrame(context.Context) (speech.AudioFrame, error) {
	if s.closed {
		return speech.AudioFrame{}, io.EOF
	}
	if s.pos >= len(s.frames) {
		return speech.AudioFrame{}, io.EOF
	}
	frame := speech.AudioFrame{Format: s.format, Data: s.frames[s.pos]}
	s.pos++
	return frame, nil
}

// Format implements speech.AudioStream.
func (s *speechStream) Format() speech.AudioFormat { return s.format }

// Close implements speech.AudioStream.
func (s *speechStream) Close() error {
	if s.closed {
		return nil
	}
	s.closed = true
	s.runtime.mu.Lock()
	s.runtime.opened--
	s.runtime.closed++
	s.runtime.mu.Unlock()
	return nil
}

// The stream implements the public audio stream contract of the SDK.
var _ speech.AudioStream = (*speechStream)(nil)

// speechModel is the fake TTS model of the tests.
func speechModel(id string, rates ...int) speech.ModelCapabilities {
	return speech.ModelCapabilities{
		ID:          id,
		Task:        "tts",
		SampleRates: rates,
		Voices:      []speech.Voice{{ID: "af"}},
	}
}

// doSpeech performs a request against the speech handler.
func doSpeech(h http.Handler, method, path, contentType, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if contentType != "" {
		r.Header.Set("Content-Type", contentType)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// errorBodyOf decodes the error envelope of a failed request.
func errorBodyOf(t *testing.T, w *httptest.ResponseRecorder) speech.ErrorBody {
	t.Helper()
	var envelope struct {
		Error speech.ErrorBody `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode error body: %v: %s", err, w.Body.String())
	}
	return envelope.Error
}

// wavInfo holds the fields of a parsed WAV file.
type wavInfo struct {
	// riffSize is the size field of the RIFF chunk.
	riffSize uint32
	// dataSize is the size field of the data chunk.
	dataSize uint32
	// sampleRate is the rate of the file.
	sampleRate uint32
	// channels is the number of channels of the file.
	channels uint16
	// data holds the samples of the file.
	data []byte
}

// parseWAV parses the header and the samples of a WAV file.
func parseWAV(t *testing.T, raw []byte) wavInfo {
	t.Helper()
	if len(raw) < 44 {
		t.Fatalf("the file holds %d bytes, want at least 44", len(raw))
	}
	if string(raw[0:4]) != "RIFF" {
		t.Fatalf("the file does not start with RIFF: %q", raw[0:4])
	}
	if string(raw[8:12]) != "WAVE" {
		t.Fatalf("the file does not hold WAVE: %q", raw[8:12])
	}
	if string(raw[12:16]) != "fmt " {
		t.Fatalf("the file does not hold a fmt chunk: %q", raw[12:16])
	}
	if string(raw[36:40]) != "data" {
		t.Fatalf("the file does not hold a data chunk: %q", raw[36:40])
	}
	info := wavInfo{
		riffSize:   binary.LittleEndian.Uint32(raw[4:8]),
		dataSize:   binary.LittleEndian.Uint32(raw[40:44]),
		channels:   binary.LittleEndian.Uint16(raw[22:24]),
		sampleRate: binary.LittleEndian.Uint32(raw[24:28]),
		data:       raw[44:],
	}
	return info
}

// TestSpeechHandlerSynthesizesOneChunk checks the answer of a short text.
func TestSpeechHandlerSynthesizesOneChunk(t *testing.T) {
	rt := &speechRuntime{models: []speech.ModelCapabilities{speechModel("kokoro", 16000)}}
	h := SpeechHandler(SpeechOptions{Enabled: true, Runtime: rt, MaxInputBytes: 8192, MaxChunkBytes: 512})
	w := doSpeech(h, http.MethodPost, SpeechPath, "application/json",
		`{"input":"hello","voice":"af"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d want 200: %s", w.Code, w.Body.String())
	}
	if got := w.Header().Get("Content-Type"); got != "audio/wav" {
		t.Fatalf("content type %q want audio/wav", got)
	}
	body := w.Body.Bytes()
	if got := w.Header().Get("Content-Length"); got != itoa(len(body)) {
		t.Fatalf("content length %q want %d", got, len(body))
	}
	info := parseWAV(t, body)
	if info.riffSize != uint32(len(body)-8) {
		t.Fatalf("riff size %d want %d", info.riffSize, len(body)-8)
	}
	if info.dataSize != uint32(len(info.data)) {
		t.Fatalf("data size %d want %d", info.dataSize, len(info.data))
	}
	if info.sampleRate != 16000 {
		t.Fatalf("sample rate %d want 16000", info.sampleRate)
	}
	if info.channels != 1 {
		t.Fatalf("channels %d want 1", info.channels)
	}
	if len(info.data)%2 != 0 {
		t.Fatalf("the data chunk holds %d bytes, want an even count", len(info.data))
	}
	if len(info.data) != 16 {
		t.Fatalf("the data chunk holds %d bytes want 16", len(info.data))
	}
	if len(rt.requests) != 1 {
		t.Fatalf("requests %d want 1", len(rt.requests))
	}
	if rt.requests[0].Voice != "af" {
		t.Fatalf("voice %q want af", rt.requests[0].Voice)
	}
	if rt.requests[0].Model != "kokoro" {
		t.Fatalf("model %q want kokoro", rt.requests[0].Model)
	}
	if rt.requests[0].Format.Encoding != speech.EncodingPCM16 ||
		rt.requests[0].Format.SampleRate != 16000 || rt.requests[0].Format.Channels != 1 {
		t.Fatalf("format %+v want PCM16 16000 mono", rt.requests[0].Format)
	}
	if rt.closed != rt.created {
		t.Fatalf("closed %d streams want %d", rt.closed, rt.created)
	}
	if rt.opened != 0 {
		t.Fatalf("%d streams are still open", rt.opened)
	}
}

// TestSpeechHandlerSynthesizesLongTextInOrder checks the order of the chunks
// and the silence between them.
func TestSpeechHandlerSynthesizesLongTextInOrder(t *testing.T) {
	const rate = 16000
	const gapMS = 50
	rt := &speechRuntime{models: []speech.ModelCapabilities{speechModel("kokoro", rate)}}
	h := SpeechHandler(SpeechOptions{Enabled: true, Runtime: rt, MaxInputBytes: 8192, MaxChunkBytes: 16, GapMS: gapMS})
	w := doSpeech(h, http.MethodPost, SpeechPath, "application/json",
		`{"input":"hello there world. another sentence here.","voice":"af"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d want 200: %s", w.Code, w.Body.String())
	}
	if len(rt.requests) < 2 {
		t.Fatalf("requests %d want at least 2", len(rt.requests))
	}
	info := parseWAV(t, w.Body.Bytes())
	// The silence of a gap holds rate*gapMS/1000 samples.
	gapSamples := rate * gapMS / 1000
	gapBytes := gapSamples * 2
	// The chunk of the fake runtime holds 16 bytes, the silence of a gap
	// holds gapBytes bytes.
	chunkBytes := 16
	chunks := len(rt.requests)
	want := chunks*chunkBytes + (chunks-1)*gapBytes
	if len(info.data) != want {
		t.Fatalf("the data chunk holds %d bytes want %d", len(info.data), want)
	}
	// The first chunk holds the marker of the first request.
	data := info.data
	if bytes.Count(data[0:chunkBytes], []byte{1}) != chunkBytes {
		t.Fatalf("the first chunk is not the first one: %v", data[0:chunkBytes])
	}
	offset := chunkBytes
	for i := 1; i < chunks; i++ {
		gap := data[offset : offset+gapBytes]
		if !bytes.Equal(gap, make([]byte, gapBytes)) {
			t.Fatalf("the gap %d holds %v, want silence", i, gap[:8])
		}
		offset += gapBytes
		marker := byte(i + 1)
		chunk := data[offset : offset+chunkBytes]
		if bytes.Count(chunk, []byte{marker}) != chunkBytes {
			t.Fatalf("the chunk %d holds %v, want the marker %d", i, chunk[:8], marker)
		}
		offset += chunkBytes
	}
	// The last byte of the answer is the last sample of the last chunk, so
	// the answer ends without silence.
	if bytes.Equal(data[len(data)-gapBytes:], make([]byte, gapBytes)) {
		t.Fatal("the answer ends with silence")
	}
}

// TestSpeechHandlerRefusesALargeAnswer checks the limit of the answer.
func TestSpeechHandlerRefusesALargeAnswer(t *testing.T) {
	rt := &speechRuntime{models: []speech.ModelCapabilities{speechModel("kokoro", 16000)}}
	h := SpeechHandler(SpeechOptions{Enabled: true, Runtime: rt, MaxInputBytes: 8192, MaxChunkBytes: 512, MaxOutputBytes: 4})
	w := doSpeech(h, http.MethodPost, SpeechPath, "application/json",
		`{"input":"hello","voice":"af"}`)
	if w.Code == http.StatusOK {
		t.Fatal("expected a failure")
	}
	if w.Code != statusForCode(speech.CodeResourceExhausted) {
		t.Fatalf("status %d want %d", w.Code, statusForCode(speech.CodeResourceExhausted))
	}
	body := errorBodyOf(t, w)
	if body.Code != speech.CodeResourceExhausted {
		t.Fatalf("code %s want RESOURCE_EXHAUSTED", body.Code)
	}
	if w.Header().Get("Content-Type") == "audio/wav" {
		t.Fatal("the failure must not carry an audio answer")
	}
	// The failure must not carry a partial audio answer.
	if bytes.Contains(w.Body.Bytes(), []byte("RIFF")) {
		t.Fatalf("the failure carries audio: %q", w.Body.Bytes())
	}
}

// TestSpeechHandlerRefusesTheWrongRequests checks the failures of the
// requests.
func TestSpeechHandlerRefusesTheWrongRequests(t *testing.T) {
	rt := &speechRuntime{models: []speech.ModelCapabilities{speechModel("kokoro", 16000)}}
	h := SpeechHandler(SpeechOptions{Enabled: true, Runtime: rt, MaxInputBytes: 8192, MaxChunkBytes: 512})
	for _, tc := range []struct {
		name        string
		method      string
		path        string
		contentType string
		body        string
		wantStatus  int
		wantCode    speech.Code
	}{
		{
			name: "wrong path", method: http.MethodPost, path: "/v1/audio/speechx",
			contentType: "application/json", body: `{}`,
			wantStatus: http.StatusNotFound, wantCode: speech.CodeModelNotFound,
		},
		{
			name: "wrong method", method: http.MethodGet, path: SpeechPath,
			contentType: "application/json", body: `{}`,
			wantStatus: http.StatusMethodNotAllowed, wantCode: speech.CodeInvalidArgument,
		},
		{
			name: "wrong content type", method: http.MethodPost, path: SpeechPath,
			contentType: "text/plain", body: `{}`,
			wantStatus: http.StatusUnsupportedMediaType, wantCode: speech.CodeUnsupported,
		},
		{
			name: "no content type", method: http.MethodPost, path: SpeechPath,
			body:       `{}`,
			wantStatus: http.StatusUnsupportedMediaType, wantCode: speech.CodeUnsupported,
		},
		{
			name: "malformed json", method: http.MethodPost, path: SpeechPath,
			contentType: "application/json", body: `{"input":`,
			wantStatus: http.StatusBadRequest, wantCode: speech.CodeInvalidArgument,
		},
		{
			name: "not an object", method: http.MethodPost, path: SpeechPath,
			contentType: "application/json", body: `["input"]`,
			wantStatus: http.StatusBadRequest, wantCode: speech.CodeInvalidArgument,
		},
		{
			name: "trailing data", method: http.MethodPost, path: SpeechPath,
			contentType: "application/json", body: `{"input":"a","voice":"b"} {"input":"c"}`,
			wantStatus: http.StatusBadRequest, wantCode: speech.CodeInvalidArgument,
		},
		{
			name: "empty input", method: http.MethodPost, path: SpeechPath,
			contentType: "application/json", body: `{"input":"   ","voice":"af"}`,
			wantStatus: http.StatusBadRequest, wantCode: speech.CodeInvalidArgument,
		},
		{
			name: "no input", method: http.MethodPost, path: SpeechPath,
			contentType: "application/json", body: `{"voice":"af"}`,
			wantStatus: http.StatusBadRequest, wantCode: speech.CodeInvalidArgument,
		},
		{
			name: "empty voice", method: http.MethodPost, path: SpeechPath,
			contentType: "application/json", body: `{"input":"hello","voice":" "}`,
			wantStatus: http.StatusBadRequest, wantCode: speech.CodeInvalidArgument,
		},
		{
			name: "negative speed", method: http.MethodPost, path: SpeechPath,
			contentType: "application/json", body: `{"input":"hello","voice":"af","speed":-1}`,
			wantStatus: http.StatusBadRequest, wantCode: speech.CodeInvalidArgument,
		},
		{
			name: "wrong response format", method: http.MethodPost, path: SpeechPath,
			contentType: "application/json", body: `{"input":"hello","voice":"af","response_format":"mp3"}`,
			wantStatus: http.StatusUnprocessableEntity, wantCode: speech.CodeUnsupported,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := doSpeech(h, tc.method, tc.path, tc.contentType, tc.body)
			if w.Code != tc.wantStatus {
				t.Fatalf("status %d want %d: %s", w.Code, tc.wantStatus, w.Body.String())
			}
			body := errorBodyOf(t, w)
			if body.Code != tc.wantCode {
				t.Fatalf("code %s want %s", body.Code, tc.wantCode)
			}
			if tc.wantStatus == http.StatusMethodNotAllowed &&
				w.Header().Get("Allow") != http.MethodPost {
				t.Fatalf("the Allow header is %q, want POST", w.Header().Get("Allow"))
			}
		})
	}
}

// TestSpeechHandlerRefusesAMissingRuntime checks the answer of a server
// without a runtime.
func TestSpeechHandlerRefusesAMissingRuntime(t *testing.T) {
	var nilPointer *speechRuntime
	for name, rt := range map[string]speech.Runtime{
		"nil interface": nil,
		"nil pointer":   nilPointer,
	} {
		t.Run(name, func(t *testing.T) {
			h := SpeechHandler(SpeechOptions{Enabled: true, Runtime: rt, MaxInputBytes: 8192, MaxChunkBytes: 512})
			w := doSpeech(h, http.MethodPost, SpeechPath, "application/json",
				`{"input":"hello","voice":"af"}`)
			if w.Code != http.StatusServiceUnavailable {
				t.Fatalf("status %d want 503: %s", w.Code, w.Body.String())
			}
			body := errorBodyOf(t, w)
			if body.Code != speech.CodeUnavailable {
				t.Fatalf("code %s want UNAVAILABLE", body.Code)
			}
		})
	}
}

// TestSpeechHandlerRefusesAnUnknownModel checks the selection of the model.
func TestSpeechHandlerRefusesAnUnknownModel(t *testing.T) {
	rt := &speechRuntime{models: []speech.ModelCapabilities{speechModel("kokoro", 16000)}}
	h := SpeechHandler(SpeechOptions{Enabled: true, Runtime: rt, MaxInputBytes: 8192, MaxChunkBytes: 512})
	w := doSpeech(h, http.MethodPost, SpeechPath, "application/json",
		`{"input":"hello","voice":"af","model":"missing"}`)
	if w.Code != http.StatusNotFound {
		t.Fatalf("status %d want 404: %s", w.Code, w.Body.String())
	}
	body := errorBodyOf(t, w)
	if body.Code != speech.CodeModelNotFound {
		t.Fatalf("code %s want MODEL_NOT_FOUND", body.Code)
	}
}

// TestSpeechHandlerRefusesARuntimeWithoutAModel checks the answer of a
// runtime without a synthesis model.
func TestSpeechHandlerRefusesARuntimeWithoutAModel(t *testing.T) {
	rt := &speechRuntime{models: []speech.ModelCapabilities{
		{ID: "sensevoice", Task: "asr", SampleRates: []int{16000}},
	}}
	h := SpeechHandler(SpeechOptions{Enabled: true, Runtime: rt, MaxInputBytes: 8192, MaxChunkBytes: 512})
	w := doSpeech(h, http.MethodPost, SpeechPath, "application/json",
		`{"input":"hello","voice":"af"}`)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status %d want 422: %s", w.Code, w.Body.String())
	}
	body := errorBodyOf(t, w)
	if body.Code != speech.CodeUnsupported {
		t.Fatalf("code %s want UNSUPPORTED", body.Code)
	}
}

// TestSpeechHandlerRefusesSeveralModels checks the answer of a runtime with
// several synthesis models.
func TestSpeechHandlerRefusesSeveralModels(t *testing.T) {
	rt := &speechRuntime{models: []speech.ModelCapabilities{
		speechModel("kokoro", 16000),
		speechModel("kokoro-en", 16000),
	}}
	h := SpeechHandler(SpeechOptions{Enabled: true, Runtime: rt, MaxInputBytes: 8192, MaxChunkBytes: 512})
	w := doSpeech(h, http.MethodPost, SpeechPath, "application/json",
		`{"input":"hello","voice":"af"}`)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d want 400: %s", w.Code, w.Body.String())
	}
	body := errorBodyOf(t, w)
	if body.Code != speech.CodeInvalidArgument {
		t.Fatalf("code %s want INVALID_ARGUMENT", body.Code)
	}
	// The request that names one of the models is accepted.
	w = doSpeech(h, http.MethodPost, SpeechPath, "application/json",
		`{"input":"hello","voice":"af","model":"kokoro-en"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d want 200: %s", w.Code, w.Body.String())
	}
}

// TestSpeechHandlerRefusesSeveralRates checks the answer of a model with
// several sample rates.
func TestSpeechHandlerRefusesSeveralRates(t *testing.T) {
	rt := &speechRuntime{models: []speech.ModelCapabilities{speechModel("kokoro", 16000, 22050)}}
	h := SpeechHandler(SpeechOptions{Enabled: true, Runtime: rt, MaxInputBytes: 8192, MaxChunkBytes: 512})
	w := doSpeech(h, http.MethodPost, SpeechPath, "application/json",
		`{"input":"hello","voice":"af"}`)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status %d want 422: %s", w.Code, w.Body.String())
	}
	body := errorBodyOf(t, w)
	if body.Code != speech.CodeUnsupported {
		t.Fatalf("code %s want UNSUPPORTED", body.Code)
	}
}

// TestSpeechHandlerMapsTheErrorOfTheRuntime checks the mapping of the
// failures of the runtime.
func TestSpeechHandlerMapsTheErrorOfTheRuntime(t *testing.T) {
	for _, tc := range []struct {
		name       string
		err        error
		wantStatus int
		wantCode   speech.Code
	}{
		{
			name: "unsupported", err: speech.NewError(speech.CodeUnsupported, "no synthesis"),
			wantStatus: http.StatusUnprocessableEntity, wantCode: speech.CodeUnsupported,
		},
		{
			name: "model not found", err: speech.NewError(speech.CodeModelNotFound, "no model"),
			wantStatus: http.StatusNotFound, wantCode: speech.CodeModelNotFound,
		},
		{
			name: "model not ready", err: speech.NewError(speech.CodeModelNotReady, "not ready"),
			wantStatus: http.StatusConflict, wantCode: speech.CodeModelNotReady,
		},
		{
			name: "resource exhausted", err: speech.NewError(speech.CodeResourceExhausted, "too long"),
			wantStatus: http.StatusTooManyRequests, wantCode: speech.CodeResourceExhausted,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt := &speechRuntime{
				models:   []speech.ModelCapabilities{speechModel("kokoro", 16000)},
				synthErr: tc.err,
			}
			h := SpeechHandler(SpeechOptions{Enabled: true, Runtime: rt, MaxInputBytes: 8192, MaxChunkBytes: 512})
			w := doSpeech(h, http.MethodPost, SpeechPath, "application/json",
				`{"input":"hello","voice":"af"}`)
			if w.Code != tc.wantStatus {
				t.Fatalf("status %d want %d: %s", w.Code, tc.wantStatus, w.Body.String())
			}
			body := errorBodyOf(t, w)
			if body.Code != tc.wantCode {
				t.Fatalf("code %s want %s", body.Code, tc.wantCode)
			}
		})
	}
}

// TestSpeechHandlerKeepsTheTextOutOfTheAnswer checks the privacy of the
// answer: it never holds the text of the request.
func TestSpeechHandlerKeepsTheTextOutOfTheAnswer(t *testing.T) {
	const secret = "the secret text of the request"
	rt := &speechRuntime{models: []speech.ModelCapabilities{speechModel("kokoro", 16000)}}
	h := SpeechHandler(SpeechOptions{Enabled: true, Runtime: rt, MaxInputBytes: 8192, MaxChunkBytes: 512})
	for _, body := range []string{
		`{"input":"` + secret + `","voice":"af"}`,
		`{"input":"` + secret + `","voice":"af","speed":-1}`,
		`{"input":"` + secret + `","voice":"af","model":"missing"}`,
		`{"input":"` + secret + `","voice":"af","response_format":"mp3"}`,
	} {
		w := doSpeech(h, http.MethodPost, SpeechPath, "application/json", body)
		if w.Code == http.StatusOK {
			continue
		}
		if strings.Contains(w.Body.String(), secret) {
			t.Fatalf("the answer holds the text of the request: %s", w.Body.String())
		}
	}
}

// TestSpeechHandlerEchoesTheRequestID checks the identifier of the request.
func TestSpeechHandlerEchoesTheRequestID(t *testing.T) {
	rt := &speechRuntime{models: []speech.ModelCapabilities{speechModel("kokoro", 16000)}}
	h := SpeechHandler(SpeechOptions{Enabled: true, Runtime: rt, MaxInputBytes: 8192, MaxChunkBytes: 512})
	r := httptest.NewRequest(http.MethodPost, SpeechPath,
		strings.NewReader(`{"input":"hello","voice":"af"}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d want 200: %s", w.Code, w.Body.String())
	}
	if w.Header().Get("X-Request-Id") != "" {
		t.Fatal("the handler must not invent a request identifier")
	}
}

// TestSpeechHandlerIgnoresTheUnknownFields checks the compatibility with the
// OpenAI subset: the unknown fields are ignored.
func TestSpeechHandlerIgnoresTheUnknownFields(t *testing.T) {
	rt := &speechRuntime{models: []speech.ModelCapabilities{speechModel("kokoro", 16000)}}
	h := SpeechHandler(SpeechOptions{Enabled: true, Runtime: rt, MaxInputBytes: 8192, MaxChunkBytes: 512})
	w := doSpeech(h, http.MethodPost, SpeechPath, "application/json",
		`{"input":"hello","voice":"af","unknown_field":"x","instructions":"y"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d want 200: %s", w.Code, w.Body.String())
	}
}

// TestSpeechHandlerAcceptsTheJSONParameters checks that the parameters of
// the media type are accepted.
func TestSpeechHandlerAcceptsTheJSONParameters(t *testing.T) {
	rt := &speechRuntime{models: []speech.ModelCapabilities{speechModel("kokoro", 16000)}}
	h := SpeechHandler(SpeechOptions{Enabled: true, Runtime: rt, MaxInputBytes: 8192, MaxChunkBytes: 512})
	w := doSpeech(h, http.MethodPost, SpeechPath, "application/json; charset=utf-8",
		`{"input":"hello","voice":"af"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d want 200: %s", w.Code, w.Body.String())
	}
}

// TestSpeechHandlerReportsTheFailureOfTheCapabilityReport checks the answer
// of a runtime that cannot report its capabilities.
func TestSpeechHandlerReportsTheFailureOfTheCapabilityReport(t *testing.T) {
	rt := &speechRuntime{capsErr: speech.NewError(speech.CodeUnavailable, "not started")}
	h := SpeechHandler(SpeechOptions{Enabled: true, Runtime: rt, MaxInputBytes: 8192, MaxChunkBytes: 512})
	w := doSpeech(h, http.MethodPost, SpeechPath, "application/json",
		`{"input":"hello","voice":"af"}`)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d want 503: %s", w.Code, w.Body.String())
	}
	body := errorBodyOf(t, w)
	if body.Code != speech.CodeUnavailable {
		t.Fatalf("code %s want UNAVAILABLE", body.Code)
	}
}

// TestSpeechHandlerRefusesAnOddFrame checks the answer of a runtime that
// returns a frame that is not PCM16.
func TestSpeechHandlerRefusesAnOddFrame(t *testing.T) {
	rt := &speechRuntime{models: []speech.ModelCapabilities{speechModel("kokoro", 16000)}}
	rt.samples = 1
	rt.oddFrames = true
	h := SpeechHandler(SpeechOptions{Enabled: true, Runtime: rt, MaxInputBytes: 8192, MaxChunkBytes: 512})
	w := doSpeech(h, http.MethodPost, SpeechPath, "application/json",
		`{"input":"hello","voice":"af"}`)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status %d want 422: %s", w.Code, w.Body.String())
	}
	body := errorBodyOf(t, w)
	if body.Code != speech.CodeUnsupported {
		t.Fatalf("code %s want UNSUPPORTED", body.Code)
	}
}

// TestSpeechHandlerRefusesAnUnsupportedFormat checks the answer of a runtime
// that returns another encoding.
func TestSpeechHandlerRefusesAnUnsupportedFormat(t *testing.T) {
	rt := &speechRuntime{
		models:  []speech.ModelCapabilities{speechModel("kokoro", 16000)},
		formats: []speech.AudioFormat{{Encoding: speech.EncodingFloat32, SampleRate: 16000, Channels: 1}},
	}
	h := SpeechHandler(SpeechOptions{Enabled: true, Runtime: rt, MaxInputBytes: 8192, MaxChunkBytes: 512})
	w := doSpeech(h, http.MethodPost, SpeechPath, "application/json",
		`{"input":"hello","voice":"af"}`)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status %d want 422: %s", w.Code, w.Body.String())
	}
	body := errorBodyOf(t, w)
	if body.Code != speech.CodeUnsupported {
		t.Fatalf("code %s want UNSUPPORTED", body.Code)
	}
}

// TestSpeechHandlerRefusesALongText checks the limit of the text of a
// request.
func TestSpeechHandlerRefusesALongText(t *testing.T) {
	rt := &speechRuntime{models: []speech.ModelCapabilities{speechModel("kokoro", 16000)}}
	h := SpeechHandler(SpeechOptions{Enabled: true, Runtime: rt, MaxInputBytes: 8, MaxChunkBytes: 4})
	w := doSpeech(h, http.MethodPost, SpeechPath, "application/json",
		`{"input":"a long text that does not fit in the limit","voice":"af"}`)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d want 400: %s", w.Code, w.Body.String())
	}
	body := errorBodyOf(t, w)
	if body.Code != speech.CodeInvalidArgument {
		t.Fatalf("code %s want INVALID_ARGUMENT", body.Code)
	}
}

// TestSpeechHandlerIsRegistered checks the route of the endpoint and the
// scope it needs.
func TestSpeechHandlerIsRegistered(t *testing.T) {
	rt := &speechRuntime{models: []speech.ModelCapabilities{speechModel("kokoro", 16000)}}
	auth := func(_ context.Context, token string) (middleware.Scopes, error) {
		if token == "inference" {
			return middleware.NewScopes(middleware.ScopeInference), nil
		}
		return nil, speech.ErrUnauthenticated
	}
	h := ServiceHandler(ServiceOptions{
		AllowedHosts: []string{"example.test"},
		Auth:         auth,
		Speech:       SpeechOptions{Enabled: true, Runtime: rt, MaxInputBytes: 8192, MaxChunkBytes: 512},
	})
	// The endpoint needs the inference scope: a request without a bearer
	// is refused.
	r := httptest.NewRequest(http.MethodPost, "http://example.test"+SpeechPath,
		strings.NewReader(`{"input":"hello","voice":"af"}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status %d want 401: %s", w.Code, w.Body.String())
	}
	// The route exists: a request with the scope reaches the handler.
	r = httptest.NewRequest(http.MethodPost, "http://example.test"+SpeechPath,
		strings.NewReader(`{"input":"hello","voice":"af"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer inference")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d want 200: %s", w.Code, w.Body.String())
	}
}

// TestSpeechHandlerRefusesWhenTheSynthesisIsOff checks that the endpoint
// answers UNSUPPORTED when the synthesis is turned off.
//
// The answer does not depend on the branch of the request: the request is
// refused before its body is read, so the buffered answer and the selection
// of the model fail the same way (tts.enabled).
func TestSpeechHandlerRefusesWhenTheSynthesisIsOff(t *testing.T) {
	for _, tc := range []struct {
		name   string
		models []speech.ModelCapabilities
	}{
		{name: "a runtime with a model", models: []speech.ModelCapabilities{speechModel("kokoro", 16000)}},
		{name: "a runtime without a model"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt := &speechRuntime{models: tc.models}
			h := SpeechHandler(SpeechOptions{Runtime: rt, MaxInputBytes: 8192, MaxChunkBytes: 512})
			for _, request := range []struct {
				name        string
				method      string
				path        string
				contentType string
				body        string
			}{
				{name: "a buffered answer", method: http.MethodPost, path: SpeechPath,
					contentType: "application/json", body: `{"input":"hello","voice":"af"}`},
				{name: "a named model", method: http.MethodPost, path: SpeechPath,
					contentType: "application/json", body: `{"input":"hello","voice":"af","model":"kokoro"}`},
				{name: "a malformed body", method: http.MethodPost, path: SpeechPath,
					contentType: "application/json", body: `{`},
				{name: "no content type", method: http.MethodPost, path: SpeechPath,
					body: `{"input":"hello","voice":"af"}`},
			} {
				t.Run(request.name, func(t *testing.T) {
					w := doSpeech(h, request.method, request.path, request.contentType, request.body)
					if w.Code != http.StatusUnprocessableEntity {
						t.Fatalf("status %d want 422: %s", w.Code, w.Body.String())
					}
					body := errorBodyOf(t, w)
					if body.Code != speech.CodeUnsupported {
						t.Fatalf("code %s want UNSUPPORTED", body.Code)
					}
					if len(rt.requests) != 0 {
						t.Fatalf("the runtime received %d requests, want none", len(rt.requests))
					}
				})
			}
		})
	}
}

// TestSpeechHandlerKeepsTheSynthesisOffWithoutARuntime checks that the
// synthesis that is turned off is refused even when the server holds no
// runtime: the answer does not depend on the state of the runtime.
func TestSpeechHandlerKeepsTheSynthesisOffWithoutARuntime(t *testing.T) {
	h := SpeechHandler(SpeechOptions{MaxInputBytes: 8192, MaxChunkBytes: 512})
	w := doSpeech(h, http.MethodPost, SpeechPath, "application/json",
		`{"input":"hello","voice":"af"}`)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status %d want 422: %s", w.Code, w.Body.String())
	}
	body := errorBodyOf(t, w)
	if body.Code != speech.CodeUnsupported {
		t.Fatalf("code %s want UNSUPPORTED", body.Code)
	}
}

// itoa returns the decimal form of a number.
func itoa(n int) string {
	return strconv.Itoa(n)
}

// TestWavBufferGrowsGeometrically guards the amortised growth of the answer
// buffer: a long synthesis writes one frame after another, so a buffer that
// reallocates the whole file for every frame would copy the answer once per
// frame.
func TestWavBufferGrowsGeometrically(t *testing.T) {
	b := &wavBuffer{}
	frame := make([]byte, 4800)
	for i := 0; i < 20000; i++ {
		if _, err := b.Write(frame); err != nil {
			t.Fatalf("write %d: %v", i, err)
		}
	}
	if len(b.data) != 20000*len(frame) {
		t.Fatalf("length = %d, want %d", len(b.data), 20000*len(frame))
	}
	// A buffer that reallocates exactly what it needs has capacity == length.
	// Geometric growth always keeps slack, and never more than a small factor.
	if cap(b.data) <= len(b.data) || cap(b.data) > 4*len(b.data) {
		t.Fatalf("capacity = %d for %d bytes: the buffer does not grow geometrically", cap(b.data), len(b.data))
	}
	// The backfill of the WAV writer writes at an earlier offset and then
	// returns to the end: the bytes in between must survive.
	if _, err := b.Seek(4, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Write([]byte{1, 2, 3, 4}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Seek(0, io.SeekEnd); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(b.data[4:8], []byte{1, 2, 3, 4}) {
		t.Fatalf("the backfilled bytes were lost: %v", b.data[4:8])
	}
	if len(b.data) != 20000*len(frame) {
		t.Fatalf("length after the backfill = %d, want %d", len(b.data), 20000*len(frame))
	}
}

func TestSpeechRequestBodyLimit(t *testing.T) {
	const limit = 64
	valid := `{"input":"hello","voice":"af"}`
	cases := []struct {
		name, body string
		unknown    bool
		status     int
	}{
		{"boundary", valid + strings.Repeat(" ", limit-len(valid)), false, 200},
		{"declared", valid + strings.Repeat(" ", limit), false, 413},
		{"chunked unknown field", `{"input":"hello","ignored":"` + strings.Repeat("x", limit) + `"}`, true, 413},
		{"chunked trailing whitespace", valid + strings.Repeat(" ", limit), true, 413},
		{"second JSON", valid + ` {}`, true, 400},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var results []*httptest.ResponseRecorder
			for _, service := range []bool{false, true} {
				rt := &speechRuntime{models: []speech.ModelCapabilities{speechModel("kokoro", 16000)}}
				opts := SpeechOptions{Enabled: true, Runtime: rt, MaxInputBytes: 8192, MaxChunkBytes: 512, MaxRequestBytes: limit}
				var h http.Handler = SpeechHandler(opts)
				if service {
					h = ServiceHandler(ServiceOptions{AllowedHosts: []string{"example.test"}, Auth: func(context.Context, string) (middleware.Scopes, error) {
						return middleware.NewScopes(middleware.ScopeInference), nil
					}, MaxUploadBytes: limit * 2, Speech: opts})
				}
				r := httptest.NewRequest("POST", "http://example.test"+SpeechPath, strings.NewReader(tc.body))
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set("Authorization", "Bearer good")
				if tc.unknown {
					r.ContentLength = -1
				}
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)
				if w.Code != tc.status {
					t.Fatalf("service=%v status=%d body=%s", service, w.Code, w.Body.String())
				}
				if tc.status == 413 && errorBodyOf(t, w).Code != speech.CodeResourceExhausted {
					t.Fatalf("wrong error: %s", w.Body.String())
				}
				if tc.status != 200 && (len(rt.requests) != 0 || rt.capCalls != 0) {
					t.Fatal("runtime invoked")
				}
				results = append(results, w)
			}
			if tc.status == 200 {
				if results[0].Body.String() != results[1].Body.String() {
					t.Fatal("audio responses differ")
				}
			} else {
				a, b := errorBodyOf(t, results[0]), errorBodyOf(t, results[1])
				a.RequestID, b.RequestID = "", ""
				if a != b {
					t.Fatalf("errors differ: %+v / %+v", a, b)
				}
			}
		})
	}
}

func TestServiceSpeechEffectiveLimit(t *testing.T) {
	for _, tc := range []struct {
		name                     string
		global, speech, declared int64
		want                     int
	}{
		{"global wins", 64, 128, 65, 413},
		{"speech wins", 128, 64, 65, 413},
		{"unset preserves larger global", 33 << 20, 0, (32 << 20) + 1, 200},
		{"negative preserves larger global", 33 << 20, -1, (32 << 20) + 1, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt := &speechRuntime{models: []speech.ModelCapabilities{speechModel("kokoro", 16000)}}
			h := ServiceHandler(ServiceOptions{AllowedHosts: []string{"example.test"}, Auth: func(context.Context, string) (middleware.Scopes, error) {
				return middleware.NewScopes(middleware.ScopeInference), nil
			}, MaxUploadBytes: tc.global, Speech: SpeechOptions{Enabled: true, Runtime: rt, MaxInputBytes: 8192, MaxChunkBytes: 512, MaxRequestBytes: tc.speech}})
			r := httptest.NewRequest("POST", "http://example.test"+SpeechPath, strings.NewReader(`{"input":"hello","voice":"af"}`))
			r.ContentLength = tc.declared
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Authorization", "Bearer good")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.want {
				t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
			}
			if tc.want == 413 && (rt.capCalls != 0 || len(rt.requests) != 0) {
				t.Fatal("runtime invoked")
			}
		})
	}
}

func TestSpeechDefaultRequestLimit(t *testing.T) {
	for _, limit := range []int64{0, -1} {
		rt := &speechRuntime{models: []speech.ModelCapabilities{speechModel("kokoro", 16000)}}
		h := SpeechHandler(SpeechOptions{Enabled: true, Runtime: rt, MaxRequestBytes: limit})
		r := httptest.NewRequest("POST", SpeechPath, strings.NewReader(`{"input":"hello"}`))
		r.Header.Set("Content-Type", "application/json")
		r.ContentLength = (32 << 20) + 1
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 413 || errorBodyOf(t, w).Code != speech.CodeResourceExhausted || rt.capCalls != 0 || len(rt.requests) != 0 {
			t.Fatalf("limit=%d status=%d body=%s", limit, w.Code, w.Body.String())
		}
	}
}

func TestSpeechOutputDurationLimit(t *testing.T) {
	opts := SpeechOptions{Enabled: true, MaxInputBytes: 8192, MaxChunkBytes: 512}
	opts.MaxOutputDuration = 500 * time.Microsecond
	rt := &speechRuntime{models: []speech.ModelCapabilities{speechModel("kokoro", 16000)}, samples: 9}
	opts.Runtime = rt
	w := doSpeech(SpeechHandler(opts), http.MethodPost, SpeechPath, "application/json", `{"input":"hello","voice":"af"}`)
	if w.Code != http.StatusRequestEntityTooLarge || errorBodyOf(t, w).Code != speech.CodeResourceExhausted {
		t.Fatalf("status %d body %s", w.Code, w.Body.String())
	}
	if rt.opened != 0 || rt.closed != rt.created {
		t.Fatalf("streams: opened %d closed %d created %d", rt.opened, rt.closed, rt.created)
	}
}

func TestSpeechOutputDurationBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name              string
		samples, channels int
		duration          time.Duration
		byteLimit         int64
		status            int
	}{
		{"exact mono", 8, 1, 500 * time.Microsecond, 0, 200},
		{"fraction floors", 9, 1, 500*time.Microsecond + 1, 0, 413},
		{"stereo exact", 16, 2, 500 * time.Microsecond, 0, 200},
		{"stereo over", 18, 2, 500 * time.Microsecond, 0, 413},
		{"byte limit", 8, 1, time.Second, 14, 429},
		{"large duration", 8, 1, time.Duration(1<<63 - 1), 0, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt := &speechRuntime{models: []speech.ModelCapabilities{speechModel("kokoro", 16000)}, samples: tc.samples, formats: []speech.AudioFormat{{Encoding: speech.EncodingPCM16, SampleRate: 16000, Channels: tc.channels}}}
			h := SpeechHandler(SpeechOptions{Enabled: true, Runtime: rt, MaxInputBytes: 8192, MaxChunkBytes: 512, MaxOutputDuration: tc.duration, MaxOutputBytes: tc.byteLimit})
			w := doSpeech(h, http.MethodPost, SpeechPath, "application/json", `{"input":"hello","voice":"af"}`)
			if w.Code != tc.status {
				t.Fatalf("status %d want %d: %s", w.Code, tc.status, w.Body.String())
			}
			if tc.status != 200 && (errorBodyOf(t, w).Code != speech.CodeResourceExhausted || bytes.Contains(w.Body.Bytes(), []byte("RIFF"))) {
				t.Fatalf("bad error: %s", w.Body.String())
			}
			if rt.opened != 0 || rt.closed != rt.created {
				t.Fatalf("streams opened %d closed %d created %d", rt.opened, rt.closed, rt.created)
			}
		})
	}
}

func TestSpeechOutputDurationIncludesGaps(t *testing.T) {
	for _, tc := range []struct {
		name     string
		duration time.Duration
		status   int
	}{{"gap fits", 51 * time.Millisecond, 200}, {"gap exceeds", 50 * time.Millisecond, 413}} {
		t.Run(tc.name, func(t *testing.T) {
			rt := &speechRuntime{models: []speech.ModelCapabilities{speechModel("kokoro", 16000)}}
			h := SpeechHandler(SpeechOptions{Enabled: true, Runtime: rt, MaxInputBytes: 8192, MaxChunkBytes: 16, GapMS: 50, MaxOutputDuration: tc.duration})
			w := doSpeech(h, http.MethodPost, SpeechPath, "application/json", `{"input":"hello there world.","voice":"af"}`)
			if w.Code != tc.status {
				t.Fatalf("status %d want %d: %s", w.Code, tc.status, w.Body.String())
			}
			if tc.status != 200 && (errorBodyOf(t, w).Code != speech.CodeResourceExhausted || bytes.Contains(w.Body.Bytes(), []byte("RIFF"))) {
				t.Fatalf("bad error: %s", w.Body.String())
			}
			if rt.opened != 0 || rt.closed != rt.created {
				t.Fatalf("streams opened %d closed %d created %d", rt.opened, rt.closed, rt.created)
			}
		})
	}
}

func TestSpeechResponseDeadline(t *testing.T) {
	for _, timeout := range []time.Duration{time.Second, 0, -time.Second} {
		t.Run(timeout.String(), func(t *testing.T) {
			rt := &speechRuntime{models: []speech.ModelCapabilities{speechModel("model", 16000)}}
			w := &transcriptionDeadlineWriter{ResponseRecorder: httptest.NewRecorder()}
			w.onSet = func() {
				if rt.created == 0 || rt.opened != 0 || rt.closed != rt.created {
					t.Errorf("stream not closed: created=%d opened=%d closed=%d", rt.created, rt.opened, rt.closed)
				}
			}
			req := httptest.NewRequest(http.MethodPost, SpeechPath, strings.NewReader(`{"input":"private text","voice":"af"}`))
			req.Header.Set("Content-Type", "application/json")
			SpeechHandler(SpeechOptions{Enabled: true, Runtime: rt, MaxInputBytes: 8192, MaxChunkBytes: 512, ResponseWriteTimeout: timeout}).ServeHTTP(w, req)
			want := "header,write"
			if timeout > 0 {
				want = "set,header,write,flush,clear"
			}
			if got := strings.Join(w.events, ","); got != want {
				t.Errorf("events %s want %s", got, want)
			}
			if w.Code != 200 || w.Header().Get("Content-Type") != "audio/wav" || w.Header().Get("Content-Length") != strconv.Itoa(w.Body.Len()) || !bytes.HasPrefix(w.Body.Bytes(), []byte("RIFF")) {
				t.Errorf("invalid WAV response status=%d headers=%v", w.Code, w.Header())
			}
		})
	}
}

func TestSpeechResponseDeadlineFailures(t *testing.T) {
	for _, failure := range []string{"set", "write", "flush"} {
		t.Run(failure, func(t *testing.T) {
			var logs bytes.Buffer
			old := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
			defer slog.SetDefault(old)
			secret := errors.New("private error token /sensitive/path")
			w := &transcriptionDeadlineWriter{ResponseRecorder: httptest.NewRecorder()}
			switch failure {
			case "set":
				w.setErr = secret
			case "write":
				w.writeErr = secret
			case "flush":
				w.flushErr = secret
			}
			rt := &speechRuntime{models: []speech.ModelCapabilities{speechModel("model", 16000)}}
			req := httptest.NewRequest(http.MethodPost, SpeechPath, strings.NewReader(`{"input":"private text","voice":"af"}`))
			req.Header.Set("Content-Type", "application/json")
			SpeechHandler(SpeechOptions{Enabled: true, Runtime: rt, MaxInputBytes: 8192, MaxChunkBytes: 512, ResponseWriteTimeout: time.Second}).ServeHTTP(w, req)
			want := map[string]string{"set": "set,header,write", "write": "set,header,write,clear", "flush": "set,header,write,flush,clear"}[failure]
			if got := strings.Join(w.events, ","); got != want {
				t.Errorf("events %s want %s", got, want)
			}
			if failure == "set" {
				if w.Code != 500 || errorBodyOf(t, w.ResponseRecorder).Code != speech.CodeInternal || w.Header().Get("Content-Type") == "audio/wav" || w.Header().Get("Content-Length") != "" {
					t.Errorf("bad failure response status=%d headers=%v body=%s", w.Code, w.Header(), w.Body.String())
				}
			} else {
				if w.Code != 200 || strings.Count(strings.Join(w.events, ","), "header") != 1 {
					t.Errorf("status=%d events=%v", w.Code, w.events)
				}
				if !strings.Contains(logs.String(), "httpapi: speech response write failed") {
					t.Error("missing fixed diagnostic")
				}
			}
			if strings.Contains(logs.String(), secret.Error()) || strings.Contains(logs.String(), "private text") || strings.Contains(logs.String(), "RIFF") {
				t.Errorf("sensitive log: %q", logs.String())
			}
			if strings.Contains(w.Body.String(), secret.Error()) || strings.Contains(w.Body.String(), "private text") {
				t.Error("sensitive response")
			}
		})
	}
}

func TestSpeechDeadlineOnlyForSuccess(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		synthErr   error
		limit      int64
	}{
		{name: "invalid", body: `{}`}, {name: "synthesis failure", body: `{"input":"test","voice":"af"}`, synthErr: speech.ErrUnavailable}, {name: "budget", body: `{"input":"test","voice":"af"}`, limit: 2}, {name: "canceled", body: `{"input":"test","voice":"af"}`, synthErr: context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt := &speechRuntime{models: []speech.ModelCapabilities{speechModel("model", 16000)}, synthErr: tc.synthErr}
			w := &transcriptionDeadlineWriter{ResponseRecorder: httptest.NewRecorder()}
			req := httptest.NewRequest(http.MethodPost, SpeechPath, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			SpeechHandler(SpeechOptions{Enabled: true, Runtime: rt, MaxInputBytes: 8192, MaxChunkBytes: 512, MaxOutputBytes: tc.limit, ResponseWriteTimeout: time.Second}).ServeHTTP(w, req)
			if strings.Contains(strings.Join(w.events, ","), "set") {
				t.Errorf("unexpected deadline: %v", w.events)
			}
			if tc.name != "canceled" && w.Code == http.StatusOK {
				t.Errorf("unexpected success: %d", w.Code)
			}
			if tc.name == "canceled" && len(w.events) != 0 {
				t.Errorf("response after cancellation: %v", w.events)
			}
		})
	}
}

func TestConfiguredSpeechDefaultWithTwoModels(t *testing.T) {
	rt := &speechRuntime{models: []speech.ModelCapabilities{speechModel("fp32", 24000), speechModel("int8", 16000)}}
	h := SpeechHandler(SpeechOptions{Enabled: true, Runtime: rt, DefaultModel: "int8", MaxInputBytes: 8192, MaxChunkBytes: 512})
	w := doSpeech(h, http.MethodPost, SpeechPath, "application/json", `{"input":"hello","voice":"af"}`)
	if w.Code != http.StatusOK || w.Body.Len() < 44 || binary.LittleEndian.Uint32(w.Body.Bytes()[24:28]) != 16000 {
		t.Fatalf("default model not used, status %d", w.Code)
	}
}
