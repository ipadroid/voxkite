//go:build native && cgo && (darwin || linux || windows)

package microphone

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/gen2brain/malgo"
	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestNullCapture(t *testing.T) {
	backends := []malgo.Backend{malgo.BackendNull}
	devices, err := listDevices(backends)
	if err != nil || len(devices) == 0 {
		t.Fatalf("enumerate: %v, %d devices", err, len(devices))
	}
	if devices[0].ID == "" {
		t.Fatal("empty device ID")
	}
	if _, err := openCapture(backends, "invalid-sensitive-id"); speech.CodeOf(err) != speech.CodeInvalidArgument || strings.Contains(err.Error(), "invalid-sensitive-id") {
		t.Fatalf("invalid ID: %v", err)
	}
	for _, device := range []struct {
		name string
		id   string
	}{{"selected", devices[0].ID}, {"default", ""}} {
		t.Run(device.name, func(t *testing.T) { checkNullCapture(t, backends, device.id) })
	}
}

func checkNullCapture(t *testing.T, backends []malgo.Backend, deviceID string) {
	t.Helper()
	c, err := openCapture(backends, deviceID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := c.Stop(); err != nil {
			t.Errorf("stop capture: %v", err)
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	buf := make([]byte, 640)
	n, err := c.Read(ctx, buf)
	if err != nil || n < 2 || n%2 != 0 {
		t.Fatalf("read: %d, %v", n, err)
	}
	for _, b := range buf[:n] {
		if b != 0 {
			t.Fatal("Null backend did not deliver silence")
		}
	}
	if err := c.Stop(); err != nil {
		t.Fatal(err)
	}
	for {
		n, err = c.Read(ctx, buf)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil || n < 2 || n%2 != 0 {
			t.Fatalf("drain: %d, %v", n, err)
		}
	}
	if err := c.Stop(); err != nil {
		t.Fatal(err)
	}
}

func TestCaptureConfigAndErrors(t *testing.T) {
	backends := productionBackends()
	if len(backends) == 0 {
		t.Fatal("production backends are unspecified")
	}
	for _, backend := range backends {
		if backend == malgo.BackendNull {
			t.Fatal("production backends include the Null device")
		}
	}
	cfg := captureConfig()
	if cfg.SampleRate != 16000 || cfg.Capture.Channels != 1 || cfg.Capture.Format != malgo.FormatS16 || cfg.PeriodSizeInMilliseconds != 20 || cfg.Alsa.NoMMap != 1 {
		t.Fatalf("unexpected config: %+v", cfg)
	}
	for _, tc := range []struct {
		err  error
		code speech.Code
	}{{malgo.ErrAccessDenied, speech.CodeForbidden}, {errors.New("secret/path"), speech.CodeUnavailable}} {
		err := deviceError("start", tc.err)
		if speech.CodeOf(err) != tc.code || strings.Contains(err.Error(), "secret/path") {
			t.Fatalf("mapped error: %v", err)
		}
	}
}
