package httpapi

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/middleware"
)

func TestOpenAITranscription(t *testing.T) {
	file := fileField(wavBytes(t, 16000, 1, 100), "application/octet-stream")
	model := textField(fieldModel, "sensevoice-int8")
	language := textField(fieldLanguage, "en")
	textFormat := textField(fieldResponseFormat, "text")
	for _, tc := range []struct {
		name   string
		parts  []formPart
		status int
		body   string
	}{
		{"file first", []formPart{file, model, language}, 200, `{"text":"raw text"}`},
		{"file middle", []formPart{model, file, language, textFormat}, 200, "raw text"},
		{"file last", []formPart{model, language, file}, 200, `{"text":"raw text"}`},
		{"repeated file", []formPart{model, file, file}, 400, ""},
		{"repeated model", []formPart{model, file, model}, 400, ""},
		{"explicit non-streaming", []formPart{model, file, language, textField("stream", "false"), textFormat}, 200, "raw text"},
		{"streaming rejected", []formPart{model, file, textField("stream", "true")}, 400, ""},
		{"malformed stream", []formPart{model, file, textField("stream", "yes")}, 400, ""},
		{"repeated stream", []formPart{model, file, textField("stream", "false"), textField("stream", "false")}, 400, ""},
		{"unsupported prompt", []formPart{model, file, textField("prompt", "private")}, 400, ""},
		{"unsupported field size", []formPart{file, textField(fieldModel, strings.Repeat("a", maxFieldBytes+1))}, 400, ""},
		{"missing model", []formPart{file, language}, 400, ""},
		{"native format", []formPart{file, model, textField(fieldResponseFormat, formatVerbose)}, 400, ""},
		{"malformed WAV", []formPart{fileField([]byte("bad"), "audio/wav"), model}, 400, ""},
		{"truncated WAV", []formPart{fileField(wavBytes(t, 16000, 1, 100)[:45], "audio/wav"), model}, 400, ""},
		{"unsupported WAV rate", []formPart{fileField(wavBytes(t, 48000, 1, 100), "audio/wav"), model}, 415, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt := &stubRuntime{transcript: stubTranscript()}
			h := ServiceHandler(ServiceOptions{
				AllowedHosts: []string{"example.test"},
				Auth: func(context.Context, string) (middleware.Scopes, error) {
					return middleware.NewScopes(middleware.ScopeInference), nil
				},
				Transcriptions: TranscriptionsOptions{Runtime: rt},
			})
			r := post(t, tc.parts...)
			r.Host = "example.test"
			r.URL.Path = "/openai/v1/audio/transcriptions"
			r.ContentLength = -1
			r.Header.Set("Authorization", "Bearer good")
			w := do(t, h, r)
			if w.Code != tc.status || tc.body != "" && w.Body.String() != tc.body {
				t.Fatalf("status=%d body=%s", w.Code, w.Body)
			}
			if tc.name == "streaming rejected" && !strings.Contains(w.Body.String(), "use stream=false") {
				t.Fatalf("missing streaming diagnostic: %s", w.Body)
			}
			if tc.status == http.StatusOK {
				if rt.request.Mode != speech.ModeRaw || rt.request.Language != "en" || rt.request.Model != "sensevoice-int8" || rt.read == 0 {
					t.Fatalf("unexpected runtime parameters or empty audio: %+v", rt.request)
				}
			} else if rt.request.Audio != nil {
				t.Fatal("invalid upload reached runtime")
			}
		})
	}
}

func TestOpenAITranscriptionLimits(t *testing.T) {
	file := fileField(wavBytes(t, 16000, 1, 100), "audio/wav")
	model := textField(fieldModel, "sensevoice-int8")
	for _, tc := range []struct {
		name string
		opts TranscriptionsOptions
		file formPart
	}{
		{"chunked request limit", TranscriptionsOptions{MaxRequestBytes: 128}, file},
		{"spool limit", TranscriptionsOptions{MaxRequestBytes: 32 << 20},
			fileField(make([]byte, openAIUploadLimit+1), "audio/wav")},
		{"duration limit", TranscriptionsOptions{MaxRequestBytes: 32 << 20, MaxAudioDuration: time.Millisecond}, file},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt := &stubRuntime{}
			tc.opts.Runtime = rt
			r := post(t, tc.file, model)
			r.ContentLength = -1
			r.URL.Path = openAITranscriptionsPath
			w := do(t, middleware.OpenAIErrorFormat(openAITranscriptionsHandler(tc.opts)), r)
			if w.Code != 413 || decodeError(t, w).Error.Code != "request_too_large" || rt.request.Audio != nil {
				t.Fatalf("status=%d body=%s", w.Code, w.Body)
			}
		})
	}
}

