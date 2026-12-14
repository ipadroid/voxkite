package tests

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/apps/desktop/dictation"
	"github.com/ipadroid/voxkite/apps/desktop/platform"
	"github.com/ipadroid/voxkite/apps/desktop/services"
)

type e2eHotkeyProvider struct {
	ch chan platform.HotkeyEvent
}

func newE2EHotkeyProvider() *e2eHotkeyProvider {
	return &e2eHotkeyProvider{ch: make(chan platform.HotkeyEvent, 128)}
}

func (p *e2eHotkeyProvider) Register(platform.HotkeyConfig) error { return nil }
func (p *e2eHotkeyProvider) Events() <-chan platform.HotkeyEvent  { return p.ch }
func (p *e2eHotkeyProvider) Unregister() error                    { return nil }
func (p *e2eHotkeyProvider) Close() error                         { return nil }
func (p *e2eHotkeyProvider) Send(ev platform.HotkeyEvent)         { p.ch <- ev }

type e2eSpeechRunner struct {
	mu          sync.Mutex
	seq         int
	stopText    string
	cancelCount atomic.Int32
}

func (s *e2eSpeechRunner) StartRealtime(_ context.Context, _, _, _, _ string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	return filepath.Join("rt", time.Now().Format("150405"), string(rune('a'+(s.seq%26)))), nil
}

func (s *e2eSpeechRunner) StopRealtime(_ string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stopText, nil
}

func (s *e2eSpeechRunner) CancelRealtime(_ string) error {
	s.cancelCount.Add(1)
	return nil
}

type e2eRewriteRunner struct {
	llmCalls atomic.Int32
}

func (r *e2eRewriteRunner) ProcessText(_ context.Context, text string, mode string, _ []string) (dictation.RewriteResult, error) {
	if mode != "" && mode != "fast" && mode != "raw" {
		r.llmCalls.Add(1)
		return dictation.RewriteResult{
			SelectedText: "[smart] " + text,
			ActualMode:   mode,
			LLMInvoked:   true,
		}, nil
	}
	return dictation.RewriteResult{
		SelectedText: strings.TrimSpace(text),
		ActualMode:   "fast",
		LLMInvoked:   false,
	}, nil
}

type e2eFocusInspector struct {
	mu      sync.Mutex
	capture platform.TargetInfo
	verify  platform.TargetVerifyResult
}

func (f *e2eFocusInspector) CaptureTarget() (platform.TargetInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.capture, nil
}

func (f *e2eFocusInspector) VerifyTarget(_ platform.TargetInfo) (platform.TargetVerifyResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.verify, nil
}

type deliveryRecord struct {
	bundleID string
	text     string
	restored bool
}

type e2eDeliverer struct {
	mu               sync.Mutex
	focus            *e2eFocusInspector
	clipboardChanged bool
	records          []deliveryRecord
}

