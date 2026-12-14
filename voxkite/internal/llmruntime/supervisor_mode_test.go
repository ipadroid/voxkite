package llmruntime

import (
	"context"
	"fmt"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestSupervisorModeArgsAndConcurrentReuse(t *testing.T) {
	for _, tc := range []struct {
		name     string
		mode     InstanceMode
		modeArgs []string
	}{
		{"generation zero value", InstanceModeGeneration, []string{"--reasoning", "off"}},
		{"embedding", InstanceModeEmbedding, []string{"--embedding", "--pooling", "last", "--embd-normalize", "2"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			starter := &fakeStarter{}
			s := newTestSupervisor(t, starter, func(o *SupervisorOptions) { o.Mode = tc.mode; o.IdleUnload = time.Hour })
			const n = 16
			endpoints := make([]Endpoint, n)
			errs := make([]error, n)
			var wg sync.WaitGroup
			for i := range endpoints {
				wg.Add(1)
				go func(i int) { defer wg.Done(); endpoints[i], errs[i] = s.Acquire(context.Background()) }(i)
			}
			wg.Wait()
			for i := range endpoints {
				if errs[i] != nil {
					t.Fatalf("acquire %d: %v", i, errs[i])
				}
				if endpoints[i] != endpoints[0] || endpoints[i].APIKey == "" {
					t.Fatalf("endpoint %d differs or lacks key", i)
				}
				if err := s.Release(); err != nil {
					t.Fatal(err)
				}
			}
			if starter.count() != 1 {
				t.Fatalf("starts = %d, want 1", starter.count())
			}
			opts := s.Options()
			want := []string{"--host", opts.Host, "--port", fmt.Sprint(opts.Port), "--cors-origins", opts.CORSOrigins}
			want = append(want, tc.modeArgs...)
			want = append(want, "-c", fmt.Sprint(opts.ContextSize), "-t", fmt.Sprint(opts.Threads), "-np", fmt.Sprint(opts.Parallel), "-ngl", fmt.Sprint(opts.GPULayers), "-m", opts.ModelPath)
			spec := starter.lastSpec()
			if !reflect.DeepEqual(spec.Args, want) {
				t.Fatalf("args = %v, want %v", spec.Args, want)
			}
			foundKey := false
			for _, entry := range spec.Env {
				if entry == APIKeyEnv+"="+opts.APIKey {
					foundKey = true
				}
			}
			if !foundKey {
				t.Fatal("API key missing from environment")
			}
		})
	}
}

func TestSupervisorRejectsUnknownInstanceMode(t *testing.T) {
	starter := &fakeStarter{}
	_, err := NewSupervisor(SupervisorOptions{Mode: InstanceMode(99), InstallDir: "unused", ModelPath: "unused", Starter: starter})
	if speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("error = %v, want INVALID_ARGUMENT", err)
	}
	if starter.count() != 0 {
		t.Fatal("invalid mode started a process")
	}
}

func TestEmbeddingSupervisorStartFailure(t *testing.T) {
	starter := &fakeStarter{failWith: fmt.Errorf("start failed")}
	s := newTestSupervisor(t, starter, func(o *SupervisorOptions) { o.Mode = InstanceModeEmbedding })
	if _, err := s.Acquire(context.Background()); speech.CodeOf(err) != speech.CodeUnavailable {
		t.Fatalf("error = %v, want UNAVAILABLE", err)
	}
	if s.Running() {
		t.Fatal("failed start is running")
	}
}
