package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/audio"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/httpapi"
)

const transcriptJSON = `{"raw_text":"原文","selected_text":"edited","normalized_text":"edited","mode":"fast","purpose":"general","segments":[{"segment_id":1,"text":"原文"}],"warnings":["warning"]}`

func TestTranscribeMultipart(t *testing.T) {
	reached := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer token" || r.URL.Path != "/v1/audio/transcriptions" {
			t.Error("wrong request")
		}
		mr, err := r.MultipartReader()
		if err != nil {
			t.Error(err)
			return
		}
		for _, want := range []string{"model", "language", "mode", "purpose", "response_format", "file"} {
			p, err := mr.NextPart()
			if err != nil {
				t.Error(err)
				return
			}
			if p.FormName() != want {
				t.Errorf("part: got %s want %s", p.FormName(), want)
			}
			if want == "file" {
				if p.FileName() != "audio.wav" {
					t.Error("filename")
				}
				close(reached)
				close(release)
			}
			b, err := io.ReadAll(p)
			if err != nil {
				t.Error(err)
				return
			}
			if expected := map[string]string{"model": "m", "language": "en", "mode": "fast", "purpose": "general", "response_format": "voxkite_verbose"}[want]; want != "file" && string(b) != expected {
				t.Errorf("%s = %q", want, b)
			}
			if want == "file" && string(b) != "audio" {
				t.Errorf("audio %q", b)
			}
		}
		if _, err := mr.NextPart(); err != io.EOF {
			t.Errorf("extra part: %v", err)
		}
		_, _ = io.WriteString(w, transcriptJSON)
	}))
	defer srv.Close()
	c, _ := New(Options{Endpoint: srv.URL, Token: func(context.Context) (string, error) { return "token", nil }})
	got, err := c.Transcribe(context.Background(), speech.TranscribeRequest{Model: "m", Language: "en", Mode: speech.ModeFast, Audio: &gatedReader{release: release}})
	if err != nil {
		t.Fatal(err)
	}
	<-reached
	if got.RawText != "原文" || got.NormalizedText != "edited" || got.Segments[0].Text != "原文" || got.Warnings[0] != "warning" {
		t.Fatalf("result: %+v", got)
	}
}

type loopbackTranscribeRuntime struct{ speech.Runtime }

func (loopbackTranscribeRuntime) Transcribe(_ context.Context, req speech.TranscribeRequest) (speech.Transcript, error) {
	wav, err := audio.NewWAVReader(req.Audio, time.Second)
	if err != nil {
		return speech.Transcript{}, err
	}
	total := 0
	var samples [128]float32
	for {
		n, err := wav.Read(samples[:])
		total += n
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return speech.Transcript{}, err
		}
	}
	if total != 160 || req.Mode != speech.ModeRaw || req.Purpose != speech.PurposeGeneral {
		return speech.Transcript{}, speech.ErrInvalidArgument
	}
	return speech.Transcript{RawText: "原文", SelectedText: "原文"}, nil
}

func TestTranscribeWithServerHandler(t *testing.T) {
	var buffer bytes.Buffer
	wav, err := audio.NewWAVWriter(&buffer, 16000, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := wav.WritePCM16(make([]byte, 320)); err != nil {
		t.Fatal(err)
	}
	if err := wav.Close(); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(httpapi.TranscriptionsHandler(httpapi.TranscriptionsOptions{Runtime: loopbackTranscribeRuntime{}}))
	defer srv.Close()
	c, err := New(Options{Endpoint: srv.URL, Token: func(context.Context) (string, error) { return "token", nil }})
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.Transcribe(context.Background(), speech.TranscribeRequest{Model: "m", Audio: &buffer})
	if err != nil || got.RawText != "原文" || got.SelectedText != got.RawText || got.Segments == nil || got.Warnings == nil {
		t.Fatalf("transcript=%+v, err=%v", got, err)
	}
}

func TestTranscribeRejectsDifferentResponseMode(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		_, _ = io.WriteString(w, transcriptJSON)
	}))
	defer srv.Close()
	c, err := New(Options{Endpoint: srv.URL, Token: func(context.Context) (string, error) { return "token", nil }})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.Transcribe(context.Background(), speech.TranscribeRequest{Model: "m", Audio: strings.NewReader("audio")}); speech.CodeOf(err) != speech.CodeInternal {
		t.Fatalf("expected a response mode mismatch, got %v", err)
	}
}

type gatedReader struct {
	release <-chan struct{}
	done    bool
}

func (r *gatedReader) Read(p []byte) (int, error) {
	if r.done {
		return 0, io.EOF
	}
	<-r.release
	r.done = true
	return copy(p, "audio"), nil
}

