package llamacpp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

type demoFakeServer struct {
	endpoint Endpoint
	mu       sync.Mutex
	acquires int
	releases int
	closes   int
	closeErr error
}

func (f *demoFakeServer) Acquire(context.Context) (Endpoint, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.acquires++
	return f.endpoint, nil
}
func (f *demoFakeServer) Release() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.releases++
	return nil
}
func (f *demoFakeServer) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closes++
	return f.closeErr
}

func newDemoTestGenerator(t *testing.T, resolve func(ctx context.Context, id string) (string, error)) (*DemoGenerator, *httptest.Server, *[]string, *[]string) {
	t.Helper()
	var models []string
	var prompts []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer key" {
			http.Error(w, "bad", http.StatusBadRequest)
			return
		}
		var req chatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if req.Stream || req.MaxTokens != DemoMaxOutputTokens || len(req.Messages) != 1 || req.Messages[0].Role != "user" {
			http.Error(w, "bad request shape", http.StatusBadRequest)
			return
		}
		models = append(models, req.Model)
		prompts = append(prompts, req.Messages[0].Content)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"answer:` + req.Model + `"},"finish_reason":"stop"}]}`))
	}))
	t.Cleanup(srv.Close)
	g, err := NewDemoGenerator(DemoOptions{
		RuntimeDir:   "/rt",
		ResolveModel: resolve,
	})
	if err != nil {
		t.Fatal(err)
	}
	fakes := map[string]*demoFakeServer{}
	g.newServer = func(o Options) (Server, error) {
		f := fakes[o.Model]
		if f == nil {
			f = &demoFakeServer{endpoint: Endpoint{BaseURL: srv.URL, APIKey: "key"}}
			fakes[o.Model] = f
		}
		return f, nil
	}
	t.Cleanup(func() { _ = g.Close() })
	return g, srv, &models, &prompts
}

func TestDemoGeneratorGenerateSwitchAndReuse(t *testing.T) {
	resolved := map[string]bool{}
	g, _, models, prompts := newDemoTestGenerator(t, func(_ context.Context, id string) (string, error) {
		if id != "model-a" && id != "model-b" {
			return "", speech.NewError(speech.CodeModelNotFound, "model not found")
		}
		resolved[id] = true
		return "/models/" + id + ".gguf", nil
	})
	ctx := context.Background()
	text, err := g.Generate(ctx, "model-a", "hello")
	if err != nil || text != "answer:model-a" {
		t.Fatalf("generate: %q %v", text, err)
	}
	if _, err := g.Generate(ctx, "model-a", "again"); err != nil {
		t.Fatal(err)
	}
	if len(*models) != 2 || len(resolved) != 1 {
		t.Fatalf("same model not reused: models=%v resolved=%v", *models, resolved)
	}
	if text, err := g.Generate(ctx, "model-b", "hello"); err != nil || text != "answer:model-b" {
		t.Fatalf("switch: %q %v", text, err)
	}
	if (*prompts)[2] != "hello" {
		t.Fatalf("prompt: %q", (*prompts)[2])
	}
	if _, err := g.Generate(ctx, "missing", "hello"); speech.CodeOf(err) != speech.CodeModelNotFound {
		t.Fatalf("missing: %v", err)
	}
	if err := g.Close(); err != nil {
		t.Fatal(err)
	}
	if err := g.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Generate(ctx, "model-a", "hello"); speech.CodeOf(err) != speech.CodeUnavailable {
		t.Fatalf("after close: %v", err)
	}
}

func TestDemoGeneratorValidation(t *testing.T) {
	g, _, _, _ := newDemoTestGenerator(t, func(_ context.Context, id string) (string, error) {
		return id, nil
	})
	ctx := context.Background()
	for _, tc := range []struct{ model, prompt string }{
		{"", "hello"},
		{"model-a", ""},
		{"model-a", "   "},
		{"model-a", strings.Repeat("x", DemoMaxPromptRunes+1)},
		{"model-a", strings.Repeat("界", DemoMaxPromptBytes)},
	} {
		if _, err := g.Generate(ctx, tc.model, tc.prompt); speech.CodeOf(err) != speech.CodeInvalidArgument {
			t.Fatalf("%q/%d: %v", tc.model, len(tc.prompt), err)
		}
	}
	if _, err := NewDemoGenerator(DemoOptions{}); !errors.Is(err, speech.ErrInvalidArgument) && speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("missing resolver: %v", err)
	}
}

func TestDemoGeneratorRefusesSwitchAfterRetirementFailure(t *testing.T) {
	g, _, _, _ := newDemoTestGenerator(t, func(_ context.Context, id string) (string, error) {
		return id, nil
	})
	ctx := context.Background()
	if _, err := g.Generate(ctx, "model-a", "hello"); err != nil {
		t.Fatal(err)
	}
	retireErr := errors.New("test retirement failure")
	current := g.server.(*demoFakeServer)
	current.closeErr = retireErr
	g.newServer = func(Options) (Server, error) {
		t.Fatal("started a second server after the first server failed to stop")
		return nil, retireErr
	}
	for _, id := range []string{"model-b", "model-a"} {
		if _, err := g.Generate(ctx, id, "hello"); speech.CodeOf(err) != speech.CodeUnavailable {
			t.Fatalf("%s: %v", id, err)
		}
	}
	if err := g.Close(); !errors.Is(err, retireErr) {
		t.Fatalf("close: %v", err)
	}
}

func TestDemoGeneratorDoesNotQueueConcurrentGeneration(t *testing.T) {
	g, _, _, _ := newDemoTestGenerator(t, func(_ context.Context, id string) (string, error) {
		t.Fatal("busy generation reached the model resolver")
		return id, nil
	})
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, err := g.Generate(context.Background(), "model-a", "hello"); speech.CodeOf(err) != speech.CodeBackpressure {
		t.Fatalf("busy generation: %v", err)
	}
}

func TestDemoGeneratorRetiresServerAfterCanceledPost(t *testing.T) {
	entered := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req chatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		if req.Messages[0].Content == "cancel" {
			close(entered)
			<-r.Context().Done()
			return
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"answer"}}]}`))
	}))
	defer srv.Close()
	first := &demoFakeServer{endpoint: Endpoint{BaseURL: srv.URL}}
	next := &demoFakeServer{endpoint: first.endpoint}
	g, err := NewDemoGenerator(DemoOptions{
		ResolveModel: func(context.Context, string) (string, error) { return "model.gguf", nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := g.Close(); err != nil {
			t.Error(err)
		}
	})
	starts := 0
	g.newServer = func(Options) (Server, error) {
		starts++
		if starts == 1 {
			return first, nil
		}
		return next, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := g.Generate(ctx, "model-a", "cancel")
		done <- err
	}()
	select {
	case <-entered:
		cancel()
	case <-ctx.Done():
		t.Fatal("request did not reach llama-server")
	}
	if err := <-done; speech.CodeOf(err) != speech.CodeCanceled {
		t.Fatalf("canceled request: %v", err)
	}
	if first.closes != 1 || first.releases != 1 {
		t.Fatalf("canceled POST returned before retiring its server: closes=%d releases=%d", first.closes, first.releases)
	}
	if answer, err := g.Generate(context.Background(), "model-a", "again"); err != nil || answer != "answer" || starts != 2 {
		t.Fatalf("generation did not recover: %q %v, starts=%d", answer, err, starts)
	}
}