type blockedOpenAITranscription struct {
	stubRuntime
	entered chan struct{}
}

func (rt *blockedOpenAITranscription) Transcribe(ctx context.Context, _ speech.TranscribeRequest) (speech.Transcript, error) {
	rt.entered <- struct{}{}
	<-ctx.Done()
	return speech.Transcript{}, ctx.Err()
}

func TestOpenAITranscriptionAdmissionReleasesAfterCancellation(t *testing.T) {
	rt := &blockedOpenAITranscription{entered: make(chan struct{}, 1)}
	h := middleware.OpenAIErrorFormat(openAITranscriptionsHandler(TranscriptionsOptions{Runtime: rt, MaxRequestBytes: 32 << 20}))
	file := fileField(wavBytes(t, 16000, 1, 100), "audio/wav")
	model := textField(fieldModel, "sensevoice-int8")

	start := func() (context.CancelFunc, <-chan struct{}) {
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		r := post(t, file, model).WithContext(ctx)
		r.URL.Path = openAITranscriptionsPath
		done := make(chan struct{})
		go func() {
			do(t, h, r)
			close(done)
		}()
		select {
		case <-rt.entered:
		case <-time.After(5 * time.Second):
			t.Fatal("runtime was not reached")
		}
		return cancel, done
	}
	stop := func(cancel context.CancelFunc, done <-chan struct{}) {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("canceled request did not finish")
		}
	}

	cancel, done := start()
	ctx, stopProbe := context.WithTimeout(context.Background(), 2*time.Second)
	defer stopProbe()
	probe := post(t, file, model).WithContext(ctx)
	probe.URL.Path = openAITranscriptionsPath
	w := do(t, h, probe)
	if w.Code != 429 || decodeError(t, w).Error.Code != "rate_limit_exceeded" {
		t.Fatalf("status=%d body=%s", w.Code, w.Body)
	}
	stop(cancel, done)
	cancel, done = start()
	stop(cancel, done)
}

type streamingStubRuntime struct {
	stubRuntime
	mu       sync.Mutex
	configs  []speech.SessionConfig
	sessions []*streamingStubSession
	newErr   error
	factory  func(speech.SessionConfig) *streamingStubSession
}

func (rt *streamingStubRuntime) NewSession(_ context.Context, cfg speech.SessionConfig) (speech.Session, error) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.configs = append(rt.configs, cfg)
	if rt.newErr != nil {
		return nil, rt.newErr
	}
	s := rt.factory(cfg)
	rt.sessions = append(rt.sessions, s)
	return s, nil
}

type streamingStubSession struct {
	events       chan speech.Event
	mu           sync.Mutex
	frames       []speech.AudioFrame
	feedCalls    int
	finishCalls  int
	canceled     atomic.Bool
	closed       atomic.Bool
	onFeed       func(call int, frame speech.AudioFrame, s *streamingStubSession) error
	onFinish     func(ctx context.Context, s *streamingStubSession) (speech.Transcript, error)
	autoCreated  *speech.SessionCreatedPayload
	createdOnce  sync.Once
	finishResult speech.Transcript
}

func newStreamingStubSession() *streamingStubSession {
	return &streamingStubSession{
		events: make(chan speech.Event, 32),
		autoCreated: &speech.SessionCreatedPayload{
			Streaming:    speech.StreamingTrue,
			Segmentation: speech.SegmentationNative,
			SampleRate:   16000,
		},
	}
}

func (s *streamingStubSession) emitCreated() {
	s.createdOnce.Do(func() {
		if s.autoCreated != nil {
			s.events <- speech.Event{
				Type:    speech.EventSessionCreated,
				Seq:     1,
				Payload: *s.autoCreated,
			}
		}
	})
}

func (s *streamingStubSession) Feed(_ context.Context, frame speech.AudioFrame) error {
	s.mu.Lock()
	s.feedCalls++
	call := s.feedCalls
	onFeed := s.onFeed
	if onFeed == nil {
		s.frames = append(s.frames, frame)
	}
	s.mu.Unlock()
	if onFeed != nil {
		if err := onFeed(call, frame, s); err != nil {
			return err
		}
		s.mu.Lock()
		s.frames = append(s.frames, frame)
		s.mu.Unlock()
	}
	return nil
}

func (s *streamingStubSession) Events() <-chan speech.Event {
	s.emitCreated()
	return s.events
}