func (d *e2eDeliverer) Deliver(target platform.TargetInfo, text string, _ platform.DeliveryStrategy) platform.DeliveryResult {
	if d.focus != nil {
		if verify, err := d.focus.VerifyTarget(target); err != nil || !verify.Valid || verify.Blocked {
			return platform.DeliveryResult{
				Status:          platform.DeliveryStatusBlocked,
				Method:          "none",
				Reason:          verify.Reason,
				RetainedForCopy: true,
			}
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	restored := !d.clipboardChanged
	d.records = append(d.records, deliveryRecord{
		bundleID: target.BundleID,
		text:     text,
		restored: restored,
	})
	return platform.DeliveryResult{
		Status:            platform.DeliveryStatusDelivered,
		Method:            "paste",
		ClipboardRestored: restored,
	}
}

func waitCoordinatorIdle(t *testing.T, coord *dictation.Coordinator) dictation.SessionSnapshot {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		snap := coord.StateSnapshot()
		if snap.State == dictation.StateCompleted || snap.State == dictation.StateCancelled || snap.State == dictation.StateFailed {
			return snap
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for coordinator terminal state, last=%+v", coord.StateSnapshot())
	return dictation.SessionSnapshot{}
}

func waitCoordinatorState(t *testing.T, coord *dictation.Coordinator, want dictation.State) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if coord.StateSnapshot().State == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for state=%s, last=%+v", want, coord.StateSnapshot())
}

// TestE2E_ContinuousDictation30Samples 验证 ≥30 次连续听写样本（覆盖 PTT、Toggle、Esc 取消、目标切换拦截、
// 密码框拦截、并发单次投递锁、剪贴板并发不覆盖、默认 Fast 零 LLM 调用与 4 类目标应用）。
func TestE2E_ContinuousDictation30Samples(t *testing.T) {
	hotkeys := newE2EHotkeyProvider()
	speech := &e2eSpeechRunner{stopText: "测试听写文本"}
	rewrite := &e2eRewriteRunner{}
	focus := &e2eFocusInspector{}
	deliverer := &e2eDeliverer{focus: focus}

	var mu sync.Mutex
	var snapshots []dictation.SessionSnapshot
	coord := dictation.NewCoordinator(dictation.Dependencies{
		Hotkey:    hotkeys,
		Focus:     focus,
		Deliverer: deliverer,
		Speech:    speech,
		Rewrite:   rewrite,
		OnState: func(snap dictation.SessionSnapshot) {
			mu.Lock()
			snapshots = append(snapshots, snap)
			mu.Unlock()
		},
	}, dictation.DefaultConfig())
	defer func() { _ = coord.Close() }()

	if err := coord.StartHotkeyLoop(); err != nil {
		t.Fatalf("StartHotkeyLoop failed: %v", err)
	}

	appTargets := []platform.TargetInfo{
		{PID: 101, BundleID: "com.microsoft.VSCode", AppName: "VS Code", IsEditable: true, Verified: true},
		{PID: 102, BundleID: "com.apple.Terminal", AppName: "Terminal", IsEditable: true, Verified: true},
		{PID: 103, BundleID: "com.google.Chrome", AppName: "Google Chrome", IsEditable: true, Verified: true},
		{PID: 104, BundleID: "com.apple.TextEdit", AppName: "TextEdit", IsEditable: true, Verified: true},
	}

	totalSamples := 0
	expectedDeliveries := 0

	// 1) 12 次 PTT 连续听写（覆盖 4 类目标应用）
	for i := 0; i < 12; i++ {
		totalSamples++
		expectedDeliveries++
		target := appTargets[i%len(appTargets)]
		focus.mu.Lock()
		focus.capture = target
		focus.verify = platform.TargetVerifyResult{Valid: true, Current: target}
		focus.mu.Unlock()
		speech.mu.Lock()
		speech.stopText = "PTT样本"
		speech.mu.Unlock()

		hotkeys.Send(platform.HotkeyEvent{Kind: platform.HotkeyEventPTTDown, Timestamp: time.Now()})
		waitCoordinatorState(t, coord, dictation.StateRecording)
		hotkeys.Send(platform.HotkeyEvent{Kind: platform.HotkeyEventPTTUp, Timestamp: time.Now()})
		snap := waitCoordinatorIdle(t, coord)
		if snap.State != dictation.StateCompleted || snap.DeliveryResult.Status != platform.DeliveryStatusDelivered {
			t.Fatalf("PTT sample %d unexpected: %+v", i, snap)
		}
	}

	// 2) 8 次 Toggle 连续听写（覆盖 4 类目标应用）
	for i := 0; i < 8; i++ {
		totalSamples++
		expectedDeliveries++
		target := appTargets[i%len(appTargets)]
		focus.mu.Lock()
		focus.capture = target
		focus.verify = platform.TargetVerifyResult{Valid: true, Current: target}
		focus.mu.Unlock()
		speech.mu.Lock()
		speech.stopText = "Toggle样本"
		speech.mu.Unlock()

		hotkeys.Send(platform.HotkeyEvent{Kind: platform.HotkeyEventToggle, Timestamp: time.Now()})
		waitCoordinatorState(t, coord, dictation.StateRecording)
		hotkeys.Send(platform.HotkeyEvent{Kind: platform.HotkeyEventToggle, Timestamp: time.Now()})
		snap := waitCoordinatorIdle(t, coord)
		if snap.State != dictation.StateCompleted || snap.DeliveryResult.Status != platform.DeliveryStatusDelivered {
			t.Fatalf("Toggle sample %d unexpected: %+v", i, snap)
		}
	}

	// 3) 4 次 Esc 取消（0 次投递）
	for i := 0; i < 4; i++ {
		totalSamples++
		target := appTargets[i%len(appTargets)]
		focus.mu.Lock()
		focus.capture = target
		focus.verify = platform.TargetVerifyResult{Valid: true, Current: target}
		focus.mu.Unlock()

		if err := coord.StartManual(); err != nil {
			t.Fatalf("StartManual sample %d failed: %v", i, err)
		}
		waitCoordinatorState(t, coord, dictation.StateRecording)
		hotkeys.Send(platform.HotkeyEvent{Kind: platform.HotkeyEventEscape, Timestamp: time.Now()})
		snap := waitCoordinatorIdle(t, coord)
		if snap.State != dictation.StateCancelled {
			t.Fatalf("Esc sample %d expected cancelled, got %+v", i, snap)
		}
	}

	// 4) 4 次目标切换拦截（0 次投递，文本保留供复制）
	for i := 0; i < 4; i++ {
		totalSamples++
		target := appTargets[i%len(appTargets)]
		other := appTargets[(i+1)%len(appTargets)]
		focus.mu.Lock()
		focus.capture = target
		focus.verify = platform.TargetVerifyResult{
			Valid:   false,
			Reason:  "目标窗口已切换",
			Current: other,
		}
		focus.mu.Unlock()

		hotkeys.Send(platform.HotkeyEvent{Kind: platform.HotkeyEventPTTDown, Timestamp: time.Now()})
		waitCoordinatorState(t, coord, dictation.StateRecording)
		hotkeys.Send(platform.HotkeyEvent{Kind: platform.HotkeyEventPTTUp, Timestamp: time.Now()})
		snap := waitCoordinatorIdle(t, coord)
		if snap.DeliveryResult.Status != platform.DeliveryStatusBlocked || !snap.DeliveryResult.RetainedForCopy {
			t.Fatalf("target switch sample %d expected blocked+retained, got %+v", i, snap)
		}
	}

	// 5) 2 次密码框拦截（0 次投递）
	for i := 0; i < 2; i++ {
		totalSamples++
		secureTarget := platform.TargetInfo{
			PID:           200 + i,
			BundleID:      "com.apple.Safari",
			AppName:       "Safari",
			IsEditable:    true,
			IsSecureField: true,
			Verified:      true,
		}
		focus.mu.Lock()
		focus.capture = secureTarget
		focus.verify = platform.TargetVerifyResult{Valid: false, Reason: "密码输入框禁止自动上屏", Current: secureTarget}
		focus.mu.Unlock()

		hotkeys.Send(platform.HotkeyEvent{Kind: platform.HotkeyEventPTTDown, Timestamp: time.Now()})
		waitCoordinatorState(t, coord, dictation.StateRecording)
		hotkeys.Send(platform.HotkeyEvent{Kind: platform.HotkeyEventPTTUp, Timestamp: time.Now()})
		snap := waitCoordinatorIdle(t, coord)
		if snap.DeliveryResult.Status != platform.DeliveryStatusBlocked || !snap.DeliveryResult.RetainedForCopy {
			t.Fatalf("secure field sample %d expected blocked+retained, got %+v", i, snap)
		}
	}

	// 6) 2 次并发停止/单次投递锁与剪贴板并发变更保护验证
	for i := 0; i < 2; i++ {
		totalSamples++
		expectedDeliveries++
		target := appTargets[i]
		focus.mu.Lock()
		focus.capture = target
		focus.verify = platform.TargetVerifyResult{Valid: true, Current: target}
		focus.mu.Unlock()
		deliverer.mu.Lock()
		deliverer.clipboardChanged = (i == 1) // 第 2 次模拟用户在投递期间修改了剪贴板
		deliverer.mu.Unlock()

		if err := coord.StartManual(); err != nil {
			t.Fatalf("StartManual sample %d failed: %v", i, err)
		}
		waitCoordinatorState(t, coord, dictation.StateRecording)
		var wg sync.WaitGroup
		for g := 0; g < 4; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_ = coord.StopManual()
			}()
		}
		wg.Wait()
		snap := waitCoordinatorIdle(t, coord)
		if snap.State != dictation.StateCompleted {
			t.Fatalf("concurrent stop sample %d expected completed, got %+v", i, snap)
		}
		if i == 1 && snap.DeliveryResult.ClipboardRestored {
			t.Fatalf("expected clipboard NOT overwritten when external changeCount advanced")
		}
	}

	if totalSamples < 30 {
		t.Fatalf("expected >= 30 dictation samples, got %d", totalSamples)
	}
	deliverer.mu.Lock()
	gotDeliveries := len(deliverer.records)
	deliverer.mu.Unlock()
	if gotDeliveries != expectedDeliveries {
		t.Fatalf("delivery count mismatch: got=%d want=%d (duplicate or mis-delivery detected)", gotDeliveries, expectedDeliveries)
	}
	if llm := rewrite.llmCalls.Load(); llm != 0 {
		t.Fatalf("expected 0 LLM calls in default fast mode, got %d", llm)
	}
	t.Logf("ContinuousDictation30Samples PASS: total=%d deliveries=%d llmCalls=%d", totalSamples, gotDeliveries, rewrite.llmCalls.Load())
}

