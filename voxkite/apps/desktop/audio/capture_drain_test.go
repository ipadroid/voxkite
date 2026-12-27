package audio

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func makeSequencedPCM16(startFrame, frameCount int) []byte {
	buf := make([]byte, frameCount*2)
	for i := 0; i < frameCount; i++ {
		binary.LittleEndian.PutUint16(buf[i*2:i*2+2], uint16(startFrame+i))
	}
	return buf
}

func readAllPCM16(t *testing.T, ctx context.Context, stream CaptureStream, chunkBytes int) ([]byte, error) {
	t.Helper()
	var out []byte
	buf := make([]byte, chunkBytes)
	for {
		n, err := stream.Read(ctx, buf)
		if n > 0 {
			out = append(out, buf[:n]...)
		}
		if err != nil {
			return out, err
		}
	}
}

func TestD11Drain_InFlightCallbackCompletesBeforeEOF(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})

	var emit func([]byte)
	var stopOnce sync.Once
	var sink *captureSink

	stream, err := NewManagedCaptureStream(1024, func(onData func([]byte), onStop func()) (func() error, error) {
		sink = newCaptureSink(onData, onStop)
		emit = func(data []byte) {
			if sink.enter() {
				sink.onData(data)
				sink.leave()
			}
		}
		return func() error {
			stopOnce.Do(func() {
				sink.closeAndWait()
			})
			return nil
		}, nil
	})
	if err != nil {
		t.Fatalf("NewManagedCaptureStream failed: %v", err)
	}

	// 先推入前 4 帧
	emit(makeSequencedPCM16(1, 4))

	// 模拟一个已进入回调但尚未完成 Push 的在途帧（第 5~8 帧）
	var inFlightDone sync.WaitGroup
	inFlightDone.Add(1)
	go func() {
		defer inFlightDone.Done()
		if !sink.enter() {
			t.Errorf("expected in-flight callback to enter before Stop")
			return
		}
		close(entered)
		<-release
		sink.onData(makeSequencedPCM16(5, 4))
		sink.leave()
	}()

	<-entered

	// 在途回调尚未完成时发起 Stop；Stop 必须等待在途回调完成再返回
	stopDone := make(chan error, 1)
	go func() {
		stopDone <- stream.Stop()
	}()

	select {
	case err := <-stopDone:
		t.Fatalf("Stop returned early while callback was still in flight: %v", err)
	case <-time.After(20 * time.Millisecond):
	}

	// 放行在途回调，并尝试在 Stop 后再推入不应被接受的新帧
	close(release)
	inFlightDone.Wait()

	if err := <-stopDone; err != nil {
		t.Fatalf("Stop failed: %v", err)
	}

	// Stop 后新增音频必须被拒绝
	emit(makeSequencedPCM16(99, 4))

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	got, err := readAllPCM16(t, ctx, stream, 6)
	if !errors.Is(err, io.EOF) {
		t.Fatalf("expected io.EOF after drain, got %v", err)
	}

	want := makeSequencedPCM16(1, 8)
	if len(got) != len(want) {
		t.Fatalf("drained byte length mismatch: got %d, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("drained byte mismatch at %d: got %d, want %d", i, got[i], want[i])
		}
	}
}

func TestD11Drain_NoNewAudioAcceptedAfterStop(t *testing.T) {
	var emit func([]byte)
	stream, err := NewManagedCaptureStream(128, func(onData func([]byte), _ func()) (func() error, error) {
		emit = onData
		return func() error { return nil }, nil
	})
	if err != nil {
		t.Fatalf("NewManagedCaptureStream failed: %v", err)
	}

	emit(makeSequencedPCM16(10, 6))
	if err := stream.Stop(); err != nil {
		t.Fatalf("Stop failed: %v", err)
	}

	// Stop 之后驱动再次回调推送音频，绝不能进入缓冲区或计入统计
	emit(makeSequencedPCM16(100, 6))
	emit(makeSequencedPCM16(200, 6))

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	got, err := readAllPCM16(t, ctx, stream, 32)
	if !errors.Is(err, io.EOF) {
		t.Fatalf("expected io.EOF, got %v", err)
	}

	want := makeSequencedPCM16(10, 6)
	if len(got) != len(want) {
		t.Fatalf("expected %d bytes before EOF, got %d", len(want), len(got))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("byte mismatch at %d: got %d, want %d", i, got[i], want[i])
		}
	}

	stats := stream.Stats()
	if stats.TotalFrames != 6 {
		t.Fatalf("expected TotalFrames=6, got %d", stats.TotalFrames)
	}
	if stats.OverflowCount != 0 || stats.DroppedBytes != 0 {
		t.Fatalf("expected no overflow/drop on post-stop reject, got %+v", stats)
	}
}

