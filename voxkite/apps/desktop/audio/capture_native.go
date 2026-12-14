//go:build cgo && (darwin || linux || windows)

package audio

/*
#include <stdlib.h>
*/
import "C"

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gen2brain/malgo"
)

// DefaultWarmIdleTimeout 为音频上下文/设备预热后的默认空闲回收超时。
const DefaultWarmIdleTimeout = 60 * time.Second

func productionBackends() []malgo.Backend {
	switch runtime.GOOS {
	case "darwin":
		return []malgo.Backend{malgo.BackendCoreaudio}
	case "linux":
		return []malgo.Backend{malgo.BackendPulseaudio, malgo.BackendAlsa, malgo.BackendJack}
	default:
		return []malgo.Backend{malgo.BackendWasapi, malgo.BackendDsound, malgo.BackendWinmm}
	}
}

func wrapMalgoErr(stage string, err error) error {
	if errors.Is(err, malgo.ErrAccessDenied) {
		return fmt.Errorf("%w: %s: %v", ErrPermissionDenied, stage, err)
	}
	return fmt.Errorf("%w: %s: %v", ErrDeviceUnavailable, stage, err)
}

func closeMalgoContext(ctx *malgo.AllocatedContext) error {
	if ctx == nil {
		return nil
	}
	err := ctx.Uninit()
	ctx.Free()
	if err != nil {
		return wrapMalgoErr("context close", err)
	}
	return nil
}

func captureDeviceConfig() malgo.DeviceConfig {
	cfg := malgo.DefaultDeviceConfig(malgo.Capture)
	cfg.SampleRate = DefaultSampleRate
	cfg.Capture.Format = malgo.FormatS16
	cfg.Capture.Channels = DefaultChannels
	cfg.PeriodSizeInMilliseconds = 20
	cfg.Alsa.NoMMap = 1
	return cfg
}

type captureSink struct {
	onData func([]byte)
	onStop func()
	active atomic.Bool
}

// MalgoProvider 基于 malgo (miniaudio) 实现跨平台音频采集，自动重采样 44.1/48kHz 设备至 16kHz PCM16 单声道。
// 支持受控的上下文与设备句柄预热复用、空闲超时自动回收，以及停止后硬件级中断与原子回调切断（严格无后台录音）。
type MalgoProvider struct {
	backends []malgo.Backend

	mu          sync.Mutex
	warmCtx     *malgo.AllocatedContext
	warmDev     *malgo.Device
	warmDevID   string
	warmDirty   bool
	capturing   bool
	closed      bool
	idleTimeout time.Duration
	idleTimer   *time.Timer
	idleGen     uint64
	metrics     CaptureMetrics

	activeSink atomic.Pointer[captureSink]
}

// NewMalgoProvider 构造使用当前平台默认后端的 MalgoProvider（默认启用 60s 空闲回收策略）。
func NewMalgoProvider() *MalgoProvider {
	return &MalgoProvider{
		backends:    productionBackends(),
		idleTimeout: DefaultWarmIdleTimeout,
		metrics: CaptureMetrics{
			IdleTimeout: DefaultWarmIdleTimeout,
		},
	}
}

// SetIdleTimeout 设置空闲上下文与设备句柄的自动回收超时。
// d < 0 表示禁用复用（每次停止后立即释放上下文）；d == 0 表示不自动超时；d > 0 表示空闲超过 d 后自动释放。
func (p *MalgoProvider) SetIdleTimeout(d time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.idleTimeout = d
	p.metrics.IdleTimeout = d
	if d < 0 {
		p.stopIdleTimerLocked()
		if !p.capturing {
			p.releaseWarmLocked(false)
		} else {
			p.warmDirty = true
		}
		return
	}
	if !p.capturing && p.warmCtx != nil {
		p.resetIdleTimerLocked()
	}
}

