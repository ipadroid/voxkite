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

func sharedStores(t *testing.T) (*Store, *Store) {
	t.Helper()
	root := t.TempDir()
	a, err := NewStore(StoreOptions{Root: root, LockTimeout: 30 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewStore(StoreOptions{Root: root, LockTimeout: 30 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	return a, b
}

func TestSharedLockInteroperability(t *testing.T) {
	if !lockSupported {
		t.Skip("advisory locks unsupported")
	}
	a, b := sharedStores(t)
	first, err := a.LockShared(context.Background(), "model", "v1")
	if err != nil {
		t.Fatal(err)
	}
	defer first()
	second, err := b.LockShared(context.Background(), "model", "v1")
	if err != nil {
		t.Fatal(err)
	}
	defer second()
	other, err := b.Lock(context.Background(), "model", "v2")
	if err != nil {
		t.Fatal(err)
	}
	other()
	entry := Entry{ID: "model", Version: "v1"}
	if err := os.MkdirAll(a.Dir(entry.ID, entry.Version), 0700); err != nil {
		t.Fatal(err)
	}
	if err := storeWriteMarker(a.Dir(entry.ID, entry.Version), entry); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		err = b.Remove(context.Background(), entry, nil)
		if speech.CodeOf(err) != speech.CodeResourceExhausted {
			t.Fatalf("Remove with shared lock: %v", err)
		}
		if !a.Exists(entry) {
			t.Fatal("Remove deleted locked model")
		}
		if i == 0 {
			first()
			first()
		}
	}
	second()
	second()
	if err := b.Remove(context.Background(), entry, nil); err != nil {
		t.Fatal(err)
	}
	exclusive, err := a.Lock(context.Background(), "model", "v1")
	if err != nil {
		t.Fatal(err)
	}
	defer exclusive()
	_, err = b.LockShared(context.Background(), "model", "v1")
	if speech.CodeOf(err) != speech.CodeResourceExhausted {
		t.Fatalf("shared timeout: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*lockPollInterval)
	defer cancel()
	_, err = b.LockShared(ctx, "model", "v1")
	if speech.CodeOf(err) != speech.CodeDeadlineExceeded {
		t.Fatalf("shared deadline: %v", err)
	}
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = b.LockShared(canceledCtx, "model", "v1")
	if speech.CodeOf(err) != speech.CodeCanceled {
		t.Fatalf("shared cancellation: %v", err)
	}
}

func TestSharedLockInvalidSegments(t *testing.T) {
	a, _ := sharedStores(t)
	for _, pair := range [][2]string{{"", "v"}, {" ", "v"}, {"../escape", "v"}, {".", "v"}, {"a/b", "v"}, {"a\\b", "v"}, {"a\x00b", "v"}, {"id", ".."}, {"id", " "}, {"id", "a/b"}} {
		for _, lock := range []func(context.Context, string, string) (func(), error){a.Lock, a.LockShared} {
			release, err := lock(context.Background(), pair[0], pair[1])
			if release != nil {
				release()
				t.Fatal("invalid lock acquired")
			}
			if speech.CodeOf(err) != speech.CodeInvalidArgument {
				t.Fatalf("%q: %v", pair, err)
			}
		}
	}
	entries, err := os.ReadDir(a.Root())
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("invalid paths touched root: %v", entries)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(a.Root()), "escape")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("escape path: %v", err)
	}
}

func TestSharedLockUnsupported(t *testing.T) {
	if lockSupported {
		t.Skip("platform supports advisory locks")
	}
	a, _ := sharedStores(t)
	_, err := a.LockShared(context.Background(), "id", "v")
	if !errors.Is(err, speech.ErrUnsupported) {
		t.Fatalf("got %v", err)
	}
}
