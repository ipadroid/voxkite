package client

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/pkg/audio"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/httpapi"
)

func TestTranscribeWordTimestamps(t *testing.T) {
	t.Run("sends timestamp_granularities[]=word and parses words", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mr, err := r.MultipartReader()
			if err != nil {
				t.Fatal(err)
			}
			var gotGranularity string
			for {
				p, err := mr.NextPart()
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Fatal(err)
				}
				b, _ := io.ReadAll(p)
				if p.FormName() == "timestamp_granularities[]" {
					gotGranularity = string(b)
				}
			}
			if gotGranularity != "word" {
				t.Fatalf("timestamp_granularities[] = %q, want word", gotGranularity)
			}
			_, _ = io.WriteString(w, `{"raw_text":"hello","selected_text":"hello","mode":"raw","purpose":"general","segments":[{"segment_id":1,"revision":1,"start_sample":0,"end_sample":16000,"text":"hello"}],"words":[{"word":"hello","start":0.1,"end":0.5}],"warnings":[]}`)
		}))
		defer srv.Close()

		c, _ := New(Options{Endpoint: srv.URL, Token: func(context.Context) (string, error) { return "token", nil }})
		tr, err := c.Transcribe(context.Background(), speech.TranscribeRequest{
			Model:          speech.WordTimestampModel,
			WordTimestamps: true,
			Audio:          strings.NewReader("audio"),
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(tr.Words) != 1 || tr.Words[0].Word != "hello" || tr.Words[0].Start != 0.1 || tr.Words[0].End != 0.5 {
			t.Fatalf("unexpected words: %+v", tr.Words)
		}
	})

	t.Run("rejects non-raw or non-general when WordTimestamps is true", func(t *testing.T) {
		c, _ := New(Options{Endpoint: "http://127.0.0.1:1", Token: func(context.Context) (string, error) { return "token", nil }})
		for _, req := range []speech.TranscribeRequest{
			{Model: speech.WordTimestampModel, WordTimestamps: true, Mode: speech.ModeFast, Audio: strings.NewReader("a")},
			{Model: speech.WordTimestampModel, WordTimestamps: true, Mode: speech.ModeRaw, Purpose: speech.PurposeAssessment, Audio: strings.NewReader("a")},
		} {
			if _, err := c.Transcribe(context.Background(), req); speech.CodeOf(err) != speech.CodeInvalidArgument {
				t.Fatalf("got err %v, want INVALID_ARGUMENT", err)
			}
		}
	})

	t.Run("rejects old server omitting words field", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			_, _ = io.WriteString(w, `{"raw_text":"hello","selected_text":"hello","mode":"raw","purpose":"general","segments":[],"warnings":[]}`)
		}))
		defer srv.Close()
		c, _ := New(Options{Endpoint: srv.URL, Token: func(context.Context) (string, error) { return "token", nil }})
		_, err := c.Transcribe(context.Background(), speech.TranscribeRequest{
			Model:          speech.WordTimestampModel,
			WordTimestamps: true,
			Audio:          strings.NewReader("audio"),
		})
		if speech.CodeOf(err) != speech.CodeUnsupported {
			t.Fatalf("got err %v, want UNSUPPORTED", err)
		}
	})
}

