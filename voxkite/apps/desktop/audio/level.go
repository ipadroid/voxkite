package audio

import (
	"encoding/binary"
	"math"
	"sync"
	"time"
)

const (
	// DefaultLevelInterval 为电平事件最小推送间隔（33ms ≈ 30fps），防止事件风暴。
	DefaultLevelInterval = 33 * time.Millisecond
	// DefaultBarCount 为波形柱状图降采样柱数。
	DefaultBarCount = 24
)

// LevelMetrics 描述降采样后的音频电平快照（不含任何原始 PCM 数据）。
type LevelMetrics struct {
	RMS  float64   `json:"rms"`  // 归一化均方根电平 [0, 1]
	Peak float64   `json:"peak"` // 归一化峰值电平 [0, 1]
	DB   float64   `json:"db"`   // 分贝值 [-60, 0]
	Bars []float64 `json:"bars"` // 降采样后的波形柱高度 [0, 1]
}

// ComputePCM16Level 从小端序 PCM16 字节切片计算 RMS、Peak、dB 与降采样柱状波形。
func ComputePCM16Level(pcm []byte, barCount int) LevelMetrics {
	if barCount <= 0 {
		barCount = DefaultBarCount
	}
	sampleCount := len(pcm) / 2
	bars := make([]float64, barCount)
	if sampleCount == 0 {
		return LevelMetrics{
			RMS:  0,
			Peak: 0,
			DB:   -60,
			Bars: bars,
		}
	}

	var sumSq float64
	var peak float64
	for i := 0; i < sampleCount; i++ {
		raw := int16(binary.LittleEndian.Uint16(pcm[i*2 : i*2+2]))
		v := math.Abs(float64(raw)) / 32768.0
		if v > peak {
			peak = v
		}
		sumSq += v * v

		barIdx := i * barCount / sampleCount
		if barIdx >= barCount {
			barIdx = barCount - 1
		}
		if v > bars[barIdx] {
			bars[barIdx] = v
		}
	}

	rms := math.Sqrt(sumSq / float64(sampleCount))
	db := -60.0
	if rms > 1e-6 {
		db = 20.0 * math.Log10(rms)
		if db < -60.0 {
			db = -60.0
		}
		if db > 0.0 {
			db = 0.0
		}
	}
	// 对低电平柱做轻微动态压缩，让 UI 波形更清晰可辨
	for i := range bars {
		if bars[i] > 0 {
			bars[i] = math.Min(1.0, math.Pow(bars[i], 0.65))
		}
	}

	return LevelMetrics{
		RMS:  math.Min(1.0, rms),
		Peak: math.Min(1.0, peak),
		DB:   db,
		Bars: bars,
	}
}

// LevelThrottler 限制电平事件推送频率不超过设定上限（默认 ≤ 30fps）。
type LevelThrottler struct {
	mu       sync.Mutex
	interval time.Duration
	lastEmit time.Time
	nowFn    func() time.Time
}

// NewLevelThrottler 创建电平限频器。
func NewLevelThrottler(interval time.Duration) *LevelThrottler {
	if interval <= 0 {
		interval = DefaultLevelInterval
	}
	return &LevelThrottler{
		interval: interval,
		nowFn:    time.Now,
	}
}

// Allow 判断当前时刻是否允许发送一次电平事件；若允许则更新上次发送时间。
func (t *LevelThrottler) Allow() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.nowFn()
	if t.lastEmit.IsZero() || now.Sub(t.lastEmit) >= t.interval {
		t.lastEmit = now
		return true
	}
	return false
}

// Reset 重置限频器状态。
func (t *LevelThrottler) Reset() {
	t.mu.Lock()
	t.lastEmit = time.Time{}
	t.mu.Unlock()
}
