package services

import (
	"encoding/binary"
	"errors"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/apps/desktop/audio"
)

type fakeCaptureProvider struct {
	capacity int
	mu       sync.Mutex
	devices  []audio.Device
	perm     audio.PermissionStatus
	openErr  error
	streams  []*fakeCaptureStream
}

func (f *fakeCaptureProvider) ListInputDevices() ([]audio.Device, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]audio.Device, len(f.devices))
	copy(out, f.devices)
	return out, nil
}

func (f *fakeCaptureProvider) OpenCapture(deviceID string) (audio.CaptureStream, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.openErr != nil {
		return nil, f.openErr
	}
	if deviceID != "" {
		found := false
		for _, d := range f.devices {
			if d.ID == deviceID {
				found = true
				break
			}
		}
		if !found {
			return nil, audio.ErrInvalidDevice
		}
	}
	var emit func([]byte)
	st := &fakeCaptureStream{}
	managed, err := audio.NewManagedCaptureStream(max(4096, f.capacity), func(onData func([]byte), onStop func()) (func() error, error) {
		emit = onData
		st.onStop = onStop
		return func() error {
			st.stopped.Store(true)
			return nil
		}, nil
	})
	if err != nil {
		return nil, err
	}
	st.CaptureStream = managed
	st.emit = emit
	f.streams = append(f.streams, st)
	return st, nil
}

func (f *fakeCaptureProvider) GetPermissionStatus() audio.PermissionStatus {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.perm
}

type fakeCaptureStream struct {
	audio.CaptureStream
	emit    func([]byte)
	onStop  func()
	stopped syncBool
}

type syncBool struct {
	mu sync.Mutex
	v  bool
}

func (b *syncBool) Store(v bool) {
	b.mu.Lock()
	b.v = v
	b.mu.Unlock()
}

func (b *syncBool) Load() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.v
}

func TestAudioServiceDeviceSelectionAndMicTest(t *testing.T) {
	prov := &fakeCaptureProvider{
		devices: []audio.Device{
			{ID: "mic-1", Name: "Built-in Mic", IsDefault: true},
			{ID: "mic-2", Name: "USB Mic", IsDefault: false},
		},
		perm: audio.PermissionStatus{Microphone: "granted"},
	}
	svc := NewAudioService(prov)

	devs, err := svc.ListInputDevices()
	if err != nil || len(devs) != 2 {
		t.Fatalf("ListInputDevices failed: %v, len=%d", err, len(devs))
	}
	if err := svc.SelectInputDevice("unknown"); err == nil {
		t.Fatalf("expected error for unknown device")
	}
	if err := svc.SelectInputDevice("mic-2"); err != nil {
		t.Fatalf("SelectInputDevice failed: %v", err)
	}
	if got := svc.GetSelectedInputDevice(); got != "mic-2" {
		t.Fatalf("expected selected device mic-2, got %q", got)
	}

	var mu sync.Mutex
	var levels []AudioLevelEvent
	svc.SetLevelCallback(func(ev AudioLevelEvent) {
		mu.Lock()
		levels = append(levels, ev)
		mu.Unlock()
	})

	ref, err := svc.StartMicTest()
	if err != nil || ref.SessionID == "" {
		t.Fatalf("StartMicTest failed: %v", err)
	}
	if _, err := svc.StartMicTest(); err == nil {
		t.Fatalf("expected second StartMicTest to return BUSY")
	}

	// 推送一段正弦波音频帧
	tone := make([]byte, 640)
	for i := 0; i < 320; i++ {
		v := int16(12000 * math.Sin(2*math.Pi*float64(i)/16.0))
		binary.LittleEndian.PutUint16(tone[i*2:i*2+2], uint16(v))
	}
	prov.streams[0].emit(tone)

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		cnt := len(levels)
		mu.Unlock()
		if cnt > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	if err := svc.StopMicTest(); err != nil {
		t.Fatalf("StopMicTest failed: %v", err)
	}
	if svc.IsMicTesting() {
		t.Fatalf("expected IsMicTesting=false after stop")
	}
	mu.Lock()
	if len(levels) == 0 || levels[0].RMS <= 0 {
		t.Fatalf("expected non-zero level event, got %+v", levels)
	}
	mu.Unlock()
}

func TestAudioServicePermissionDenied(t *testing.T) {
	prov := &fakeCaptureProvider{
		perm:    audio.PermissionStatus{Microphone: "denied"},
		openErr: audio.ErrPermissionDenied,
	}
	svc := NewAudioService(prov)
	_, err := svc.StartMicTest()
	var svcErr *ServiceError
	if !errors.As(err, &svcErr) || svcErr.Code != "PERMISSION_DENIED" {
		t.Fatalf("expected PERMISSION_DENIED ServiceError, got %v", err)
	}
}
