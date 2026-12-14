package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/pkg/rewrite"
	"github.com/ipadroid/voxkite/pkg/speech"
)

type s06Rewriter struct {
	calls, closes int
	closeErr      error
}

func (r *s06Rewriter) Rewrite(_ context.Context, req rewrite.RewriteRequest) (rewrite.RewriteResult, error) {
	r.calls++
	return rewrite.RewriteResult{Text: req.Text}, nil
}
func (r *s06Rewriter) Close() error { r.closes++; return r.closeErr }

func TestS06ConstructionRollbackClosesRewriter(t *testing.T) {
	sentinel := errors.New("close failure")
	rw := &s06Rewriter{closeErr: sentinel}
	_, err := newServeRuntime(serveRuntimeOptions{Mode: "embedded", Environment: environmentOptions{CatalogPath: filepath.Join("..", "..", "models", "catalog.json"), CacheDir: t.TempDir(), ASRProvider: "unknown"}, cleanupFactory: func(config.TextCleanupConfig, cleanupProviderSeams) (cleanupRewriter, error) { return rw, nil }})
	if !errors.Is(err, sentinel) || rw.closes != 1 {
		t.Fatalf("error=%v closes=%d", err, rw.closes)
	}
}

func TestS06ServeInjectsAndClosesOnce(t *testing.T) {
	rw := &s06Rewriter{closeErr: errors.New("close failure")}
	r, err := newServeRuntime(serveRuntimeOptions{Mode: "embedded", Environment: environmentOptions{CatalogPath: filepath.Join("..", "..", "models", "catalog.json"), CacheDir: t.TempDir(), ASRProvider: "mock", VADProvider: "mock"}, cleanupFactory: func(config.TextCleanupConfig, cleanupProviderSeams) (cleanupRewriter, error) { return rw, nil }})
	if err != nil {
		t.Fatal(err)
	}
	if err = r.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(writeWAV(t, t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	tr, err := r.Transcribe(context.Background(), speech.TranscribeRequest{Model: mockASRModelID, Audio: f, Mode: speech.ModeSmart})
	if err != nil {
		t.Fatal(err)
	}
	if rw.calls != 1 || tr.RewrittenText == "" {
		t.Fatalf("calls=%d transcript=%+v", rw.calls, tr)
	}
	if !errors.Is(r.Close(), rw.closeErr) || !errors.Is(r.Close(), rw.closeErr) || rw.closes != 1 {
		t.Fatalf("close count=%d", rw.closes)
	}
}

func TestS06CommandRuntimeUsesOwnedRewriter(t *testing.T) {
	env, err := newEnvironment(environmentOptions{ASRProvider: "mock", VADProvider: "mock", CacheDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	rw := &s06Rewriter{}
	rt, err := newCommandRuntimeWithFactory(env, func(config.TextCleanupConfig, cleanupProviderSeams) (cleanupRewriter, error) { return rw, nil })
	if err != nil {
		t.Fatal(err)
	}
	if err = rt.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(writeWAV(t, t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	tr, err := rt.Transcribe(context.Background(), speech.TranscribeRequest{Model: mockASRModelID, Audio: f, Mode: speech.ModeSmart})
	if err != nil {
		t.Fatal(err)
	}
	if rw.calls != 1 || tr.RewrittenText == "" {
		t.Fatalf("calls=%d transcript=%+v", rw.calls, tr)
	}
	if err = rt.Close(); err != nil || rw.closes != 1 {
		t.Fatalf("close=%v count=%d", err, rw.closes)
	}
}
