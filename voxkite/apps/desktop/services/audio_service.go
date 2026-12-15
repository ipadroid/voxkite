package services

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"

	"github.com/ipadroid/voxkite/apps/desktop/audio"
)

// AudioLevelEvent 是通过 Wails 事件总线推送的限频音频电平载荷（不含任何原始 PCM）。
type AudioLevelEvent struct {
	SessionID     string    `json:"sessionId"`
	RMS           float64   `json:"rms"`
	Peak          float64   `json:"peak"`
	DB            float64   `json:"db"`
	Bars          []float64 `json:"bars"`
	OverflowCount uint64    `json:"overflowCount"`
	DroppedBytes  uint64    `json:"droppedBytes"`
}

// AudioService 管理本机音频输入设备枚举、选择、权限查询与试音电平采集（供 D02/D03/D06 复用）。
type AudioService struct {
	provider audio.CaptureProvider

	mu              sync.Mutex
	selectedInputID string
	micTestActive   bool
	micTestCancel   context.CancelFunc
	micTestDone     chan struct{}
	micTestStop     func() error
	micTestSeq      atomic.Uint64
	onLevel         func(AudioLevelEvent)
}

// NewAudioService 构造 AudioService 实例；若 provider 为空则使用默认 MalgoProvider。
func NewAudioService(provider audio.CaptureProvider) *AudioService {
	if provider == nil {
		provider = audio.NewMalgoProvider()
	}
	return &AudioService{
		provider: provider,
	}
}

// SetLevelCallback 设置音频电平事件回调（供 Wails 事件总线绑定）。
func (s *AudioService) SetLevelCallback(cb func(AudioLevelEvent)) {
	s.mu.Lock()
	s.onLevel = cb
	s.mu.Unlock()
}

// ListInputDevices 列出本机所有可用音频输入设备。
func (s *AudioService) ListInputDevices() ([]audio.Device, error) {
	devices, err := s.provider.ListInputDevices()
	if err != nil {
		return nil, mapAudioError(err)
	}
	return devices, nil
}

// SelectInputDevice 选择默认或指定输入设备 ID（空字符串代表系统默认设备）。
func (s *AudioService) SelectInputDevice(id string) error {
	if id != "" {
		devices, err := s.provider.ListInputDevices()
		if err != nil {
			return mapAudioError(err)
		}
		found := false
		for _, d := range devices {
			if d.ID == id {
				found = true
				break
			}
		}
		if !found {
			return &ServiceError{
				Code:      "INVALID_ARGUMENT",
				Message:   "所选麦克风设备不存在或已断开",
				Retryable: false,
				Detail:    id,
			}
		}
	}
	s.mu.Lock()
	s.selectedInputID = id
	s.mu.Unlock()
	return nil
}

// GetSelectedInputDevice 返回当前已选中的输入设备 ID（空串代表系统默认）。
func (s *AudioService) GetSelectedInputDevice() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.selectedInputID
}

// GetPermissionStatus 查询当前麦克风权限状态。
func (s *AudioService) GetPermissionStatus() audio.PermissionStatus {
	return s.provider.GetPermissionStatus()
}

// OpenCapture 打开指定输入设备（若 deviceID 为空则使用当前选中设备或系统默认）的 16kHz PCM16 采集流。
func (s *AudioService) OpenCapture(deviceID string) (audio.CaptureStream, error) {
	if deviceID == "" {
		deviceID = s.GetSelectedInputDevice()
	}
	stream, err := s.provider.OpenCapture(deviceID)
	if err != nil {
		return nil, mapAudioError(err)
	}
	return stream, nil
}

