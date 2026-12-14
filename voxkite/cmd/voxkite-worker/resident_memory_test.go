package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestResidentWorkerOptions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("resources: {resident_memory: {limit_bytes: 3, models: [{id: mock-asr, version: v1, model_bytes: 4}]}}"), 0600); err != nil {
		t.Fatal(err)
	}
	env, err := newEnvironment(options{Mock: true, ConfigPath: path})
	if err != nil {
		t.Fatal(err)
	}
	opts := runtimeOptionsWithMetrics(env, nil, nil)
	if opts.ResidentMemory == nil || opts.ResidentMemory.LimitBytes != 3 {
		t.Fatal("budget not passed")
	}
	got, err := opts.ResidentMemory.EstimateModel(context.Background(), speech.ModelSpec{ID: "mock-asr", Version: "v1"})
	if err != nil || got.ModelBytes != 4 {
		t.Fatalf("estimate: %+v %v", got, err)
	}
	_, err = opts.ResidentMemory.EstimateModel(context.Background(), speech.ModelSpec{ID: "mock-asr", Version: "v2"})
	if speech.CodeOf(err) != speech.CodeModelNotReady {
		t.Fatalf("version: %v", err)
	}
}
