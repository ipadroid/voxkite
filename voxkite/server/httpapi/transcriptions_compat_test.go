package httpapi

import (
	"context"
	"net/http"
	"strings"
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