func (s *streamingStubSession) Finish(ctx context.Context) (speech.Transcript, error) {
	s.mu.Lock()
	s.finishCalls++
	onFinish := s.onFinish
	res := s.finishResult
	s.mu.Unlock()
	if onFinish != nil {
		return onFinish(ctx, s)
	}
	close(s.events)
	return res, nil
}

func (s *streamingStubSession) Cancel() error {
	s.canceled.Store(true)
	return nil
}

func (s *streamingStubSession) Close() error {
	s.closed.Store(true)
	return nil
}

func TestOpenAITranscriptionStreamFirstFrameBarrierAndAssemble(t *testing.T) {
	sess := newStreamingStubSession()
	firstFinalSent := make(chan struct{})
	releaseFinish := make(chan struct{})

	sess.onFeed = func(call int, _ speech.AudioFrame, s *streamingStubSession) error {
		if call == 1 {
			s.events <- speech.Event{Type: speech.EventTranscriptPartial, Seq: 2, Payload: speech.Segment{Text: "partial should be ignored"}}
			s.events <- speech.Event{Type: speech.EventTranscriptFinal, Seq: 3, Payload: speech.Segment{SegmentID: 1, Text: "Hello"}}
			close(firstFinalSent)
		}
		return nil
	}
	sess.onFinish = func(ctx context.Context, s *streamingStubSession) (speech.Transcript, error) {
		select {
		case <-releaseFinish:
		case <-ctx.Done():
			return speech.Transcript{}, ctx.Err()
		}
		s.events <- speech.Event{Type: speech.EventTranscriptFinal, Seq: 4, Payload: speech.Segment{SegmentID: 2, Text: "world"}}
		s.events <- speech.Event{Type: speech.EventTranscriptFinal, Seq: 5, Payload: speech.Segment{SegmentID: 3, Text: "你好"}}
		s.events <- speech.Event{Type: speech.EventTranscriptFinal, Seq: 6, Payload: speech.Segment{SegmentID: 4, Text: "世界"}}
		s.events <- speech.Event{Type: speech.EventTranscriptFinal, Seq: 7, Payload: speech.Segment{SegmentID: 5, Text: "Test."}}
		s.events <- speech.Event{Type: speech.EventTranscriptFinal, Seq: 8, Payload: speech.Segment{SegmentID: 6, Text: "Next"}}
		raw := "Hello world你好世界Test. Next"
		tr := speech.Transcript{RawText: raw, SelectedText: raw, Mode: speech.ModeRaw, Purpose: speech.PurposeGeneral}
		s.events <- speech.Event{Type: speech.EventSessionCompleted, Seq: 9, Payload: tr}
		close(s.events)
		return tr, nil
	}

	rt := &streamingStubRuntime{factory: func(speech.SessionConfig) *streamingStubSession { return sess }}
	srv := httptest.NewServer(middleware.OpenAIErrorFormat(openAITranscriptionsHandler(TranscriptionsOptions{
		Runtime:         rt,
		MaxRequestBytes: 32 << 20,
	})))
	defer srv.Close()

	req := post(t, textField(fieldModel, "zipformer-streaming-zh-en"), fileField(wavBytes(t, 16000, 1, 100), "audio/wav"), textField("stream", "true"))
	req.URL.Scheme = "http"
	req.URL.Host = strings.TrimPrefix(srv.URL, "http://")
	req.URL.Path = openAITranscriptionsPath
	req.RequestURI = ""

	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("status=%d body=%s", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("content-type=%q", ct)
	}

	// Barrier: first delta must arrive before Finish is released.
	select {
	case <-firstFinalSent:
	case <-time.After(5 * time.Second):
		t.Fatal("first final was not emitted")
	}

	scanner := bufio.NewScanner(resp.Body)
	readData := func() map[string]any {
		for scanner.Scan() {
			line := scanner.Text()
			if strings.HasPrefix(line, "data: ") {
				var m map[string]any
				if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &m); err != nil {
					t.Fatalf("bad json %q: %v", line, err)
				}
				return m
			}
		}
		t.Fatalf("unexpected EOF (err=%v)", scanner.Err())
		return nil
	}

	ev1 := readData()
	if ev1["type"] != "transcript.text.delta" || ev1["delta"] != "Hello" {
		t.Fatalf("first event = %#v", ev1)
	}
	close(releaseFinish)

	var deltas []string
	deltas = append(deltas, ev1["delta"].(string))
	var doneText string
	doneCount := 0
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &m); err != nil {
			t.Fatalf("bad json %q: %v", line, err)
		}
		switch m["type"] {
		case "transcript.text.delta":
			deltas = append(deltas, m["delta"].(string))
		case "transcript.text.done":
			doneCount++
			doneText = m["text"].(string)
		default:
			t.Fatalf("unexpected event: %#v", m)
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan error: %v", err)
	}
	wantDeltas := []string{"Hello", " world", "你好", "世界", "Test.", " Next"}
	if strings.Join(deltas, "") != "Hello world你好世界Test. Next" || len(deltas) != len(wantDeltas) {
		t.Fatalf("deltas=%q, want %q", deltas, wantDeltas)
	}
	if doneCount != 1 || doneText != "Hello world你好世界Test. Next" {
		t.Fatalf("doneCount=%d doneText=%q", doneCount, doneText)
	}
	if len(rt.configs) != 1 || rt.configs[0].Streaming != speech.StreamingTrue ||
		rt.configs[0].Mode != speech.ModeRaw || rt.configs[0].Purpose != speech.PurposeGeneral ||
		rt.configs[0].Format != speech.FormatPCM16Mono16k {
		t.Fatalf("unexpected session config: %+v", rt.configs)
	}
}

