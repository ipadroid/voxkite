package remote

import (
	"context"
	"strings"
	"sync"

	"github.com/ipadroid/voxkite/pkg/client"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// Runtime adapts a remote client to the speech runtime contract.
type Runtime struct {
	client          *client.Client
	lifecycle       context.Context
	cancel          context.CancelFunc
	mu              sync.Mutex
	started, closed bool
	attempt         *startAttempt
}
type startAttempt struct {
	done chan struct{}
	err  error
}

var _ speech.Runtime = (*Runtime)(nil)

// New constructs a remote runtime without connecting to the server.
func New(opts client.Options) (*Runtime, error) {
	parent := opts.SessionLifecycle
	if parent == nil {
		parent = context.Background()
	}
	lifecycle, cancel := context.WithCancel(parent)
	opts.SessionLifecycle = lifecycle
	c, err := client.New(opts)
	if err != nil {
		cancel()
		return nil, err
	}
	return &Runtime{client: c, lifecycle: lifecycle, cancel: cancel}, nil
}

func nonnil(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

// Start probes the remote catalog. Concurrent calls share the first caller's
// probe and authentication context values, and can stop waiting independently.
func (r *Runtime) Start(ctx context.Context) error {
	ctx = nonnil(ctx)
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	if r.closed || r.lifecycle.Err() != nil {
		r.mu.Unlock()
		return speech.ErrUnavailable
	}
	if r.started {
		r.mu.Unlock()
		return nil
	}
	a := r.attempt
	if a == nil {
		a = &startAttempt{done: make(chan struct{})}
		r.attempt = a
		go func() {
			probe, cancel := context.WithCancel(context.WithoutCancel(ctx))
			stop := context.AfterFunc(r.lifecycle, cancel)
			if r.lifecycle.Err() != nil {
				cancel()
			}
			_, err := r.client.Models(probe)
			stop()
			cancel()
			r.mu.Lock()
			if r.closed || r.lifecycle.Err() != nil {
				err = speech.ErrUnavailable
			}
			if err == nil {
				r.started = true
			}
			a.err = err
			r.attempt = nil
			close(a.done)
			r.mu.Unlock()
		}()
	}
	r.mu.Unlock()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-a.done:
		return a.err
	}
}

func (r *Runtime) active(ctx context.Context) (context.Context, context.CancelFunc, error) {
	ctx = nonnil(ctx)
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || !r.started || r.lifecycle.Err() != nil {
		return nil, nil, speech.ErrUnavailable
	}
	bound, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(r.lifecycle, cancel)
	if err := r.lifecycle.Err(); err != nil {
		stop()
		cancel()
		return nil, nil, speech.ErrUnavailable
	}
	return bound, func() { stop(); cancel() }, nil
}

// Transcribe sends the caller's audio stream to the remote server.
func (r *Runtime) Transcribe(ctx context.Context, req speech.TranscribeRequest) (speech.Transcript, error) {
	ctx, done, err := r.active(ctx)
	if err != nil {
		return speech.Transcript{}, err
	}
	defer done()
	return r.client.Transcribe(ctx, req)
}

// NewSession opens a remote streaming session.
func (r *Runtime) NewSession(ctx context.Context, cfg speech.SessionConfig) (speech.Session, error) {
	ctx, done, err := r.active(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	return r.client.NewSession(ctx, cfg)
}

// Synthesize reports that remote synthesis is not yet supported.
func (r *Runtime) Synthesize(ctx context.Context, _ speech.SynthesizeRequest) (speech.AudioStream, error) {
	_, done, err := r.active(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	return nil, speech.ErrUnsupported
}

// Capabilities returns a conservative mapping of the current catalog.
func (r *Runtime) Capabilities(ctx context.Context) (speech.Capabilities, error) {
	ctx, done, err := r.active(ctx)
	if err != nil {
		return speech.Capabilities{}, err
	}
	defer done()
	models, err := r.client.Models(ctx)
	if err != nil {
		return speech.Capabilities{}, err
	}
	result := speech.Capabilities{Mode: "remote", Models: make([]speech.ModelCapabilities, 0, len(models))}
	for _, m := range models {
		c := speech.ModelCapabilities{ID: m.ID, Task: m.Task, Timestamps: speech.TimestampsNone}
		var streaming speech.Streaming
		conflict := false
		for _, v := range m.Capabilities {
			var s speech.Streaming
			switch v {
			case "offline", "streaming:offline":
				s = speech.StreamingOffline
			case "streaming:simulated_streaming":
				s = speech.StreamingSimulated
			case "streaming:true_streaming":
				s = speech.StreamingTrue
			}
			if s != "" {
				if streaming != "" && streaming != s {
					conflict = true
				}
				streaming = s
			}
			if strings.HasPrefix(v, "languages:") {
				for _, lang := range strings.Split(strings.TrimPrefix(v, "languages:"), ",") {
					if lang = strings.TrimSpace(lang); lang != "" {
						c.Languages = append(c.Languages, lang)
					}
				}
			}
		}
		if !conflict {
			c.Streaming = streaming
		}
		result.Models = append(result.Models, c)
	}
	return result, nil
}

// Close cancels outstanding requests and sessions and permanently closes the runtime.
func (r *Runtime) Close() error {
	r.mu.Lock()
	if !r.closed {
		r.closed = true
		r.cancel()
	}
	r.mu.Unlock()
	return nil
}
