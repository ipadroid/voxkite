package audio

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
)

var (
	// ErrPlaybackStopped 表示播放流已被显式停止。
	ErrPlaybackStopped = errors.New("audio: playback stopped")
	// ErrInvalidFormat 表示音频播放格式不支持或参数非法。
	ErrInvalidFormat = errors.New("audio: invalid playback format")
	// ErrInvalidWAV 表示 WAV 容器头无效或非 PCM16 格式。
	ErrInvalidWAV = errors.New("audio: invalid PCM16 WAV payload")
)

// PlaybackFormat 描述输出音频流的 PCM 格式参数。
type PlaybackFormat struct {
	SampleRate    int `json:"sampleRate"`
	Channels      int `json:"channels"`
	BitsPerSample int `json:"bitsPerSample"`
}

// Validate 校验播放格式是否为合法 PCM16 参数。
func (f PlaybackFormat) Validate() error {
	if f.SampleRate <= 0 || f.SampleRate > 192000 {
		return fmt.Errorf("%w: unsupported sample rate %d", ErrInvalidFormat, f.SampleRate)
	}
	if f.Channels < 1 || f.Channels > 2 {
		return fmt.Errorf("%w: unsupported channels %d", ErrInvalidFormat, f.Channels)
	}
	if f.BitsPerSample != 16 {
		return fmt.Errorf("%w: unsupported bits per sample %d", ErrInvalidFormat, f.BitsPerSample)
	}
	return nil
}

// BytesPerFrame 返回单帧 PCM16 字节数（Channels * 2）。
func (f PlaybackFormat) BytesPerFrame() int {
	return f.Channels * 2
}

// PlaybackStats 记录播放过程中的字节数、队列占用与欠载计数。
type PlaybackStats struct {
	PlayedBytes   uint64 `json:"playedBytes"`
	PlayedFrames  uint64 `json:"playedFrames"`
	QueuedBytes   uint64 `json:"queuedBytes"`
	UnderrunCount uint64 `json:"underrunCount"`
}

// PlaybackStream 表示一个已打开的实时音频输出流。
type PlaybackStream interface {
	Write(ctx context.Context, pcm []byte) error
	Drain(ctx context.Context) error
	Stop() error
	Stats() PlaybackStats
	Format() PlaybackFormat
}

// PlaybackProvider 定义供 SynthesisService 复用的音频输出设备枚举与播放流抽象。
type PlaybackProvider interface {
	ListOutputDevices() ([]Device, error)
	OpenPlayback(deviceID string, format PlaybackFormat) (PlaybackStream, error)
}

// BoundedPCMQueue 是有界流式 PCM 播放队列：
// 写入端在队列满时可受 ctx 控制地背压等待；音频回调端读取绝不阻塞，Stop 时立即清空并解除所有等待。
type BoundedPCMQueue struct {
	mu            sync.Mutex
	spaceCh       chan struct{}
	drainedCh     chan struct{}
	data          []byte
	head          int
	tail          int
	size          int
	capacity      int
	frameBytes    int
	closed        bool
	stopErr       error
	drainMarked   bool
	drained       bool
	playedBytes   atomic.Uint64
	underrunCount atomic.Uint64
}

// NewBoundedPCMQueue 构造容量为 capacityBytes（按 frameBytes 对齐）的有界播放队列。
func NewBoundedPCMQueue(capacityBytes, frameBytes int) (*BoundedPCMQueue, error) {
	if frameBytes <= 0 {
		return nil, fmt.Errorf("%w: invalid frame bytes %d", ErrInvalidFormat, frameBytes)
	}
	aligned := (capacityBytes / frameBytes) * frameBytes
	if aligned < frameBytes*64 {
		aligned = frameBytes * 64
	}
	return &BoundedPCMQueue{
		spaceCh:    make(chan struct{}, 1),
		drainedCh:  make(chan struct{}),
		data:       make([]byte, aligned),
		capacity:   aligned,
		frameBytes: frameBytes,
	}, nil
}

func (q *BoundedPCMQueue) signalSpace() {
	select {
	case q.spaceCh <- struct{}{}:
	default:
	}
}

func (q *BoundedPCMQueue) markDrainedLocked() {
	if !q.drained {
		q.drained = true
		close(q.drainedCh)
	}
}