func TestOpenAITranscriptionStreamRejectionsAndFallbacks(t *testing.T) {
	file := fileField(wavBytes(t, 16000, 1, 100), "audio/wav")
	model := textField(fieldModel, "sensevoice-int8")

	t.Run("model_not_found maps to 400 use stream=false", func(t *testing.T) {
		rt := &streamingStubRuntime{newErr: speech.NewError(speech.CodeModelNotFound, "missing in online")}
		h := middleware.OpenAIErrorFormat(openAITranscriptionsHandler(TranscriptionsOptions{Runtime: rt, MaxRequestBytes: 32 << 20}))
		r := post(t, model, file, textField("stream", "true"))
		r.URL.Path = openAITranscriptionsPath
		w := do(t, h, r)
		if w.Code != http.StatusBadRequest || decodeError(t, w).Error.Code != "unsupported_parameter" || !strings.Contains(w.Body.String(), "use stream=false") {
			t.Fatalf("status=%d body=%s", w.Code, w.Body)
		}
	})

	t.Run("downgraded session negotiation rejected before streaming", func(t *testing.T) {
		sess := newStreamingStubSession()
		sess.autoCreated = &speech.SessionCreatedPayload{Streaming: speech.StreamingOffline, SampleRate: 16000}
		rt := &streamingStubRuntime{factory: func(speech.SessionConfig) *streamingStubSession { return sess }}
		h := middleware.OpenAIErrorFormat(openAITranscriptionsHandler(TranscriptionsOptions{Runtime: rt, MaxRequestBytes: 32 << 20}))
		r := post(t, model, file, textField("stream", "true"))
		r.URL.Path = openAITranscriptionsPath
		w := do(t, h, r)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "use stream=false") {
			t.Fatalf("status=%d body=%s", w.Code, w.Body)
		}
		if !sess.canceled.Load() || !sess.closed.Load() {
			t.Fatal("downgraded session was not canceled and closed")
		}
	})

	t.Run("zero sample rate rejected before streaming", func(t *testing.T) {
		sess := newStreamingStubSession()
		sess.autoCreated = &speech.SessionCreatedPayload{Streaming: speech.StreamingTrue, SampleRate: 0}
		rt := &streamingStubRuntime{factory: func(speech.SessionConfig) *streamingStubSession { return sess }}
		h := middleware.OpenAIErrorFormat(openAITranscriptionsHandler(TranscriptionsOptions{Runtime: rt, MaxRequestBytes: 32 << 20}))
		r := post(t, model, file, textField("stream", "true"))
		r.URL.Path = openAITranscriptionsPath
		w := do(t, h, r)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "use stream=false") {
			t.Fatalf("status=%d body=%s", w.Code, w.Body)
		}
		if !sess.canceled.Load() || !sess.closed.Load() {
			t.Fatal("zero sample rate session was not canceled and closed")
		}
	})

	t.Run("text format rejected with stream=true", func(t *testing.T) {
		rt := &streamingStubRuntime{}
		h := middleware.OpenAIErrorFormat(openAITranscriptionsHandler(TranscriptionsOptions{Runtime: rt, MaxRequestBytes: 32 << 20}))
		r := post(t, model, file, textField("stream", "true"), textField(fieldResponseFormat, "text"))
		r.URL.Path = openAITranscriptionsPath
		w := do(t, h, r)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status=%d body=%s", w.Code, w.Body)
		}
	})
}

