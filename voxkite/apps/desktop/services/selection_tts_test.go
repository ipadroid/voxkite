package services

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/apps/desktop/audio"
	"github.com/ipadroid/voxkite/apps/desktop/platform"
)

// stubSelReader 是 D12 回修的可信 AX 选区替身：只返回 AXSelectedText 与目标信息，
// 从不触发复制、从不读写剪贴板（并发用户复制由 onRead 模拟外部世界变化）。
type stubSelReader struct {
	text        string
	target      platform.TargetInfo
	err         error
	onRead      func()
	calls       atomic.Int32
	blockFirst  <-chan struct{}
	entered     chan<- struct{}
	textForCall func(call int32) string
}

func (s *stubSelReader) ReadSelectedText(_ int) (string, platform.TargetInfo, error) {
	call := s.calls.Add(1)
	if s.entered != nil {
		select {
		case s.entered <- struct{}{}:
		default:
		}
	}
	if call == 1 && s.blockFirst != nil {
		<-s.blockFirst
	}
	if s.onRead != nil {
		s.onRead()
	}
	text := s.text
	if s.textForCall != nil {
		text = s.textForCall(call)
	}
	return text, s.target, s.err
}

// selSceneryClipboard 仅存在于测试风景中模拟用户系统剪贴板（含图片/富文本种类标记），
// 服务不持有其引用：并发复制后其内容必须原样保留。
type selSceneryClipboard struct {
	mu   sync.Mutex
	text string
	kind string
}

func (c *selSceneryClipboard) set(text, kind string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.text, c.kind = text, kind
}

func (c *selSceneryClipboard) get() (string, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.text, c.kind
}

// selBlockingStream 播放排空阻塞至取消/停止的假播放流（不触真实设备）。
type selBlockingStream struct {
	format   audio.PlaybackFormat
	mu       sync.Mutex
	written  []byte
	stopped  bool
	stopCh   chan struct{}
	stopOnce sync.Once
}

func (s *selBlockingStream) Write(ctx context.Context, pcm []byte) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-s.stopCh:
		return audio.ErrPlaybackStopped
	default:
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return audio.ErrPlaybackStopped
	}
	s.written = append(s.written, pcm...)
	return nil
}

func (s *selBlockingStream) Drain(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-s.stopCh:
		return audio.ErrPlaybackStopped
	}
}

func (s *selBlockingStream) Stop() error {
	s.mu.Lock()
	already := s.stopped
	s.stopped = true
	s.mu.Unlock()
	if !already {
		s.stopOnce.Do(func() { close(s.stopCh) })
	}
	return nil
}

func (s *selBlockingStream) Stats() audio.PlaybackStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	frames := 0
	if s.format.BytesPerFrame() > 0 {
		frames = len(s.written) / s.format.BytesPerFrame()
	}
	return audio.PlaybackStats{PlayedBytes: uint64(len(s.written)), PlayedFrames: uint64(frames)}
}

func (s *selBlockingStream) isStopped() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stopped
}

func (s *selBlockingStream) Format() audio.PlaybackFormat { return s.format }

type selBlockingProvider struct {
	mu      sync.Mutex
	streams []*selBlockingStream
}

func (p *selBlockingProvider) ListOutputDevices() ([]audio.Device, error) { return nil, nil }
func (p *selBlockingProvider) OpenPlayback(_ string, format audio.PlaybackFormat) (audio.PlaybackStream, error) {
	s := &selBlockingStream{format: format, stopCh: make(chan struct{})}
	p.mu.Lock()
	p.streams = append(p.streams, s)
	p.mu.Unlock()
	return s, nil
}
func (p *selBlockingProvider) waitCount(t *testing.T, n int) *selBlockingStream {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		p.mu.Lock()
		count := len(p.streams)
		var latest *selBlockingStream
		if count > 0 {
			latest = p.streams[count-1]
		}
		p.mu.Unlock()
		if count >= n {
			return latest
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timeout waiting playback streams >=%d", n)
	return nil
}

func (p *selBlockingProvider) Latest() *selBlockingStream {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.streams) == 0 {
		return nil
	}
	return p.streams[len(p.streams)-1]
}

