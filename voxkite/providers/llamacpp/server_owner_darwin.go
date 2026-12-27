package llamacpp

import (
	"context"
	"sync"
	"time"

	"github.com/ipadroid/voxkite/internal/llmruntime"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// ownerServer keeps an independent lifeline owner per active model. The timer
// and requests serialize retirement so a successful unload precedes a reload.
type ownerServer struct {
	mu           sync.Mutex
	path         string
	options      llmruntime.SupervisorOptions
	idle         time.Duration
	owner        *llmruntime.DarwinOwnerClient
	timer        *time.Timer
	inflight     int
	loadedAt     time.Time
	lastActivity time.Time
	closed       bool
	retireErr    error
}

func newOwnerServer(opts Options, supervisor llmruntime.SupervisorOptions) (Server, error) {
	idle := opts.IdleUnload
	if idle <= 0 {
		idle = llmruntime.DefaultIdleUnload
	}
	return &ownerServer{path: opts.WorkerPath, options: supervisor, idle: idle}, nil
}

func (s *ownerServer) Acquire(ctx context.Context) (Endpoint, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return Endpoint{}, speech.ErrUnavailable
	}
	s.stopTimer()
	if s.retireErr != nil {
		s.retire()
		if s.retireErr != nil {
			return Endpoint{}, s.retireErr
		}
	}
	if s.owner == nil {
		owner, err := llmruntime.StartDarwinOwner(ctx, s.path, s.options)
		if err != nil {
			return Endpoint{}, err
		}
		s.owner = owner
		s.loadedAt = time.Now()
	}
	s.lastActivity = time.Now()
	s.inflight++
	endpoint := s.owner.Endpoint()
	return Endpoint{BaseURL: endpoint.BaseURL, APIKey: endpoint.APIKey}, nil
}

func (s *ownerServer) Release() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inflight == 0 {
		return nil
	}
	s.inflight--
	if s.inflight == 0 && !s.closed {
		var timer *time.Timer
		timer = time.AfterFunc(s.idle, func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.timer == timer {
				s.timer = nil
				s.retire()
			}
		})
		s.timer = timer
	}
	return nil
}

func (s *ownerServer) stopTimer() {
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
}

func (s *ownerServer) retire() {
	if s.owner == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s.retireErr = s.owner.Close(ctx)
	if s.retireErr == nil {
		s.owner = nil
		s.loadedAt = time.Time{}
		s.lastActivity = time.Time{}
	}
}

func (s *ownerServer) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	s.stopTimer()
	s.retire()
	return s.retireErr
}

// residency 使用 TryLock 避免冷启动持锁期间阻塞状态查询；
// 锁被占用时视作繁忙状态返回，避免在未持锁下读取时间戳产生数据竞争。
func (s *ownerServer) residency() (running bool, inflight int, loadedAt, lastActivity time.Time) {
	if !s.mu.TryLock() {
		return true, 1, time.Time{}, time.Time{}
	}
	defer s.mu.Unlock()
	if s.owner == nil {
		return false, 0, time.Time{}, time.Time{}
	}
	return true, s.inflight, s.loadedAt, s.lastActivity
}

// unloadIdle 在空闲时退役当前属主进程，保留 ownerServer 本身以供后续按需重启。
func (s *ownerServer) unloadIdle(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !s.mu.TryLock() {
		return speech.ErrModelNotReady
	}
	defer s.mu.Unlock()
	if s.inflight > 0 {
		return speech.ErrModelNotReady
	}
	s.stopTimer()
	s.retire()
	return s.retireErr
}