func TestOpenAITranscriptionStreamTailFrameAndBackpressure(t *testing.T) {
	// 4000 samples = 8000 bytes PCM16 -> 6400 + 1600 tail frame
	sess := newStreamingStubSession()
	var feedAttempt int
	sess.onFeed = func(call int, _ speech.AudioFrame, _ *streamingStubSession) error {
		feedAttempt++
		if call == 1 && feedAttempt == 1 {
			return speech.NewError(speech.CodeBackpressure, "queue full")
		}
		return nil
	}
	sess.onFinish = func(_ context.Context, s *streamingStubSession) (speech.Transcript, error) {
		tr := speech.Transcript{RawText: "", SelectedText: ""}
		s.events <- speech.Event{Type: speech.EventSessionCompleted, Seq: 2, Payload: tr}
		close(s.events)
		return tr, nil
	}

	rt := &streamingStubRuntime{factory: func(speech.SessionConfig) *streamingStubSession { return sess }}
	h := middleware.OpenAIErrorFormat(openAITranscriptionsHandler(TranscriptionsOptions{Runtime: rt, MaxRequestBytes: 32 << 20}))
	r := post(t, textField(fieldModel, "zipformer-streaming-zh-en"), fileField(wavBytes(t, 16000, 1, 4000), "audio/wav"), textField("stream", "true"))
	r.URL.Path = openAITranscriptionsPath
	w := do(t, h, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body)
	}
	if !strings.Contains(w.Body.String(), `"type":"transcript.text.done"`) {
		t.Fatalf("missing done event: %s", w.Body)
	}
	var totalBytes int
	for _, f := range sess.frames {
		totalBytes += len(f.Data)
	}
	if totalBytes != 8000 || len(sess.frames) < 2 {
		t.Fatalf("frames=%d totalBytes=%d, want tail frame preserved (8000 bytes)", len(sess.frames), totalBytes)
	}
}

func TestOpenAITranscriptionStreamAdmissionUnknownDoesNotRetry(t *testing.T) {
	sess := newStreamingStubSession()
	sess.onFeed = func(_ int, _ speech.AudioFrame, _ *streamingStubSession) error {
		return speech.ErrAudioAdmissionUnknown
	}
	rt := &streamingStubRuntime{factory: func(speech.SessionConfig) *streamingStubSession { return sess }}
	h := middleware.OpenAIErrorFormat(openAITranscriptionsHandler(TranscriptionsOptions{Runtime: rt, MaxRequestBytes: 32 << 20}))
	r := post(t, textField(fieldModel, "zipformer-streaming-zh-en"), fileField(wavBytes(t, 16000, 1, 100), "audio/wav"), textField("stream", "true"))
	r.URL.Path = openAITranscriptionsPath
	w := do(t, h, r)
	if w.Code < 400 {
		t.Fatalf("expected HTTP error before streaming, got status=%d body=%s", w.Code, w.Body)
	}
	if sess.feedCalls != 1 || sess.finishCalls != 0 {
		t.Fatalf("feedCalls=%d finishCalls=%d, want 1 and 0", sess.feedCalls, sess.finishCalls)
	}
	if !sess.canceled.Load() || !sess.closed.Load() {
		t.Fatal("session was not canceled and closed")
	}
}

func TestOpenAITranscriptionStreamFinishDoesNotRetryAndSanitizesMidStreamError(t *testing.T) {
	sess := newStreamingStubSession()
	sess.onFeed = func(call int, _ speech.AudioFrame, s *streamingStubSession) error {
		if call == 1 {
			s.events <- speech.Event{Type: speech.EventTranscriptFinal, Seq: 2, Payload: speech.Segment{SegmentID: 1, Text: "Hi"}}
		}
		return nil
	}
	sess.onFinish = func(_ context.Context, s *streamingStubSession) (speech.Transcript, error) {
		close(s.events)
		return speech.Transcript{}, speech.NewError(speech.CodeBackpressure, "secret /tmp/token-abc")
	}

	rt := &streamingStubRuntime{factory: func(speech.SessionConfig) *streamingStubSession { return sess }}
	h := middleware.OpenAIErrorFormat(openAITranscriptionsHandler(TranscriptionsOptions{Runtime: rt, MaxRequestBytes: 32 << 20}))
	r := post(t, textField(fieldModel, "zipformer-streaming-zh-en"), fileField(wavBytes(t, 16000, 1, 100), "audio/wav"), textField("stream", "true"))
	r.URL.Path = openAITranscriptionsPath
	w := do(t, h, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body)
	}
	if sess.finishCalls != 1 {
		t.Fatalf("finishCalls=%d, want 1 (Finish must not retry)", sess.finishCalls)
	}
	body := w.Body.String()
	if strings.Contains(body, "secret") || strings.Contains(body, "token-abc") {
		t.Fatalf("error leaked secret: %s", body)
	}
	if strings.Count(body, `"type":"error"`) != 1 || strings.Contains(body, `"transcript.text.done"`) {
		t.Fatalf("expected single error event without done: %s", body)
	}
}