// Push 将 PCM16 数据写入有界队列；队列满时阻塞等待消费或取消/停止。
func (q *BoundedPCMQueue) Push(ctx context.Context, pcm []byte) error {
	if len(pcm) == 0 {
		return nil
	}
	if len(pcm)%q.frameBytes != 0 {
		return fmt.Errorf("%w: unaligned PCM length %d", ErrInvalidFormat, len(pcm))
	}

	offset := 0
	for offset < len(pcm) {
		q.mu.Lock()
		if q.closed {
			err := q.stopErr
			if err == nil {
				err = ErrPlaybackStopped
			}
			q.mu.Unlock()
			return err
		}
		if q.drainMarked {
			q.mu.Unlock()
			return ErrPlaybackStopped
		}

		avail := q.capacity - q.size
		if avail >= q.frameBytes {
			toWrite := len(pcm) - offset
			if toWrite > avail {
				toWrite = (avail / q.frameBytes) * q.frameBytes
			}
			first := copy(q.data[q.tail:], pcm[offset:offset+toWrite])
			if first < toWrite {
				copy(q.data[0:], pcm[offset+first:offset+toWrite])
			}
			q.tail = (q.tail + toWrite) % q.capacity
			q.size += toWrite
			offset += toWrite
			q.mu.Unlock()
			continue
		}
		q.mu.Unlock()

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-q.spaceCh:
		}
	}
	return nil
}

// PopNonBlocking 供底层音频回调线程调用，从队列拷贝最多 len(dst) 字节到 dst，绝不阻塞。
// 不足部分填充静音（0），若已请求 Drain 且队列为空则触发排空完成通知。
func (q *BoundedPCMQueue) PopNonBlocking(dst []byte) int {
	if len(dst) == 0 {
		return 0
	}
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		clear(dst)
		return 0
	}

	toRead := (len(dst) / q.frameBytes) * q.frameBytes
	if toRead > q.size {
		toRead = q.size
	}
	if toRead > 0 {
		first := copy(dst[:toRead], q.data[q.head:])
		if first < toRead {
			copy(dst[first:toRead], q.data[0:toRead-first])
		}
		q.head = (q.head + toRead) % q.capacity
		q.size -= toRead
		q.playedBytes.Add(uint64(toRead))
		q.signalSpace()
	}
	if toRead < len(dst) {
		clear(dst[toRead:])
		if !q.drainMarked && toRead == 0 {
			q.underrunCount.Add(1)
		}
	}
	if q.drainMarked && q.size == 0 {
		q.markDrainedLocked()
	}
	q.mu.Unlock()
	return toRead
}