func TestTranscribeErrors(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(503)
		_, _ = io.WriteString(w, `{"error":{"code":"UNAVAILABLE","message":"secret"}}`)
	}))
	defer srv.Close()
	c, _ := New(Options{Endpoint: srv.URL, MaxAttempts: 5, Token: func(context.Context) (string, error) { return "token", nil }})
	_, err := c.Transcribe(context.Background(), speech.TranscribeRequest{Model: "m", Audio: strings.NewReader("audio")})
	if speech.CodeOf(err) != speech.CodeUnavailable || strings.Contains(err.Error(), "secret") || calls.Load() != 1 {
		t.Fatalf("error %v calls %d", err, calls.Load())
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = c.Transcribe(ctx, speech.TranscribeRequest{Model: "m", Audio: strings.NewReader("audio")})
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestTranscribeInvalidResponses(t *testing.T) {
	for _, body := range []string{
		`{"selected_text":"","mode":"raw","purpose":"general","segments":[],"warnings":[]}`,
		`{"raw_text":"","selected_text":"","mode":"raw","purpose":"general","segments":null,"warnings":[]}`,
		`{"raw_text":"a","selected_text":"b","mode":"raw","purpose":"assessment","segments":[],"warnings":[]}`,
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			_, _ = io.WriteString(w, body)
		}))
		c, _ := New(Options{Endpoint: srv.URL, Token: func(context.Context) (string, error) { return "token", nil }})
		_, err := c.Transcribe(context.Background(), speech.TranscribeRequest{Model: "m", Purpose: speech.PurposeAssessment, Audio: strings.NewReader("audio")})
		if speech.CodeOf(err) != speech.CodeInternal {
			t.Errorf("body %s: %v", body, err)
		}
		srv.Close()
	}
}

type failingAudio struct{}

func (failingAudio) Read([]byte) (int, error) { return 0, errors.New("private reader error") }
func TestTranscribeReaderError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		_, _ = io.WriteString(w, transcriptJSON)
	}))
	defer srv.Close()
	c, _ := New(Options{Endpoint: srv.URL, Token: func(context.Context) (string, error) { return "token", nil }})
	_, err := c.Transcribe(context.Background(), speech.TranscribeRequest{Model: "m", Audio: failingAudio{}})
	if err == nil || strings.Contains(err.Error(), "private reader error") {
		t.Fatalf("error: %v", err)
	}
}

func wordTimelineJSON(rawText string, words []speech.Word) string {
	payload := map[string]any{
		"raw_text": rawText, "selected_text": rawText, "mode": "raw", "purpose": "general",
		"segments": []speech.Segment{}, "warnings": []string{},
	}
	if words != nil {
		payload["words"] = words
	}
	b, _ := json.Marshal(payload)
	return string(b)
}

func transcribeWordTimeline(t *testing.T, body string) (speech.Transcript, error) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		_, _ = io.WriteString(w, body)
	}))
	defer srv.Close()
	c, _ := New(Options{Endpoint: srv.URL, Token: func(context.Context) (string, error) { return "token", nil }})
	return c.Transcribe(context.Background(), speech.TranscribeRequest{
		Model: speech.WordTimestampModel, WordTimestamps: true, Audio: strings.NewReader("audio"),
	})
}

func TestTranscribeWordTimelineValidation(t *testing.T) {
	for _, tc := range []struct {
		name    string
		rawText string
		words   []speech.Word
	}{
		{"non-empty text with empty words", "hello", []speech.Word{}},
		{"empty word", "hello", []speech.Word{{Word: "", Start: 0, End: 0.5}}},
		{"blank word", "hello", []speech.Word{{Word: "  ", Start: 0, End: 0.5}}},
		{"negative start", "hello", []speech.Word{{Word: "hello", Start: -0.1, End: 0.5}}},
		{"zero duration", "hello", []speech.Word{{Word: "hello", Start: 0.5, End: 0.5}}},
		{"negative duration", "hello", []speech.Word{{Word: "hello", Start: 0.6, End: 0.5}}},
		{"overlapping words", "hello world", []speech.Word{
			{Word: "hello", Start: 0.1, End: 0.6},
			{Word: "world", Start: 0.5, End: 1.0},
		}},
		{"out of order words", "hello world", []speech.Word{
			{Word: "hello", Start: 0.6, End: 0.9},
			{Word: "world", Start: 0.1, End: 0.4},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := transcribeWordTimeline(t, wordTimelineJSON(tc.rawText, tc.words))
			if speech.CodeOf(err) != speech.CodeInternal {
				t.Fatalf("got err %v, want INTERNAL", err)
			}
		})
	}

	t.Run("accepts silent audio without words", func(t *testing.T) {
		got, err := transcribeWordTimeline(t, wordTimelineJSON("", []speech.Word{}))
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Words) != 0 {
			t.Fatalf("words = %+v", got.Words)
		}
	})

	t.Run("accepts ordered adjacent words and Unicode", func(t *testing.T) {
		got, err := transcribeWordTimeline(t, wordTimelineJSON("hello café", []speech.Word{
			{Word: "hello", Start: 0.1, End: 0.5},
			{Word: "café", Start: 0.5, End: 0.9},
		}))
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Words) != 2 || got.Words[1].Word != "café" {
			t.Fatalf("words = %+v", got.Words)
		}
	})
}
