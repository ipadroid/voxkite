package llamacpp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// Bounds of the loopback demo generation. The demo is a comparison aid, not
// a public chat API: one bounded prompt, one bounded answer, one request at
// a time.
const (
	// DemoMaxPromptRunes is the largest prompt (in runes) the demo accepts.
	DemoMaxPromptRunes = 4096
	// DemoMaxPromptBytes is the largest prompt (in bytes) the demo accepts.
	DemoMaxPromptBytes = 16 << 10
	// DemoMaxOutputTokens caps the generated answer.
	DemoMaxOutputTokens = 512
	// DemoTimeout bounds one generation including server startup.
	DemoTimeout = 120 * time.Second
)

// DemoOptions configures a DemoGenerator.
type DemoOptions struct {
	// WorkerPath 选择 macOS 应用包内独立的 lifeline owner 路径。
	WorkerPath string
	// RuntimeDir is the directory that holds the llama-server binary.
	RuntimeDir string
	// Threads is the number of CPU threads of the managed server.
	Threads int
	// CtxSize is the context size of the managed server.
	CtxSize int
	// IdleUnload unloads the server after this idle time.
	IdleUnload time.Duration
	// Timeout bounds one generation including queue time. Zero means DemoTimeout.
	Timeout time.Duration
	// ResolveModel maps a catalog model id to its verified local GGUF path.
	// The caller owns catalog and store access; the generator never accepts
	// a path from a request.
	ResolveModel func(ctx context.Context, modelID string) (string, error)
	// Schedule runs one complete generation and waits for it to return.
	// If nil, the generator runs the call directly.
	Schedule func(context.Context, func(context.Context) error) error
}

// DemoGenerator serves direct text generation for the loopback web demo.
//
// One model server runs at a time: a request for another model closes the
// current server before starting the new one, so switching never accumulates
// llama-server processes. Concurrent requests are rejected while
// the generator is waiting for admission or running. The server is
// reused across requests for the same model and stopped by Close.
type DemoGenerator struct {
	opts    DemoOptions
	timeout time.Duration
	client  *http.Client

	mu        sync.Mutex
	current   string
	server    Server
	closed    bool
	retireErr error
	newServer func(Options) (Server, error)
}

// NewDemoGenerator creates a demo generator. It does not start a process.
func NewDemoGenerator(opts DemoOptions) (*DemoGenerator, error) {
	if opts.ResolveModel == nil {
		return nil, speech.NewError(speech.CodeInvalidArgument, "demo generation needs a model resolver")
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DemoTimeout
	}
	return &DemoGenerator{
		opts:      opts,
		timeout:   timeout,
		client:    &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		newServer: func(o Options) (Server, error) { return newManagedServer(o) },
	}, nil
}

// Generate runs one prompt on the selected model and returns the model's
// native answer text. The prompt travels as the user turn; no rewrite prompt
// or pipeline is involved.
func (g *DemoGenerator) Generate(ctx context.Context, modelID, prompt string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	modelID = strings.TrimSpace(modelID)
	if modelID == "" {
		return "", speech.NewError(speech.CodeInvalidArgument, "demo generation needs a model")
	}
	if !utf8.ValidString(prompt) || strings.TrimSpace(prompt) == "" {
		return "", speech.NewError(speech.CodeInvalidArgument, "demo generation needs a non-empty prompt")
	}
	if len(prompt) > DemoMaxPromptBytes || len([]rune(prompt)) > DemoMaxPromptRunes {
		return "", speech.NewError(speech.CodeInvalidArgument, "demo prompt exceeds the size limit")
	}

	if !g.mu.TryLock() {
		return "", speech.NewError(speech.CodeBackpressure, "demo generation is busy")
	}
	defer g.mu.Unlock()
	if g.closed || g.retireErr != nil {
		return "", speech.NewError(speech.CodeUnavailable, "demo generation is closed")
	}
	if err := ctx.Err(); err != nil {
		return "", speech.WrapError(speech.CodeCanceled, err, "demo generation was canceled")
	}
	genCtx, cancel := context.WithTimeout(ctx, g.timeout)
	defer cancel()
	if g.opts.Schedule == nil {
		return g.generateLocked(genCtx, modelID, prompt)
	}
	var answer string
	err := g.opts.Schedule(genCtx, func(runCtx context.Context) error {
		var err error
		answer, err = g.generateLocked(runCtx, modelID, prompt)
		return err
	})
	return answer, err
}

