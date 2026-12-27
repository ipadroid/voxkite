package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/middleware"
)

func TestTranscriptionsVerboseJSONAndGranularities(t *testing.T) {
	baseTranscript := speech.Transcript{
		RawText:      "Hello world",
		SelectedText: "Hello world",
		Mode:         speech.ModeRaw,
		Purpose:      speech.PurposeGeneral,
		Segments: []speech.Segment{
			{SegmentID: 1, Revision: 1, StartSample: 1600, EndSample: 16000, Text: "Hello world", Language: "en"},
		},
		Words: []speech.Word{
			{Word: "Hello", Start: 0.1, End: 0.5},
			{Word: "world", Start: 0.6, End: 1.0},
		},
		Warnings: []string{},
	}

	t.Run("default verbose_json returns segments without words and omits unknown language", func(t *testing.T) {
		tr := baseTranscript
		tr.Segments = append([]speech.Segment(nil), baseTranscript.Segments...)
		tr.Segments[0].Language = ""
		tr.Words = nil
		rt := &stubRuntime{transcript: tr}
		req := post(t,
			textField(fieldModel, speech.WordTimestampModel),
			textField(fieldResponseFormat, "verbose_json"),
			fileField(wavBytes(t, 16000, 1, 16000), "audio/wav"),
		)
		w := do(t, newHandler(rt, nil), req)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
		}
		if rt.request.WordTimestamps {
			t.Fatal("expected WordTimestamps=false when only default segment granularity is used")
		}
		if rt.request.Mode != speech.ModeRaw || rt.request.Purpose != speech.PurposeGeneral {
			t.Fatalf("expected raw/general default, got %s/%s", rt.request.Mode, rt.request.Purpose)
		}
		var body map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if body["text"] != "Hello world" {
			t.Fatalf("text = %v", body["text"])
		}
		if dur, ok := body["duration"].(float64); !ok || dur != 1.0 {
			t.Fatalf("duration = %v", body["duration"])
		}
		if _, hasLang := body["language"]; hasLang {
			t.Fatalf("unknown language should be omitted, got %v", body["language"])
		}
		if _, hasWords := body["words"]; hasWords {
			t.Fatalf("words should be omitted when not requested, got %v", body["words"])
		}
		segs, ok := body["segments"].([]any)
		if !ok || len(segs) != 1 {
			t.Fatalf("segments = %v", body["segments"])
		}
		seg0 := segs[0].(map[string]any)
		if seg0["id"] != float64(1) || seg0["start"] != 0.1 || seg0["end"] != 1.0 || seg0["text"] != "Hello world" {
			t.Fatalf("segment = %v", seg0)
		}
	})

	t.Run("verbose_json with word and segment repeated keys and bracketless SDK form", func(t *testing.T) {
		for _, fieldName := range []string{"timestamp_granularities[]", "timestamp_granularities"} {
			rt := &stubRuntime{transcript: baseTranscript}
			req := post(t,
				textField(fieldModel, speech.WordTimestampModel),
				textField(fieldResponseFormat, "verbose_json"),
				textField(fieldName, "word"),
				textField(fieldName, "segment"),
				fileField(wavBytes(t, 16000, 1, 16000), "audio/wav"),
			)
			w := do(t, newHandler(rt, nil), req)
			if w.Code != http.StatusOK {
				t.Fatalf("%s: status = %d, body = %s", fieldName, w.Code, w.Body.String())
			}
			if !rt.request.WordTimestamps {
				t.Fatalf("%s: expected WordTimestamps=true", fieldName)
			}
			var body map[string]any
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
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
		}
	})

	t.Run("verbose_json with word only omits segments", func(t *testing.T) {
		rt := &stubRuntime{transcript: baseTranscript}
		req := post(t,
			textField(fieldModel, speech.WordTimestampModel),
			textField(fieldResponseFormat, "verbose_json"),
			textField("timestamp_granularities[]", "word"),
			fileField(wavBytes(t, 16000, 1, 16000), "audio/wav"),
		)
		w := do(t, newHandler(rt, nil), req)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
		}
		var body map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if _, hasSegs := body["segments"]; hasSegs {
			t.Fatalf("segments should be omitted when only word requested: %v", body["segments"])
		}
		if words, ok := body["words"].([]any); !ok || len(words) != 2 {
			t.Fatalf("words = %v", body["words"])
		}
	})

	t.Run("verbose_json silent audio returns empty selected arrays", func(t *testing.T) {
		rt := &stubRuntime{transcript: speech.Transcript{
			Mode: speech.ModeRaw, Purpose: speech.PurposeGeneral,
			Segments: []speech.Segment{}, Words: []speech.Word{}, Warnings: []string{},
		}}
		req := post(t,
			textField(fieldModel, speech.WordTimestampModel),
			textField(fieldResponseFormat, "verbose_json"),
			textField("timestamp_granularities[]", "word"),
			textField("timestamp_granularities[]", "segment"),
			fileField(wavBytes(t, 16000, 1, 16000), "audio/wav"),
		)
		w := do(t, newHandler(rt, nil), req)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
		}
		var body map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if words, ok := body["words"].([]any); !ok || len(words) != 0 {
			t.Fatalf("expected empty words array [], got %T %v", body["words"], body["words"])
		}
		if segs, ok := body["segments"].([]any); !ok || len(segs) != 0 {
			t.Fatalf("expected empty segments array [], got %T %v", body["segments"], body["segments"])
		}
	})

	t.Run("voxkite_verbose keeps old behavior by default and appends words when requested", func(t *testing.T) {
		rt := &stubRuntime{transcript: baseTranscript}
		req := post(t,
			textField(fieldModel, speech.WordTimestampModel),
			textField(fieldResponseFormat, "voxkite_verbose"),
			fileField(wavBytes(t, 16000, 1, 16000), "audio/wav"),
		)
		w := do(t, newHandler(rt, nil), req)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d", w.Code)
		}
		if rt.request.WordTimestamps {
			t.Fatal("default voxkite_verbose should not request WordTimestamps")
		}
		var body map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &body)
		if _, hasWords := body["words"]; hasWords {
			t.Fatalf("default voxkite_verbose should omit words: %v", body["words"])
		}

		reqWithWord := post(t,
			textField(fieldModel, speech.WordTimestampModel),
			textField(fieldResponseFormat, "voxkite_verbose"),
			textField("timestamp_granularities[]", "word"),
			fileField(wavBytes(t, 16000, 1, 16000), "audio/wav"),
		)
		w2 := do(t, newHandler(rt, nil), reqWithWord)
		if w2.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", w2.Code, w2.Body.String())
		}
		if !rt.request.WordTimestamps {
			t.Fatal("expected WordTimestamps=true")
		}
		var body2 map[string]any
		_ = json.Unmarshal(w2.Body.Bytes(), &body2)
		if words, ok := body2["words"].([]any); !ok || len(words) != 2 {
			t.Fatalf("expected words on voxkite_verbose, got %v", body2["words"])
		}
		segs := body2["segments"].([]any)
		seg0 := segs[0].(map[string]any)
		if seg0["start_sample"] != float64(1600) {
			t.Fatalf("voxkite_verbose segments should keep sample offsets: %v", seg0)
		}
	})

	t.Run("streaming WAV with unknown data size omits duration in verbose_json", func(t *testing.T) {
		rt := &stubRuntime{transcript: baseTranscript}
		wav := wavBytes(t, 16000, 1, 16000)
		// Set RIFF and data sizes to 0xFFFFFFFF (unknown streaming WAV length).
		wav[4], wav[5], wav[6], wav[7] = 0xff, 0xff, 0xff, 0xff
		wav[40], wav[41], wav[42], wav[43] = 0xff, 0xff, 0xff, 0xff
		req := post(t,
			textField(fieldModel, speech.WordTimestampModel),
			textField(fieldResponseFormat, "verbose_json"),
			fileField(wav, "audio/wav"),
		)
		w := do(t, newHandler(rt, nil), req)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
		}
		var body map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &body)
		if _, hasDur := body["duration"]; hasDur {
			t.Fatalf("expected duration omitted for unknown streaming WAV length, got %v", body["duration"])
		}
	})

	t.Run("invalid granularities and mode/purpose combinations return 400", func(t *testing.T) {
		badCases := [][]formPart{
			// Granularity with json or text
			{textField(fieldModel, "m"), textField("timestamp_granularities[]", "word"), fileField(wavBytes(t, 16000, 1, 1600), "audio/wav")},
			{textField(fieldModel, "m"), textField(fieldResponseFormat, "text"), textField("timestamp_granularities[]", "segment"), fileField(wavBytes(t, 16000, 1, 1600), "audio/wav")},
			// Unknown granularity
			{textField(fieldModel, "m"), textField(fieldResponseFormat, "verbose_json"), textField("timestamp_granularities[]", "char"), fileField(wavBytes(t, 16000, 1, 1600), "audio/wav")},
			// Duplicate granularity
			{textField(fieldModel, "m"), textField(fieldResponseFormat, "verbose_json"), textField("timestamp_granularities[]", "word"), textField("timestamp_granularities[]", "word"), fileField(wavBytes(t, 16000, 1, 1600), "audio/wav")},
			{textField(fieldModel, "m"), textField(fieldResponseFormat, "verbose_json"), textField("timestamp_granularities[]", "word"), textField("timestamp_granularities", "word"), fileField(wavBytes(t, 16000, 1, 1600), "audio/wav")},
			// Non-raw mode with verbose_json
			{textField(fieldModel, "m"), textField(fieldResponseFormat, "verbose_json"), textField(fieldMode, "fast"), fileField(wavBytes(t, 16000, 1, 1600), "audio/wav")},
			// Non-general purpose with verbose_json
			{textField(fieldModel, "m"), textField(fieldResponseFormat, "verbose_json"), textField(fieldMode, "raw"), textField(fieldPurpose, "assessment"), fileField(wavBytes(t, 16000, 1, 1600), "audio/wav")},
			// Non-raw mode with voxkite_verbose + word
			{textField(fieldModel, "m"), textField(fieldResponseFormat, "voxkite_verbose"), textField("timestamp_granularities[]", "word"), textField(fieldMode, "fast"), fileField(wavBytes(t, 16000, 1, 1600), "audio/wav")},
		}
		for i, parts := range badCases {
			w := do(t, newHandler(&stubRuntime{transcript: baseTranscript}, nil), post(t, parts...))
			if w.Code != http.StatusBadRequest {
				t.Errorf("case %d: status = %d, want 400; body = %s", i, w.Code, w.Body.String())
			}
		}
	})

	t.Run("runtime returning raw text without words on word request returns 422", func(t *testing.T) {
		tr := baseTranscript
		tr.Words = nil
		rt := &stubRuntime{transcript: tr}
		req := post(t,
			textField(fieldModel, speech.WordTimestampModel),
			textField(fieldResponseFormat, "verbose_json"),
			textField("timestamp_granularities[]", "word"),
			fileField(wavBytes(t, 16000, 1, 16000), "audio/wav"),
		)
		w := do(t, newHandler(rt, nil), req)
		if w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422; body = %s", w.Code, w.Body.String())
		}
	})
}