func writeTestPCM16WAV(t *testing.T, path string, durationSec float64) {
	t.Helper()
	const sampleRate = 16000
	numSamples := int(float64(sampleRate) * durationSec)
	dataSize := numSamples * 2
	buf := make([]byte, 44+dataSize)
	copy(buf[0:4], "RIFF")
	binary.LittleEndian.PutUint32(buf[4:8], uint32(36+dataSize))
	copy(buf[8:12], "WAVE")
	copy(buf[12:16], "fmt ")
	binary.LittleEndian.PutUint32(buf[16:20], 16)
	binary.LittleEndian.PutUint16(buf[20:22], 1)
	binary.LittleEndian.PutUint16(buf[22:24], 1)
	binary.LittleEndian.PutUint32(buf[24:28], sampleRate)
	binary.LittleEndian.PutUint32(buf[28:32], sampleRate*2)
	binary.LittleEndian.PutUint16(buf[32:34], 2)
	binary.LittleEndian.PutUint16(buf[34:36], 16)
	copy(buf[36:40], "data")
	binary.LittleEndian.PutUint32(buf[40:44], uint32(dataSize))
	for i := 0; i < numSamples; i++ {
		val := int16(8000 * math.Sin(2*math.Pi*440*float64(i)/float64(sampleRate)))
		binary.LittleEndian.PutUint16(buf[44+i*2:46+i*2], uint16(val))
	}
	if err := os.WriteFile(path, buf, 0600); err != nil {
		t.Fatalf("write test wav failed: %v", err)
	}
}

