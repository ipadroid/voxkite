package audio

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"sync"
	"testing"
	"time"
)

func TestRingBufferOverflowAccounting(t *testing.T) {
	ring, err := NewRingBuffer(4) // 8 字节容量
	if err != nil {
		t.Fatalf("NewRingBuffer failed: %v", err)
	}

	// 写入 6 字节（3 帧）应成功
	if ok := ring.Push([]byte{1, 0, 2, 0, 3, 0}); !ok {
		t.Fatalf("expected initial push to succeed")
	}
	// 再写入 4 字节（超过剩余 2 字节空间）应失败且显式计入溢出
	if ok := ring.Push([]byte{4, 0, 5, 0}); ok {
		t.Fatalf("expected overflow push to fail without blocking")
	}
	// 奇数长度也应失败并计入溢出
	if ok := ring.Push([]byte{9}); ok {
		t.Fatalf("expected odd-length push to fail")
	}

	stats := ring.Stats()
	if stats.OverflowCount != 2 {
		t.Fatalf("expected OverflowCount=2, got %d", stats.OverflowCount)
	}
	if stats.DroppedBytes != 5 {
		t.Fatalf("expected DroppedBytes=5, got %d", stats.DroppedBytes)
	}
	if stats.TotalFrames != 3 {
		t.Fatalf("expected TotalFrames=3, got %d", stats.TotalFrames)
	}

	// 已入队的数据仍应完整可读，且读出后可继续写入（验证环形回绕）
	dst := make([]byte, 6)
	if n := ring.Pop(dst); n != 6 {
		t.Fatalf("expected Pop=6, got %d", n)
	}
	if ok := ring.Push([]byte{6, 0, 7, 0, 8, 0, 9, 0}); !ok {
		t.Fatalf("expected wrap-around push to succeed")
	}
	dst2 := make([]byte, 8)
	if n := ring.Pop(dst2); n != 8 {
		t.Fatalf("expected wrap-around Pop=8, got %d", n)
	}
	if dst2[0] != 6 || dst2[6] != 9 {
		t.Fatalf("unexpected wrap-around data: %v", dst2)
	}
}

func TestManagedCaptureStreamDrainOnStopAndRace(t *testing.T) {
	var emit func([]byte)
	var stopCalled bool
	stream, err := NewManagedCaptureStream(1024, func(onData func([]byte), _ func()) (func() error, error) {
		emit = onData
		return func() error {
			stopCalled = true
			return nil
		}, nil
	})
	if err != nil {
		t.Fatalf("NewManagedCaptureStream failed: %v", err)
	}

	// 并发推入数据并读取
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		chunk := make([]byte, 320)
		for i := 0; i < 20; i++ {
			binary.LittleEndian.PutUint16(chunk[0:2], uint16(i+1))
			emit(chunk)
			time.Sleep(time.Millisecond)
		}
		// 模拟尾段音频推入后立即 Stop
		emit([]byte{0xAA, 0x00, 0xBB, 0x00})
		if err := stream.Stop(); err != nil {
			t.Errorf("Stop failed: %v", err)
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	buf := make([]byte, 640)
	totalBytes := 0
	for {
		n, err := stream.Read(ctx, buf)
		totalBytes += n
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("unexpected Read error: %v", err)
		}
	}
	wg.Wait()

	if !stopCalled {
		t.Fatalf("expected stop callback to be invoked")
	}
	expected := 20*320 + 4
	if totalBytes != expected {
		t.Fatalf("expected drained totalBytes=%d, got %d", expected, totalBytes)
	}
}

func TestManagedCaptureStreamDeviceLost(t *testing.T) {
	var lost func()
	stream, err := NewManagedCaptureStream(64, func(_ func([]byte), onStop func()) (func() error, error) {
		lost = onStop
		return func() error { return nil }, nil
	})
	if err != nil {
		t.Fatalf("NewManagedCaptureStream failed: %v", err)
	}
	lost()
	buf := make([]byte, 64)
	_, err = stream.Read(context.Background(), buf)
	if !errors.Is(err, ErrDeviceUnavailable) {
		t.Fatalf("expected ErrDeviceUnavailable on device loss, got %v", err)
	}
	_ = stream.Stop()
}

func TestComputePCM16LevelAndThrottler(t *testing.T) {
	silent := make([]byte, 320)
	m0 := ComputePCM16Level(silent, 16)
	if m0.RMS != 0 || m0.Peak != 0 || m0.DB != -60 || len(m0.Bars) != 16 {
		t.Fatalf("unexpected silent metrics: %+v", m0)
	}

	tone := make([]byte, 320)
	for i := 0; i < 160; i++ {
		val := int16(16384 * math.Sin(2*math.Pi*float64(i)/16.0))
		binary.LittleEndian.PutUint16(tone[i*2:i*2+2], uint16(val))
	}
	m1 := ComputePCM16Level(tone, 12)
	if m1.RMS <= 0.2 || m1.Peak <= 0.4 || m1.DB <= -20 || len(m1.Bars) != 12 {
		t.Fatalf("unexpected tone metrics: %+v", m1)
	}

	now := time.Unix(1000, 0)
	throttler := NewLevelThrottler(DefaultLevelInterval)
	throttler.nowFn = func() time.Time { return now }
	if !throttler.Allow() {
		t.Fatalf("first emit should be allowed")
	}
	now = now.Add(10 * time.Millisecond)
	if throttler.Allow() {
		t.Fatalf("emit within 33ms should be throttled")
	}
	now = now.Add(25 * time.Millisecond)
	if !throttler.Allow() {
		t.Fatalf("emit after >=33ms should be allowed")
	}
}

func TestMalgoProviderListDevicesSmoke(t *testing.T) {
	p := NewMalgoProvider()
	status := p.GetPermissionStatus()
	if status.Microphone == "" {
		t.Fatalf("expected non-empty permission status")
	}
	_, _ = p.ListInputDevices()
}
