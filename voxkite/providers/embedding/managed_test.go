package embedding

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/ipadroid/voxkite/internal/llmruntime"
	"github.com/ipadroid/voxkite/pkg/speech"
)

type managedFake struct {
	endpoint                         llmruntime.Endpoint
	acquireErr, releaseErr, closeErr error
	acquired, released, closed       int
}

func (f *managedFake) Acquire(context.Context) (llmruntime.Endpoint, error) {
	f.acquired++
	return f.endpoint, f.acquireErr
}
func (f *managedFake) Release() error { f.released++; return f.releaseErr }
func (f *managedFake) Close() error   { f.closed++; return f.closeErr }

func TestManagedProviderLifecycle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "model.gguf")
	if err := os.WriteFile(path, []byte("model"), 0600); err != nil {
		t.Fatal(err)
	}
	f := &managedFake{endpoint: llmruntime.Endpoint{BaseURL: "http://127.0.0.1:1234", APIKey: "key"}}
	p, err := NewManagedProvider(ManagedOptions{RuntimeDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	p.newSupervisor = func(o llmruntime.SupervisorOptions) (managedSupervisor, error) {
		if o.Mode != llmruntime.InstanceModeEmbedding || o.Threads != 1 || o.ModelPath != path {
			t.Errorf("unexpected options: %+v", o)
		}
		return f, nil
	}
	if p.Name() != "llama.cpp" {
		t.Fatal(p.Name())
	}
	m, err := p.Load(context.Background(), speech.ModelSpec{ID: ManagedModelID, Version: ManagedModelVersion, Path: path})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := m.Close(); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if f.acquired != 1 || f.released != 1 || f.closed != 1 {
		t.Fatalf("lifecycle: %+v", f)
	}
}
func TestManagedValidationAndRollback(t *testing.T) {
	path := filepath.Join(t.TempDir(), "model")
	if err := os.WriteFile(path, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, o := range []ManagedOptions{{}, {RuntimeDir: "relative"}, {RuntimeDir: t.TempDir(), Threads: -1}} {
		if _, err := NewManagedProvider(o); err == nil {
			t.Fatalf("accepted %+v", o)
		}
	}
	p, err := NewManagedProvider(ManagedOptions{RuntimeDir: t.TempDir(), Threads: 2})
	if err != nil {
		t.Fatal(err)
	}
	f := &managedFake{acquireErr: speech.NewError(speech.CodeUnavailable, "failed")}
	p.newSupervisor = func(o llmruntime.SupervisorOptions) (managedSupervisor, error) {
		if o.Threads != 2 {
			t.Error(o.Threads)
		}
		return f, nil
	}
	spec := speech.ModelSpec{ID: ManagedModelID, Version: ManagedModelVersion, Path: path}
	for _, bad := range []speech.ModelSpec{{ID: "other", Version: spec.Version, Path: path}, {ID: spec.ID, Version: "", Path: path}, {ID: spec.ID, Version: spec.Version, Path: "relative"}, {ID: spec.ID, Version: spec.Version, Path: t.TempDir()}} {
		if _, err := p.Load(context.Background(), bad); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	_, err = p.Load(context.Background(), spec)
	if !errors.Is(err, f.acquireErr) || f.closed != 1 || f.released != 0 {
		t.Fatalf("rollback %v %+v", err, f)
	}
	f = &managedFake{endpoint: llmruntime.Endpoint{BaseURL: "http://example.com"}}
	_, err = p.Load(context.Background(), spec)
	if err == nil || f.closed != 1 || f.released != 1 {
		t.Fatalf("adapter rollback %v %+v", err, f)
	}
}

func TestManagedCancellationAndCleanupErrors(t *testing.T) {
	path := filepath.Join(t.TempDir(), "model")
	if err := os.WriteFile(path, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	p, err := NewManagedProvider(ManagedOptions{RuntimeDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	spec := speech.ModelSpec{ID: ManagedModelID, Version: ManagedModelVersion, Path: path}
	f := &managedFake{acquireErr: context.Canceled, closeErr: errors.New("private path")}
	p.newSupervisor = func(llmruntime.SupervisorOptions) (managedSupervisor, error) { return f, nil }
	_, err = p.Load(context.Background(), spec)
	if !errors.Is(err, context.Canceled) || f.closed != 1 || speech.CodeOf(err) != speech.CodeCanceled {
		t.Fatalf("cancel cleanup: %v %+v", err, f)
	}
	f = &managedFake{endpoint: llmruntime.Endpoint{BaseURL: "http://127.0.0.1:1234"}, releaseErr: errors.New("release"), closeErr: errors.New("close")}
	m, err := p.Load(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Close(); speech.CodeOf(err) != speech.CodeInternal {
		t.Fatalf("close error: %v", err)
	}
	if err := m.Close(); speech.CodeOf(err) != speech.CodeInternal || f.released != 1 || f.closed != 1 {
		t.Fatalf("repeat close: %v %+v", err, f)
	}
}