func TestClientAlign(t *testing.T) {
	t.Run("roundtrips with AlignmentsHandler", func(t *testing.T) {
		var buf bytes.Buffer
		wav, err := audio.NewWAVWriter(&buf, 16000, 1)
		if err != nil {
			t.Fatal(err)
		}
		if err := wav.WritePCM16(make([]byte, 3200)); err != nil {
			t.Fatal(err)
		}
		if err := wav.Close(); err != nil {
			t.Fatal(err)
		}
		rt := &alignStubRuntime{
			tr: speech.Transcript{
				RawText: "hello world",
				Words: []speech.Word{
					{Word: "hello", Start: 0.05, End: 0.1},
					{Word: "world", Start: 0.12, End: 0.2},
				},
			},
		}
		srv := httptest.NewServer(httpapi.AlignmentsHandler(httpapi.TranscriptionsOptions{Runtime: rt}))
		defer srv.Close()

		c, _ := New(Options{Endpoint: srv.URL, Token: func(context.Context) (string, error) { return "token", nil }})
		got, err := c.Align(context.Background(), speech.TranscribeRequest{
			Model:    speech.WordTimestampModel,
			Language: "en",
			Audio:    bytes.NewReader(buf.Bytes()),
		}, "Hello, world!")
		if err != nil {
			t.Fatal(err)
		}
		if got.Text != "Hello, world!" || got.MatchedWords != 2 || got.Coverage != 1.0 {
			t.Fatalf("unexpected alignment: %+v", got)
		}
	})

	t.Run("rejects invalid mode, purpose, language, or reference locally", func(t *testing.T) {
		c, _ := New(Options{Endpoint: "http://127.0.0.1:1", Token: func(context.Context) (string, error) { return "token", nil }})
		cases := []struct {
			req  speech.TranscribeRequest
			text string
		}{
			{speech.TranscribeRequest{Model: speech.WordTimestampModel, Mode: speech.ModeFast, Audio: strings.NewReader("a")}, "Hello"},
			{speech.TranscribeRequest{Model: speech.WordTimestampModel, Purpose: speech.PurposeAssessment, Audio: strings.NewReader("a")}, "Hello"},
			{speech.TranscribeRequest{Model: speech.WordTimestampModel, Language: "zh", Audio: strings.NewReader("a")}, "Hello"},
			{speech.TranscribeRequest{Model: speech.WordTimestampModel, Audio: strings.NewReader("a")}, "你好"},
			{speech.TranscribeRequest{Model: "", Audio: strings.NewReader("a")}, "Hello"},
		}
		for i, tc := range cases {
			if _, err := c.Align(context.Background(), tc.req, tc.text); speech.CodeOf(err) != speech.CodeInvalidArgument {
				t.Errorf("case %d: got %v, want INVALID_ARGUMENT", i, err)
			}
		}
	})

	t.Run("rejects invalid alignment JSON from server", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			b, _ := json.Marshal(map[string]any{"text": "other", "raw_text": "hello"})
			_, _ = w.Write(b)
		}))
		defer srv.Close()
		c, _ := New(Options{Endpoint: srv.URL, Token: func(context.Context) (string, error) { return "token", nil }})
		_, err := c.Align(context.Background(), speech.TranscribeRequest{
			Model: speech.WordTimestampModel,
			Audio: strings.NewReader("audio"),
		}, "Hello")
		if speech.CodeOf(err) != speech.CodeInternal {
			t.Fatalf("got %v, want INTERNAL", err)
		}
	})
}

type alignStubRuntime struct {
	speech.Runtime
	tr speech.Transcript
}

func (a *alignStubRuntime) Transcribe(_ context.Context, req speech.TranscribeRequest) (speech.Transcript, error) {
	if _, err := io.Copy(io.Discard, req.Audio); err != nil {
		return speech.Transcript{}, err
	}
	return a.tr, nil
}

func cloneAlignment(t *testing.T, a speech.Alignment) speech.Alignment {
	t.Helper()
	b, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	var out speech.Alignment
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func clientAlignJSON(t *testing.T, text, body string) (speech.Alignment, error) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		_, _ = io.WriteString(w, body)
	}))
	defer srv.Close()
	c, _ := New(Options{Endpoint: srv.URL, Token: func(context.Context) (string, error) { return "token", nil }})
	return c.Align(context.Background(), speech.TranscribeRequest{
		Model: speech.WordTimestampModel, Audio: strings.NewReader("audio"),
	}, text)
}

