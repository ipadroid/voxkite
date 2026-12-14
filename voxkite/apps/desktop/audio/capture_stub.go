//go:build !cgo || (!darwin && !linux && !windows)

package audio

import "time"

// MalgoProvider 为非 CGO 或未支持平台的兜底实现。
type MalgoProvider struct{}

// NewMalgoProvider 构造兜底采集提供者。
func NewMalgoProvider() *MalgoProvider {
	return &MalgoProvider{}
}

// SetIdleTimeout 设置空闲上下文回收超时（兜底实现为空操作）。
func (p *MalgoProvider) SetIdleTimeout(_ time.Duration) {}

// Warmup 预热采集上下文（兜底实现返回设备不可用）。
func (p *MalgoProvider) Warmup(_ string) error { return ErrDeviceUnavailable }

// Metrics 返回当前采集性能指标快照。
func (p *MalgoProvider) Metrics() CaptureMetrics { return CaptureMetrics{} }

// Invalidate 失效当前预热上下文（兜底实现为空操作）。
func (p *MalgoProvider) Invalidate(_ string) {}

// HandleSystemWake 处理系统唤醒恢复（兜底实现为空操作）。
func (p *MalgoProvider) HandleSystemWake() {}

// Close 释放采集资源（兜底实现为空操作）。
func (p *MalgoProvider) Close() error { return nil }

// ListInputDevices 返回设备不可用错误。
func (p *MalgoProvider) ListInputDevices() ([]Device, error) {
	return nil, ErrDeviceUnavailable
}

// OpenCapture 返回设备不可用错误。
func (p *MalgoProvider) OpenCapture(_ string) (CaptureStream, error) {
	return nil, ErrDeviceUnavailable
}

// GetPermissionStatus 返回未知权限状态。
func (p *MalgoProvider) GetPermissionStatus() PermissionStatus {
	return PermissionStatus{Microphone: "unknown", Detail: "cgo audio capture disabled"}
}
