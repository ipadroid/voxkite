package llamacpp

import (
	"context"
	"time"

	"github.com/ipadroid/voxkite/internal/llmruntime"
)

// Endpoint is the address of a running llama.cpp server.
type Endpoint struct {
	// BaseURL is the base URL of the server.
	BaseURL string
	// APIKey is the key the server requires. It is empty when the server
	// does not require one.
	APIKey string
}

// Server is a llama.cpp server the rewriter talks to.
//
// The interface exists so that the rewriter can be tested without a real
// llama-server. A managed server is acquired before a request and released
// afterwards, so the supervisor can unload it when it stays idle.
type Server interface {
	// Acquire makes the server available and returns its endpoint.
	Acquire(ctx context.Context) (Endpoint, error)
	// Release marks the request as finished.
	Release() error
	// Close stops the server. It only ever stops a process the server
	// started itself.
	Close() error
}

// managedServer is a Server backed by the supervisor of internal/llmruntime.
//
// The supervisor starts the llama-server lazily, keeps it on the loopback
// interface, gives it an API key and unloads it again when it stays idle.
// It only ever terminates a process it started itself.
type managedServer struct {
	// supervisor is the managed supervisor.
	supervisor *llmruntime.Supervisor
}

// newManagedServer creates the managed server.
//
// The llama-server itself is started on the first Acquire, so a missing
// runtime surfaces as a failing request instead of a failing construction.
func newManagedServer(opts Options) (Server, error) {
	options := llmruntime.SupervisorOptions{
		InstallDir:     opts.RuntimeDir,
		ModelPath:      opts.ModelPath,
		Host:           llmruntime.DefaultLoopbackHost,
		ContextSize:    opts.CtxSize,
		Threads:        opts.Threads,
		IdleUnload:     opts.IdleUnload,
		StartupTimeout: llmruntime.DefaultStartupTimeout,
		LogFile:        opts.LogFile,
	}
	if opts.WorkerPath != "" {
		return newOwnerServer(opts, options)
	}
	supervisor, err := llmruntime.NewSupervisor(options)
	if err != nil {
		return nil, err
	}
	return &managedServer{supervisor: supervisor}, nil
}

// Acquire starts the server when it is not running and returns its endpoint.
func (m *managedServer) Acquire(ctx context.Context) (Endpoint, error) {
	endpoint, err := m.supervisor.Acquire(ctx)
	if err != nil {
		return Endpoint{}, err
	}
	return Endpoint{BaseURL: endpoint.BaseURL, APIKey: endpoint.APIKey}, nil
}

// Release marks the request as finished.
func (m *managedServer) Release() error {
	return m.supervisor.Release()
}

// Close stops the server.
//
// The supervisor only stops the process it started itself, so a server of
// another owner is never affected.
func (m *managedServer) Close() error {
	return m.supervisor.Close()
}

// ownedResidency 是包内私有接口，不扩展公开 Server 契约。
// 仅本地自有且独立托管的进程（managedServer 与 ownerServer）实现该接口。
type ownedResidency interface {
	residency() (running bool, inflight int, loadedAt, lastActivity time.Time)
	unloadIdle(ctx context.Context) error
}

// residency reports whether the owned supervisor currently holds a live
// process. It never starts the process.
func (m *managedServer) residency() (running bool, inflight int, loadedAt, lastActivity time.Time) {
	if m == nil || m.supervisor == nil {
		return false, 0, time.Time{}, time.Time{}
	}
	snap := m.supervisor.Residency()
	return snap.Running, snap.Inflight, snap.LoadedAt, snap.LastActivity
}

func (m *managedServer) unloadIdle(context.Context) error {
	if m == nil || m.supervisor == nil {
		return nil
	}
	return m.supervisor.UnloadIdle()
}
