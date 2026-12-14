package audio

import (
	"context"
	"errors"
	"time"
)

// 音频采集模块的标准错误定义。
var (
	ErrPermissionDenied  = errors.New("audio: microphone permission denied")
	ErrDeviceUnavailable = errors.New("audio: capture device unavailable")
	ErrInvalidDevice     = errors.New("audio: unknown capture device")
)

// Device 描述本机可用的音频输入设备。
type Device struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	IsDefault bool   `json:"isDefault"`
}

// PermissionStatus 描述当前系统的麦克风权限状态。
type PermissionStatus struct {
	Microphone string `json:"microphone"` // granted / denied / unknown
	Detail     string `json:"detail,omitempty"`
}

// CaptureStats 记录音频采集过程中的帧统计与缓冲区溢出指标。
type CaptureStats struct {
	OverflowCount uint64 `json:"overflowCount"`
	DroppedBytes  uint64 `json:"droppedBytes"`
	TotalFrames   uint64 `json:"totalFrames"`
}

// CaptureStream 表示一个已打开的实时音频采集流（16kHz 单声道 PCM16）。
type CaptureStream interface {
	Read(ctx context.Context, dst []byte) (int, error)
	Stop() error
	Stats() CaptureStats
}

// CaptureProvider 定义供 AudioService、D02、D06 复用的音频采集抽象接口。
type CaptureProvider interface {
	ListInputDevices() ([]Device, error)
	OpenCapture(deviceID string) (CaptureStream, error)
	GetPermissionStatus() PermissionStatus
}

// CaptureMetrics 记录音频采集上下文预热、复用与启停的可观测性能指标。
type CaptureMetrics struct {
	StartLatency         time.Duration `json:"startLatency"`
	LastColdStartLatency time.Duration `json:"lastColdStartLatency"`
	LastWarmStartLatency time.Duration `json:"lastWarmStartLatency"`
	WarmReused           bool          `json:"warmReused"`
	IsCapturing          bool          `json:"isCapturing"`
	ContextActive        bool          `json:"contextActive"`
	DeviceWarm           bool          `json:"deviceWarm"`
	ResetCount           uint64        `json:"resetCount"`
	ColdStartCount       uint64        `json:"coldStartCount"`
	WarmStartCount       uint64        `json:"warmStartCount"`
	IdleTimeout          time.Duration `json:"idleTimeout"`
}