func TestOpenAITranscriptionStreamCancellationReleasesSlot(t *testing.T) {
	sess := newStreamingStubSession()
	entered := make(chan struct{})
	sess.onFeed = func(_ int, _ speech.AudioFrame, _ *streamingStubSession) error {
		select {
		case <-entered:
		default:
			close(entered)
		}
		return nil
	}
	sess.onFinish = func(ctx context.Context, _ *streamingStubSession) (speech.Transcript, error) {
		<-ctx.Done()
		return speech.Transcript{}, ctx.Err()
	}

	rt := &streamingStubRuntime{factory: func(speech.SessionConfig) *streamingStubSession { return sess }}
	h := middleware.OpenAIErrorFormat(openAITranscriptionsHandler(TranscriptionsOptions{Runtime: rt, MaxRequestBytes: 32 << 20}))
	file := fileField(wavBytes(t, 16000, 1, 100), "audio/wav")
	model := textField(fieldModel, "zipformer-streaming-zh-en")

	ctx, cancel := context.WithCancel(context.Background())
	r := post(t, model, file, textField("stream", "true")).WithContext(ctx)
	r.URL.Path = openAITranscriptionsPath
	done := make(chan struct{})
	go func() {
		do(t, h, r)
		close(done)
	}()

	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("session was not reached")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("canceled stream did not exit")
	}
	if !sess.canceled.Load() || !sess.closed.Load() {
		t.Fatal("session was not canceled and closed")
	}

	// Slot must be available immediately for a subsequent non-streaming or streaming request.
	probe := post(t, model, file)
	probe.URL.Path = openAITranscriptionsPath
	w := do(t, h, probe)
	if w.Code != http.StatusOK {
		t.Fatalf("slot not released: status=%d body=%s", w.Code, w.Body)
	}
}

func TestOpenAITranscriptionStreamWorkerLostDoesNotRetry(t *testing.T) {
	sess := newStreamingStubSession()
	sess.onFeed = func(_ int, _ speech.AudioFrame, _ *streamingStubSession) error {
		return speech.NewError(speech.CodeWorkerLost, "worker crashed")
	}
	rt := &streamingStubRuntime{factory: func(speech.SessionConfig) *streamingStubSession { return sess }}
	h := middleware.OpenAIErrorFormat(openAITranscriptionsHandler(TranscriptionsOptions{Runtime: rt, MaxRequestBytes: 32 << 20}))
	r := post(t, textField(fieldModel, "zipformer-streaming-zh-en"), fileField(wavBytes(t, 16000, 1, 100), "audio/wav"), textField("stream", "true"))
	r.URL.Path = openAITranscriptionsPath
	w := do(t, h, r)
	if w.Code < 400 {
		t.Fatalf("expected HTTP error before streaming, got status=%d body=%s", w.Code, w.Body)
	}
	if sess.feedCalls != 1 || sess.finishCalls != 0 {
		t.Fatalf("feedCalls=%d finishCalls=%d, want 1 and 0", sess.feedCalls, sess.finishCalls)
	}
}

