//go:build native && cgo && (darwin || linux || windows)

package microphone

/*
#include <stdlib.h>
*/
import "C"

import (
	"errors"
	"runtime"

	"github.com/gen2brain/malgo"
	"github.com/ipadroid/voxkite/pkg/speech"
)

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

func deviceError(stage string, err error) error {
	code := speech.CodeUnavailable
	if errors.Is(err, malgo.ErrAccessDenied) {
		code = speech.CodeForbidden
	}
	return speech.NewError(code, "microphone: %s failed", stage)
}

func closeContext(ctx *malgo.AllocatedContext) error {
	err := ctx.Uninit()
	ctx.Free()
	if err != nil {
		return deviceError("context close", err)
	}
	return nil
}

// ListDevices lists available capture devices.
func ListDevices() ([]Device, error) { return listDevices(productionBackends()) }

func listDevices(backends []malgo.Backend) ([]Device, error) {
	ctx, err := malgo.InitContext(backends, malgo.ContextConfig{}, nil)
	if err != nil {
		return nil, deviceError("context initialization", err)
	}
	infos, err := ctx.Devices(malgo.Capture)
	if err != nil {
		return nil, errors.Join(deviceError("device enumeration", err), closeContext(ctx))
	}
	devices := make([]Device, 0, len(infos))
	for _, info := range infos {
		devices = append(devices, Device{ID: info.ID.String(), Name: info.Name(), IsDefault: info.IsDefault != 0})
	}
	if err := closeContext(ctx); err != nil {
		return nil, err
	}
	return devices, nil
}

func captureConfig() malgo.DeviceConfig {
	cfg := malgo.DefaultDeviceConfig(malgo.Capture)
	cfg.SampleRate = 16000
	cfg.Capture.Format = malgo.FormatS16
	cfg.Capture.Channels = 1
	cfg.PeriodSizeInMilliseconds = 20
	cfg.Alsa.NoMMap = 1
	return cfg
}

// Open starts capture from the specified device, or the default when empty.
func Open(deviceID string) (*Capture, error) { return openCapture(productionBackends(), deviceID) }

func openCapture(backends []malgo.Backend, deviceID string) (*Capture, error) {
	return newCapture(32000, func(onData func([]byte), onStop func()) (func() error, error) {
		ctx, err := malgo.InitContext(backends, malgo.ContextConfig{}, nil)
		if err != nil {
			return nil, deviceError("context initialization", err)
		}
		cfg := captureConfig()
		if deviceID != "" {
			infos, err := ctx.Devices(malgo.Capture)
			if err != nil {
				return nil, errors.Join(deviceError("device enumeration", err), closeContext(ctx))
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
				return nil, errors.Join(speech.NewError(speech.CodeInvalidArgument, "microphone: unknown device"), closeContext(ctx))
			}
		}
		dev, err := malgo.InitDevice(ctx.Context, cfg, malgo.DeviceCallbacks{Data: func(_ []byte, input []byte, _ uint32) {
			if len(input) != 0 {
				onData(input)
			}
		}, Stop: onStop})
		C.free(cfg.Capture.DeviceID)
		if err != nil {
			return nil, errors.Join(deviceError("device initialization", err), closeContext(ctx))
		}
		if dev.SampleRate() != 16000 || dev.CaptureChannels() != 1 || dev.CaptureFormat() != malgo.FormatS16 {
			dev.Uninit()
			return nil, errors.Join(speech.NewError(speech.CodeUnavailable, "microphone: capture format unavailable"), closeContext(ctx))
		}
		if err := dev.Start(); err != nil {
			dev.Uninit()
			return nil, errors.Join(deviceError("device start", err), closeContext(ctx))
		}
		return func() error {
			err := dev.Stop()
			dev.Uninit()
			var stopErr error
			if err != nil {
				stopErr = deviceError("device stop", err)
			}
			return errors.Join(stopErr, closeContext(ctx))
		}, nil
	})
}