func TestClientAlignTimelineValidation(t *testing.T) {
	text := "Hello, café! Missing."
	valid, err := speech.AlignReference(context.Background(), text, speech.Transcript{
		RawText: "hello café",
		Words: []speech.Word{
			{Word: "hello", Start: 0.1, End: 0.4},
			{Word: "café", Start: 0.5, End: 0.9},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	marshal := func(a speech.Alignment) string {
		t.Helper()
		b, err := json.Marshal(a)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	ptr := func(v float64) *float64 { return &v }

	t.Run("accepts Unicode rune spans and silent unmatched words", func(t *testing.T) {
		got, err := clientAlignJSON(t, text, marshal(valid))
		if err != nil {
			t.Fatal(err)
		}
		if got.MatchedWords != 2 || got.Words[2].Start != nil || got.Words[2].End != nil {
			t.Fatalf("alignment = %+v", got)
		}
		silent, err := speech.AlignReference(context.Background(), "Hello world", speech.Transcript{})
		if err != nil {
			t.Fatal(err)
		}
		gotSilent, err := clientAlignJSON(t, "Hello world", marshal(silent))
		if err != nil {
			t.Fatal(err)
		}
		if gotSilent.MatchedWords != 0 || gotSilent.Coverage != 0 || len(gotSilent.Words) != 2 || gotSilent.Words[0].Start != nil {
			t.Fatalf("silent alignment = %+v", gotSilent)
		}
	})

	goGo := "Go. Go."
	goGoValid, err := speech.AlignReference(context.Background(), goGo, speech.Transcript{
		RawText: "go go",
		Words: []speech.Word{
			{Word: "go", Start: 0.1, End: 0.3},
			{Word: "go", Start: 0.4, End: 0.6},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name   string
		base   speech.Alignment
		mutate func(*speech.Alignment)
	}{
		{"empty words", valid, func(a *speech.Alignment) { a.Words = []speech.AlignedWord{} }},
		{"empty sentences", valid, func(a *speech.Alignment) { a.Sentences = []speech.AlignedSentence{} }},
		{"word text does not match rune slice", valid, func(a *speech.Alignment) {
			a.Words[1].Word = "cafe"
		}},
		{"word byte offsets do not match rune slice", valid, func(a *speech.Alignment) {
			a.Words[1].StartChar = 7
			a.Words[1].EndChar = 12
		}},
		{"sentence text does not match rune slice", valid, func(a *speech.Alignment) {
			a.Sentences[0].Text = "Hello, cafe!"
		}},
		{"sentence range does not match text", valid, func(a *speech.Alignment) {
			a.Sentences[0].EndChar--
		}},
		{"overlapping word spans", goGoValid, func(a *speech.Alignment) {
			a.Words[1].StartChar = 0
			a.Words[1].EndChar = 2
			a.Words[1].Word = "go"
		}},
		{"reversed word spans", goGoValid, func(a *speech.Alignment) {
			a.Words[0].StartChar, a.Words[0].EndChar = 4, 6
			a.Words[1].StartChar, a.Words[1].EndChar = 0, 2
		}},
		{"overlapping word times", valid, func(a *speech.Alignment) {
			a.Words[1].Start = ptr(0.3)
		}},
		{"out of order word times", valid, func(a *speech.Alignment) {
			a.Words[1].Start = ptr(0.05)
			a.Words[1].End = ptr(0.09)
			a.Sentences[0].Start = ptr(0.1)
			a.Sentences[0].End = ptr(0.09)
		}},
		{"negative word time", valid, func(a *speech.Alignment) {
			a.Words[0].Start = ptr(-0.1)
		}},
		{"sentence start differs from matched word", valid, func(a *speech.Alignment) {
			a.Sentences[0].Start = ptr(0.05)
		}},
		{"sentence end differs from matched word", valid, func(a *speech.Alignment) {
			a.Sentences[0].End = ptr(0.95)
		}},
		{"sentence matched word count differs", valid, func(a *speech.Alignment) {
			a.Sentences[0].MatchedWords = 1
		}},
		{"unmatched sentence has times", valid, func(a *speech.Alignment) {
			a.Sentences[1].Start = ptr(1.0)
			a.Sentences[1].End = ptr(1.2)
		}},
		{"overlapping sentence spans", goGoValid, func(a *speech.Alignment) {
			a.Sentences[1].StartChar = 0
			a.Sentences[1].EndChar = 3
			a.Sentences[1].Text = "Go."
		}},
		{"sentence word count overflows remaining words", valid, func(a *speech.Alignment) {
			a.Sentences[1].WordCount = int(^uint(0) >> 1)
		}},
		{"sentence word count exceeds remaining words", valid, func(a *speech.Alignment) {
			a.Sentences[1].WordCount = 2
		}},
		{"sentence includes a word past its end", valid, func(a *speech.Alignment) {
			a.Sentences[0].EndChar = 5
			a.Sentences[0].Text = "Hello"
		}},
		{"sentence includes a word before its start", valid, func(a *speech.Alignment) {
			a.Sentences[0].StartChar = 7
			a.Sentences[0].Text = "café!"
		}},
		{"reversed sentence spans", goGoValid, func(a *speech.Alignment) {
			a.Sentences[0].StartChar = 4
			a.Sentences[0].EndChar = 7
			a.Sentences[0].Text = "Go."
			a.Sentences[1].StartChar = 0
			a.Sentences[1].EndChar = 3
			a.Sentences[1].Text = "Go."
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := cloneAlignment(t, tc.base)
			tc.mutate(&a)
			_, err := clientAlignJSON(t, tc.base.Text, marshal(a))
			if speech.CodeOf(err) != speech.CodeInternal {
				t.Fatalf("got err %v, want INTERNAL", err)
			}
		})
	}
}
