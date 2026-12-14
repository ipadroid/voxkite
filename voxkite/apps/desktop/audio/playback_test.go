package audio

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"testing"
	"time"
)

func TestPlaybackBoundedQueueSequentialAndDrain(t *testing.T) {
	q, err := NewBoundedPCMQueue(512, 2)
	if err != nil {
		t.Fatalf("NewBoundedPCMQueue failed: %v", err)
	}

	// 写入超过队列容量的数据，验证生产者/消费者并发背压与顺序完整性。
	totalBytes := 2048
	src := make([]byte, totalBytes)
	for i := 0; i < totalBytes; i += 2 {
		binary.LittleEndian.PutUint16(src[i:i+2], uint16(i/2))
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	writeDone := make(chan error, 1)
	go func() {
		if err := q.Push(ctx, src); err != nil {
			writeDone <- err
			return
		}
		writeDone <- q.MarkDrainAndWait(ctx)
	}()

	var got []byte
	buf := make([]byte, 128)
	for len(got) < totalBytes {
		n := q.PopNonBlocking(buf)
		if n > 0 {
			got = append(got, buf[:n]...)
		} else {
			time.Sleep(time.Millisecond)
		}
	}
	// 再触发一次回调使 Drain 感知队列已空。
	q.PopNonBlocking(buf)

	if err := <-writeDone; err != nil {
		t.Fatalf("Push/Drain failed: %v", err)
	}
	if !bytes.Equal(got, src) {
		t.Fatalf("played bytes mismatch: got %d bytes, want %d bytes", len(got), len(src))
	}
	stats := q.Stats()
	if stats.PlayedBytes != uint64(totalBytes) || stats.QueuedBytes != 0 {
		t.Fatalf("unexpected stats: %+v", stats)
	}
}

func TestPlaybackStopClearsQueueImmediately(t *testing.T) {
	q, err := NewBoundedPCMQueue(256, 2)
	if err != nil {
		t.Fatalf("NewBoundedPCMQueue failed: %v", err)
	}

	// 填满队列后再次写入应当阻塞，直到 ClearAndClose 立即唤醒并清空队列。
	full := make([]byte, 256)
	for i := range full {
		full[i] = 0x5A
	}
	if err := q.Push(context.Background(), full); err != nil {
		t.Fatalf("initial Push failed: %v", err)
	}

	blockedErr := make(chan error, 1)
	go func() {
		blockedErr <- q.Push(context.Background(), make([]byte, 64))
	}()

	time.Sleep(15 * time.Millisecond)
	q.ClearAndClose(ErrPlaybackStopped)

	select {
	case err := <-blockedErr:
		if !errors.Is(err, ErrPlaybackStopped) {
			t.Fatalf("expected ErrPlaybackStopped, got %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("blocked Push did not unblock on ClearAndClose")
	}

	// 清空后回调读取必须只产出静音且不再漏播残留数据。
	out := make([]byte, 64)
	for i := range out {
		out[i] = 0xFF
	}
	n := q.PopNonBlocking(out)
	if n != 0 {
		t.Fatalf("expected 0 bytes read after stop, got %d", n)
	}
	for i, b := range out {
		if b != 0 {
			t.Fatalf("expected silence byte 0 at index %d, got %d", i, b)
		}
	}
	if q.Stats().QueuedBytes != 0 {
		t.Fatalf("expected 0 queued bytes after stop, got %d", q.Stats().QueuedBytes)
	}
}

func TestPlaybackWAVRoundTripAndExtraChunks(t *testing.T) {
	format := PlaybackFormat{SampleRate: 24000, Channels: 1, BitsPerSample: 16}
	pcm := []byte{0x01, 0x02, 0x03, 0x04, 0x10, 0x20, 0x30, 0x40}

	wav, err := EncodeWAVPCM16(format, pcm)
	if err != nil {
		t.Fatalf("EncodeWAVPCM16 failed: %v", err)
	}
	gotFmt, gotPCM, err := ParseWAVPCM16(wav)
	if err != nil {
		t.Fatalf("ParseWAVPCM16 failed: %v", err)
	}
	if gotFmt != format || !bytes.Equal(gotPCM, pcm) {
		t.Fatalf("WAV roundtrip mismatch: fmt=%+v pcm=%x", gotFmt, gotPCM)
	}

	// 构造含额外 LIST chunk（奇数长度测试对齐）的合法 WAV。
	var custom bytes.Buffer
	custom.WriteString("RIFF")
	_ = binary.Write(&custom, binary.LittleEndian, uint32(0))
	custom.WriteString("WAVE")
	custom.WriteString("fmt ")
	_ = binary.Write(&custom, binary.LittleEndian, uint32(16))
	_ = binary.Write(&custom, binary.LittleEndian, uint16(1))
	_ = binary.Write(&custom, binary.LittleEndian, uint16(1))
	_ = binary.Write(&custom, binary.LittleEndian, uint32(24000))
	_ = binary.Write(&custom, binary.LittleEndian, uint32(48000))
	_ = binary.Write(&custom, binary.LittleEndian, uint16(2))
	_ = binary.Write(&custom, binary.LittleEndian, uint16(16))
	custom.WriteString("LIST")
	_ = binary.Write(&custom, binary.LittleEndian, uint32(5))
	custom.WriteString("abcde")
	custom.WriteByte(0) // pad
	custom.WriteString("data")
	_ = binary.Write(&custom, binary.LittleEndian, uint32(len(pcm)))
	custom.Write(pcm)
	raw := custom.Bytes()
	binary.LittleEndian.PutUint32(raw[4:8], uint32(len(raw)-8))

	gotFmt2, gotPCM2, err := ParseWAVPCM16(raw)
	if err != nil {
		t.Fatalf("ParseWAVPCM16 with LIST chunk failed: %v", err)
	}
	if gotFmt2 != format || !bytes.Equal(gotPCM2, pcm) {
		t.Fatalf("custom WAV mismatch: fmt=%+v pcm=%x", gotFmt2, gotPCM2)
	}

	if _, _, err := ParseWAVPCM16([]byte("not a wav")); !errors.Is(err, ErrInvalidWAV) {
		t.Fatalf("expected ErrInvalidWAV, got %v", err)
	}
}

func TestPlaybackNativeListOutputDevices(t *testing.T) {
	provider := NewMalgoPlaybackProvider()
	devices, err := provider.ListOutputDevices()
	if err != nil {
		if errors.Is(err, ErrDeviceUnavailable) {
			t.Skipf("output devices unavailable in current environment: %v", err)
		}
		t.Fatalf("ListOutputDevices failed: %v", err)
	}
	t.Logf("detected %d output device(s)", len(devices))
	for _, d := range devices {
		if d.ID == "" || d.Name == "" {
			t.Fatalf("invalid device entry: %+v", d)
		}
	}
}
