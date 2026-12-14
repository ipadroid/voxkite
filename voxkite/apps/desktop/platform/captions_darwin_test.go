//go:build darwin && cgo

package platform

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func waitCaptionVisible(t *testing.T, wantVisible bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if captionPanelVisible() == wantVisible {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("caption visible=%v want %v", captionPanelVisible(), wantVisible)
}

func waitCaptionFieldContains(t *testing.T, needle string) string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	var got string
	for time.Now().Before(deadline) {
		got = captionFieldText()
		if strings.Contains(got, needle) {
			return got
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("caption field %q does not contain %q", got, needle)
	return got
}

// 不传参数仍兼容：默认 capsule/22/95/2，多行字段真实高度足够容纳两行。
func TestCaptionPanelDefaultsWithoutOptions(t *testing.T) {
	frontBefore := captionFrontmostPID()
	w := OpenCaptions(func() {})
	if w == nil {
		t.Fatal("OpenCaptions returned nil")
	}
	defer w.Close()
	waitCaptionVisible(t, true)
	if frontBefore != 0 && captionFrontmostPID() != frontBefore {
		t.Fatalf("frontmost changed: before=%d after=%d", frontBefore, captionFrontmostPID())
	}
	m := captionPanelMetrics()
	if m.Style != 0 || m.FontSize != 22 || m.Opacity != 95 || m.Lines != 2 {
		t.Fatalf("metrics=%+v want style0 font22 opacity95 lines2", m)
	}
	if m.FieldMaxLines != 2 {
		t.Fatalf("field max lines=%d want 2", m.FieldMaxLines)
	}
	if m.FieldHeight < 2*22 {
		t.Fatalf("field height=%v cannot really show 2 lines at 22pt", m.FieldHeight)
	}
	if m.Height <= m.FieldHeight {
		t.Fatalf("panel height=%v must exceed field height=%v (header/padding)", m.Height, m.FieldHeight)
	}
	// 长文跟随最新端：开头标记不应残留，结尾标记必须可见。
	long := "STARTMARK " + strings.Repeat("これは長い字幕テキストです。", 30) + " TAILENDXYZ"
	w.Update(long, false)
	got := waitCaptionFieldContains(t, "TAILENDXYZ")
	if strings.Contains(got, "STARTMARK") {
		t.Fatalf("long text did not follow tail, field=%q", got)
	}
	if !strings.HasSuffix(strings.TrimSpace(got), "TAILENDXYZ") {
		t.Fatalf("field does not end with latest text: %q", got)
	}
}

// 四主题与钳制后的原生参数一致；停止按钮只回调一次。
func TestCaptionPanelStylesClampAndStopOnce(t *testing.T) {
	cases := []struct {
		name string
		opt  CaptionOptions
		// style int, font, opacity, lines after normalization
		style, font, opacity, lines int
	}{
		{"capsule", CaptionOptions{Style: "capsule", FontSize: 22, Opacity: 95, Lines: 2}, 0, 22, 95, 2},
		{"ink", CaptionOptions{Style: "ink", FontSize: 16, Opacity: 40, Lines: 1}, 1, 16, 40, 1},
		{"frost", CaptionOptions{Style: "frost", FontSize: 36, Opacity: 200, Lines: 9}, 2, 36, 100, 3},
		{"blue", CaptionOptions{Style: "blue", FontSize: 28, Opacity: 80, Lines: 3}, 3, 28, 80, 3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stops atomic.Int32
			stopped := make(chan struct{}, 1)
			w := OpenCaptions(func() {
				if stops.Add(1) == 1 {
					select {
					case stopped <- struct{}{}:
					default:
					}
				}
			}, tc.opt)
			if w == nil {
				t.Fatal("nil caption window")
			}
			waitCaptionVisible(t, true)
			m := captionPanelMetrics()
			if m.Style != tc.style || m.FontSize != tc.font || m.Opacity != tc.opacity || m.Lines != tc.lines {
				t.Fatalf("metrics=%+v want style%d font%d opacity%d lines%d", m, tc.style, tc.font, tc.opacity, tc.lines)
			}
			if m.FieldMaxLines != tc.lines {
				t.Fatalf("field max lines=%d want %d", m.FieldMaxLines, tc.lines)
			}
			if float64(m.Lines*tc.font) > m.FieldHeight {
				t.Fatalf("field height=%v too small for %d lines at %dpt", m.FieldHeight, tc.lines, tc.font)
			}
			w.Update("样式与停止原生验证", false)
			waitCaptionFieldContains(t, "样式与停止原生验证")
			captionClickStop()
			select {
			case <-stopped:
			case <-time.After(3 * time.Second):
				t.Fatal("stop button did not invoke callback")
			}
			captionClickStop()
			time.Sleep(250 * time.Millisecond)
			if got := stops.Load(); got != 1 {
				t.Fatalf("stop invoked %d times, want exactly 1", got)
			}
			w.Close()
			waitCaptionVisible(t, false)
		})
	}
}

// final 段落保留在最新端之前，多行字段仍跟随最新 interim。
func TestCaptionPanelFinalThenInterimFollowsLatest(t *testing.T) {
	w := OpenCaptions(func() {}, CaptionOptions{Style: "ink", FontSize: 20, Opacity: 90, Lines: 3})
	if w == nil {
		t.Fatal("nil caption window")
	}
	defer w.Close()
	waitCaptionVisible(t, true)
	w.Update("第一段已经确定。", true)
	waitCaptionFieldContains(t, "第一段已经确定。")
	w.Update("第二段最新 interim", false)
	got := waitCaptionFieldContains(t, "第二段最新 interim")
	if !strings.HasSuffix(strings.TrimSpace(got), "第二段最新 interim") {
		t.Fatalf("latest interim not at tail: %q", got)
	}
}

// 并发 Update 与单次 Close 在 -race 下无竞争/重复释放（Close 幂等由 Go 侧守卫）。
func TestCaptionPanelConcurrentUpdatesAndClose(t *testing.T) {
	w := OpenCaptions(func() {})
	if w == nil {
		t.Fatal("nil caption window")
	}
	waitCaptionVisible(t, true)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 50; i++ {
			w.Update("并发字幕更新", false)
		}
	}()
	<-done
	w.Close()
	w.Close()
	waitCaptionVisible(t, false)
}
