package model

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestRemoveVersionLock(t *testing.T) {
	if !lockSupported {
		t.Skip("advisory file locks unsupported")
	}
	root := t.TempDir()
	a, err := NewStore(StoreOptions{Root: root, LockTimeout: 40 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewStore(StoreOptions{Root: root, LockTimeout: 40 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	entry, src := storeTestEntry(t, "demo", "v1", []storeTestFile{{"model.onnx", "model-bytes"}})
	other, otherSrc := storeTestEntry(t, "demo", "v2", []storeTestFile{{"model.onnx", "other"}})
	for _, item := range []struct {
		e   Entry
		src string
	}{{entry, src}, {other, otherSrc}} {
		if err := a.Import(context.Background(), item.e, item.src); err != nil {
			t.Fatal(err)
		}
	}
	release, err := a.Lock(context.Background(), entry.ID, entry.Version)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	assertIntact := func() {
		t.Helper()
		for _, name := range []string{storeMarkerName, "model.onnx"} {
			if _, err := os.Stat(filepath.Join(a.Dir(entry.ID, entry.Version), name)); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
		}
	}
	called := false
	err = b.Remove(context.Background(), entry, func(string, string) bool { called = true; return false })
	if !errors.Is(err, speech.ErrResourceExhausted) || called {
		t.Fatalf("contended Remove: %v, callback called=%v", err, called)
	}
	assertIntact()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	err = b.Remove(ctx, entry, nil)
	if !errors.Is(err, speech.ErrDeadlineExceeded) {
		t.Fatalf("deadline Remove: %v", err)
	}
	assertIntact()
	if err := b.Remove(context.Background(), other, nil); err != nil {
		t.Fatalf("other version: %v", err)
	}
	release()
	err = b.Remove(context.Background(), entry, func(id, version string) bool {
		if id != entry.ID || version != entry.Version {
			t.Errorf("callback arguments: %s/%s", id, version)
		}
		unlock, lockErr := a.Lock(context.Background(), id, version)
		if lockErr == nil {
			unlock()
			t.Error("callback ran without version lock")
		} else if !errors.Is(lockErr, speech.ErrResourceExhausted) {
			t.Errorf("callback lock: %v", lockErr)
		}
		return true
	})
	if !errors.Is(err, speech.ErrModelNotReady) {
		t.Fatalf("in-use Remove: %v", err)
	}
	assertIntact()
	callbackCtx, cancelCallback := context.WithCancel(context.Background())
	defer cancelCallback()
	err = b.Remove(callbackCtx, entry, func(string, string) bool {
		cancelCallback()
		return false
	})
	if !errors.Is(err, speech.ErrCanceled) {
		t.Fatalf("cancellation during activity check: %v", err)
	}
	assertIntact()
	if err := b.Remove(context.Background(), entry, nil); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if _, err := os.Stat(a.Dir(entry.ID, entry.Version)); !os.IsNotExist(err) {
		t.Fatalf("version directory after removal: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, entry.ID, entry.Version+".lock")); err != nil {
		t.Fatalf("lock file: %v", err)
	}
}