// Metrics 返回当前采集上下文与设备复用的可观测性能指标快照。
func (p *MalgoProvider) Metrics() CaptureMetrics {
	p.mu.Lock()
	defer p.mu.Unlock()
	m := p.metrics
	m.IsCapturing = p.capturing
	m.ContextActive = p.warmCtx != nil
	m.DeviceWarm = p.warmDev != nil
	m.IdleTimeout = p.idleTimeout
	return m
}

// Warmup 预热音频采集上下文与目标设备句柄（不启动采集，IsCapturing 保持 false）。
func (p *MalgoProvider) Warmup(deviceID string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return ErrDeviceUnavailable
	}
	if p.capturing {
		return nil
	}
	if p.idleTimeout < 0 {
		return nil
	}
	_, _, _, err := p.prepareWarmHandlesLocked(deviceID)
	if err != nil {
		return err
	}
	p.resetIdleTimerLocked()
	return nil
}

// Invalidate 显式失效当前预热上下文与设备句柄（用于设备热插拔、权限变化或异常恢复）。
func (p *MalgoProvider) Invalidate(_ string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stopIdleTimerLocked()
	if p.capturing {
		if !p.warmDirty {
			p.warmDirty = true
			p.metrics.ResetCount++
		}
		return
	}
	if p.warmCtx != nil || p.warmDev != nil {
		p.releaseWarmLocked(true)
	}
}

// HandleSystemWake 处理 macOS 休眠唤醒事件，强制失效旧的音频上下文以便下一次采集安全重建。
func (p *MalgoProvider) HandleSystemWake() {
	p.Invalidate("system_wake")
}

// Close 关闭 MalgoProvider 并释放全部预热资源。
func (p *MalgoProvider) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	p.stopIdleTimerLocked()
	if p.capturing {
		p.warmDirty = true
		return nil
	}
	p.releaseWarmLocked(false)
	return nil
}

func (p *MalgoProvider) stopIdleTimerLocked() {
	p.idleGen++
	if p.idleTimer != nil {
		p.idleTimer.Stop()
		p.idleTimer = nil
	}
}

func (p *MalgoProvider) resetIdleTimerLocked() {
	p.stopIdleTimerLocked()
	if p.idleTimeout <= 0 || p.closed || p.capturing || p.warmCtx == nil {
		return
	}
	gen := p.idleGen
	p.idleTimer = time.AfterFunc(p.idleTimeout, func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.closed || p.capturing || p.idleGen != gen {
			return
		}
		p.releaseWarmLocked(false)
	})
}

func (p *MalgoProvider) releaseWarmLocked(countReset bool) {
	hadResource := p.warmDev != nil || p.warmCtx != nil
	if p.warmDev != nil {
		p.warmDev.Uninit()
		p.warmDev = nil
	}
	p.warmDevID = ""
	if p.warmCtx != nil {
		_ = closeMalgoContext(p.warmCtx)
		p.warmCtx = nil
	}
	p.warmDirty = false
	if countReset && hadResource {
		p.metrics.ResetCount++
	}
	p.metrics.ContextActive = false
	p.metrics.DeviceWarm = false
}

