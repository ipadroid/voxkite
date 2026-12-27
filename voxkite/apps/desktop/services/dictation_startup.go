package services

import (
	"context"
	"sync"
	"time"
)

type hotkeyStartupKey struct{}

// dictationStartupCoordinator 在热键听写按下时并行连接或启动本地服务，
// 已连接时走内存态快速路径不做慢查询，未连接时通过 ConnectOrStart(false) 并发去重。
type dictationStartupCoordinator struct {
	mu       sync.Mutex
	inFlight *backendStartupFlight
	connect  func(externalAccess bool) (RuntimeSnapshot, error)
	isReady  func() bool
	timeout  time.Duration
}

type backendStartupFlight struct {
	done chan struct{}
	err  error
}

func newDictationStartupCoordinator(rt *RuntimeService) *dictationStartupCoordinator {
	if rt == nil {
		return nil
	}
	timeout := rt.cfg.StartupTimeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	return &dictationStartupCoordinator{
		isReady: func() bool {
			rt.mu.RLock()
			connected := rt.client != nil
			rt.mu.RUnlock()
			return connected
		},
		connect: func(externalAccess bool) (RuntimeSnapshot, error) {
			return rt.ConnectOrStart(externalAccess)
		},
		timeout: timeout,
	}
}

func (d *dictationStartupCoordinator) ensureAsync() *backendStartupFlight {
	if d == nil || d.isReady == nil || d.connect == nil {
		return nil
	}
	if d.isReady() {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.isReady() {
		return nil
	}
	if d.inFlight != nil {
		return d.inFlight
	}
	flight := &backendStartupFlight{done: make(chan struct{})}
	d.inFlight = flight
	go func() {
		defer close(flight.done)
		_, err := d.connect(false)
		flight.err = err
		d.mu.Lock()
		if d.inFlight == flight {
			d.inFlight = nil
		}
		d.mu.Unlock()
	}()
	return flight
}

func (f *backendStartupFlight) wait(ctx context.Context, timeout time.Duration) error {
	if f == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-f.done:
		return f.err
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return &ServiceError{Code: "TIMEOUT", Message: "本地服务启动超时", Retryable: true}
	}
}
