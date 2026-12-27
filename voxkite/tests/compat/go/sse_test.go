package main

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
)

func requireEnv(t *testing.T, key string) string {
	t.Helper()
	val := strings.TrimSpace(os.Getenv(key))
	if val == "" {
		t.Fatalf("missing required environment variable: %s", key)
	}
	return val
}

func TestOpenAITranscriptionSSE(t *testing.T) {
	if strings.TrimSpace(os.Getenv("VOXKITE_SSE_URL")) == "" &&
		strings.TrimSpace(os.Getenv("VOXKITE_SSE_TOKEN_FILE")) == "" &&
		strings.TrimSpace(os.Getenv("VOXKITE_SSE_WAV")) == "" {
		t.Skip("VOXKITE_SSE_URL, VOXKITE_SSE_TOKEN_FILE, and VOXKITE_SSE_WAV are not set")
	}
	rawURL := strings.TrimRight(requireEnv(t, "VOXKITE_SSE_URL"), "/")
	base, err := url.Parse(rawURL)
	if err != nil || base.Scheme != "http" || !slices.Contains([]string{"127.0.0.1", "::1", "localhost"}, base.Hostname()) || base.Path != "" {
		t.Fatalf("VOXKITE_SSE_URL must be a loopback http://host:port URL without path")
	}
	base.Path = "/openai/v1"

	tokenData, err := os.ReadFile(requireEnv(t, "VOXKITE_SSE_TOKEN_FILE"))
	if err != nil {
		t.Fatalf("read token file: %v", err)
	}
	var tokens struct {
		Inference string `json:"inference"`
	}
	if err := json.Unmarshal(tokenData, &tokens); err != nil || tokens.Inference == "" {
		t.Fatalf("invalid inference token file")
	}

	wavPath := requireEnv(t, "VOXKITE_SSE_WAV")
	wav, err := os.Open(wavPath)
	if err != nil {
		t.Fatalf("open wav: %v", err)
	}
	defer wav.Close()

	client := openai.NewClient(
		option.WithBaseURL(base.String()),
		option.WithAPIKey(tokens.Inference),
		option.WithMaxRetries(0),
		option.WithRequestTimeout(time.Minute),
	)

	started := time.Now()
	var firstDeltaMs int64 = -1
	var deltas []string
	var doneTexts []string

	stream := client.Audio.Transcriptions.NewStreaming(context.Background(), openai.AudioTranscriptionNewParams{
		File:  openai.File(wav, filepath.Base(wavPath), "audio/wav"),
		Model: openai.AudioModel("zipformer-streaming-zh-en"),
	})
	defer stream.Close()

	for stream.Next() {
		ev := stream.Current()
		switch ev.Type {
		case "transcript.text.delta":
			delta := ev.AsTranscriptTextDelta().Delta
			if delta != "" {
				if firstDeltaMs < 0 {
					firstDeltaMs = time.Since(started).Milliseconds()
				}
				deltas = append(deltas, delta)
			}
		case "transcript.text.done":
			doneTexts = append(doneTexts, ev.AsTranscriptTextDone().Text)
		}
	}
	if err := stream.Err(); err != nil {
		t.Fatalf("stream error: %v", err)
	}
	totalMs := time.Since(started).Milliseconds()

	if len(deltas) < 2 {
		t.Fatalf("expected >= 2 non-empty deltas, got %d", len(deltas))
	}
	if len(doneTexts) != 1 {
		t.Fatalf("expected 1 done event, got %d", len(doneTexts))
	}
	if doneTexts[0] == "" {
		t.Fatal("expected non-empty done text")
	}
	if strings.Join(deltas, "") != doneTexts[0] {
		t.Fatal("assembled deltas did not equal done text")
	}

	t.Logf("sdk=go model=zipformer-streaming-zh-en deltas=%d text_len=%d first_delta_ms=%d total_ms=%d",
		len(deltas), len([]rune(doneTexts[0])), firstDeltaMs, totalMs)
}
