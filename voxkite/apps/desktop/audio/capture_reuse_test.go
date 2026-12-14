//go:build cgo && (darwin || linux || windows)

package audio

import (
	"context"
	"errors"
	"io"
	"sort"
	"testing"
	"time"
)

func requireNativeMicOrSkip(t *testing.T, p *MalgoProvider) {
	t.Helper()
	perm := p.GetPermissionStatus()
	if perm.Microphone == "denied" {
		t.Skipf("microphone permission denied: %s", perm.Detail)
	}
	devs, err := p.ListInputDevices()
	if err != nil || len(devs) == 0 {
		t.Skipf("no capture device available (err=%v, count=%d)", err, len(devs))
	}
}

func percentileDuration(sorted []time.Duration, p float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(float64(len(sorted)-1) * p)
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

func meanDuration(vals []time.Duration) time.Duration {
	if len(vals) == 0 {
		return 0
	}
	var sum time.Duration
	for _, v := range vals {
		sum += v
	}
	return sum / time.Duration(len(vals))
}

func TestMalgoProviderWarmupReuseAndIdleTimeout(t *testing.T) {
	p := NewMalgoProvider()
	defer func() { _ = p.Close() }()
	requireNativeMicOrSkip(t, p)

	// 配置较短的空闲回收超时，验证自动回收
	p.SetIdleTimeout(180 * time.Millisecond)

	if err := p.Warmup(""); err != nil {
		t.Fatalf("Warmup failed: %v", err)
	}
	m := p.Metrics()
	if !m.ContextActive || !m.DeviceWarm || m.IsCapturing {
		t.Fatalf("unexpected metrics after Warmup: %+v", m)
	}

	// 第一次 OpenCapture 应命中预热复用
	s1, err := p.OpenCapture("")
	if err != nil {
		t.Fatalf("OpenCapture 1 failed: %v", err)
	}
	m1 := p.Metrics()
	if !m1.WarmReused || !m1.IsCapturing || m1.WarmStartCount != 1 {
		t.Fatalf("expected warm reuse on first OpenCapture after Warmup, got %+v", m1)
	}
	if err := s1.Stop(); err != nil {
		t.Fatalf("Stop 1 failed: %v", err)
	}
	if mAfterStop := p.Metrics(); mAfterStop.IsCapturing {
		t.Fatalf("expected IsCapturing=false after Stop, got %+v", mAfterStop)
	}

	// 在超时前再次 OpenCapture 应继续热复用
	s2, err := p.OpenCapture("")
	if err != nil {
		t.Fatalf("OpenCapture 2 failed: %v", err)
	}
	m2 := p.Metrics()
	if !m2.WarmReused || m2.WarmStartCount != 2 {
		t.Fatalf("expected warm reuse on second OpenCapture, got %+v", m2)
	}
	if err := s2.Stop(); err != nil {
		t.Fatalf("Stop 2 failed: %v", err)
	}

	// 等待超过 IdleTimeout，验证底层上下文与设备句柄被自动回收
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if !p.Metrics().ContextActive && !p.Metrics().DeviceWarm {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	mIdle := p.Metrics()
	if mIdle.ContextActive || mIdle.DeviceWarm || mIdle.IsCapturing {
		t.Fatalf("expected context and device to be reclaimed after IdleTimeout, got %+v", mIdle)
	}

	// 回收后再次启动应走冷启动
	s3, err := p.OpenCapture("")
	if err != nil {
		t.Fatalf("OpenCapture 3 failed: %v", err)
	}
	m3 := p.Metrics()
	if m3.WarmReused || m3.ColdStartCount < 1 {
		t.Fatalf("expected cold start after idle reclaim, got %+v", m3)
	}
	_ = s3.Stop()
}

func TestMalgoProviderNoBackgroundRecordingAfterStop(t *testing.T) {
	p := NewMalgoProvider()
	defer func() { _ = p.Close() }()
	requireNativeMicOrSkip(t, p)

	stream, err := p.OpenCapture("")
	if err != nil {
		t.Fatalf("OpenCapture failed: %v", err)
	}

	// 读一小段音频确认采集链路活跃
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	buf := make([]byte, 640)
	_, readErr := stream.Read(ctx, buf)
	cancel()
	if readErr != nil && !errors.Is(readErr, context.DeadlineExceeded) {
		t.Fatalf("unexpected Read error during capture: %v", readErr)
	}

	if err := stream.Stop(); err != nil {
		t.Fatalf("Stop failed: %v", err)
	}

	// 排空停止前已入队的尾音帧
	drainCtx, drainCancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	for {
		_, err := stream.Read(drainCtx, buf)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("unexpected drain Read error: %v", err)
		}
	}
	drainCancel()

	statsAtStop := stream.Stats()
	if p.Metrics().IsCapturing {
		t.Fatalf("expected IsCapturing=false immediately after Stop")
	}

	// 停止后持续等待 200ms，并尝试向当前 activeSink 注入（应为 nil）
	time.Sleep(200 * time.Millisecond)
	if sink := p.activeSink.Load(); sink != nil {
		t.Fatalf("expected activeSink to be nil after Stop")
	}

	statsLater := stream.Stats()
	if statsLater.TotalFrames != statsAtStop.TotalFrames {
		t.Fatalf("background frames captured after Stop! atStop=%d later=%d", statsAtStop.TotalFrames, statsLater.TotalFrames)
	}
}

func TestMalgoProviderInvalidateAndSystemWakeRecovery(t *testing.T) {
	p := NewMalgoProvider()
	defer func() { _ = p.Close() }()
	requireNativeMicOrSkip(t, p)

	if err := p.Warmup(""); err != nil {
		t.Fatalf("Warmup failed: %v", err)
	}
	beforeReset := p.Metrics().ResetCount

	// 模拟系统唤醒，强制失效预热状态
	p.HandleSystemWake()
	m := p.Metrics()
	if m.ContextActive || m.DeviceWarm {
		t.Fatalf("expected HandleSystemWake to clear active context/device, got %+v", m)
	}
	if m.ResetCount <= beforeReset {
		t.Fatalf("expected ResetCount to increment on HandleSystemWake, before=%d after=%d", beforeReset, m.ResetCount)
	}

	// 唤醒后重新启动应能自愈重建
	s1, err := p.OpenCapture("")
	if err != nil {
		t.Fatalf("OpenCapture after system wake failed: %v", err)
	}
	if s1Metrics := p.Metrics(); s1Metrics.WarmReused || !s1Metrics.IsCapturing {
		t.Fatalf("expected cold rebuild after system wake, got %+v", s1Metrics)
	}

	// 模拟采集中途发生权限/设备失效标记，停止后绝不复用脏句柄
	p.Invalidate("device_changed")
	if err := s1.Stop(); err != nil {
		t.Fatalf("Stop after Invalidate failed: %v", err)
	}
	mAfter := p.Metrics()
	if mAfter.ContextActive || mAfter.DeviceWarm {
		t.Fatalf("expected dirty context/device not to be retained after Stop, got %+v", mAfter)
	}

	// 下一次采集应干净重建
	s2, err := p.OpenCapture("")
	if err != nil {
		t.Fatalf("OpenCapture recovery failed: %v", err)
	}
	_ = s2.Stop()
}

func TestMalgoProviderRepeatedStartStop20Rounds(t *testing.T) {
	p := NewMalgoProvider()
	defer func() { _ = p.Close() }()
	requireNativeMicOrSkip(t, p)

	const rounds = 20
	for i := 0; i < rounds; i++ {
		s, err := p.OpenCapture("")
		if err != nil {
			t.Fatalf("round %d OpenCapture failed: %v", i, err)
		}
		if err := s.Stop(); err != nil {
			t.Fatalf("round %d Stop failed: %v", i, err)
		}
	}

	m := p.Metrics()
	if m.IsCapturing {
		t.Fatalf("expected IsCapturing=false after %d rounds", rounds)
	}
	if m.WarmStartCount < rounds-1 {
		t.Fatalf("expected at least %d warm starts, got %d (metrics=%+v)", rounds-1, m.WarmStartCount, m)
	}
	t.Logf("20 rounds start/stop completed: cold=%d warm=%d lastCold=%v lastWarm=%v",
		m.ColdStartCount, m.WarmStartCount, m.LastColdStartLatency, m.LastWarmStartLatency)
}

func TestMalgoProviderColdVsWarmBenchmarkAB(t *testing.T) {
	pCheck := NewMalgoProvider()
	requireNativeMicOrSkip(t, pCheck)
	_ = pCheck.Close()

	const samples = 10

	// A 组：纯冷启动（禁用上下文与设备复用）
	coldLatencies := make([]time.Duration, 0, samples)
	coldProv := NewMalgoProvider()
	coldProv.SetIdleTimeout(-1)
	defer func() { _ = coldProv.Close() }()

	for i := 0; i < samples; i++ {
		s, err := coldProv.OpenCapture("")
		if err != nil {
			t.Fatalf("cold OpenCapture %d failed: %v", i, err)
		}
		m := coldProv.Metrics()
		if m.WarmReused {
			t.Fatalf("cold provider unexpectedly reused warm context on sample %d", i)
		}
		coldLatencies = append(coldLatencies, m.StartLatency)
		if err := s.Stop(); err != nil {
			t.Fatalf("cold Stop %d failed: %v", i, err)
		}
	}

	// B 组：预热后热复用启动
	warmLatencies := make([]time.Duration, 0, samples)
	warmProv := NewMalgoProvider()
	defer func() { _ = warmProv.Close() }()
	if err := warmProv.Warmup(""); err != nil {
		t.Fatalf("warmProv Warmup failed: %v", err)
	}

	for i := 0; i < samples; i++ {
		s, err := warmProv.OpenCapture("")
		if err != nil {
			t.Fatalf("warm OpenCapture %d failed: %v", i, err)
		}
		m := warmProv.Metrics()
		if !m.WarmReused {
			t.Fatalf("warm provider expected WarmReused=true on sample %d", i)
		}
		warmLatencies = append(warmLatencies, m.StartLatency)
		if err := s.Stop(); err != nil {
			t.Fatalf("warm Stop %d failed: %v", i, err)
		}
	}

	coldSorted := append([]time.Duration(nil), coldLatencies...)
	warmSorted := append([]time.Duration(nil), warmLatencies...)
	sort.Slice(coldSorted, func(i, j int) bool { return coldSorted[i] < coldSorted[j] })
	sort.Slice(warmSorted, func(i, j int) bool { return warmSorted[i] < warmSorted[j] })

	coldMean := meanDuration(coldSorted)
	coldP50 := percentileDuration(coldSorted, 0.50)
	coldP95 := percentileDuration(coldSorted, 0.95)

	warmMean := meanDuration(warmSorted)
	warmP50 := percentileDuration(warmSorted, 0.50)
	warmP95 := percentileDuration(warmSorted, 0.95)

	speedup := float64(coldMean) / float64(warmMean)
	t.Logf("A/B Capture Start Latency (%d samples): COLD[mean=%v p50=%v p95=%v] vs WARM[mean=%v p50=%v p95=%v] speedup=%.2fx",
		samples, coldMean, coldP50, coldP95, warmMean, warmP50, warmP95, speedup)

	if warmMean >= coldMean {
		t.Fatalf("expected warmMean (%v) to be faster than coldMean (%v)", warmMean, coldMean)
	}
}