func buildMinimalTTSWAV(samples int) []byte {
	dataSize := samples * 2
	buf := make([]byte, 44+dataSize)
	copy(buf[0:4], "RIFF")
	binary.LittleEndian.PutUint32(buf[4:8], uint32(36+dataSize))
	copy(buf[8:12], "WAVE")
	copy(buf[12:16], "fmt ")
	binary.LittleEndian.PutUint32(buf[16:20], 16)
	binary.LittleEndian.PutUint16(buf[20:22], 1)
	binary.LittleEndian.PutUint16(buf[22:24], 1)
	binary.LittleEndian.PutUint32(buf[24:28], KokoroSampleRate)
	binary.LittleEndian.PutUint32(buf[28:32], KokoroSampleRate*2)
	binary.LittleEndian.PutUint16(buf[32:34], 2)
	binary.LittleEndian.PutUint16(buf[34:36], 16)
	copy(buf[36:40], "data")
	binary.LittleEndian.PutUint32(buf[40:44], uint32(dataSize))
	return buf
}

func selTrustedTarget(pid int) platform.TargetInfo {
	return platform.TargetInfo{
		PID: pid, BundleID: "com.microsoft.VSCode", AppName: "VS Code",
		WindowTitle: "editor", ElementRole: "AXTextArea", IsEditable: true, Verified: true,
	}
}

type selCapture struct {
	mu     sync.Mutex
	inputs []string
	calls  atomic.Int32
}

