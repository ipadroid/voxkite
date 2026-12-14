//go:build native

package parakeet_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/audio"
	"github.com/ipadroid/voxkite/pkg/client"
	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestLocalParakeetSDK(t *testing.T) {
	if os.Getenv("VOXKITE_PARAKEET_SDK") != "1" {
		t.Skip("set VOXKITE_PARAKEET_SDK=1 and provide a local server and WAV")
	}
	endpoint := os.Getenv("VOXKITE_PARAKEET_URL")
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" {
		t.Fatal("loopback HTTP endpoint required")
	}
	raw, err := os.ReadFile(os.Getenv("VOXKITE_PARAKEET_TOKEN_FILE"))
	if err != nil {
		t.Fatal(err)
	}
	var tokens struct {
		Inference string `json:"inference"`
	}
	if json.Unmarshal(raw, &tokens) != nil || tokens.Inference == "" {
		t.Fatal("invalid inference credentials")
	}
	c, err := client.New(client.Options{
		Endpoint: endpoint, Token: func(context.Context) (string, error) { return tokens.Inference, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	wav, err := os.ReadFile(os.Getenv("VOXKITE_PARAKEET_WAV"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	const id = "parakeet-tdt-0.6b-v3-int8"
	req := speech.TranscribeRequest{Model: id, Language: "en", Audio: bytes.NewReader(wav), Mode: speech.ModeRaw, Purpose: speech.PurposeAssessment}
	got, err := c.Transcribe(ctx, req)
	if err != nil || got.RawText == "" || got.SelectedText != got.RawText || got.RewrittenText != "" {
		t.Fatalf("SDK REST: %+v, %v", got, err)
	}
	cfg := speech.SessionConfig{Model: id, Language: "en", Mode: req.Mode, Purpose: req.Purpose, Format: speech.FormatPCM16Mono16k}
	if _, err := c.NewSession(ctx, speech.SessionConfig{Model: id, Format: cfg.Format, Streaming: speech.StreamingTrue}); !errors.Is(err, speech.ErrUnsupported) {
		t.Fatalf("Parakeet true streaming: %v", err)
	}
	session, err := c.NewSession(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := session.Close(); err != nil {
			t.Error(err)
		}
	})
	reader, err := audio.NewWAVReader(bytes.NewReader(wav), 15*time.Second)
	if err != nil || reader.Info().SampleRate != 16000 || reader.Info().Channels != 1 {
		t.Fatal("fixture must be a valid 16 kHz mono WAV")
	}
	buffer := make([]float32, 640)
	for {
		n, err := reader.ReadMono(buffer)
		if n > 0 {
			pcm, encErr := audio.Float32ToPCM16(buffer[:n], nil)
			if encErr != nil {
				t.Fatal(encErr)
			}
			if feedErr := session.Feed(ctx, speech.AudioFrame{Format: cfg.Format, Data: pcm}); feedErr != nil {
				t.Fatal(feedErr)
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	result, err := session.Finish(ctx)
	if err != nil || result.RawText != got.RawText || result.SelectedText != result.RawText || result.RewrittenText != "" {
		t.Fatalf("SDK WebSocket: %+v, %v", result, err)
	}
	t.Logf("REST and WAV-fed offline WebSocket: %q", result.RawText)
}
