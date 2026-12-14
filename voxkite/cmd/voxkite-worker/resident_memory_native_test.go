//go:build native

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/model"
)

// TestResidentMemoryNativeServe exercises logical estimates, not process RSS.
// VOXKITE_RESIDENT_NATIVE_CACHE explicitly opts in to the local model cache.
func TestResidentMemoryNativeServe(t *testing.T) {
	root := os.Getenv("VOXKITE_RESIDENT_NATIVE_CACHE")
	if root == "" {
		t.Skip("set VOXKITE_RESIDENT_NATIVE_CACHE to opt in to local native models")
	}
	catalog, err := model.Load(nativeCatalogPath(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct{ id, version string }{{nativeASRModelID, "2024-07-17"}, {nativeVADModelID, "v4"}} {
		entry, ok := catalog.Find(item.id, item.version)
		if !ok {
			t.Fatalf("catalog missing %s %s", item.id, item.version)
		}
		found := false
		for _, dir := range []string{filepath.Join(root, entry.ID+"-"+entry.Version), filepath.Join(root, entry.ID, entry.Version), filepath.Join(root, entry.ID)} {
			if info, err := os.Stat(dir); err == nil && info.IsDir() {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("configured cache missing %s %s", item.id, item.version)
		}
	}
	fixture := filepath.Join(root, nativeASRModelID+"-2024-07-17", "test_wavs", "zh.wav")
	if _, err := os.Stat(fixture); err != nil {
		fixture = filepath.Join(root, nativeASRModelID, "2024-07-17", "test_wavs", "zh.wav")
		if _, err := os.Stat(fixture); err != nil {
			t.Fatalf("configured cache missing audio fixture: %v", err)
		}
	}
	t.Setenv("VOXKITE_MODEL_CACHE", root)
	store := nativeStore(t)
	audio := nativeFixture(t, nativeEntry(t))
	parent := nativeBinary(t, "./cmd/voxkite", "voxkite", "native")
	worker := nativeBinary(t, "./cmd/voxkite-worker", "voxkite-worker", "native")
	tokenFile, token, _ := nativeCredentials(t)
	for _, mode := range []string{"embedded", "worker"} {
		for _, scenario := range []struct {
			name      string
			limit     int
			exhausted bool
		}{{"low", 1, true}, {"enough", 1000, false}} {
			t.Run(mode+"/"+scenario.name, func(t *testing.T) {
				config := fmt.Sprintf(`asr: {provider: sherpa, model: sensevoice-int8, device: cpu, threads: 1, language: auto, itn: true}
vad: {provider: silero, threads: 1}
resources:
  resident_memory:
    limit_bytes: %d
    models:
      - {id: sensevoice-int8, version: "2024-07-17", model_bytes: 100, offline_decode_bytes: 50}
      - {id: silero-vad, version: "v4", model_bytes: 100, vad_session_bytes: 50}
`, scenario.limit)
				path := filepath.Join(t.TempDir(), "config.yaml")
				if err := os.WriteFile(path, []byte(config), 0600); err != nil {
					t.Fatal(err)
				}
				port := nativeFreePort(t)
				addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
				args := []string{"serve", "--runtime", mode, "--config", path, "--catalog", nativeCatalogPath(t), "--model-cache", store, "--host", "127.0.0.1", "--port", strconv.Itoa(port), "--token-file", tokenFile}
				if mode == "worker" {
					args = append(args, "--worker-path", worker)
				}
				cmd := exec.Command(parent, args...)
				configureNativeCleanup(cmd)
				if err := cmd.Start(); err != nil {
					t.Fatal(err)
				}
				defer func() {
					// Signal the test process group before Wait releases its leader PID.
					cleanupNativeProcess(t, cmd)
					done := make(chan struct{})
					go func() {
						_ = cmd.Wait()
						close(done)
					}()
					select {
					case <-done:
					case <-time.After(10 * time.Second):
						t.Error("process did not exit after cleanup")
					}
				}()
				client := &http.Client{Timeout: time.Second}
				ready := false
				deadline := time.Now().Add(90 * time.Second)
				for time.Now().Before(deadline) {
					resp, err := client.Get("http://" + addr + "/readyz")
					if err == nil {
						resp.Body.Close()
						if resp.StatusCode == http.StatusOK {
							ready = true
							break
						}
					}
					time.Sleep(200 * time.Millisecond)
				}
				if !ready {
					t.Fatal("serve readiness timed out")
				}
				var body bytes.Buffer
				form := multipart.NewWriter(&body)
				for k, v := range map[string]string{"model": nativeASRModelID, "purpose": "assessment", "mode": "raw", "response_format": "voxkite_verbose"} {
					if err := form.WriteField(k, v); err != nil {
						t.Fatal(err)
					}
				}
				part, err := form.CreateFormFile("file", "audio.wav")
				if err != nil {
					t.Fatal(err)
				}
				if _, err := part.Write(audio); err != nil {
					t.Fatal(err)
				}
				if err := form.Close(); err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
				defer cancel()
				req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+addr+"/v1/audio/transcriptions", &body)
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Authorization", "Bearer "+token)
				req.Header.Set("Content-Type", form.FormDataContentType())
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatalf("transcription request: %v", err)
				}
				defer resp.Body.Close()
				data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
				if err != nil {
					t.Fatal(err)
				}
				if scenario.exhausted {
					var result struct {
						Error struct {
							Code string `json:"code"`
						} `json:"error"`
					}
					if err := json.Unmarshal(data, &result); err != nil || resp.StatusCode != http.StatusTooManyRequests || result.Error.Code != "RESOURCE_EXHAUSTED" {
						t.Fatalf("low limit: status=%d got RESOURCE_EXHAUSTED=%t JSON valid=%t", resp.StatusCode, result.Error.Code == "RESOURCE_EXHAUSTED", err == nil)
					}
				} else {
					var result struct {
						RawText      string `json:"raw_text"`
						SelectedText string `json:"selected_text"`
						Mode         string `json:"mode"`
						Purpose      string `json:"purpose"`
					}
					if err := json.Unmarshal(data, &result); err != nil || resp.StatusCode != http.StatusOK || strings.TrimSpace(result.RawText) == "" || result.SelectedText != result.RawText || result.Mode != "raw" || result.Purpose != "assessment" {
						t.Fatalf("sufficient limit: status=%d raw present=%t selected raw=%t assessment/raw=%t JSON valid=%t", resp.StatusCode, strings.TrimSpace(result.RawText) != "", result.SelectedText == result.RawText, result.Mode == "raw" && result.Purpose == "assessment", err == nil)
					}
				}
			})
		}
	}
}