func TestOpenAITranscriptionStreamTerminalConsistencyAndErrors(t *testing.T) {
	cases := []struct {
		name      string
		emitFinal bool
		onFinish  func(context.Context, *streamingStubSession) (speech.Transcript, error)
		wantHTTP  int
	}{
		{
			name:      "missing completed event after delta",
			emitFinal: true,
			onFinish: func(_ context.Context, s *streamingStubSession) (speech.Transcript, error) {
				close(s.events)
				return speech.Transcript{RawText: "Hi"}, nil
			},
			wantHTTP: http.StatusOK,
		},
		{
			name:      "duplicate completed event after delta",
			emitFinal: true,
			onFinish: func(_ context.Context, s *streamingStubSession) (speech.Transcript, error) {
				tr := speech.Transcript{RawText: "Hi"}
				s.events <- speech.Event{Type: speech.EventSessionCompleted, Seq: 3, Payload: tr}
				s.events <- speech.Event{Type: speech.EventSessionCompleted, Seq: 4, Payload: tr}
				close(s.events)
				return tr, nil
			},
			wantHTTP: http.StatusOK,
		},
		{
			name:      "mismatched completed RawText after delta",
			emitFinal: true,
			onFinish: func(_ context.Context, s *streamingStubSession) (speech.Transcript, error) {
				s.events <- speech.Event{Type: speech.EventSessionCompleted, Seq: 3, Payload: speech.Transcript{RawText: "Different"}}
				close(s.events)
				return speech.Transcript{RawText: "Hi"}, nil
			},
			wantHTTP: http.StatusOK,
		},
		{
			name:      "mismatched finish RawText after delta",
			emitFinal: true,
			onFinish: func(_ context.Context, s *streamingStubSession) (speech.Transcript, error) {
				s.events <- speech.Event{Type: speech.EventSessionCompleted, Seq: 3, Payload: speech.Transcript{RawText: "Hi"}}
				close(s.events)
				return speech.Transcript{RawText: "Other"}, nil
			},
			wantHTTP: http.StatusOK,
		},
		{
			name:      "session canceled event after delta",
			emitFinal: true,
			onFinish: func(_ context.Context, s *streamingStubSession) (speech.Transcript, error) {
				s.events <- speech.Event{Type: speech.EventSessionCanceled, Seq: 3, Payload: speech.SessionCanceledPayload{Reason: "secret"}}
				s.events <- speech.Event{Type: speech.EventSessionCompleted, Seq: 4, Payload: speech.Transcript{RawText: "Hi"}}
				close(s.events)
				return speech.Transcript{RawText: "Hi"}, nil
			},
			wantHTTP: http.StatusOK,
		},
		{
			name:      "malformed final payload",
			emitFinal: false,
			onFinish: func(_ context.Context, s *streamingStubSession) (speech.Transcript, error) {
				s.events <- speech.Event{Type: speech.EventTranscriptFinal, Seq: 2, Payload: "bad-payload"}
				s.events <- speech.Event{Type: speech.EventSessionCompleted, Seq: 3, Payload: speech.Transcript{RawText: ""}}
				close(s.events)
				return speech.Transcript{RawText: ""}, nil
			},
			wantHTTP: http.StatusInternalServerError,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sess := newStreamingStubSession()
			if tc.emitFinal {
				sess.onFeed = func(call int, _ speech.AudioFrame, s *streamingStubSession) error {
					if call == 1 {
						s.events <- speech.Event{Type: speech.EventTranscriptFinal, Seq: 2, Payload: speech.Segment{SegmentID: 1, Text: "Hi"}}
					}
					return nil
				}
			}
			sess.onFinish = tc.onFinish
			rt := &streamingStubRuntime{factory: func(speech.SessionConfig) *streamingStubSession { return sess }}
			h := middleware.OpenAIErrorFormat(openAITranscriptionsHandler(TranscriptionsOptions{Runtime: rt, MaxRequestBytes: 32 << 20}))
			r := post(t, textField(fieldModel, "zipformer-streaming-zh-en"), fileField(wavBytes(t, 16000, 1, 100), "audio/wav"), textField("stream", "true"))
			r.URL.Path = openAITranscriptionsPath
			w := do(t, h, r)
			if w.Code != tc.wantHTTP {
				t.Fatalf("status=%d, want %d body=%s", w.Code, tc.wantHTTP, w.Body)
			}
			body := w.Body.String()
			if strings.Contains(body, `"transcript.text.done"`) {
				t.Fatalf("must not emit done on terminal error: %s", body)
			}
			if tc.wantHTTP == http.StatusOK && strings.Count(body, `"type":"error"`) != 1 {
				t.Fatalf("expected single sanitized SSE error: %s", body)
			}
		})
	}
}