func newSelTestService(t *testing.T, provider audio.PlaybackProvider, reader SelectionTextReader, maxBytes int, speechStatus int) (*SelectionTTSService, *SynthesisService, *selCapture) {
	t.Helper()
	cap := &selCapture{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/audio/speech" {
			cap.calls.Add(1)
			var body struct {
				Input string `json:"input"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			cap.mu.Lock()
			cap.inputs = append(cap.inputs, body.Input)
			cap.mu.Unlock()
			if speechStatus != 0 && speechStatus != http.StatusOK {
				w.WriteHeader(speechStatus)
				_, _ = w.Write([]byte(`{"error":{"code":"UPSTREAM","message":"boom"}}`))
				return
			}
			w.Header().Set("Content-Type", "audio/wav")
			_, _ = w.Write(buildMinimalTTSWAV(2400))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)

	rt := NewRuntimeService(RuntimeConfig{DataDir: t.TempDir()})
	cli, err := NewRuntimeClient(srv.URL, TokenPair{Inference: "inf", Admin: "adm"})
	if err != nil {
		t.Fatalf("NewRuntimeClient failed: %v", err)
	}
	rt.mu.Lock()
	rt.client = cli
	rt.snapshot.ConnState = ConnConnected
	rt.snapshot.Capabilities.TTS = CapabilityItem{Task: "tts", Status: CapabilityAvailable, ModelID: KokoroModelID}
	rt.snapshot.Models = []ModelResidencyInfo{{ID: KokoroModelID, Task: "tts", State: "loaded"}}
	rt.mu.Unlock()

	synth := NewSynthesisService(rt, provider)
	sel := NewSelectionTTSService(synth, SelectionTTSOptions{TextReader: reader, MaxBytes: maxBytes})
	return sel, synth, cap
}

func waitSelState(t *testing.T, sel *SelectionTTSService, what string, cond func(SelectionTTSSnapshot) bool) SelectionTTSSnapshot {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		snap := sel.GetState()
		if cond(snap) {
			return snap
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timeout waiting %s; state=%+v", what, sel.GetState())
	return SelectionTTSSnapshot{}
}

// D12 回修 02/12：密码/不可信/自身窗口/目标变化/未选中/过长一律明确拒绝，且不进入合成。
func TestSelectionTTS_AXRejectsUntrustedStates(t *testing.T) {
	reader := &stubSelReader{}
	sel, _, cap := newSelTestService(t, &selBlockingProvider{}, reader, 10, http.StatusOK)

	cases := []struct {
		name      string
		text      string
		target    platform.TargetInfo
		err       error
		wantCode  string
		wantState string
	}{
		{
			name: "secure field", text: "", err: platform.ErrSelectionSecureField,
			target:   func() platform.TargetInfo { tg := selTrustedTarget(4242); tg.IsSecureField = true; return tg }(),
			wantCode: ErrCodeSecureFieldBlocked, wantState: "blocked",
		},
		{
			name: "unverified reader error", text: "", err: platform.ErrSelectionUnverified,
			target: selTrustedTarget(4242), wantCode: ErrCodeSelectionUnverified, wantState: "blocked",
		},
		{
			name: "target changed between reads", text: "", err: platform.ErrSelectionChanged,
			target: selTrustedTarget(4242), wantCode: ErrCodeSelectionUnverified, wantState: "blocked",
		},
		{
			name: "own window", text: "你好", target: selTrustedTarget(os.Getpid()),
			wantCode: ErrCodeSelectionOwnWindow, wantState: "blocked",
		},
		{
			name: "unverified target without error", text: "你好",
			target:   func() platform.TargetInfo { tg := selTrustedTarget(4242); tg.Verified = false; return tg }(),
			wantCode: ErrCodeSelectionUnverified, wantState: "blocked",
		},
		{
			name: "empty selection", text: "  ", target: selTrustedTarget(4242),
			wantCode: ErrCodeEmptySelection, wantState: "idle",
		},
		{
			name: "empty reader error", text: "", err: platform.ErrSelectionEmpty,
			target: selTrustedTarget(4242), wantCode: ErrCodeEmptySelection, wantState: "idle",
		},
		{
			name: "too long", text: strings.Repeat("字", 20), target: selTrustedTarget(4242),
			wantCode: ErrCodeSelectionTooLong, wantState: "error",
		},
		{
			name: "too long reader error", text: "", err: platform.ErrSelectionTooLong,
			target: selTrustedTarget(4242), wantCode: ErrCodeSelectionTooLong, wantState: "error",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reader.text, reader.target, reader.err = tc.text, tc.target, tc.err
			snap, err := sel.SpeakSelection(SelectionTTSRequest{Voice: "zf_001"})
			if err == nil {
				t.Fatalf("expected rejection %s, got snap=%+v", tc.name, snap)
			}
			se, ok := err.(*ServiceError)
			if !ok || se.Code != tc.wantCode {
				t.Fatalf("expected code %s, got %v (snap=%+v)", tc.wantCode, err, snap)
			}
			if snap.State != tc.wantState {
				t.Fatalf("expected state %s, got %+v", tc.wantState, snap)
			}
		})
	}
	if cap.calls.Load() != 0 {
		t.Fatalf("rejected selections must never reach synthesis, calls=%d", cap.calls.Load())
	}
}

// D12 回修 02：读取期间用户并发复制（含图片/富文本剪贴板）不得被恢复逻辑破坏；朗读的是 AX 选区而非剪贴板文本。
func TestSelectionTTS_ConcurrentClipboardCopyPreserved(t *testing.T) {
	clip := &selSceneryClipboard{text: "before", kind: "rich-text"}
	reader := &stubSelReader{
		text:   "AX 选区文本",
		target: selTrustedTarget(4242),
		onRead: func() { clip.set("new-user-copy", "image") },
	}
	provider := &selBlockingProvider{}
	sel, synth, cap := newSelTestService(t, provider, reader, 0, http.StatusOK)
	defer func() { _ = synth.StopPlayback() }()

	snap, err := sel.SpeakSelection(SelectionTTSRequest{Voice: "zf_001"})
	if err != nil {
		t.Fatalf("SpeakSelection: %v (snap=%+v)", err, snap)
	}
	if snap.State != "speaking" || snap.ClipboardRestored {
		t.Fatalf("expected speaking without clipboard restore claim, got %+v", snap)
	}
	deadline := time.Now().Add(2 * time.Second)
	for cap.calls.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	cap.mu.Lock()
	inputs := append([]string(nil), cap.inputs...)
	cap.mu.Unlock()
	if len(inputs) == 0 || !strings.Contains(strings.Join(inputs, ""), "AX 选区文本") {
		t.Fatalf("synthesis must speak AX selection, inputs=%q", inputs)
	}
	if strings.Contains(strings.Join(inputs, ""), "new-user-copy") {
		t.Fatalf("synthesis must not speak clipboard content, inputs=%q", inputs)
	}
	if text, kind := clip.get(); text != "new-user-copy" || kind != "image" {
		t.Fatalf("user clipboard (image) must be preserved, got %q/%q", text, kind)
	}

	if err := sel.StopSpeaking(); err != nil {
		t.Fatalf("StopSpeaking: %v", err)
	}
	if got := sel.GetState(); got.State != "stopped" {
		t.Fatalf("expected stopped after own stop, got %+v", got)
	}
	if text, kind := clip.get(); text != "new-user-copy" || kind != "image" {
		t.Fatalf("clipboard changed by stop: %q/%q", text, kind)
	}
}

// D12 回修 12：自然播放结束须按任务 ID 转终态，不再悬停 speaking。
func TestSelectionTTS_NaturalCompletionTransitionsToIdle(t *testing.T) {
	reader := &stubSelReader{text: "自然结束的选区", target: selTrustedTarget(4242)}
	sel, _, _ := newSelTestService(t, &fakePlaybackProvider{}, reader, 0, http.StatusOK)

	snap, err := sel.SpeakSelection(SelectionTTSRequest{Voice: "zf_001"})
	if err != nil || snap.TaskID == "" {
		t.Fatalf("SpeakSelection snap=%+v err=%v", snap, err)
	}
	taskID := snap.TaskID
	final := waitSelState(t, sel, "natural idle", func(s SelectionTTSSnapshot) bool {
		return s.State == "idle" && s.TaskID == taskID
	})
	if final.Error != nil {
		t.Fatalf("natural completion must not carry error: %+v", final.Error)
	}
	// 迟到停止不得影响已经结束的选择状态语义（仍 idle）。
	if err := sel.StopSpeaking(); err != nil {
		t.Fatalf("late StopSpeaking: %v", err)
	}
	if got := sel.GetState(); got.State != "idle" {
		t.Fatalf("late stop must be no-op after natural end, got %+v", got)
	}
}

// D12 回修 12：合成/播放失败须按任务 ID 转 error 终态。
func TestSelectionTTS_PlaybackFailureTransitionsToError(t *testing.T) {
	reader := &stubSelReader{text: "将失败的选区", target: selTrustedTarget(4242)}
	sel, _, _ := newSelTestService(t, &fakePlaybackProvider{}, reader, 0, http.StatusInternalServerError)

	snap, err := sel.SpeakSelection(SelectionTTSRequest{Voice: "zf_001"})
	if err != nil || snap.TaskID == "" {
		t.Fatalf("SpeakSelection snap=%+v err=%v", snap, err)
	}
	taskID := snap.TaskID
	final := waitSelState(t, sel, "failure error", func(s SelectionTTSSnapshot) bool {
		return s.State == "error" && s.TaskID == taskID
	})
	if final.Error == nil {
		t.Fatalf("failure terminal must carry error, got %+v", final)
	}
}

// D12 回修 12：旧选区停止不得停新普通 TTS；迟到终态不得覆盖新选区任务；新选区停止只停自身。
func TestSelectionTTS_OldStopCannotStopNewOrdinaryTTS(t *testing.T) {
	provider := &selBlockingProvider{}
	reader := &stubSelReader{text: "第一段选区", target: selTrustedTarget(4242)}
	sel, synth, _ := newSelTestService(t, provider, reader, 0, http.StatusOK)
	defer func() { _ = synth.StopPlayback() }()

	snapA, err := sel.SpeakSelection(SelectionTTSRequest{Voice: "zf_001"})
	if err != nil || snapA.State != "speaking" {
		t.Fatalf("first selection snap=%+v err=%v", snapA, err)
	}
	streamA := provider.waitCount(t, 1)

	// 普通 TTS（页面合成）接管单播放会话：旧选区任务被取消、新任务独立。
	refB, err := synth.SynthesizeAndPlay(SynthesizeRequest{Text: "普通朗读文本", Voice: "zf_001"})
	if err != nil {
		t.Fatalf("ordinary SynthesizeAndPlay: %v", err)
	}
	streamB := provider.waitCount(t, 2)
	if streamB == streamA {
		t.Fatal("expected distinct ordinary playback stream")
	}
	waitSelState(t, sel, "selection A canceled by ordinary", func(s SelectionTTSSnapshot) bool {
		return s.TaskID == snapA.TaskID && s.State == "stopped"
	})

	// 此时点击（旧）停止朗读：不得误停普通 TTS。
	if err := sel.StopSpeaking(); err != nil {
		t.Fatalf("stale StopSpeaking: %v", err)
	}
	if ref, ok := synth.LastProgressForTask(refB.TaskID); ok && ref.PlayState == "stopped" {
		t.Fatalf("stale selection stop stopped ordinary TTS: %+v", ref)
	}
	streamB.mu.Lock()
	bStopped := streamB.stopped
	streamB.mu.Unlock()
	if bStopped {
		t.Fatal("stale selection stop stopped ordinary stream")
	}

	// 新选区任务 C 接管；迟到的 B/A 终态不得覆盖 C。
	reader.text = "第二段选区"
	snapC, err := sel.SpeakSelection(SelectionTTSRequest{Voice: "zf_001"})
	if err != nil || snapC.State != "speaking" || snapC.TaskID == snapA.TaskID {
		t.Fatalf("second selection snap=%+v err=%v", snapC, err)
	}
	streamC := provider.waitCount(t, 3)
	sel.onSynthProgress(TTSProgressEvent{TaskID: refB.TaskID, SynthState: "completed", PlayState: "idle"})
	sel.onSynthProgress(TTSProgressEvent{TaskID: snapA.TaskID, SynthState: "canceled", PlayState: "stopped"})
	if got := sel.GetState(); got.State != "speaking" || got.TaskID != snapC.TaskID {
		t.Fatalf("late terminal overwrote current selection task: %+v", got)
	}

	// 停止新选区只停 C。
	if err := sel.StopSpeaking(); err != nil {
		t.Fatalf("StopSpeaking C: %v", err)
	}
	if got := sel.GetState(); got.State != "stopped" || got.TaskID != snapC.TaskID {
		t.Fatalf("expected stopped C, got %+v", got)
	}
	streamC.mu.Lock()
	cStopped := streamC.stopped
	streamC.mu.Unlock()
	if !cStopped {
		t.Fatal("own stop must stop selection C stream")
	}
}

type selSpeakResult struct {
	snap SelectionTTSSnapshot
	err  error
}

// D12 第二轮 1：慢捕获期间二次/并发触发必须 BUSY 且不修改快照、不重复读选区；
// 捕获中停止须阻止迟到合成；被取代的旧代不得覆盖新任务或发声。
func TestSelectionTTS_ConcurrentClaimBusyStopDuringCaptureAndSupersede(t *testing.T) {
	release := make(chan struct{})
	entered := make(chan struct{}, 4)
	reader := &stubSelReader{
		target:     selTrustedTarget(4242),
		blockFirst: release,
		entered:    entered,
		textForCall: func(call int32) string {
			if call == 1 {
				return "第一代迟到选区"
			}
			return "第二代选区"
		},
	}
	provider := &selBlockingProvider{}
	sel, synth, cap := newSelTestService(t, provider, reader, 0, http.StatusOK)
	defer func() { _ = synth.StopPlayback() }()

	result1 := make(chan selSpeakResult, 1)
	go func() {
		snap, err := sel.SpeakSelection(SelectionTTSRequest{Voice: "zf_001"})
		result1 <- selSpeakResult{snap, err}
	}()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("first capture never entered reader")
	}
	if got := sel.GetState(); got.State != "capturing" {
		t.Fatalf("expected capturing while reader blocked, got %+v", got)
	}

	// 连续点击（多 goroutine 并发重入）：全部 BUSY，快照与选区读取次数不变。
	var wg sync.WaitGroup
	busyErrs := make([]error, 4)
	for i := range busyErrs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, busyErrs[i] = sel.SpeakSelection(SelectionTTSRequest{Voice: "zf_001"})
		}(i)
	}
	wg.Wait()
	for i, err := range busyErrs {
		se, ok := err.(*ServiceError)
		if !ok || se.Code != "BUSY" {
			t.Fatalf("concurrent reentry %d: expected BUSY, got %v", i, err)
		}
	}
	if got := sel.GetState(); got.State != "capturing" {
		t.Fatalf("BUSY reentry must not modify snapshot, got %+v", got)
	}
	if reader.calls.Load() != 1 {
		t.Fatalf("BUSY reentry must not read selection again, calls=%d", reader.calls.Load())
	}

	// 捕获中停止：状态转 stopped，迟到捕获结果不得进入合成。
	if err := sel.StopSpeaking(); err != nil {
		t.Fatalf("StopSpeaking during capture: %v", err)
	}
	if got := sel.GetState(); got.State != "stopped" {
		t.Fatalf("stop during capture must settle stopped, got %+v", got)
	}

	// 新一代在旧代释放前合法抢占并进入 speaking。
	snap2, err := sel.SpeakSelection(SelectionTTSRequest{Voice: "zf_001"})
	if err != nil || snap2.State != "speaking" {
		t.Fatalf("second generation speak snap=%+v err=%v", snap2, err)
	}
	provider.waitCount(t, 1)

	// 释放第一代：迟到结果被取消，不得发声、不得覆盖第二代快照。
	close(release)
	select {
	case res := <-result1:
		if res.err == nil {
			t.Fatalf("superseded first generation must be canceled, got snap=%+v", res.snap)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("first generation never returned")
	}
	if got := sel.GetState(); got.State != "speaking" || got.TaskID != snap2.TaskID {
		t.Fatalf("superseded generation overwrote new task: %+v", got)
	}
	deadline := time.Now().Add(2 * time.Second)
	for cap.calls.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	cap.mu.Lock()
	inputs := append([]string(nil), cap.inputs...)
	cap.mu.Unlock()
	for _, in := range inputs {
		if strings.Contains(in, "第一代迟到选区") {
			t.Fatalf("superseded generation text must never be spoken, inputs=%q", inputs)
		}
	}
	if !strings.Contains(strings.Join(inputs, ""), "第二代选区") {
		t.Fatalf("second generation text must be spoken, inputs=%q", inputs)
	}

	if err := sel.StopSpeaking(); err != nil {
		t.Fatalf("final StopSpeaking: %v", err)
	}
	if got := sel.GetState(); got.State != "stopped" || got.TaskID != snap2.TaskID {
		t.Fatalf("expected stopped second generation, got %+v", got)
	}
}

// D12 第二轮 1：speaking 期间重入同样 BUSY 且不抹掉播放任务，后续停止仍能停掉原任务。
func TestSelectionTTS_SpeakingReentryBusyKeepsTaskStoppable(t *testing.T) {
	reader := &stubSelReader{text: "播放中选区", target: selTrustedTarget(4242)}
	provider := &selBlockingProvider{}
	sel, synth, _ := newSelTestService(t, provider, reader, 0, http.StatusOK)
	defer func() { _ = synth.StopPlayback() }()

	snap, err := sel.SpeakSelection(SelectionTTSRequest{Voice: "zf_001"})
	if err != nil || snap.State != "speaking" {
		t.Fatalf("first speak snap=%+v err=%v", snap, err)
	}
	stream := provider.waitCount(t, 1)

	busySnap, busyErr := sel.SpeakSelection(SelectionTTSRequest{Voice: "zf_001"})
	se, ok := busyErr.(*ServiceError)
	if !ok || se.Code != "BUSY" {
		t.Fatalf("speaking reentry: expected BUSY, got %v (snap=%+v)", busyErr, busySnap)
	}
	if busySnap.State != "speaking" || busySnap.TaskID != snap.TaskID {
		t.Fatalf("BUSY must return current speaking snapshot unchanged, got %+v", busySnap)
	}
	if got := sel.GetState(); got.TaskID != snap.TaskID || got.State != "speaking" {
		t.Fatalf("playing task snapshot was wiped by reentry: %+v", got)
	}
	if reader.calls.Load() != 1 {
		t.Fatalf("speaking reentry must not read selection, calls=%d", reader.calls.Load())
	}

	if err := sel.StopSpeaking(); err != nil {
		t.Fatalf("StopSpeaking after BUSY: %v", err)
	}
	if got := sel.GetState(); got.State != "stopped" || got.TaskID != snap.TaskID {
		t.Fatalf("original task must remain stoppable after BUSY reentry, got %+v", got)
	}
	stream.mu.Lock()
	stopped := stream.stopped
	stream.mu.Unlock()
	if !stopped {
		t.Fatal("original playback stream must be stopped")
	}
}

// D12 第二轮 3：托盘路径必须先捕获选区、后解析默认音色；解析失败须有可见错误状态且不发声。
func TestSelectionTTS_VoiceResolverCapturesFirstAndSurfacesFailure(t *testing.T) {
	var orderMu sync.Mutex
	var order []string
	record := func(label string) {
		orderMu.Lock()
		order = append(order, label)
		orderMu.Unlock()
	}
	reader := &stubSelReader{
		text:   "托盘捕获选区",
		target: selTrustedTarget(4242),
		onRead: func() { record("capture") },
	}
	provider := &selBlockingProvider{}
	sel, synth, cap := newSelTestService(t, provider, reader, 0, http.StatusOK)
	defer func() { _ = synth.StopPlayback() }()

	snap, err := SpeakSelectionWithVoiceResolver(sel, SelectionTTSRequest{}, func() (string, string, error) {
		record("resolve")
		return "", "zf_001", nil
	})
	if err != nil || snap.State != "speaking" {
		t.Fatalf("resolver speak snap=%+v err=%v", snap, err)
	}
	orderMu.Lock()
	gotOrder := append([]string(nil), order...)
	orderMu.Unlock()
	if len(gotOrder) != 2 || gotOrder[0] != "capture" || gotOrder[1] != "resolve" {
		t.Fatalf("capture must precede voice resolution, order=%q", gotOrder)
	}
	deadline := time.Now().Add(2 * time.Second)
	for cap.calls.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if n := cap.calls.Load(); n != 1 {
		t.Fatalf("successful resolver speak must reach synthesis once, calls=%d", n)
	}
	if err := sel.StopSpeaking(); err != nil {
		t.Fatalf("StopSpeaking: %v", err)
	}

	// 解析失败：错误状态可见（快照 error + 错误码），且不进入合成。
	resolveErr := &ServiceError{Code: "MODEL_NOT_FOUND", Message: "未安装本地语音合成模型，无法朗读选中文本"}
	snapErr, err := SpeakSelectionWithVoiceResolver(sel, SelectionTTSRequest{}, func() (string, string, error) {
		return "", "", resolveErr
	})
	if err == nil {
		t.Fatalf("resolver failure must return error, snap=%+v", snapErr)
	}
	if snapErr.State != "error" || snapErr.Error == nil || snapErr.Error.Code != "MODEL_NOT_FOUND" {
		t.Fatalf("resolver failure must surface visible error state, got %+v", snapErr)
	}
	if got := sel.GetState(); got.State != "error" {
		t.Fatalf("visible state must persist via GetState, got %+v", got)
	}
	// 仅第一段成功朗读到达合成端点一次（失败段不进入合成）。
	if n := cap.calls.Load(); n != 1 {
		t.Fatalf("resolver failure must not reach synthesis, calls=%d", n)
	}
}

// D12 第二轮 1+3：音色解析期间停止，迟到解析结果不得进入合成。
func TestSelectionTTS_StopDuringVoiceResolvePreventsSynth(t *testing.T) {
	resolveEntered := make(chan struct{}, 1)
	resolveRelease := make(chan struct{})
	reader := &stubSelReader{text: "解析中选区", target: selTrustedTarget(4242)}
	provider := &selBlockingProvider{}
	sel, synth, cap := newSelTestService(t, provider, reader, 0, http.StatusOK)
	defer func() { _ = synth.StopPlayback() }()

	result := make(chan selSpeakResult, 1)
	go func() {
		snap, err := SpeakSelectionWithVoiceResolver(sel, SelectionTTSRequest{}, func() (string, string, error) {
			resolveEntered <- struct{}{}
			<-resolveRelease
			return "", "zf_001", nil
		})
		result <- selSpeakResult{snap, err}
	}()
	select {
	case <-resolveEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("voice resolver never entered")
	}
	if err := sel.StopSpeaking(); err != nil {
		t.Fatalf("StopSpeaking during resolve: %v", err)
	}
	close(resolveRelease)
	select {
	case res := <-result:
		if res.err == nil {
			t.Fatalf("stopped-during-resolve must be canceled, got %+v", res.snap)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("resolver speak never returned")
	}
	if got := sel.GetState(); got.State != "stopped" {
		t.Fatalf("expected stopped after stop-during-resolve, got %+v", got)
	}
	if n := cap.calls.Load(); n != 0 {
		t.Fatalf("stopped-during-resolve must not reach synthesis, calls=%d", n)
	}
}