// StartMicTest 启动本地试音采集并按 ≤30fps 推送 audio.level 事件（不传原始 PCM）。
func (s *AudioService) StartMicTest() (TaskRef, error) {
	s.mu.Lock()
	if s.micTestActive {
		s.mu.Unlock()
		return TaskRef{}, &ServiceError{
			Code:      "BUSY",
			Message:   "试音正在进行中",
			Retryable: true,
		}
	}
	deviceID := s.selectedInputID
	s.mu.Unlock()

	stream, err := s.provider.OpenCapture(deviceID)
	if err != nil {
		return TaskRef{}, mapAudioError(err)
	}

	sessionID := fmt.Sprintf("mic-test-%d", s.micTestSeq.Add(1))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	stop := sync.OnceValue(stream.Stop)

	s.mu.Lock()
	if s.micTestActive {
		s.mu.Unlock()
		cancel()
		_ = stream.Stop()
		return TaskRef{}, &ServiceError{
			Code:      "BUSY",
			Message:   "试音正在进行中",
			Retryable: true,
		}
	}
	s.micTestActive = true
	s.micTestCancel = cancel
	s.micTestDone = done
	s.micTestStop = stop
	s.mu.Unlock()

	go s.runMicTestLoop(ctx, sessionID, stream, done, cancel, stop)

	return TaskRef{
		TaskID:    sessionID,
		SessionID: sessionID,
	}, nil
}

func (s *AudioService) runMicTestLoop(ctx context.Context, sessionID string, stream audio.CaptureStream, done chan struct{}, cancel context.CancelFunc, stop func() error) {
	defer close(done)
	defer func() {
		// A device-disconnect callback ends Read without closing the native handle.
		// Share one stop with StopMicTest and retire the slot only after release.
		cancel()
		_ = stop() // The caller of StopMicTest observes the memoized error.
		s.mu.Lock()
		s.micTestActive = false
		s.micTestCancel = nil
		s.micTestStop = nil
		s.mu.Unlock()
	}()

	throttler := audio.NewLevelThrottler(audio.DefaultLevelInterval)
	buf := make([]byte, 640) // 20ms @ 16kHz PCM16
	for {
		n, err := stream.Read(ctx, buf)
		if n > 0 && throttler.Allow() {
			metrics := audio.ComputePCM16Level(buf[:n], audio.DefaultBarCount)
			stats := stream.Stats()
			s.emitLevel(AudioLevelEvent{
				SessionID:     sessionID,
				RMS:           metrics.RMS,
				Peak:          metrics.Peak,
				DB:            metrics.DB,
				Bars:          metrics.Bars,
				OverflowCount: stats.OverflowCount,
				DroppedBytes:  stats.DroppedBytes,
			})
		}
		if err != nil {
			if !errors.Is(err, io.EOF) && !errors.Is(err, context.Canceled) {
				// 设备异常断开时推送一次零电平以复位 UI
				s.emitLevel(AudioLevelEvent{
					SessionID: sessionID,
					DB:        -60,
					Bars:      make([]float64, audio.DefaultBarCount),
				})
			}
			return
		}
	}
}

func (s *AudioService) emitLevel(ev AudioLevelEvent) {
	s.mu.Lock()
	cb := s.onLevel
	s.mu.Unlock()
	if cb != nil {
		cb(ev)
	}
}

// StopMicTest 停止当前试音会话并释放麦克风设备。
func (s *AudioService) StopMicTest() error {
	s.mu.Lock()
	if !s.micTestActive {
		s.mu.Unlock()
		return nil
	}
	cancel := s.micTestCancel
	stop := s.micTestStop
	done := s.micTestDone
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	var stopErr error
	if stop != nil {
		stopErr = stop()
	}
	if done != nil {
		<-done
	}
	if stopErr != nil {
		return mapAudioError(stopErr)
	}
	return nil
}

// IsMicTesting 返回当前是否正在进行试音。
func (s *AudioService) IsMicTesting() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.micTestActive
}

func mapAudioError(err error) *ServiceError {
	if err == nil {
		return nil
	}
	var svcErr *ServiceError
	if errors.As(err, &svcErr) {
		return svcErr
	}
	switch {
	case errors.Is(err, audio.ErrPermissionDenied):
		return &ServiceError{
			Code:      "PERMISSION_DENIED",
			Message:   "麦克风权限被拒绝，请在系统设置中授权 Voxkite 访问麦克风",
			Retryable: false,
			Detail:    err.Error(),
		}
	case errors.Is(err, audio.ErrInvalidDevice):
		return &ServiceError{
			Code:      "INVALID_ARGUMENT",
			Message:   "指定的音频输入设备无效或已断开",
			Retryable: false,
			Detail:    err.Error(),
		}
	default:
		return &ServiceError{
			Code:      "UNAVAILABLE",
			Message:   "音频设备不可用或已断开连接",
			Retryable: true,
			Detail:    err.Error(),
		}
	}
}