func (g *DemoGenerator) generateLocked(ctx context.Context, modelID, prompt string) (string, error) {
	if modelID != g.current {
		if err := g.switchLocked(ctx, modelID); err != nil {
			return "", err
		}
	}
	endpoint, err := g.server.Acquire(ctx)
	if err != nil {
		return "", speech.NewError(speech.CodeUnavailable, "demo generation server is unavailable")
	}
	answer, err := g.post(ctx, endpoint, modelID, prompt)
	releaseErr := g.server.Release()
	if err != nil && ctx.Err() != nil {
		// A canceled HTTP request can return before llama-server stops
		// decoding. Retire the process before returning the lane.
		err = errors.Join(err, g.retireLocked())
	}
	if releaseErr != nil {
		err = errors.Join(err, speech.WrapError(speech.CodeUnavailable, releaseErr, "demo generation server could not be released"))
	}
	return answer, err
}

// switchLocked closes the current server (if any) and starts the server of
// the requested model. The caller holds g.mu.
func (g *DemoGenerator) switchLocked(ctx context.Context, modelID string) error {
	// Resolve (and verify) the new model first: a failed switch keeps the
	// currently running server instead of closing it for nothing.
	path, err := g.opts.ResolveModel(ctx, modelID)
	if err != nil {
		return err
	}
	if err := g.retireLocked(); err != nil {
		return speech.NewError(speech.CodeUnavailable, "previous demo generation server did not stop")
	}
	server, err := g.newServer(Options{
		Mode:       ModeManaged,
		Model:      modelID,
		ModelPath:  path,
		RuntimeDir: g.opts.RuntimeDir,
		Threads:    g.opts.Threads,
		CtxSize:    g.opts.CtxSize,
		IdleUnload: g.opts.IdleUnload,
		WorkerPath: g.opts.WorkerPath,
	})
	if err != nil {
		return speech.NewError(speech.CodeUnavailable, "demo generation server is unavailable")
	}
	g.server = server
	g.current = modelID
	return nil
}

// retireLocked stops the current server before another can be started.
func (g *DemoGenerator) retireLocked() error {
	if g.server == nil {
		return nil
	}
	if err := g.server.Close(); err != nil {
		g.retireErr = err
		return err
	}
	g.server = nil
	g.current = ""
	return nil
}

func (g *DemoGenerator) post(ctx context.Context, endpoint Endpoint, modelID, prompt string) (string, error) {
	body, err := json.Marshal(chatRequest{
		Model:       modelID,
		Messages:    []chatMessage{{Role: "user", Content: prompt}},
		Temperature: 0,
		MaxTokens:   DemoMaxOutputTokens,
		Stream:      false,
	})
	if err != nil {
		return "", speech.NewError(speech.CodeInternal, "demo generation request cannot be encoded")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(endpoint.BaseURL, "/")+"/v1/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", speech.NewError(speech.CodeInternal, "demo generation request cannot be built")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if endpoint.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+endpoint.APIKey)
	}
	resp, err := g.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			code := speech.CodeCanceled
			if ctx.Err() == context.DeadlineExceeded {
				code = speech.CodeDeadlineExceeded
			}
			return "", speech.WrapError(code, ctx.Err(), "demo generation was canceled")
		}
		return "", speech.NewError(speech.CodeUnavailable, "demo generation server cannot be reached")
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBytes+1))
	if err != nil {
		return "", speech.NewError(speech.CodeUnavailable, "demo generation answer cannot be read")
	}
	if len(raw) > MaxResponseBytes {
		return "", speech.NewError(speech.CodeUnavailable, "demo generation answer is too large")
	}
	if resp.StatusCode != http.StatusOK {
		return "", speech.NewError(speech.CodeUnavailable, "demo generation server answered with an error status")
	}
	var payload chatResponse
	if err := json.Unmarshal(raw, &payload); err != nil || len(payload.Choices) == 0 {
		return "", speech.NewError(speech.CodeUnavailable, "demo generation answer is not valid")
	}
	content := payload.Choices[0].Message.Content
	if strings.TrimSpace(content) == "" {
		return "", speech.NewError(speech.CodeUnavailable, "demo generation returned an empty answer")
	}
	return content, nil
}

// Close stops the current server. It is idempotent.
func (g *DemoGenerator) Close() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return nil
	}
	g.closed = true
	if g.server == nil {
		return nil
	}
	err := errors.Join(g.retireErr, g.server.Close())
	g.server = nil
	g.current = ""
	return err
}
