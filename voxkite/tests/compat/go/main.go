// Command openai verifies models and audio on a local native Voxkite server.
package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"time"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
)

func main() {
	if err := check(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func check(args []string) error {
	if len(args) != 4 || (args[3] != "embedded" && args[3] != "worker") {
		return errors.New("usage: openai BASE_URL TOKEN_FILE WAV_FILE embedded|worker")
	}
	base, err := url.Parse(args[0])
	if err != nil || base.Scheme != "http" || !slices.Contains([]string{"127.0.0.1", "::1", "localhost"}, base.Hostname()) {
		return errors.New("BASE_URL must be a loopback HTTP URL")
	}
	base.Path = "/openai/v1"
	data, err := os.ReadFile(args[1])
	if err != nil {
		return err
	}
	var tokens struct {
		Inference string `json:"inference"`
	}
	if err := json.Unmarshal(data, &tokens); err != nil || tokens.Inference == "" {
		return errors.New("invalid inference token file")
	}
	client := openai.NewClient(option.WithBaseURL(base.String()),
		option.WithAPIKey(tokens.Inference), option.WithMaxRetries(0), option.WithRequestTimeout(time.Minute))
	ctx := context.Background()

	const modelID = "sensevoice-int8"
	models, err := client.Models.List(ctx)
	if err != nil {
		return fmt.Errorf("list models: %w", err)
	}
	if !slices.ContainsFunc(models.Data, func(model openai.Model) bool { return model.ID == modelID }) {
		return errors.New("list did not include installed SenseVoice")
	}
	model, err := client.Models.Get(ctx, modelID)
	if err != nil {
		return fmt.Errorf("get model: %w", err)
	}
	if model.ID != modelID || model.Object != "model" || model.OwnedBy != "voxkite" {
		return errors.New("unexpected model object")
	}
	_, err = client.Models.Get(ctx, "voxkite-missing-model")
	if err := expectError(err, http.StatusNotFound, "model_not_found"); err != nil {
		return err
	}
	_, err = client.Models.List(ctx, option.WithAPIKey("invalid"))
	if err := expectError(err, http.StatusUnauthorized, "invalid_api_key"); err != nil {
		return err
	}

	wav, err := os.Open(args[2])
	if err != nil {
		return err
	}
	defer wav.Close()
	started := time.Now()
	transcript, err := client.Audio.Transcriptions.New(ctx, openai.AudioTranscriptionNewParams{
		File: openai.File(wav, "fixture.wav", "audio/wav"), Model: openai.AudioModel(model.ID),
		Language: openai.String("zh"),
	})
	if err != nil {
		return fmt.Errorf("transcribe: %w", err)
	}
	if transcript.Text != "今天天气很好。" {
		return fmt.Errorf("unexpected transcript %q", transcript.Text)
	}
	fmt.Printf("model=%s text=%q ms=%d\n", model.ID, transcript.Text, time.Since(started).Milliseconds())

	synthesis := openai.AudioSpeechNewParams{
		Model: "kokoro-int8-multi-lang-v1_1", Voice: "af_maple", Input: "The train leaves at nine.",
	}
	if err := refusedSynthesis(ctx, client, synthesis); err != nil {
		return err
	}
	synthesis.ResponseFormat = openai.AudioSpeechNewParamsResponseFormatWAV
	if args[3] == "worker" {
		return refusedSynthesis(ctx, client, synthesis)
	}
	started = time.Now()
	response, err := client.Audio.Speech.New(ctx, synthesis)
	if err != nil {
		return fmt.Errorf("synthesize: %w", err)
	}
	defer response.Body.Close()
	if response.Header.Get("Content-Type") != "audio/wav" {
		return errors.New("speech response is not WAV")
	}
	audio, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return err
	}
	if len(audio) <= 44 || string(audio[:4]) != "RIFF" || string(audio[8:12]) != "WAVE" ||
		binary.LittleEndian.Uint16(audio[22:24]) != 1 || binary.LittleEndian.Uint32(audio[24:28]) != 24000 ||
		binary.LittleEndian.Uint16(audio[34:36]) != 16 ||
		int(binary.LittleEndian.Uint32(audio[40:44])) != len(audio)-44 ||
		!slices.ContainsFunc(audio[44:], func(b byte) bool { return b != 0 }) {
		return errors.New("expected non-silent 24 kHz mono PCM16 WAV")
	}
	fmt.Printf("wav_bytes=%d ms=%d\n", len(audio), time.Since(started).Milliseconds())
	return nil
}

func refusedSynthesis(ctx context.Context, client openai.Client, params openai.AudioSpeechNewParams) error {
	response, err := client.Audio.Speech.New(ctx, params)
	if response != nil {
		response.Body.Close()
	}
	return expectError(err, http.StatusUnprocessableEntity, "unsupported_parameter")
}

func expectError(err error, status int, code string) error {
	var apiError *openai.Error
	if !errors.As(err, &apiError) || apiError.StatusCode != status || apiError.Code != code ||
		apiError.Response.Header.Get("X-Request-Id") == "" {
		return fmt.Errorf("expected HTTP %d %s, got %v", status, code, err)
	}
	fmt.Printf("status=%d code=%s\n", status, code)
	return nil
}
