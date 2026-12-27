package model

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// Verify currently checks ctx once before opening the version, three times
// while copying the small marker, once before scanning the tree, and once per
// directory entry. With the single-file fixture below, checks 8 and 9 are
// before the first and second 64 KiB reads of model.bin.
type storeVerifyPause struct {
	context.Context
	checks, pauseAt int
	paused, resume  chan struct{}
}

func (c *storeVerifyPause) Err() error {
	c.checks++
	if c.checks == c.pauseAt {
		close(c.paused)
		<-c.resume
	}
	return c.Context.Err()
}

func startPausedStoreVerify(t *testing.T, ctx context.Context, s *Store, e Entry, check int) (<-chan error, func()) {
	t.Helper()
	paused := &storeVerifyPause{Context: ctx, pauseAt: check, paused: make(chan struct{}), resume: make(chan struct{})}
	result := make(chan error, 1)
	finished := make(chan struct{})
	resume := sync.OnceFunc(func() { close(paused.resume) })
	t.Cleanup(func() {
		resume()
		guardWait(t, finished)
	})
	go func() {
		defer close(finished)
		result <- s.Verify(paused, e)
	}()
	guardWait(t, paused.paused)
	return result, resume
}

func TestStoreIntegrityLateRequestDoesNotSharePartialScan(t *testing.T) {
	s := storeTestNew(t)
	e, src := storeTestEntry(t, "demo", "v1", []storeTestFile{{"model.bin", strings.Repeat("x", 256<<10)}})
	ctx := context.Background()
	if err := s.Import(ctx, e, src); err != nil {
		t.Fatal(err)
	}

	first, resume := startPausedStoreVerify(t, ctx, s, e, 9)
	path := filepath.Join(s.Dir(e.ID, e.Version), "model.bin")
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := f.Close(); err != nil {
			t.Error(err)
		}
	})
	if _, err := f.WriteAt([]byte("y"), 0); err != nil {
		t.Fatal(err)
	}
	later, proceed := startPausedStoreVerify(t, ctx, s, e, 8)
	proceed()
	if err := storeVerifyResult(t, later); !errors.Is(err, speech.ErrModelNotReady) {
		t.Fatalf("request starting after edit = %v, want MODEL_NOT_READY", err)
	}
	resume()
	if err := storeVerifyResult(t, first); err != nil {
		t.Fatalf("first scan already hashed the edited byte: %v", err)
	}
	if _, err := f.WriteAt([]byte("x"), 0); err != nil {
		t.Fatal(err)
	}
	if err := s.Verify(ctx, e); err != nil {
		t.Fatalf("fresh scan after repair: %v", err)
	}
}

func TestStoreIntegrityConcurrentCancellation(t *testing.T) {
	for _, scenario := range []string{"first", "second", "both"} {
		t.Run(scenario, func(t *testing.T) {
			s := storeTestNew(t)
			e, src := storeTestEntry(t, "demo", "v1", []storeTestFile{{"model.bin", strings.Repeat("x", 256<<10)}})
			ctx := context.Background()
			if err := s.Import(ctx, e, src); err != nil {
				t.Fatal(err)
			}
			firstCtx, cancelFirst := context.WithCancel(ctx)
			defer cancelFirst()
			secondCtx, cancelSecond := context.WithCancel(ctx)
			defer cancelSecond()
			first, resumeFirst := startPausedStoreVerify(t, firstCtx, s, e, 9)
			second, resumeSecond := startPausedStoreVerify(t, secondCtx, s, e, 8)

			if scenario != "second" {
				cancelFirst()
			}
			if scenario != "first" {
				cancelSecond()
			}
			resumeFirst()
			resumeSecond()
			for _, check := range []struct {
				name   string
				result <-chan error
				cancel bool
			}{{"first", first, scenario != "second"}, {"second", second, scenario != "first"}} {
				err := storeVerifyResult(t, check.result)
				if check.cancel && !errors.Is(err, speech.ErrCanceled) || !check.cancel && err != nil {
					t.Errorf("%s Verify = %v (canceled=%t)", check.name, err, check.cancel)
				}
			}
			if err := s.Verify(ctx, e); err != nil {
				t.Fatalf("fresh scan after cancellation: %v", err)
			}
			if err := s.Remove(ctx, e, nil); err != nil {
				t.Fatalf("remove after concurrent Verify: %v", err)
			}
		})
	}
}

func storeVerifyResult(t *testing.T, result <-chan error) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
		t.Fatal("Verify did not finish")
		return nil
	}
}

func TestRepublishedArchiveAcceptsOnlyPinnedInstallation(t *testing.T) {
	old, src := storeTestEntry(t, "release", "v1", []storeTestFile{{"data", "old"}})
	current, _ := storeTestEntry(t, "release", "v1", []storeTestFile{{"data", "new"}, {"more", "file"}})
	s := storeTestNew(t)
	ctx := context.Background()
	if err := s.Import(ctx, old, src); err != nil {
		t.Fatal(err)
	}
	if err := s.Verify(ctx, current); err == nil {
		t.Fatal("unlisted marker accepted")
	}
	current.PreviousManifestSHA256 = manifestSHA256(old.Files)
	files, err := s.VerifiedFiles(ctx, current)
	if err != nil || len(files) != 1 || files[0] != old.Files[0] {
		t.Fatalf("legacy: %v %v", files, err)
	}
	if err := os.WriteFile(filepath.Join(s.Dir(old.ID, old.Version), "data"), []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.Verify(ctx, current); err == nil {
		t.Fatal("tampered legacy data accepted")
	}
	forged, _ := storeTestEntry(t, "release", "v1", []storeTestFile{{"data", "bad"}})
	if err := storeWriteMarker(s.Dir(old.ID, old.Version), forged); err != nil {
		t.Fatal(err)
	}
	if err := s.Verify(ctx, current); err == nil {
		t.Fatal("self-signed marker accepted")
	}
}