func TestD11Drain_DeviceLostBeforeStopDoesNotSilentlySucceed(t *testing.T) {
	var lost func()
	stream, err := NewManagedCaptureStream(64, func(_ func([]byte), onStop func()) (func() error, error) {
		lost = onStop
		return func() error { return nil }, nil
	})
	if err != nil {
		t.Fatalf("NewManagedCaptureStream failed: %v", err)
	}

	lost()
	// 重复触发设备断开也不得 panic
	lost()

	buf := make([]byte, 32)
	if _, err := stream.Read(context.Background(), buf); !errors.Is(err, ErrDeviceUnavailable) {
		t.Fatalf("expected ErrDeviceUnavailable on Read, got %v", err)
	}

	// 设备已断开后调用 Stop，即使底层 stopFn 返回 nil，也不得静默成功
	if err := stream.Stop(); !errors.Is(err, ErrDeviceUnavailable) {
		t.Fatalf("expected Stop to return ErrDeviceUnavailable after device lost, got %v", err)
	}
}

func TestD11Drain_ConcurrentDeviceLostAndMultiStopNoPanic(t *testing.T) {
	for iter := 0; iter < 50; iter++ {
		var emit func([]byte)
		var lost func()
		var stopCalls atomic.Int32
		stream, err := NewManagedCaptureStream(256, func(onData func([]byte), onStop func()) (func() error, error) {
			emit = onData
			lost = onStop
			return func() error {
				stopCalls.Add(1)
				return nil
			}, nil
		})
		if err != nil {
			t.Fatalf("NewManagedCaptureStream failed: %v", err)
		}

		var wg sync.WaitGroup
		for i := 0; i < 4; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_ = stream.Stop()
			}()
		}
		for i := 0; i < 2; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				lost()
			}()
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				emit(makeSequencedPCM16(j+1, 2))
			}
		}()

		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_, readErr := readAllPCM16(t, ctx, stream, 64)
		cancel()
		wg.Wait()

		if !errors.Is(readErr, io.EOF) && !errors.Is(readErr, ErrDeviceUnavailable) {
			t.Fatalf("iter %d: unexpected Read error: %v", iter, readErr)
		}
		if stopCalls.Load() != 1 {
			t.Fatalf("iter %d: expected stopFn called once, got %d", iter, stopCalls.Load())
		}
	}
}

func TestD11Drain_CallbackGateNonBlockingAndZeroAlloc(t *testing.T) {
	gate := newCallbackGate()
	allocs := testing.AllocsPerRun(100, func() {
		if gate.enter() {
			gate.leave()
		}
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocs for callbackGate enter/leave, got %.2f", allocs)
	}

	gate.closeAndWait()
	if gate.enter() {
		t.Fatalf("expected enter to return false after closeAndWait")
	}
	// 重复 closeAndWait 不得阻塞或 panic
	gate.closeAndWait()
}

func TestD11Drain_DictationCapacityHelper(t *testing.T) {
	if got := normalizeCaptureCapacityFrames(0); got != DefaultRingCapacityFrames {
		t.Fatalf("expected DefaultRingCapacityFrames=%d, got %d", DefaultRingCapacityFrames, got)
	}
	if got := normalizeCaptureCapacityFrames(dictationRingCapacityFrames); got != dictationRingCapacityFrames {
		t.Fatalf("expected dictationRingCapacityFrames=%d, got %d", dictationRingCapacityFrames, got)
	}
}
