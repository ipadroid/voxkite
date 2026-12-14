package embedded

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/mock"
)

func TestCatalogIntegrityResidentRechecksAndRecovers(t *testing.T) {
	resolver, other, entry := guardFixture(t)
	ctx := context.Background()
	var calls atomic.Int32
	rt := guardRuntime(t, resolver, func(context.Context, speech.ModelSpec) (io.Closer, error) {
		calls.Add(1)
		return &mock.ASRModel{}, nil
	})
	load := func() error { return rt.LoadModel(ctx, entry.ID, TaskASR) }
	if err := load(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(other.Dir(entry.ID, entry.Version), "model.bin")
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	replace := func(data []byte) {
		t.Helper()
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
			t.Fatal(err)
		}
		actual, err := os.Stat(path)
		if err != nil || actual.Size() != info.Size() || !actual.ModTime().Equal(info.ModTime()) {
			t.Fatalf("size or mtime changed after replacement: %v (%v)", actual, err)
		}
	}
	tampered := append([]byte(nil), original...)
	tampered[0] ^= 1
	replace(tampered)
	guardCode(t, load(), speech.CodeModelNotReady)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	guardCode(t, load(), speech.CodeModelNotReady)
	replace(original)
	if err := load(); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatalf("resident loads = %d, want 1", calls.Load())
	}
	guardCode(t, other.Remove(ctx, entry, nil), speech.CodeResourceExhausted)

	if err := rt.UnloadModel(ctx, entry.ID); err != nil {
		t.Fatal(err)
	}
	spec, err := resolver.Resolve(ctx, entry.ID)
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(spec.Path, ".installed")
	savedMarker := filepath.Join(t.TempDir(), "marker")
	if err := os.Rename(marker, savedMarker); err != nil {
		t.Fatal(err)
	}
	guardCode(t, load(), speech.CodeModelNotFound)
	if err := os.Rename(savedMarker, marker); err != nil {
		t.Fatal(err)
	}
	// Simulate a direct edit between resolving and acquiring the shared lock.
	replace(tampered)
	release, err := resolver.guardLoad(ctx, spec)
	if release != nil {
		release()
		t.Error("failed guard returned a lock")
	}
	guardCode(t, err, speech.CodeModelNotReady)
	lock, err := other.Lock(ctx, entry.ID, entry.Version)
	if err != nil {
		t.Fatal(err)
	}
	lock()
	replace(original)
	if err := load(); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatalf("loads after unload = %d, want 2", calls.Load())
	}
}

func TestCatalogIntegrityVersionAndManifestIsolation(t *testing.T) {
	resolver, _, first := guardFixture(t)
	second := first
	second.Version = "v2"
	v2 := resolver
	v2.Catalog = &model.Catalog{Entries: []model.Entry{second}}
	changed := first
	changed.Files = append([]model.FileEntry(nil), first.Files...)
	changed.Files[0].Size++
	wrongManifest := resolver
	wrongManifest.Catalog = &model.Catalog{Entries: []model.Entry{changed}}

	ctx := context.Background()
	spec1, _, _, err := resolver.resolveIdentity(ctx, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	spec2, _, _, err := v2.resolveIdentity(ctx, first.ID)
	if err != nil || spec1.Path == spec2.Path || spec2.Version != "v2" {
		t.Fatalf("version resolution returned %+v, %v", spec2, err)
	}
	if _, err := wrongManifest.Resolve(ctx, first.ID); speech.CodeOf(err) != speech.CodeModelNotReady {
		t.Fatalf("same version with incompatible size: %v", err)
	}
	if err := os.Remove(filepath.Join(spec2.Path, "model.bin")); err != nil {
		t.Fatal(err)
	}
	if _, err := v2.Resolve(ctx, first.ID); speech.CodeOf(err) != speech.CodeModelNotReady {
		t.Fatalf("missing v2 artifact: %v", err)
	}
	if _, err := resolver.Resolve(ctx, first.ID); err != nil {
		t.Fatalf("v1 contaminated by another manifest/version's failure: %v", err)
	}
}

type integrityWaitContext struct {
	context.Context
	waiting func()
}

func (c integrityWaitContext) Done() <-chan struct{} {
	c.waiting()
	return c.Context.Done()
}

func TestCatalogIntegrityAllQueuedCallersCancel(t *testing.T) {
	resolver, other, entry := guardFixture(t)
	entered := make(chan struct{})
	var calls atomic.Int32
	rt := guardRuntime(t, resolver, func(context.Context, speech.ModelSpec) (io.Closer, error) {
		if calls.Add(1) == 1 {
			close(entered)
		}
		return &mock.ASRModel{}, nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, unblock := holdLoadTestSlot(t, rt)
	defer unblock()
	first := make(chan error, 1)
	go func() { first <- rt.LoadModel(ctx, entry.ID, TaskASR) }()
	waitLoadTestQueue(t, rt.sched, 1, entered)
	guardCode(t, other.Remove(context.Background(), entry, nil), speech.CodeResourceExhausted)
	otherCtx, cancelOther := context.WithCancel(context.Background())
	defer cancelOther()
	waiting := make(chan struct{})
	second := make(chan error, 1)
	go func() {
		_, lease, err := rt.acquireASR(integrityWaitContext{otherCtx, sync.OnceFunc(func() { close(waiting) })}, entry.ID)
		if lease != nil {
			lease.Release()
		}
		second <- err
	}()
	guardWait(t, waiting)
	cancel()
	guardCode(t, loadTestResult(t, first), speech.CodeCanceled)
	waitLoadTestQueue(t, rt.sched, 1, entered)
	cancelOther()
	guardCode(t, loadTestResult(t, second), speech.CodeCanceled)
	// Canceling the last caller does not revoke the manager-owned attempt.
	waitLoadTestQueue(t, rt.sched, 1, entered)
	if err := rt.Close(); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 0 {
		t.Fatalf("provider entered %d times while blocked", calls.Load())
	}
	if err := other.Remove(context.Background(), entry, nil); err != nil {
		t.Fatalf("installation remained locked after shutdown: %v", err)
	}
}