// MarkDrainAndWait 标记写入结束并等待队列中已写入的所有 PCM 播完，或因停止/取消返回。
func (q *BoundedPCMQueue) MarkDrainAndWait(ctx context.Context) error {
	q.mu.Lock()
	if q.closed {
		err := q.stopErr
		if err == nil {
			err = ErrPlaybackStopped
		}
		q.mu.Unlock()
		return err
	}
	q.drainMarked = true
	if q.size == 0 {
		q.markDrainedLocked()
	}
	drainedCh := q.drainedCh
	q.mu.Unlock()

	select {
	case <-drainedCh:
		q.mu.Lock()
		closed := q.closed
		err := q.stopErr
		q.mu.Unlock()
		if closed {
			if err != nil {
				return err
			}
			return ErrPlaybackStopped
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ClearAndClose 立即清空未播放队列并唤醒所有等待协程，防止 Stop 后漏播或死锁。
func (q *BoundedPCMQueue) ClearAndClose(reason error) {
	q.mu.Lock()
	if !q.closed {
		q.closed = true
		q.stopErr = reason
		q.head = 0
		q.tail = 0
		q.size = 0
		q.markDrainedLocked()
		q.signalSpace()
	}
	q.mu.Unlock()
}

// Stats 返回队列当前的播放统计快照。
func (q *BoundedPCMQueue) Stats() PlaybackStats {
	q.mu.Lock()
	queued := uint64(q.size)
	q.mu.Unlock()
	played := q.playedBytes.Load()
	return PlaybackStats{
		PlayedBytes:   played,
		PlayedFrames:  played / uint64(q.frameBytes),
		QueuedBytes:   queued,
		UnderrunCount: q.underrunCount.Load(),
	}
}

// ParseWAVPCM16 解析标准 RIFF/WAVE PCM16 字节流，返回音频格式与纯 PCM16 负载。
func ParseWAVPCM16(wav []byte) (PlaybackFormat, []byte, error) {
	if len(wav) < 44 {
		return PlaybackFormat{}, nil, fmt.Errorf("%w: header too short (%d bytes)", ErrInvalidWAV, len(wav))
	}
	if !bytes.Equal(wav[0:4], []byte("RIFF")) || !bytes.Equal(wav[8:12], []byte("WAVE")) {
		return PlaybackFormat{}, nil, fmt.Errorf("%w: missing RIFF/WAVE signature", ErrInvalidWAV)
	}

	var (
		hasFmt  bool
		hasData bool
		format  PlaybackFormat
		pcm     []byte
	)

	offset := 12
	for offset+8 <= len(wav) {
		chunkID := wav[offset : offset+4]
		chunkSize := int(binary.LittleEndian.Uint32(wav[offset+4 : offset+8]))
		payloadStart := offset + 8
		payloadEnd := payloadStart + chunkSize
		if payloadEnd > len(wav) || chunkSize < 0 {
			return PlaybackFormat{}, nil, fmt.Errorf("%w: truncated chunk %q", ErrInvalidWAV, string(chunkID))
		}
		payload := wav[payloadStart:payloadEnd]

		switch string(chunkID) {
		case "fmt ":
			if len(payload) < 16 {
				return PlaybackFormat{}, nil, fmt.Errorf("%w: fmt chunk too short", ErrInvalidWAV)
			}
			audioFormat := binary.LittleEndian.Uint16(payload[0:2])
			channels := int(binary.LittleEndian.Uint16(payload[2:4]))
			sampleRate := int(binary.LittleEndian.Uint32(payload[4:8]))
			bitsPerSample := int(binary.LittleEndian.Uint16(payload[14:16]))
			if audioFormat != 1 {
				return PlaybackFormat{}, nil, fmt.Errorf("%w: unsupported audio format %d (expected PCM=1)", ErrInvalidWAV, audioFormat)
			}
			format = PlaybackFormat{
				SampleRate:    sampleRate,
				Channels:      channels,
				BitsPerSample: bitsPerSample,
			}
			if err := format.Validate(); err != nil {
				return PlaybackFormat{}, nil, fmt.Errorf("%w: %v", ErrInvalidWAV, err)
			}
			hasFmt = true
		case "data":
			pcm = payload
			hasData = true
		}

		// RIFF chunk 按偶数字节对齐，奇数长度后存在 1 字节填充。
		next := payloadEnd + (chunkSize & 1)
		if next <= offset {
			break
		}
		offset = next
		if hasFmt && hasData {
			break
		}
	}

	if !hasFmt || !hasData {
		return PlaybackFormat{}, nil, fmt.Errorf("%w: missing fmt or data chunk", ErrInvalidWAV)
	}
	if len(pcm)%format.BytesPerFrame() != 0 {
		return PlaybackFormat{}, nil, fmt.Errorf("%w: data length %d not aligned to frame size %d", ErrInvalidWAV, len(pcm), format.BytesPerFrame())
	}
	return format, pcm, nil
}

// WriteWAVHeader 向 w 写入 44 字节标准 RIFF/WAVE PCM16 文件头。
func WriteWAVHeader(w io.Writer, format PlaybackFormat, dataBytes uint32) error {
	if err := format.Validate(); err != nil {
		return err
	}
	var hdr [44]byte
	copy(hdr[0:4], "RIFF")
	binary.LittleEndian.PutUint32(hdr[4:8], 36+dataBytes)
	copy(hdr[8:12], "WAVE")
	copy(hdr[12:16], "fmt ")
	binary.LittleEndian.PutUint32(hdr[16:20], 16)
	binary.LittleEndian.PutUint16(hdr[20:22], 1) // PCM
	binary.LittleEndian.PutUint16(hdr[22:24], uint16(format.Channels))
	binary.LittleEndian.PutUint32(hdr[24:28], uint32(format.SampleRate))
	byteRate := uint32(format.SampleRate * format.Channels * (format.BitsPerSample / 8))
	binary.LittleEndian.PutUint32(hdr[28:32], byteRate)
	blockAlign := uint16(format.Channels * (format.BitsPerSample / 8))
	binary.LittleEndian.PutUint16(hdr[32:34], blockAlign)
	binary.LittleEndian.PutUint16(hdr[34:36], uint16(format.BitsPerSample))
	copy(hdr[36:40], "data")
	binary.LittleEndian.PutUint32(hdr[40:44], dataBytes)
	_, err := w.Write(hdr[:])
	return err
}

// EncodeWAVPCM16 将纯 PCM16 数据封装为完整的 RIFF/WAVE 字节切片。
func EncodeWAVPCM16(format PlaybackFormat, pcm []byte) ([]byte, error) {
	if err := format.Validate(); err != nil {
		return nil, err
	}
	if len(pcm)%format.BytesPerFrame() != 0 {
		return nil, fmt.Errorf("%w: unaligned PCM length %d", ErrInvalidFormat, len(pcm))
	}
	if uint64(len(pcm)) > uint64(^uint32(0)-36) {
		return nil, fmt.Errorf("%w: PCM payload exceeds 4GiB WAV limit", ErrInvalidFormat)
	}
	buf := bytes.NewBuffer(make([]byte, 0, 44+len(pcm)))
	if err := WriteWAVHeader(buf, format, uint32(len(pcm))); err != nil {
		return nil, err
	}
	buf.Write(pcm)
	return buf.Bytes(), nil
}
