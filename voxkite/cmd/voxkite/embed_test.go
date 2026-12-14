package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestEmbedDispatchAndBatch(t *testing.T) {
	t.Setenv("VOXKITE_TOKEN", "test-token")
	var received speech.EmbeddingRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/base/v1/embedding/encode" || r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer test-token" {
			t.Errorf("unexpected request: %s %s auth=%q", r.Method, r.URL.Path, r.Header.Get("Authorization"))
		}
		var request speech.EmbeddingRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		received = request
		vectors := make([][]float32, len(received.Input))
		for i := range vectors {
			vectors[i] = []float32{1, 2}
		}
		if err := json.NewEncoder(w).Encode(speech.EmbeddingResponse{Model: received.Model, Version: "v1", VectorSpaceID: "space", Profile: received.Profile, Dimensions: 2, Embeddings: vectors}); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	file := filepath.Join(t.TempDir(), "input.json")
	if err := os.WriteFile(file, []byte(`[" first ","second"]`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		flags []string
		want  []string
		dim   int
	}{
		{"text", []string{"--text", " text ", "--json", "--dimensions", "2"}, []string{" text "}, 2},
		{"batch", []string{"--input-file", file, "--dimensions", "0"}, []string{" first ", "second"}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"embed", "--endpoint", server.URL + "/base", "--model", "m", "--profile", "raw-v1"}, tc.flags...)
			var out, stderr bytes.Buffer
			if code := run(args, &out, &stderr); code != exitOK {
				t.Fatalf("code=%d stderr=%s", code, stderr.String())
			}
			var response speech.EmbeddingResponse
			if err := json.Unmarshal(out.Bytes(), &response); err != nil || len(response.Embeddings) != len(tc.want) {
				t.Fatalf("output=%q err=%v", out.String(), err)
			}
			if !reflect.DeepEqual(received.Input, tc.want) || received.Dimensions != tc.dim {
				t.Fatalf("request=%+v", received)
			}
		})
	}
}

func TestEmbedErrors(t *testing.T) {
	t.Setenv("VOXKITE_TOKEN", "secret-token")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `secret-token private text`, http.StatusForbidden)
	}))
	defer server.Close()
	base := []string{"embed", "--endpoint", server.URL, "--model", "m", "--profile", "raw-v1"}
	file := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(file, []byte(`[null]`), 0600); err != nil {
		t.Fatal(err)
	}
	big := filepath.Join(t.TempDir(), "big.json")
	if err := os.WriteFile(big, []byte(strings.Repeat(" ", 128*1024+1)), 0600); err != nil {
		t.Fatal(err)
	}
	invalidUTF8 := filepath.Join(t.TempDir(), "invalid-utf8.json")
	if err := os.WriteFile(invalidUTF8, []byte("[\"\xff\"]"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		args []string
		code int
	}{
		{"forbidden", append(append([]string{}, base...), "--text", "private text"), exitFailure},
		{"missing", []string{"embed", "--text", "x"}, exitUsage},
		{"both", append(append([]string{}, base...), "--text", "x", "--input-file", file), exitUsage},
		{"null", append(append([]string{}, base...), "--input-file", file), exitUsage},
		{"large", append(append([]string{}, base...), "--input-file", big), exitUsage},
		{"dimensions", append(append([]string{}, base...), "--text", "x", "--dimensions", "-1"), exitUsage},
		{"invalid utf8", append(append([]string{}, base...), "--input-file", invalidUTF8), exitUsage},
		{"positional", append(append([]string{}, base...), "--text", "x", "extra"), exitUsage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out, stderr bytes.Buffer
			code := run(tc.args, &out, &stderr)
			if code != tc.code || out.Len() != 0 {
				t.Fatalf("code=%d stdout=%q stderr=%q", code, out.String(), stderr.String())
			}
			if strings.Contains(stderr.String(), "secret-token") || strings.Contains(stderr.String(), "private text") {
				t.Fatalf("sensitive error: %s", stderr.String())
			}
		})
	}
}

func TestEmbedCanceled(t *testing.T) {
	t.Setenv("VOXKITE_TOKEN", "test-token")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out, stderr bytes.Buffer
	code := runEmbedContext(ctx, []string{"--endpoint", "http://127.0.0.1", "--model", "m", "--profile", "raw-v1", "--text", "x"}, &out, &stderr)
	if code != exitFailure || out.Len() != 0 || !strings.Contains(fmt.Sprint(&stderr), "canceled") {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, out.String(), stderr.String())
	}
}

func TestEmbedCancelInFlight(t *testing.T) {
	t.Setenv("VOXKITE_TOKEN", "test-token")
	started := make(chan struct{})
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
	}))
	defer server.Close()
	defer close(release)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var out, stderr bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- runEmbedContext(ctx, []string{"--endpoint", server.URL, "--model", "m", "--profile", "raw-v1", "--text", "x"}, &out, &stderr)
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("request did not reach server")
	}
	cancel()
	var code int
	select {
	case code = <-done:
	case <-time.After(time.Second):
		t.Fatal("command did not return after cancellation")
	}
	if code != exitFailure || out.Len() != 0 || !strings.Contains(stderr.String(), "canceled") {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, out.String(), stderr.String())
	}
}

func TestEmbedLocalRequiresExplicitEnablement(t *testing.T) {
	file := filepath.Join(t.TempDir(), "local.yaml")
	if err := os.WriteFile(file, []byte("embedding:\n  enabled: false\n"), 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"embed", "--config", file, "--catalog", "../../models/catalog.json",
		"--model-cache", t.TempDir(), "--model", "m", "--profile", "raw-v1", "--text", "x"}
	var out, stderr bytes.Buffer
	if got := run(args, &out, &stderr); got != exitFailure || out.Len() != 0 || !strings.Contains(stderr.String(), "UNAVAILABLE") {
		t.Fatalf("code=%d stdout=%q stderr=%q", got, out.String(), stderr.String())
	}
	if got := run(append(args, "--endpoint", "http://127.0.0.1"), &out, &stderr); got != exitUsage {
		t.Fatalf("accepted conflicting command: code=%d", got)
	}
}
