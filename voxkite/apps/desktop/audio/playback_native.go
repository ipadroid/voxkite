//go:build cgo && (darwin || linux || windows)

package audio

/*
#include <stdlib.h>
*/
import "C"

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/gen2brain/malgo"
)

const defaultPlaybackBufferSeconds = 4

// MalgoPlaybackProvider 基于 malgo (miniaudio) 实现跨平台音频输出设备枚举与流式播放。
type MalgoPlaybackProvider struct {
	backends []malgo.Backend
}

// NewMalgoPlaybackProvider 构造使用当前平台默认音频后端的播放提供者。
func NewMalgoPlaybackProvider() *MalgoPlaybackProvider {
	return &MalgoPlaybackProvider{
		backends: productionBackends(),
	}
}

// ListOutputDevices 枚举本机所有可用音频输出设备（含默认设备标记）。
func (p *MalgoPlaybackProvider) ListOutputDevices() ([]Device, error) {
	ctx, err := malgo.InitContext(p.backends, malgo.ContextConfig{}, nil)
	if err != nil {
		return nil, wrapMalgoErr("playback context initialization", err)
	}
	infos, err := ctx.Devices(malgo.Playback)
	if err != nil {
		return nil, errors.Join(wrapMalgoErr("playback device enumeration", err), closeMalgoContext(ctx))
	}
	devices := make([]Device, 0, len(infos))
	for _, info := range infos {
		devices = append(devices, Device{
			ID:        info.ID.String(),
			Name:      info.Name(),
			IsDefault: info.IsDefault != 0,
		})
	}
	if err := closeMalgoContext(ctx); err != nil {
		return nil, err
	}
	return devices, nil
}

// OpenPlayback 按指定设备（deviceID 为空表示系统默认）和真实采样率/声道打开有界流式播放设备。
func (p *MalgoPlaybackProvider) OpenPlayback(deviceID string, format PlaybackFormat) (PlaybackStream, error) {
	if err := format.Validate(); err != nil {
		return nil, err
	}

	capacityBytes := format.SampleRate * format.BytesPerFrame() * defaultPlaybackBufferSeconds
	queue, err := NewBoundedPCMQueue(capacityBytes, format.BytesPerFrame())
	if err != nil {
		return nil, err
	}

	ctx, err := malgo.InitContext(p.backends, malgo.ContextConfig{}, nil)
	if err != nil {
		return nil, wrapMalgoErr("playback context initialization", err)
	}

	cfg := malgo.DefaultDeviceConfig(malgo.Playback)
	cfg.SampleRate = uint32(format.SampleRate)
	cfg.Playback.Format = malgo.FormatS16
	cfg.Playback.Channels = uint32(format.Channels)
	cfg.PeriodSizeInMilliseconds = 20
	cfg.Alsa.NoMMap = 1

	if deviceID != "" {
		infos, err := ctx.Devices(malgo.Playback)
		if err != nil {
			return nil, errors.Join(wrapMalgoErr("playback device enumeration", err), closeMalgoContext(ctx))
		}
		found := false
		for _, info := range infos {
			if info.ID.String() == deviceID {
				cfg.Playback.DeviceID = info.ID.Pointer()
				found = true
				break
			}
		}
		if !found {
			return nil, errors.Join(fmt.Errorf("%w: %s", ErrInvalidDevice, deviceID), closeMalgoContext(ctx))
		}
	}

	stream := &malgoPlaybackStream{
		format: format,
		queue:  queue,
	}

	dev, err := malgo.InitDevice(ctx.Context, cfg, malgo.DeviceCallbacks{
		Data: func(output, _ []byte, _ uint32) {
			queue.PopNonBlocking(output)
		},
		Stop: func() {
			// 设备意外断开或底层停止时立即唤醒等待协程，避免阻塞。
			queue.ClearAndClose(ErrDeviceUnavailable)
		},
	})
	if cfg.Playback.DeviceID != nil {
		C.free(cfg.Playback.DeviceID)
	}
	if err != nil {
		return nil, errors.Join(wrapMalgoErr("playback device initialization", err), closeMalgoContext(ctx))
	}

	if err := dev.Start(); err != nil {
		dev.Uninit()
		return nil, errors.Join(wrapMalgoErr("playback device start", err), closeMalgoContext(ctx))
	}

	stream.closeFn = func() error {
		stopErr := dev.Stop()
		dev.Uninit()
		var wrapped error
		if stopErr != nil {
			wrapped = wrapMalgoErr("playback device stop", stopErr)
		}
		return errors.Join(wrapped, closeMalgoContext(ctx))
	}
	return stream, nil
}

type malgoPlaybackStream struct {
	format PlaybackFormat
	queue  *BoundedPCMQueue

	mu      sync.Mutex
	stopped bool
	closeFn func() error
}

func (s *malgoPlaybackStream) Write(ctx context.Context, pcm []byte) error {
	return s.queue.Push(ctx, pcm)
}

func (s *malgoPlaybackStream) Drain(ctx context.Context) error {
	return s.queue.MarkDrainAndWait(ctx)
}

func (s *malgoPlaybackStream) Stop() error {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return nil
	}
	s.stopped = true
	closeFn := s.closeFn
	s.closeFn = nil
	s.mu.Unlock()

	s.queue.ClearAndClose(ErrPlaybackStopped)
	if closeFn != nil {
		return closeFn()
	}
	return nil
}

func (s *malgoPlaybackStream) Stats() PlaybackStats {
	return s.queue.Stats()
}

func (s *malgoPlaybackStream) Format() PlaybackFormat {
	return s.format
}