func (p *MalgoProvider) initDeviceForContext(ctx *malgo.AllocatedContext, deviceID string, onData func([]byte), onStop func()) (*malgo.Device, error) {
	cfg := captureDeviceConfig()
	if deviceID != "" {
		infos, err := ctx.Devices(malgo.Capture)
		if err != nil {
			return nil, wrapMalgoErr("device enumeration", err)
		}
		found := false
		for _, info := range infos {
			if info.ID.String() == deviceID {
				cfg.Capture.DeviceID = info.ID.Pointer()
				found = true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("%w: %s", ErrInvalidDevice, deviceID)
		}
	}

	dev, err := malgo.InitDevice(ctx.Context, cfg, malgo.DeviceCallbacks{
		Data: func(_ []byte, input []byte, _ uint32) {
			if len(input) != 0 {
				onData(input)
			}
		},
		Stop: onStop,
	})
	if cfg.Capture.DeviceID != nil {
		C.free(cfg.Capture.DeviceID)
	}
	if err != nil {
		return nil, wrapMalgoErr("device initialization", err)
	}
	if dev.SampleRate() != DefaultSampleRate || dev.CaptureChannels() != DefaultChannels || dev.CaptureFormat() != malgo.FormatS16 {
		dev.Uninit()
		return nil, fmt.Errorf("%w: negotiated format unsupported", ErrDeviceUnavailable)
	}
	return dev, nil
}

// prepareWarmHandlesLocked 在持有 p.mu 时准备可复用的上下文与设备句柄。
func (p *MalgoProvider) prepareWarmHandlesLocked(deviceID string) (*malgo.AllocatedContext, *malgo.Device, bool, error) {
	if p.warmDirty {
		p.releaseWarmLocked(false)
	}

	reused := false
	if p.warmCtx == nil {
		ctx, err := malgo.InitContext(p.backends, malgo.ContextConfig{}, nil)
		if err != nil {
			return nil, nil, false, wrapMalgoErr("context initialization", err)
		}
		p.warmCtx = ctx
	} else {
		reused = true
	}

	if p.warmDev != nil && p.warmDevID == deviceID {
		p.metrics.ContextActive = true
		p.metrics.DeviceWarm = true
		return p.warmCtx, p.warmDev, true, nil
	}

	if p.warmDev != nil {
		p.warmDev.Uninit()
		p.warmDev = nil
		p.warmDevID = ""
	}

	dev, err := p.initDeviceForContext(
		p.warmCtx,
		deviceID,
		func(data []byte) {
			if sink := p.activeSink.Load(); sink != nil && sink.active.Load() {
				sink.onData(data)
			}
		},
		func() {
			if sink := p.activeSink.Load(); sink != nil && sink.active.Load() {
				if sink.onStop != nil {
					sink.onStop()
				}
				go p.Invalidate("device_lost")
			}
		},
	)
	if err != nil {
		if reused {
			// 上下文可能已失效，清理后重试一次冷重建
			p.releaseWarmLocked(true)
			ctx, ctxErr := malgo.InitContext(p.backends, malgo.ContextConfig{}, nil)
			if ctxErr != nil {
				return nil, nil, false, wrapMalgoErr("context initialization", ctxErr)
			}
			p.warmCtx = ctx
			dev2, devErr := p.initDeviceForContext(
				p.warmCtx,
				deviceID,
				func(data []byte) {
					if sink := p.activeSink.Load(); sink != nil && sink.active.Load() {
						sink.onData(data)
					}
				},
				func() {
					if sink := p.activeSink.Load(); sink != nil && sink.active.Load() {
						if sink.onStop != nil {
							sink.onStop()
						}
						go p.Invalidate("device_lost")
					}
				},
			)
			if devErr != nil {
				p.releaseWarmLocked(false)
				return nil, nil, false, devErr
			}
			p.warmDev = dev2
			p.warmDevID = deviceID
			p.metrics.ContextActive = true
			p.metrics.DeviceWarm = true
			return p.warmCtx, p.warmDev, false, nil
		}
		p.releaseWarmLocked(false)
		return nil, nil, false, err
	}

	p.warmDev = dev
	p.warmDevID = deviceID
	p.metrics.ContextActive = true
	p.metrics.DeviceWarm = true
	return p.warmCtx, p.warmDev, reused, nil
}

// ListInputDevices 枚举所有可用音频输入设备（含虚拟音频设备）。
func (p *MalgoProvider) ListInputDevices() ([]Device, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	var ctx *malgo.AllocatedContext
	temporary := false
	if p.warmCtx != nil && !p.warmDirty {
		ctx = p.warmCtx
	} else {
		var err error
		ctx, err = malgo.InitContext(p.backends, malgo.ContextConfig{}, nil)
		if err != nil {
			return nil, wrapMalgoErr("context initialization", err)
		}
		if p.idleTimeout >= 0 && !p.closed && !p.capturing {
			p.warmCtx = ctx
			p.warmDirty = false
			p.metrics.ContextActive = true
		} else {
			temporary = true
		}
	}

	infos, err := ctx.Devices(malgo.Capture)
	if err != nil {
		if temporary {
			return nil, errors.Join(wrapMalgoErr("device enumeration", err), closeMalgoContext(ctx))
		}
		p.releaseWarmLocked(true)
		return nil, wrapMalgoErr("device enumeration", err)
	}

	devices := make([]Device, 0, len(infos))
	for _, info := range infos {
		devices = append(devices, Device{
			ID:        info.ID.String(),
			Name:      info.Name(),
			IsDefault: info.IsDefault != 0,
		})
	}

	if temporary {
		if err := closeMalgoContext(ctx); err != nil {
			return nil, err
		}
	} else if !p.capturing {
		p.resetIdleTimerLocked()
	}
	return devices, nil
}

// OpenCapture 打开指定设备（deviceID 为空时使用系统默认设备）并返回 16kHz PCM16 采集流。
func (p *MalgoProvider) OpenCapture(deviceID string) (CaptureStream, error) {
	return p.openCapture(deviceID, DefaultRingCapacityFrames)
}

// OpenDictationCapture reserves bounded RAM for cold model loading and the
// WebSocket handshake. No samples are collected before the hotkey press.
func (p *MalgoProvider) OpenDictationCapture(deviceID string) (CaptureStream, error) {
	return p.openCapture(deviceID, 75*16000)
}
func (p *MalgoProvider) openCapture(deviceID string, frames int) (CaptureStream, error) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, ErrDeviceUnavailable
	}
	// 若已有主采集流活跃，回退到独立非复用流以保持向后兼容
	if p.capturing {
		p.mu.Unlock()
		return p.openStandaloneCapture(deviceID)
	}
	p.stopIdleTimerLocked()
	p.capturing = true
	p.mu.Unlock()

	return NewManagedCaptureStream(frames, func(onData func([]byte), onStop func()) (func() error, error) {
		startAt := time.Now()

		p.mu.Lock()
		_, dev, reused, err := p.prepareWarmHandlesLocked(deviceID)
		if err != nil {
			p.capturing = false
			p.metrics.IsCapturing = false
			p.mu.Unlock()
			return nil, err
		}

		sink := &captureSink{
			onData: onData,
			onStop: onStop,
		}
		sink.active.Store(true)
		p.activeSink.Store(sink)
		p.mu.Unlock()

		if err := dev.Start(); err != nil {
			sink.active.Store(false)
			p.activeSink.CompareAndSwap(sink, nil)

			if reused {
				// 热复用句柄可能因设备变化/休眠失效，自动清理并冷重建重试一次
				p.mu.Lock()
				p.releaseWarmLocked(true)
				_, dev2, _, rebuildErr := p.prepareWarmHandlesLocked(deviceID)
				if rebuildErr != nil {
					p.capturing = false
					p.metrics.IsCapturing = false
					p.mu.Unlock()
					return nil, rebuildErr
				}
				sink2 := &captureSink{onData: onData, onStop: onStop}
				sink2.active.Store(true)
				p.activeSink.Store(sink2)
				p.mu.Unlock()

				if startErr2 := dev2.Start(); startErr2 != nil {
					sink2.active.Store(false)
					p.activeSink.CompareAndSwap(sink2, nil)
					p.mu.Lock()
					p.releaseWarmLocked(true)
					p.capturing = false
					p.metrics.IsCapturing = false
					p.mu.Unlock()
					return nil, wrapMalgoErr("device start", startErr2)
				}
				dev = dev2
				sink = sink2
				reused = false
			} else {
				p.mu.Lock()
				p.releaseWarmLocked(true)
				p.capturing = false
				p.metrics.IsCapturing = false
				p.mu.Unlock()
				return nil, wrapMalgoErr("device start", err)
			}
		}

		latency := time.Since(startAt)
		p.mu.Lock()
		p.metrics.StartLatency = latency
		p.metrics.WarmReused = reused
		p.metrics.IsCapturing = true
		p.metrics.ContextActive = p.warmCtx != nil
		p.metrics.DeviceWarm = p.warmDev != nil
		if reused {
			p.metrics.LastWarmStartLatency = latency
			p.metrics.WarmStartCount++
		} else {
			p.metrics.LastColdStartLatency = latency
			p.metrics.ColdStartCount++
		}
		p.mu.Unlock()

		return func() error {
			// 第一时间原子切断回调网关，绝不在停止后写入任何新帧
			sink.active.Store(false)
			p.activeSink.CompareAndSwap(sink, nil)

			stopErr := dev.Stop()
			var wrapped error
			if stopErr != nil {
				wrapped = wrapMalgoErr("device stop", stopErr)
			}

			p.mu.Lock()
			p.capturing = false
			p.metrics.IsCapturing = false
			if stopErr != nil || p.warmDirty || p.closed {
				p.releaseWarmLocked(stopErr != nil)
			} else if p.idleTimeout < 0 {
				p.releaseWarmLocked(false)
			} else {
				p.resetIdleTimerLocked()
			}
			p.mu.Unlock()

			return wrapped
		}, nil
	})
}

