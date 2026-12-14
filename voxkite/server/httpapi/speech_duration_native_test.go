//go:build native

package httpapi

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/mock"
	"github.com/ipadroid/voxkite/providers/sherpa"
	"github.com/ipadroid/voxkite/runtime/embedded"
)

func TestNativeSpeechDurationHTTP(t *testing.T) {
	if os.Getenv("VOXKITE_NATIVE_TTS_HTTP") != "1" {
		t.Skip("set VOXKITE_NATIVE_TTS_HTTP=1 to run real Kokoro HTTP acceptance")
	}
	cache := os.Getenv("VOXKITE_MODEL_CACHE")
	if cache == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			t.Fatal(err)
		}
		cache = filepath.Join(home, "Library", "Caches", "voxkite", "models")
	}
	path := filepath.Join(cache, sherpa.KokoroModelID)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("required Kokoro fixture: %v", err)
	}
	if !info.IsDir() {
		t.Fatal("Kokoro fixture is not a directory")
	}
	cfg := config.Default()
	cfg.Runtime.Mode = "embedded"
	cfg.ASR.Provider = "mock"
	cfg.ASR.Model = "mock-asr"
	cfg.ASR.Language = ""
	cfg.VAD.Provider = "mock"
	cfg.TTS.Enabled = true
	cfg.TTS.Provider = "sherpa"
	cfg.TTS.Model = sherpa.KokoroModelID
	rt, err := embedded.New(embedded.Options{Config: &cfg, ASR: mock.NewASRProvider(mock.ASROptions{Capabilities: speech.ModelCapabilities{ID: "mock-asr", Task: "asr", Streaming: speech.StreamingOffline}}), VAD: mock.NewVADProvider(mock.VADOptions{Mode: mock.VADFrameProbability}), TTS: sherpa.NewTTSProvider(sherpa.TTSOptions{}), VADModelID: "mock-vad", Resolver: embedded.StaticResolver{Specs: map[string]speech.ModelSpec{"mock-asr": {ID: "mock-asr", Version: "v1", Path: "/models/mock-asr"}, "mock-vad": {ID: "mock-vad", Version: "v1", Path: "/models/mock-vad"}, sherpa.KokoroModelID: {ID: sherpa.KokoroModelID, Version: "v1", Path: path}}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := rt.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := rt.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	for _, tc := range []struct {
		path     string
		duration time.Duration
	}{{"/low", time.Millisecond}, {"/ample", time.Minute}} {
		h := SpeechHandler(SpeechOptions{Enabled: true, Runtime: rt, MaxInputBytes: 8192, MaxChunkBytes: 512, MaxOutputDuration: tc.duration})
		mux.Handle(tc.path, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { r.URL.Path = SpeechPath; h.ServeHTTP(w, r) }))
	}
	server := httptest.NewServer(mux)
	defer server.Close()
	client := server.Client()
	client.Timeout = time.Minute
	request := func(route string) (*http.Response, []byte) {
		t.Helper()
		resp, err := client.Post(server.URL+route, "application/json", strings.NewReader(`{"input":"Hello world.","voice":"af_maple"}`))
		if err != nil {
			t.Fatal(err)
		}
		data, readErr := io.ReadAll(resp.Body)
		closeErr := resp.Body.Close()
		if readErr != nil || closeErr != nil {
			t.Fatalf("read WAV response: read=%v close=%v", readErr, closeErr)
		}
		return resp, data
	}
	checkRefs := func() {
		t.Helper()
		status, err := rt.ModelStatus(context.Background(), sherpa.KokoroModelID)
		if err != nil || status.RefCount != 0 || status.LoadedAt.IsZero() {
			t.Fatalf("model status: %+v, %v", status, err)
		}
	}
	resp, body := request("/low")
	var failure struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &failure); err != nil || resp.StatusCode != http.StatusRequestEntityTooLarge || failure.Error.Code != "RESOURCE_EXHAUSTED" || bytes.Contains(body, []byte("RIFF")) || !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") {
		t.Fatalf("low budget: status=%d type=%q body=%q json=%v", resp.StatusCode, resp.Header.Get("Content-Type"), body, err)
	}
	checkRefs()
	resp, body = request("/ample")
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "audio/wav" || resp.Header.Get("Content-Length") != strconv.Itoa(len(body)) {
		t.Fatalf("ample: status=%d type=%q length=%q actual=%d", resp.StatusCode, resp.Header.Get("Content-Type"), resp.Header.Get("Content-Length"), len(body))
	}
	if len(body) <= 44 || string(body[:4]) != "RIFF" || string(body[8:12]) != "WAVE" || string(body[12:16]) != "fmt " || string(body[36:40]) != "data" || int(binary.LittleEndian.Uint32(body[4:8])) != len(body)-8 || int(binary.LittleEndian.Uint32(body[40:44])) != len(body)-44 || binary.LittleEndian.Uint16(body[20:22]) != 1 || binary.LittleEndian.Uint16(body[22:24]) != 1 || binary.LittleEndian.Uint32(body[24:28]) != 24000 || binary.LittleEndian.Uint16(body[34:36]) != 16 || (len(body)-44)%2 != 0 || bytes.Count(body[44:], []byte{0}) == len(body)-44 {
		t.Fatal("invalid or silent PCM WAV")
	}
	checkRefs()
	if err := rt.UnloadModel(context.Background(), sherpa.KokoroModelID); err != nil {
		t.Fatalf("unload after requests: %v", err)
	}
}
