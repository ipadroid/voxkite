package embedded

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/mock"
)

type guardModel struct {
	*mock.ASRModel
	entered, unblock chan struct{}
}

func (m *guardModel) Close() error {
	if m.entered != nil {
		close(m.entered)
		select {
		case <-m.unblock:
		case <-time.After(5 * time.Second):
			return errors.New("close timeout")
		}
	}
	return m.ASRModel.Close()
}

func guardFixture(t *testing.T) (CatalogResolver, *model.Store, model.Entry) {
	t.Helper()
	root := t.TempDir()
	a, err := model.NewStore(model.StoreOptions{Root: root, LockTimeout: 40 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	b, err := model.NewStore(model.StoreOptions{Root: root, LockTimeout: 40 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	probe, err := a.LockShared(context.Background(), "probe", "v1")
	if errors.Is(err, speech.ErrUnsupported) {
		t.Skip("platform does not support store locks or import")
	}
	if err != nil {
		t.Fatal(err)
	}
	probe()
	data := []byte("synthetic model")
	sum := sha256.Sum256(data)
	entry := model.Entry{ID: "guard-model", Version: "v1", Provider: "test", Task: "asr", Format: "test", Quantization: "test", Files: []model.FileEntry{{RelativePath: "model.bin", Size: int64(len(data)), SHA256: hex.EncodeToString(sum[:])}}, License: "Apache-2.0", LicenseURL: "https://example.invalid/license", Redistribution: model.PermissionAllowed, CommercialUse: model.PermissionAllowed, SourceURL: "https://example.invalid/source", SourceCommit: "abc123", Verification: model.VerificationVerified, VerifiedAt: "2026-12-05T00:00:00Z", VerifiedBy: "test", Evidence: "evidence/test.md"}
	entry.Archive = &model.Archive{URL: "https://example.invalid/model", Size: int64(len(data)), SHA256: hex.EncodeToString(sum[:])}
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "model.bin"), data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := a.Import(context.Background(), entry, src); err != nil {
		t.Fatal(err)
	}
	second := entry
	second.Version = "v2"
	if err := a.Import(context.Background(), second, src); err != nil {
		t.Fatal(err)
	}
	return CatalogResolver{Catalog: &model.Catalog{Entries: []model.Entry{entry}}, Store: a}, b, entry
}
func guardRuntime(t *testing.T, resolver ModelResolver, loader model.Loader) *Runtime {
	t.Helper()
	return newTestRuntime(t, func(o *Options) { o.Resolver = resolver; o.Loader = loader })
}
func guardCode(t *testing.T, err error, code speech.Code) {
	t.Helper()
	if speech.CodeOf(err) != code {
		t.Fatalf("got %v, want %s", err, code)
	}
}
func guardWait(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out")
	}
}

func TestGuardResidentAndClose(t *testing.T) {
	resolver, other, entry := guardFixture(t)
	entered, unblock := make(chan struct{}), make(chan struct{})
	finishClose := sync.OnceFunc(func() { close(unblock) })
	defer finishClose()
	m := &guardModel{ASRModel: &mock.ASRModel{}, entered: entered, unblock: unblock}
	rt := guardRuntime(t, resolver, func(ctx context.Context, spec speech.ModelSpec) (io.Closer, error) {
		if err := other.Remove(ctx, entry, nil); speech.CodeOf(err) != speech.CodeResourceExhausted {
			return nil, fmt.Errorf("Remove during load returned %v, want RESOURCE_EXHAUSTED", err)
		}
		if !other.Exists(entry) {
			return nil, errors.New("model removed during load")
		}
		second := entry
		second.Version = "v2"
		if err := other.Remove(ctx, second, nil); err != nil {
			return nil, err
		}
		return m, nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := rt.LoadModel(ctx, entry.ID, TaskASR); err != nil {
		t.Fatal(err)
	}
	guardCode(t, other.Remove(ctx, entry, nil), speech.CodeResourceExhausted)
	done := make(chan error, 1)
	go func() { done <- rt.UnloadModel(ctx, entry.ID) }()
	guardWait(t, entered)
	guardCode(t, other.Remove(ctx, entry, nil), speech.CodeResourceExhausted)
	finishClose()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := other.Remove(ctx, entry, nil); err != nil {
		t.Fatal(err)
	}
}

func TestGuardRevalidatesAndReleases(t *testing.T) {
	for _, scenario := range []string{"tamper", "deleted", "busy", "provider"} {
		t.Run(scenario, func(t *testing.T) {
			resolver, other, entry := guardFixture(t)
			var calls atomic.Int32
			rt := guardRuntime(t, &resolver, func(context.Context, speech.ModelSpec) (io.Closer, error) {
				calls.Add(1)
				if scenario == "provider" {
					return nil, speech.NewError(speech.CodeUnavailable, "provider failure")
				}
				return &mock.ASRModel{}, nil
			})
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			spec, err := resolver.Resolve(ctx, entry.ID)
			if err != nil {
				t.Fatal(err)
			}
			spec.Options = withTask(spec.Options, TaskASR)
			var unlock func()
			switch scenario {
			case "tamper":
				if err := os.WriteFile(filepath.Join(spec.Path, "model.bin"), []byte("synthetic modeX"), 0600); err != nil {
					t.Fatal(err)
				}
			case "deleted":
				if err := other.Remove(ctx, entry, nil); err != nil {
					t.Fatal(err)
				}
			case "busy":
				unlock, err = other.Lock(ctx, entry.ID, entry.Version)
				if err != nil {
					t.Fatal(err)
				}
				defer unlock()
			}
			lease, err := rt.manager.Acquire(ctx, spec)
			if lease != nil {
				lease.Release()
			}
			switch scenario {
			case "tamper":
				guardCode(t, err, speech.CodeModelNotReady)
			case "deleted":
				guardCode(t, err, speech.CodeModelNotFound)
			case "busy":
				guardCode(t, err, speech.CodeResourceExhausted)
			case "provider":
				guardCode(t, err, speech.CodeUnavailable)
			}
			if scenario != "provider" && calls.Load() != 0 {
				t.Fatalf("provider called %d times", calls.Load())
			}
			if scenario == "busy" {
				unlock()
				lease, err = rt.manager.Acquire(ctx, spec)
				if err != nil {
					t.Fatal(err)
				}
				lease.Release()
				if err := rt.UnloadModel(ctx, entry.ID); err != nil {
					t.Fatal(err)
				}
			}
			lock, err := other.Lock(ctx, entry.ID, entry.Version)
			if err != nil {
				t.Fatal(err)
			}
			lock()
		})
	}
}

func TestGuardStaticResolver(t *testing.T) {
	var calls atomic.Int32
	rt := guardRuntime(t, testResolver(), func(context.Context, speech.ModelSpec) (io.Closer, error) { calls.Add(1); return &mock.ASRModel{}, nil })
	if err := rt.LoadModel(context.Background(), mockASRModelID, TaskASR); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatal("loader not called")
	}
}

func TestMixedResolverGuardAndStaticIsolation(t *testing.T) {
	catalog, other, entry := guardFixture(t)
	resolver := CatalogStaticResolver{Catalog: catalog, Static: StaticResolver{Specs: map[string]speech.ModelSpec{"mock-only": {ID: "mock-only", Version: "v1", Path: "mock"}}}}
	rt := guardRuntime(t, resolver, func(context.Context, speech.ModelSpec) (io.Closer, error) { return &mock.ASRModel{}, nil })
	ctx := context.Background()
	if err := rt.LoadModel(ctx, entry.ID, TaskASR); err != nil {
		t.Fatal(err)
	}
	guardCode(t, other.Remove(ctx, entry, nil), speech.CodeResourceExhausted)
	if err := rt.LoadModel(ctx, "mock-only", TaskASR); err != nil {
		t.Fatal(err)
	}
	if _, err := resolver.Resolve(ctx, "unselected-mock"); speech.CodeOf(err) != speech.CodeModelNotFound {
		t.Fatalf("unselected mock: %v", err)
	}
	if err := rt.UnloadModel(ctx, entry.ID); err != nil {
		t.Fatal(err)
	}
	if err := other.Remove(ctx, entry, nil); err != nil {
		t.Fatal(err)
	}
}

func TestLocalEmbeddingCatalogOptInStillVerifiesInstalledFiles(t *testing.T) {
	resolver, _, entry := guardFixture(t)
	ctx := context.Background()
	entry.Task = TaskEmbedding
	entry.Verification = model.VerificationBlocked
	resolver.Catalog.Entries[0] = entry
	_, err := resolver.Resolve(ctx, entry.ID)
	guardCode(t, err, speech.CodeForbidden)

	resolver.LocalEmbeddingID = entry.ID
	guardCode(t, entry.CheckDownload(model.Policy{AllowUnverified: true}), speech.CodeForbidden)
	// Even an explicit exception must not override a blocked manifest.
	_, err = resolver.Resolve(ctx, entry.ID)
	guardCode(t, err, speech.CodeForbidden)
	resolver.AllowLocalUnverified = true
	_, err = resolver.Resolve(ctx, entry.ID)
	guardCode(t, err, speech.CodeForbidden)
	entry.Verification = model.VerificationUnverified
	resolver.Catalog.Entries[0] = entry
	resolver.AllowLocalUnverified = false
	spec, err := resolver.Resolve(ctx, entry.ID)
	if err != nil {
		t.Fatal(err)
	}
	unlock, err := resolver.guardLoad(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	unlock()
	if err := os.WriteFile(filepath.Join(spec.Path, "model.bin"), []byte("tampered"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := resolver.Resolve(ctx, entry.ID); err == nil {
		t.Fatal("modified artifact was accepted")
	}
	if unlock, err := resolver.guardLoad(ctx, spec); err == nil {
		unlock()
		t.Fatal("modified artifact passed the load guard")
	}
}

func TestCatalogParakeetLocalOptInRequiresInstallation(t *testing.T) {
	catalog, err := model.Load("../../models/catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	store, err := model.NewStore(model.StoreOptions{Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	r := CatalogResolver{Catalog: catalog, Store: store}
	const id = "parakeet-tdt-0.6b-v3-int8"
	if _, err := r.Resolve(context.Background(), id); speech.CodeOf(err) != speech.CodeForbidden {
		t.Fatalf("by default: %v", err)
	}
	r.LocalParakeet = true
	if _, err := r.Resolve(context.Background(), id); speech.CodeOf(err) != speech.CodeModelNotFound {
		t.Fatalf("local opt-in without installation: %v", err)
	}
}