func (p *MalgoProvider) openStandaloneCapture(deviceID string) (CaptureStream, error) {
	return NewManagedCaptureStream(DefaultRingCapacityFrames, func(onData func([]byte), onStop func()) (func() error, error) {
		ctx, err := malgo.InitContext(p.backends, malgo.ContextConfig{}, nil)
		if err != nil {
			return nil, wrapMalgoErr("context initialization", err)
		}
		var stopped atomic.Bool
		dev, err := p.initDeviceForContext(ctx, deviceID, func(data []byte) {
			if !stopped.Load() {
				onData(data)
			}
		}, func() {
			if !stopped.Load() && onStop != nil {
				onStop()
			}
		})
		if err != nil {
			return nil, errors.Join(err, closeMalgoContext(ctx))
		}
		if err := dev.Start(); err != nil {
			dev.Uninit()
			return nil, errors.Join(wrapMalgoErr("device start", err), closeMalgoContext(ctx))
		}
		return func() error {
			stopped.Store(true)
			stopErr := dev.Stop()
			dev.Uninit()
			var wrapped error
			if stopErr != nil {
				wrapped = wrapMalgoErr("device stop", stopErr)
			}
			return errors.Join(wrapped, closeMalgoContext(ctx))
		}, nil
	})
}

// GetPermissionStatus 检查当前平台麦克风权限状态。
func (p *MalgoProvider) GetPermissionStatus() PermissionStatus {
	p.mu.Lock()
	defer p.mu.Unlock()

	var ctx *malgo.AllocatedContext
	temporary := false
	if p.warmCtx != nil && !p.warmDirty {
		ctx = p.warmCtx
	} else {
		var err error
		ctx, err = malgo.InitContext(p.backends, malgo.ContextConfig{}, nil)
		if err != nil {
			if errors.Is(err, malgo.ErrAccessDenied) {
				return PermissionStatus{Microphone: "denied", Detail: err.Error()}
			}
			return PermissionStatus{Microphone: "unknown", Detail: err.Error()}
		}
		temporary = true
	}

	infos, err := ctx.Devices(malgo.Capture)
	if err != nil {
		if temporary {
			_ = closeMalgoContext(ctx)
		} else {
			p.releaseWarmLocked(true)
		}
		if errors.Is(err, malgo.ErrAccessDenied) {
			return PermissionStatus{Microphone: "denied", Detail: err.Error()}
		}
		return PermissionStatus{Microphone: "unknown", Detail: err.Error()}
	}

	if temporary {
		_ = closeMalgoContext(ctx)
	}
	if len(infos) == 0 {
		return PermissionStatus{Microphone: "unknown", Detail: "no capture devices detected"}
	}
	return PermissionStatus{Microphone: "granted"}
}
