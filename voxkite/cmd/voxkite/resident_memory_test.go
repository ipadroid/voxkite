package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/runtime/worker"
)

func residentConfigFile(t *testing.T, limit string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.yaml")
	data := "tts: {enabled: true}\nresources:\n  resident_memory:\n    limit_bytes: " + limit + "\n    models:\n      - {id: mock-tts, version: v1, model_bytes: 10, synthesis_bytes: 5}\n"
	if err := os.WriteFile(p, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestResidentSpeakAdmission(t *testing.T) {
	for _, tc := range []struct {
		limit string
		ok    bool
	}{{"1", false}, {"15", true}} {
		t.Run(tc.limit, func(t *testing.T) {
			var out, stderr bytes.Buffer
			code := runSpeak([]string{"hello", "--config", residentConfigFile(t, tc.limit), "--asr-provider", "mock", "--vad-provider", "mock", "--tts-provider", "mock"}, strings.NewReader(""), &out, &stderr)
			if tc.ok && code != 0 {
				t.Fatalf("code %d: %s", code, stderr.String())
			}
			if !tc.ok && (code == 0 || !strings.Contains(stderr.String(), string(speech.CodeResourceExhausted))) {
				t.Fatalf("code %d: %s", code, stderr.String())
			}
		})
	}
}

func TestResidentServeModes(t *testing.T) {
	path := residentConfigFile(t, "1")
	env := environmentOptions{ConfigPath: path, CatalogPath: filepath.Join("..", "..", "models", "catalog.json"), CacheDir: t.TempDir(), ASRProvider: "mock", VADProvider: "mock", TTSProvider: "mock"}
	t.Run("embedded", func(t *testing.T) {
		r, err := newServeRuntime(serveRuntimeOptions{Mode: "embedded", Environment: env})
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		if err = r.Start(context.Background()); err != nil {
			t.Fatal(err)
		}
		err = r.load(context.Background(), model.Entry{ID: mockTTSModelID, Task: "tts"})
		if speech.CodeOf(err) != speech.CodeResourceExhausted {
			t.Fatalf("load error: %v", err)
		}
	})
	t.Run("worker", func(t *testing.T) {
		s := &rejectingSpawner{spec: make(chan worker.Spec, 1)}
		r, err := newServeRuntime(serveRuntimeOptions{Mode: "worker", Environment: env, Spawner: s})
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = r.Start(ctx)
		select {
		case spec := <-s.spec:
			i := slices.Index(spec.Args, "--config")
			if i < 0 || i+1 >= len(spec.Args) {
				t.Fatalf("args %v", spec.Args)
			}
			cfg, err := config.Load(spec.Args[i+1])
			if err != nil || cfg.Resources.ResidentMemory.LimitBytes != 1 || cfg.Resources.ResidentMemory.Models[0].Version != "v1" {
				t.Fatalf("worker config: %+v %v", cfg.Resources.ResidentMemory, err)
			}
		case <-ctx.Done():
			t.Fatal("no worker spawn")
		}
	})
}