func TestAlignmentsEndpoint(t *testing.T) {
	newAlignPost := func(parts ...formPart) *http.Request {
		r := post(t, parts...)
		r.URL.Path = AlignmentsPath
		return r
	}

	t.Run("aligns English reference without passing text to runtime or logs", func(t *testing.T) {
		var logs bytes.Buffer
		oldLogger := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
		defer slog.SetDefault(oldLogger)

		rt := &stubRuntime{
			transcript: speech.Transcript{
				RawText: "hello world",
				Words: []speech.Word{
					{Word: "hello", Start: 0.2, End: 0.5},
					{Word: "world", Start: 0.6, End: 1.0},
				},
			},
		}
		h := AlignmentsHandler(TranscriptionsOptions{Runtime: rt})
		refText := "Hello, world! Missing."
		req := newAlignPost(
			textField(fieldModel, speech.WordTimestampModel),
			textField("text", refText),
			textField(fieldLanguage, "en"),
			fileField(wavBytes(t, 16000, 1, 16000), "audio/wav"),
		)
		w := do(t, h, req)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
		}
		if !rt.request.WordTimestamps || rt.request.Mode != speech.ModeRaw || rt.request.Purpose != speech.PurposeGeneral {
			t.Fatalf("unexpected runtime req: %+v", rt.request)
		}
		if strings.Contains(logs.String(), refText) {
			t.Fatalf("reference text leaked to logs: %s", logs.String())
		}
		var got speech.Alignment
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if got.Text != refText || got.RawText != "hello world" || got.MatchedWords != 2 || len(got.Words) != 3 || len(got.Sentences) != 2 {
			t.Fatalf("unexpected alignment: %+v", got)
		}
		if got.Words[2].Start != nil || got.Words[2].End != nil {
			t.Fatalf("expected unmatched word to have nil times, got %+v", got.Words[2])
		}
	})

	t.Run("accepts reference text larger than 4KiB up to 64KiB", func(t *testing.T) {
		longText := strings.Repeat("hello ", 1500) // ~9 KiB > maxFieldBytes (4 KiB)
		rt := &stubRuntime{
			transcript: speech.Transcript{
				RawText: "hello",
				Words:   []speech.Word{{Word: "hello", Start: 0.1, End: 0.4}},
			},
		}
		h := AlignmentsHandler(TranscriptionsOptions{Runtime: rt})
		req := newAlignPost(
			textField(fieldModel, speech.WordTimestampModel),
			textField("text", longText),
			fileField(wavBytes(t, 16000, 1, 1600), "audio/wav"),
		)
		w := do(t, h, req)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
		}
	})

	t.Run("validates fields strictly, file last, and reference before audio", func(t *testing.T) {
		badCases := []struct {
			name  string
			parts []formPart
		}{
			{"missing text", []formPart{textField(fieldModel, "m"), fileField(wavBytes(t, 16000, 1, 1600), "audio/wav")}},
			{"non-english text", []formPart{textField(fieldModel, "m"), textField("text", "你好世界"), fileField(wavBytes(t, 16000, 1, 1600), "audio/wav")}},
			{"unsupported language", []formPart{textField(fieldModel, "m"), textField("text", "Hello world"), textField(fieldLanguage, "zh"), fileField(wavBytes(t, 16000, 1, 1600), "audio/wav")}},
			{"disallowed mode field", []formPart{textField(fieldModel, "m"), textField("text", "Hello world"), textField(fieldMode, "raw"), fileField(wavBytes(t, 16000, 1, 1600), "audio/wav")}},
			{"disallowed purpose field", []formPart{textField(fieldModel, "m"), textField("text", "Hello world"), textField(fieldPurpose, "general"), fileField(wavBytes(t, 16000, 1, 1600), "audio/wav")}},
			{"file not last", []formPart{textField(fieldModel, "m"), fileField(wavBytes(t, 16000, 1, 1600), "audio/wav"), textField("text", "Hello world")}},
			{"text after file", []formPart{textField(fieldModel, "m"), textField("text", "Hello world"), fileField(wavBytes(t, 16000, 1, 1600), "audio/wav"), textField(fieldLanguage, "en")}},
		}
		for _, tc := range badCases {
			t.Run(tc.name, func(t *testing.T) {
				rt := &stubRuntime{}
				w := do(t, AlignmentsHandler(TranscriptionsOptions{Runtime: rt}), newAlignPost(tc.parts...))
				if w.Code != http.StatusBadRequest {
					t.Fatalf("status = %d, want 400; body = %s", w.Code, w.Body.String())
				}
				// The trailing field after the audio is detected once the
				// streamed file has been consumed, like the native endpoint.
				if tc.name != "text after file" && rt.request.Audio != nil {
					t.Fatal("runtime should not be called on invalid alignment request")
				}
			})
		}
	})

	t.Run("ServiceHandler wires /v1/audio/alignments with inference scope", func(t *testing.T) {
		rt := &stubRuntime{
			transcript: speech.Transcript{
				RawText: "hello",
				Words:   []speech.Word{{Word: "hello", Start: 0.1, End: 0.4}},
			},
		}
		svc := ServiceHandler(ServiceOptions{
			AllowedHosts: []string{"127.0.0.1", "localhost"},
			Auth: func(_ context.Context, token string) (middleware.Scopes, error) {
				if token == "inf" {
					return middleware.NewScopes(middleware.ScopeInference), nil
				}
				return middleware.NewScopes(middleware.ScopeAdmin), nil
			},
			Transcriptions: TranscriptionsOptions{Runtime: rt},
		})
		// Without inference scope -> 403
		reqNoScope := newAlignPost(
			textField(fieldModel, speech.WordTimestampModel),
			textField("text", "Hello"),
			fileField(wavBytes(t, 16000, 1, 1600), "audio/wav"),
		)
		reqNoScope.Header.Set("Authorization", "Bearer admin-only")
		reqNoScope.Host = "127.0.0.1"
		w403 := httptest.NewRecorder()
		svc.ServeHTTP(w403, reqNoScope)
		if w403.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", w403.Code)
		}

		// With inference scope -> 200
		reqOK := newAlignPost(
			textField(fieldModel, speech.WordTimestampModel),
			textField("text", "Hello"),
			fileField(wavBytes(t, 16000, 1, 1600), "audio/wav"),
		)
		reqOK.Header.Set("Authorization", "Bearer inf")
		reqOK.Host = "127.0.0.1"
		w200 := httptest.NewRecorder()
		svc.ServeHTTP(w200, reqOK)
		if w200.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body = %s", w200.Code, w200.Body.String())
		}
	})

	t.Run("Audio duration limit returns 413", func(t *testing.T) {
		rt := &stubRuntime{}
		h := AlignmentsHandler(TranscriptionsOptions{Runtime: rt, MaxAudioDuration: 50 * time.Millisecond})
		req := newAlignPost(
			textField(fieldModel, speech.WordTimestampModel),
			textField("text", "Hello"),
			fileField(wavBytes(t, 16000, 1, 3200), "audio/wav"),
		)
		w := do(t, h, req)
		if w.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("status = %d, want 413; body = %s", w.Code, w.Body.String())
		}
	})
}