// TestE2E_SharedDaemonMixedCapabilities 启动单一受管原生 Daemon（挂载本机模型库），
// 串联验证真实 WAV 转写、Fast 文本规范化、真实 Kokoro TTS 导出、模型状态与空闲释放、干净退出。
func TestE2E_SharedDaemonMixedCapabilities(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skipf("cannot resolve home dir: %v", err)
	}
	storeDir := filepath.Join(home, "Library", "Application Support", "Voxkite", "model-library", "store")
	for _, required := range []string{"sensevoice-int8", "silero-vad", "kokoro-int8-multi-lang-v1_1"} {
		if _, err := os.Stat(filepath.Join(storeDir, required)); err != nil {
			t.Skipf("native model %s not found in %s: %v", required, storeDir, err)
		}
	}

	voxkiteRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatalf("resolve voxkite root: %v", err)
	}
	binDir := t.TempDir()
	voxkiteBin := filepath.Join(binDir, "voxkite")
	workerBin := filepath.Join(binDir, "voxkite-worker")
	for target, pkg := range map[string]string{
		voxkiteBin: "./cmd/voxkite",
		workerBin:  "./cmd/voxkite-worker",
	} {
		cmd := exec.Command("go", "build", "-tags", "native", "-o", target, pkg)
		cmd.Dir = voxkiteRoot
		out, buildErr := cmd.CombinedOutput()
		if buildErr != nil {
			t.Fatalf("build native %s failed: %v\n%s", pkg, buildErr, string(out))
		}
	}

	catalogPath := filepath.Join(voxkiteRoot, "models", "catalog.json")
	tmp := t.TempDir()
	fakeHome := filepath.Join(tmp, "home")
	voxkiteUserCfgDir := filepath.Join(fakeHome, "Library", "Application Support", "voxkite")
	if err := os.MkdirAll(voxkiteUserCfgDir, 0700); err != nil {
		t.Fatalf("mkdir voxkite config dir: %v", err)
	}
	configPath := filepath.Join(voxkiteUserCfgDir, "config.yaml")
	if err := os.WriteFile(configPath, []byte("tts:\n  enabled: true\n  provider: sherpa\n  model: kokoro-int8-multi-lang-v1_1\n"), 0600); err != nil {
		t.Fatalf("write config.yaml: %v", err)
	}
	t.Setenv("HOME", fakeHome)

	// 通过测试临时目录下的 exec 包装器为受管 serve 注入 --config，使同一受管 Daemon 启用 TTS 能力
	voxkiteWrapper := filepath.Join(binDir, "voxkite-serve-wrapper.sh")
	wrapperScript := "#!/usr/bin/env bash\nif [ \"${1:-}\" = \"serve\" ]; then\n  shift\n  exec \"" + voxkiteBin + "\" serve --config \"" + configPath + "\" \"$@\"\nfi\nexec \"" + voxkiteBin + "\" \"$@\"\n"
	if err := os.WriteFile(voxkiteWrapper, []byte(wrapperScript), 0755); err != nil {
		t.Fatalf("write voxkite wrapper: %v", err)
	}

	// Avoid racing the services package for the same default fallback port.
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	rt := services.NewRuntimeService(services.RuntimeConfig{
		DataDir:          filepath.Join(tmp, "desktop-data"),
		ExternalPort:     port,
		VoxkiteConfigDir: voxkiteUserCfgDir,
		VoxkiteBinary:    voxkiteWrapper,
		WorkerBinary:     workerBin,
		RuntimeMode:      "embedded",
		CatalogPath:      catalogPath,
		ModelCacheDir:    storeDir,
		StartupTimeout:   30 * time.Second,
	})

	snap, err := rt.StartManaged(false)
	if err != nil {
		t.Fatalf("StartManaged failed: %v", err)
	}
	managedPID := snap.PID
	t.Cleanup(func() {
		rt.ShutdownUI(true)
	})
	if snap.ConnState != services.ConnConnected || !snap.Healthy || !snap.Ready || managedPID <= 0 {
		t.Fatalf("unexpected managed snapshot: %+v", snap)
	}

	// 1. ModelService: 查询 Catalog 与模型状态
	modelSvc := services.NewModelService(services.ModelServiceOptions{
		Runtime:       rt,
		CatalogPath:   catalogPath,
		ModelCacheDir: storeDir,
		VoxkiteBinary: voxkiteBin,
	})
	catalog, err := modelSvc.ListCatalog(false)
	if err != nil || len(catalog) == 0 {
		t.Fatalf("ListCatalog failed: len=%d err=%v", len(catalog), err)
	}

	// 2. SpeechService: 真实 WAV 转写
	audioSvc := services.NewAudioService(nil)
	speechSvc := services.NewSpeechService(rt, audioSvc)
	var taskMu sync.Mutex
	fileDone := make(chan services.TaskProgressEvent, 4)
	speechSvc.SetCallbacks(nil, nil, func(_ string, ev services.TaskProgressEvent) {
		if ev.Terminal {
			taskMu.Lock()
			fileDone <- ev
			taskMu.Unlock()
		}
	})
	inWav := filepath.Join(tmp, "sample.wav")
	writeTestPCM16WAV(t, inWav, 1.5)
	taskRef, err := speechSvc.TranscribeFile(services.TranscribeFileRequest{
		FilePath: inWav,
		Model:    "sensevoice-int8",
		Mode:     "fast",
	})
	if err != nil {
		t.Fatalf("TranscribeFile failed: %v", err)
	}
	select {
	case ev := <-fileDone:
		if ev.Error != nil {
			t.Fatalf("TranscribeFile terminal error: %+v", ev.Error)
		}
	case <-time.After(30 * time.Second):
		t.Fatalf("TranscribeFile timeout for task %s", taskRef.TaskID)
	}
	if _, err := speechSvc.GetFileTaskResult(taskRef.TaskID); err != nil {
		t.Fatalf("GetFileTaskResult failed: %v", err)
	}

	// 3. RewriteService: Fast 确定性规范化（零 LLM 调用）
	rwSvc := services.NewRewriteService(rt)
	rwRes, err := rwSvc.ProcessText(services.ProcessTextRequest{
		Text: "hello   world",
		Mode: services.TextModeFast,
	})
	if err != nil {
		t.Fatalf("ProcessText fast failed: %v", err)
	}
	if rwRes.ActualMode != services.TextModeFast || rwRes.NormalizedText == "" {
		t.Fatalf("unexpected fast rewrite result: %+v", rwRes)
	}

	// 4. SynthesisService: 触发 Daemon 加载 Kokoro TTS 模型后导出 WAV 并校验头与 PCM
	creds, err := services.LoadCredentialsFile(filepath.Join(tmp, "desktop-data", "managed-credentials.json"))
	if err != nil {
		t.Fatalf("LoadCredentialsFile failed: %v", err)
	}
	loadReq, err := http.NewRequest(http.MethodPost, snap.Endpoint+"/v1/models/kokoro-int8-multi-lang-v1_1/load", nil)
	if err != nil {
		t.Fatalf("build load request: %v", err)
	}
	loadReq.Header.Set("Authorization", "Bearer "+creds.Admin)
	loadResp, err := (&http.Client{Timeout: 30 * time.Second}).Do(loadReq)
	if err != nil {
		t.Fatalf("load kokoro request failed: %v", err)
	}
	loadBody, _ := io.ReadAll(loadResp.Body)
	_ = loadResp.Body.Close()
	if loadResp.StatusCode < 200 || loadResp.StatusCode >= 300 {
		t.Fatalf("load kokoro HTTP %d: %s", loadResp.StatusCode, string(loadBody))
	}
	var op struct {
		OperationID string `json:"operation_id"`
	}
	_ = json.Unmarshal(loadBody, &op)
	if op.OperationID != "" {
		opClient := &http.Client{Timeout: 5 * time.Second}
		for i := 0; i < 60; i++ {
			opReq, _ := http.NewRequest(http.MethodGet, snap.Endpoint+"/v1/operations/"+op.OperationID, nil)
			opReq.Header.Set("Authorization", "Bearer "+creds.Admin)
			opResp, opErr := opClient.Do(opReq)
			if opErr == nil {
				var opState struct {
					Status string `json:"status"`
					Error  string `json:"error"`
				}
				_ = json.NewDecoder(opResp.Body).Decode(&opState)
				_ = opResp.Body.Close()
				if opState.Status == "completed" {
					break
				}
				if opState.Status == "failed" {
					t.Fatalf("load kokoro operation failed: %s", opState.Error)
				}
			}
			time.Sleep(200 * time.Millisecond)
		}
	}

	t.Logf("Daemon capabilities before ExportWAV: %+v", rt.Capabilities())
	synthSvc := services.NewSynthesisService(rt, nil)
	voicesRes, err := synthSvc.ListVoices("kokoro-int8-multi-lang-v1_1")
	if err != nil || len(voicesRes.Voices) == 0 {
		t.Fatalf("ListVoices failed: len=%d err=%v", len(voicesRes.Voices), err)
	}
	voiceID := voicesRes.Voices[0].ID
	ttsText := "Hello Voxkite, local speech synthesis works."
	for _, v := range voicesRes.Voices {
		if strings.HasPrefix(v.ID, "zf_") || strings.HasPrefix(v.ID, "zm_") {
			voiceID = v.ID
			ttsText = "你好，世界。今天天气真不错。"
			break
		}
	}
	t.Logf("Using Kokoro voice=%q text=%q", voiceID, ttsText)
	outWav := filepath.Join(tmp, "kokoro-out.wav")
	expRes, err := synthSvc.ExportWAV(services.SynthesizeRequest{
		Text:  ttsText,
		Model: "kokoro-int8-multi-lang-v1_1",
		Voice: voiceID,
	}, outWav)
	if err != nil {
		t.Fatalf("ExportWAV failed: %v", err)
	}
	wavBytes, err := os.ReadFile(outWav)
	if err != nil {
		t.Fatalf("read exported wav failed: %v", err)
	}
	if len(wavBytes) <= 44 || string(wavBytes[0:4]) != "RIFF" || string(wavBytes[8:12]) != "WAVE" {
		t.Fatalf("invalid exported WAV header or empty PCM: len=%d", len(wavBytes))
	}
	t.Logf("Kokoro ExportWAV PASS: path=%s bytes=%d durationMs=%d", outWav, len(wavBytes), expRes.DurationMs)

	// 5. 释放空闲模型并停止受管 Daemon
	if _, err := rt.ReleaseIdleModels(); err != nil {
		t.Fatalf("ReleaseIdleModels failed: %v", err)
	}
	stoppedSnap, err := rt.StopManaged()
	if err != nil {
		t.Fatalf("StopManaged failed: %v", err)
	}
	if stoppedSnap.ConnState != services.ConnDisconnected || stoppedSnap.Healthy {
		t.Fatalf("expected disconnected after StopManaged, got %+v", stoppedSnap)
	}

	// 确认受管进程已完全退出（0 孤儿进程）
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(managedPID, 0); err != nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("managed daemon pid=%d still alive after StopManaged", managedPID)
}
