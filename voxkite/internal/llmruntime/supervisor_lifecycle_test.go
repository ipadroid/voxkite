package llmruntime

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSupervisorProcessHelper(t *testing.T) {
	switch os.Getenv("VOXKITE_PROCESS_HELPER") {
	case "exit":
		os.Exit(3)
	case "wait":
		for {
			time.Sleep(time.Hour)
		}
	}
}

func helperSpec(t *testing.T, mode, address string) ProcessSpec {
	t.Helper()
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		t.Fatal(err)
	}
	return ProcessSpec{Path: os.Args[0], Args: []string{"-test.run=^TestSupervisorProcessHelper$", "--", "--host", host, "--port", port, "-m", "test-model.gguf"}, Env: append(os.Environ(), "VOXKITE_PROCESS_HELPER="+mode, APIKeyEnv+"=test-key")}
}

func TestStarterObservesEarlyExitDuringProbe(t *testing.T) {
	entered := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { close(entered); <-r.Context().Done() }))
	defer server.Close()
	starter := execStarter{timeout: 2 * time.Second}
	start := time.Now()
	_, err := starter.Start(context.Background(), helperSpec(t, "exit", server.Listener.Addr().String()))
	if err == nil || time.Since(start) > time.Second {
		t.Fatalf("early exit: error=%v elapsed=%v", err, time.Since(start))
	}
}

func TestStarterProbeDeadlineAndOwnedProcess(t *testing.T) {
	entered := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { entered <- struct{}{}; <-r.Context().Done() }))
	defer server.Close()
	starter := execStarter{timeout: 120 * time.Millisecond, logFile: t.TempDir() + "/server.log"}
	start := time.Now()
	_, err := starter.Start(context.Background(), helperSpec(t, "wait", server.Listener.Addr().String()))
	if err == nil || time.Since(start) > time.Second {
		t.Fatalf("deadline: error=%v elapsed=%v", err, time.Since(start))
	}
	select {
	case <-entered:
	default:
		t.Fatal("probe did not start")
	}
}

func TestProcessRepeatedStopAndExit(t *testing.T) {
	server := httptest.NewServer(authModelHandler("test-model.gguf"))
	defer server.Close()
	starter := execStarter{timeout: time.Second}
	proc, err := starter.Start(context.Background(), helperSpec(t, "wait", server.Listener.Addr().String()))
	if err != nil {
		t.Fatal(err)
	}
	if err := proc.Stop(); err != nil {
		t.Fatal(err)
	}
	if err := proc.Stop(); err != nil {
		t.Fatal(err)
	}
	resp, err := server.Client().Get(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
}

func TestStarterCallerDeadlineDuringProbe(t *testing.T) {
	entered := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { entered <- struct{}{}; <-r.Context().Done() }))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	starter := execStarter{timeout: 3 * time.Second}
	_, err := starter.Start(ctx, helperSpec(t, "wait", server.Listener.Addr().String()))
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("deadline error: %v", err)
	}
	select {
	case <-entered:
	default:
		t.Fatal("probe did not start")
	}
}

func authModelHandler(model string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Header.Get("Authorization") != "Bearer test-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		fmt.Fprintf(w, `{"data":[{"id":%q}]}`, model)
	}
}

func TestStarterRejectsUnownedEndpoint(t *testing.T) {
	for _, tc := range []struct {
		name    string
		handler http.HandlerFunc
	}{
		{"health only", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }},
		{"wrong model", authModelHandler("other.gguf")},
		{"unprotected models", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"data":[{"id":"test-model.gguf"}]}`) }},
		{"redirect", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/elsewhere", http.StatusFound) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(tc.handler)
			defer server.Close()
			starter := execStarter{timeout: 180 * time.Millisecond}
			if proc, err := starter.Start(context.Background(), helperSpec(t, "wait", server.Listener.Addr().String())); err == nil {
				proc.Stop()
				t.Fatal("accepted unowned endpoint")
			}
		})
	}
}

func TestStarterNegativeProbeDoesNotDiscloseKey(t *testing.T) {
	observed := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case observed <- r.Header.Get("Authorization"):
		default:
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	starter := execStarter{timeout: 180 * time.Millisecond}
	proc, err := starter.Start(context.Background(), helperSpec(t, "wait", server.Listener.Addr().String()))
	if err == nil {
		_ = proc.Stop()
		t.Fatal("accepted unowned endpoint")
	}
	select {
	case authorization := <-observed:
		if strings.Contains(authorization, "test-key") {
			t.Fatal("negative probe disclosed the configured key")
		}
	default:
		t.Fatal("negative probe never reached the endpoint")
	}
}

func TestStarterRealModels(t *testing.T) {
	dir := os.Getenv("VOXKITE_E03_RUNTIME")
	root := os.Getenv("VOXKITE_E03_MODELS")
	if dir == "" || root == "" {
		t.Skip("E03 local runtime and models not configured")
	}
	for _, tc := range []struct {
		name string
		mode InstanceMode
	}{{"qwen35.gguf", InstanceModeGeneration}, {"qwen-embed.gguf", InstanceModeEmbedding}} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := NewSupervisor(SupervisorOptions{InstallDir: dir, ModelPath: filepath.Join(root, tc.name), Mode: tc.mode, StartupTimeout: 60 * time.Second})
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := s.Close(); err != nil {
					t.Error(err)
				}
			}()
			if _, err = s.Acquire(context.Background()); err != nil {
				t.Fatal(err)
			}
			if err = s.Release(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
