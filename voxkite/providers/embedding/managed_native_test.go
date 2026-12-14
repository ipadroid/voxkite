//go:build native

package embedding

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/llmruntime"
	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestManagedRealLifecycle(t *testing.T) {
	dir, path := os.Getenv("VOXKITE_E07B_RUNTIME"), os.Getenv("VOXKITE_E07B_MODEL")
	if dir == "" && path == "" {
		t.Skip("E07B local runtime and model not configured; native acceptance skipped")
	}
	if dir == "" || path == "" {
		t.Fatal("both E07B runtime and model must be configured")
	}
	for _, p := range []string{filepath.Join(dir, llmruntime.ServerEntrypoint), path} {
		if _, err := os.Stat(p); err != nil {
			t.Fatal(err)
		}
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.New()
	_, readErr := io.Copy(h, f)
	closeErr := f.Close()
	if readErr != nil || closeErr != nil {
		t.Fatalf("hash: %v, close: %v", readErr, closeErr)
	}
	if fmt.Sprintf("%x", h.Sum(nil)) != "06507c7b42688469c4e7298b0a1e16deff06caf291cf0a5b278c308249c3e439" {
		t.Fatal("model digest does not match E07B Q8")
	}
	p, err := NewManagedProvider(ManagedOptions{RuntimeDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	var s *llmruntime.Supervisor
	p.newSupervisor = func(o llmruntime.SupervisorOptions) (managedSupervisor, error) {
		var e error
		s, e = llmruntime.NewSupervisor(o)
		return s, e
	}
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	m, err := p.Load(ctx, speech.ModelSpec{ID: ManagedModelID, Version: ManagedModelVersion, Path: path})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	})
	count, err := m.CountTokens(ctx, "A small synthetic sentence.")
	if err != nil || count <= 0 {
		t.Fatalf("count %d: %v", count, err)
	}
	vectors, err := m.Encode(ctx, []string{"A small synthetic sentence."})
	if err != nil || len(vectors) != 1 || len(vectors[0]) != 1024 {
		t.Fatalf("encode: %v", err)
	}
	u, err := url.Parse(m.(*LlamaCPP).endpoint)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	if s.Running() {
		t.Fatal("supervisor still running")
	}
	conn, err := net.DialTimeout("tcp", u.Host, time.Second)
	if err == nil {
		if closeErr := conn.Close(); closeErr != nil {
			t.Error(closeErr)
		}
		t.Fatal("server port still accepting connections")
	}
	t.Logf("count %d, dimension %d, server stopped", count, len(vectors[0]))
}
