package model

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestLockFileExcludesOtherCallers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "model.lock")
	release, err := lockFile(context.Background(), path, 100*time.Millisecond)
	if err != nil {
		t.Fatalf("lockFile: %v", err)
	}
	_, err = lockFile(context.Background(), path, 50*time.Millisecond)
	if err == nil {
		t.Fatal("the second lockFile succeeded although the lock is held")
	}
	if !errors.Is(err, speech.ErrResourceExhausted) {
		t.Fatalf("error %v is not RESOURCE_EXHAUSTED", err)
	}
	release()
	release2, err := lockFile(context.Background(), path, time.Second)
	if err != nil {
		t.Fatalf("lockFile after the release: %v", err)
	}
	release2()
}

func TestLockFileReleaseIsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "model.lock")
	release, err := lockFile(context.Background(), path, time.Second)
	if err != nil {
		t.Fatalf("lockFile: %v", err)
	}
	release()
	release()
}

func TestLockFileHonoursContextCancellation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "model.lock")
	release, err := lockFile(context.Background(), path, time.Second)
	if err != nil {
		t.Fatalf("lockFile: %v", err)
	}
	defer release()
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(30 * time.Millisecond)
		cancel()
	}()
	_, err = lockFile(ctx, path, 10*time.Second)
	if err == nil {
		t.Fatal("lockFile succeeded although the context was cancelled")
	}
	if !errors.Is(err, speech.ErrCanceled) {
		t.Fatalf("error %v is not CANCELED", err)
	}
}

func TestLockFileRejectsACancelledContextUpFront(t *testing.T) {
	path := filepath.Join(t.TempDir(), "model.lock")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := lockFile(ctx, path, time.Second)
	if err == nil {
		t.Fatal("lockFile succeeded with a cancelled context")
	}
	if !errors.Is(err, speech.ErrCanceled) {
		t.Fatalf("error %v is not CANCELED", err)
	}
}

func TestLockFileIsExclusiveAcrossGoroutines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "model.lock")
	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		inside  int
		maxSeen int
	)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			release, err := lockFile(context.Background(), path, 10*time.Second)
			if err != nil {
				t.Errorf("lockFile: %v", err)
				return
			}
			mu.Lock()
			inside++
			if inside > maxSeen {
				maxSeen = inside
			}
			mu.Unlock()
			time.Sleep(5 * time.Millisecond)
			mu.Lock()
			inside--
			mu.Unlock()
			release()
		}()
	}
	wg.Wait()
	if maxSeen != 1 {
		t.Fatalf("%d goroutines held the lock at the same time", maxSeen)
	}
}

func TestLockFileCreatesTheLockFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "model.lock")
	release, err := lockFile(context.Background(), path, time.Second)
	if err != nil {
		t.Fatalf("lockFile: %v", err)
	}
	defer release()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if !info.Mode().IsRegular() {
		t.Fatal("the lock file is not a regular file")
	}
}