func TestOpenAITranscriptionsVerboseJSONAndGranularities(t *testing.T) {
	baseTranscript := speech.Transcript{
		RawText:      "Hello world",
		SelectedText: "Hello world",
		Mode:         speech.ModeRaw,
		Purpose:      speech.PurposeGeneral,
		Segments: []speech.Segment{
			{SegmentID: 1, Revision: 1, StartSample: 0, EndSample: 16000, Text: "Hello world", Language: "en"},
		},
		Words: []speech.Word{
			{Word: "Hello", Start: 0.1, End: 0.5},
			{Word: "world", Start: 0.6, End: 1.0},
		},
		Warnings: []string{},
	}

	t.Run("verbose_json uses PCM duration and respects granularities", func(t *testing.T) {
		rt := &stubRuntime{transcript: baseTranscript}
		h := middleware.OpenAIErrorFormat(openAITranscriptionsHandler(TranscriptionsOptions{Runtime: rt, MaxRequestBytes: 32 << 20}))
		// Streaming WAV with unknown data size (0xFFFFFFFF), actual PCM is 16000 samples (1.0s)
		wav := wavBytes(t, 16000, 1, 16000)
		wav[4], wav[5], wav[6], wav[7] = 0xff, 0xff, 0xff, 0xff
		wav[40], wav[41], wav[42], wav[43] = 0xff, 0xff, 0xff, 0xff

		req := post(t,
			textField(fieldModel, speech.WordTimestampModel),
			textField(fieldResponseFormat, "verbose_json"),
			textField("timestamp_granularities[]", "word"),
			textField("timestamp_granularities[]", "segment"),
			fileField(wav, "audio/wav"),
		)
		req.URL.Path = openAITranscriptionsPath
		w := do(t, h, req)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
		}
		if !rt.request.WordTimestamps {
			t.Fatal("expected WordTimestamps=true")
		}
		var body map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if body["duration"] != 1.0 {
			t.Fatalf("duration = %v, want 1.0 from PCM", body["duration"])
		}
		if body["language"] != "en" {
			t.Fatalf("language = %v", body["language"])
		}
		if words, ok := body["words"].([]any); !ok || len(words) != 2 {
			t.Fatalf("words = %v", body["words"])
		}
		if segs, ok := body["segments"].([]any); !ok || len(segs) != 1 {
			t.Fatalf("segments = %v", body["segments"])
		}
	})

	t.Run("rejects stream=true with verbose_json or granularities", func(t *testing.T) {
		rt := &stubRuntime{transcript: baseTranscript}
		h := middleware.OpenAIErrorFormat(openAITranscriptionsHandler(TranscriptionsOptions{Runtime: rt, MaxRequestBytes: 32 << 20}))
		for _, parts := range [][]formPart{
			{textField(fieldModel, "m"), textField("stream", "true"), textField(fieldResponseFormat, "verbose_json"), fileField(wavBytes(t, 16000, 1, 1600), "audio/wav")},
			{textField(fieldModel, "m"), textField("stream", "true"), textField("timestamp_granularities[]", "word"), fileField(wavBytes(t, 16000, 1, 1600), "audio/wav")},
			{textField(fieldModel, "m"), textField(fieldResponseFormat, "voxkite_verbose"), fileField(wavBytes(t, 16000, 1, 1600), "audio/wav")},
			{textField(fieldModel, "m"), textField(fieldResponseFormat, "verbose_json"), textField("timestamp_granularities", "word"), textField("timestamp_granularities", "word"), fileField(wavBytes(t, 16000, 1, 1600), "audio/wav")},
		} {
			req := post(t, parts...)
			req.URL.Path = openAITranscriptionsPath
			w := do(t, h, req)
			if w.Code != http.StatusBadRequest {
				t.Errorf("status = %d, want 400; body = %s", w.Code, w.Body.String())
			}
		}
	})

	t.Run("word only omits segments and unknown language", func(t *testing.T) {
		tr := baseTranscript
		tr.Segments = append([]speech.Segment(nil), baseTranscript.Segments...)
		tr.Segments[0].Language = ""
		rt := &stubRuntime{transcript: tr}
		h := middleware.OpenAIErrorFormat(openAITranscriptionsHandler(TranscriptionsOptions{Runtime: rt, MaxRequestBytes: 32 << 20}))
		req := post(t,
			textField(fieldModel, speech.WordTimestampModel),
			textField(fieldResponseFormat, "verbose_json"),
			textField("timestamp_granularities", "word"),
			fileField(wavBytes(t, 16000, 1, 16000), "audio/wav"),
		)
		req.URL.Path = openAITranscriptionsPath
		w := do(t, h, req)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
		}
		var body map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if _, ok := body["segments"]; ok {
			t.Fatalf("segments should be omitted when only word is requested: %v", body["segments"])
		}
		if _, ok := body["language"]; ok {
			t.Fatalf("unknown language should be omitted: %v", body["language"])
		}
		if words, ok := body["words"].([]any); !ok || len(words) != 2 {
			t.Fatalf("words = %v", body["words"])
		}
	})

	t.Run("word request without word timings returns 422", func(t *testing.T) {
		tr := baseTranscript
		tr.Words = nil
		rt := &stubRuntime{transcript: tr}
		h := middleware.OpenAIErrorFormat(openAITranscriptionsHandler(TranscriptionsOptions{Runtime: rt, MaxRequestBytes: 32 << 20}))
		req := post(t,
			textField(fieldModel, speech.WordTimestampModel),
			textField(fieldResponseFormat, "verbose_json"),
			textField("timestamp_granularities[]", "word"),
			fileField(wavBytes(t, 16000, 1, 16000), "audio/wav"),
		)
		req.URL.Path = openAITranscriptionsPath
		w := do(t, h, req)
		if w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422; body = %s", w.Code, w.Body.String())
		}
	})
}
