package services

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestD12_NativeDaemon_BatchSubtitleAndSelectionTTS 使用本机真实编译的 voxkite/voxkite-worker 与模型库，
// 端到端实测：
// 1) Kokoro TTS 生成真实中文语音 WAV -> 转为 .m4a 音视频样本；
// 2) BatchTranscriptionService 受控解码 (.m4a -> 16kHz mono PCM16 WAV) 并送 SenseVoice 转写；
// 3) 实测 /v1/audio/transcriptions 返回的真实 segments 时间戳结构，导出 SRT / WebVTT / Markdown；
// 4) SelectionTTSService 可信 AX 选区直读（隔离替身，不触真实剪贴板/选区）与真实 Kokoro 朗读/停止闭环。
func TestD12_NativeDaemon_BatchSubtitleAndSelectionTTS(t *testing.T) {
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

	voxkiteWrapper := filepath.Join(binDir, "voxkite-serve-wrapper.sh")
	wrapperScript := "#!/usr/bin/env bash\nif [ \"${1:-}\" = \"serve\" ]; then\n  shift\n  exec \"" + voxkiteBin + "\" serve --config \"" + configPath + "\" \"$@\"\nfi\nexec \"" + voxkiteBin + "\" \"$@\"\n"
	if err := os.WriteFile(voxkiteWrapper, []byte(wrapperScript), 0755); err != nil {
		t.Fatalf("write voxkite wrapper: %v", err)
	}

	port, err := allocateLoopbackPort()
	if err != nil {
		t.Fatal(err)
	}
	rt := NewRuntimeService(RuntimeConfig{
		ExternalPort:     port,
		DataDir:          filepath.Join(tmp, "desktop-data"),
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
	t.Cleanup(func() {
		rt.ShutdownUI(true)
	})

	// 显式加载 Kokoro TTS 模型
	creds, err := LoadCredentialsFile(filepath.Join(tmp, "desktop-data", "managed-credentials.json"))
	if err != nil {
		t.Fatalf("LoadCredentialsFile failed: %v", err)
	}
	loadReq, _ := http.NewRequest(http.MethodPost, snap.Endpoint+"/v1/models/kokoro-int8-multi-lang-v1_1/load", nil)
	loadReq.Header.Set("Authorization", "Bearer "+creds.Admin)
	loadResp, err := (&http.Client{Timeout: 30 * time.Second}).Do(loadReq)
	if err != nil {
		t.Fatalf("load kokoro failed: %v", err)
	}
	loadBody, _ := io.ReadAll(loadResp.Body)
	_ = loadResp.Body.Close()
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
				var st struct {
					Status string `json:"status"`
				}
				_ = json.NewDecoder(opResp.Body).Decode(&st)
				_ = opResp.Body.Close()
				if st.Status == "completed" || st.Status == "failed" {
					break
				}
			}
			time.Sleep(200 * time.Millisecond)
		}
	}

	// 1. 使用真实 Kokoro 生成中文语音 WAV
	playback := &fakePlaybackProvider{}
	synthSvc := NewSynthesisService(rt, playback)
	rawSpeechWAV := filepath.Join(tmp, "kokoro-speech.wav")
	expWav, err := synthSvc.ExportWAV(SynthesizeRequest{
		Text:  "你好，世界。今天天气真不错。",
		Model: KokoroModelID,
		Voice: "zf_001",
	}, rawSpeechWAV)
	if err != nil {
		t.Fatalf("Kokoro ExportWAV failed: %v", err)
	}
	t.Logf("Generated real speech WAV: bytes=%d durationMs=%d", expWav.BytesWritten, expWav.DurationMs)

	// 2. 若本机有 ffmpeg 或 afconvert，转为 .m4a 验证受控非 WAV 解码链路
	inputMediaPath := rawSpeechWAV
	if ffmpegPath, err := exec.LookPath("ffmpeg"); err == nil {
		m4aPath := filepath.Join(tmp, "kokoro-speech.m4a")
		convCmd := exec.Command(ffmpegPath, "-nostdin", "-hide_banner", "-loglevel", "error", "-y", "-i", rawSpeechWAV, "-c:a", "aac", "-b:a", "128k", m4aPath)
		if out, convErr := convCmd.CombinedOutput(); convErr != nil {
			t.Fatalf("ffmpeg encode test m4a failed: %v\n%s", convErr, string(out))
		}
		inputMediaPath = m4aPath
		t.Logf("Encoded test M4A via ffmpeg: %s", m4aPath)
	}

	// 3. 通过 BatchTranscriptionService 进行受控解码 + 真实 SenseVoice 转写
	speechSvc := NewSpeechService(rt, NewAudioService(nil))
	batchTemp := filepath.Join(tmp, "batch-tmp")
	batchSvc := NewBatchTranscriptionService(speechSvc, BatchServiceOptions{
		TempDir: batchTemp,
	})
	defer batchSvc.Close()

	_, err = batchSvc.EnqueueFiles(BatchEnqueueRequest{
		FilePaths: []string{inputMediaPath},
		Model:     "sensevoice-int8",
		Language:  "zh",
		Mode:      "fast",
	})
	if err != nil {
		t.Fatalf("EnqueueFiles failed: %v", err)
	}
	// Include real model cold loading and media decoding in the native budget.
	started := time.Now()
	settled := batchSvc.GetQueue()
	for settled.PendingCount+settled.ActiveCount > 0 && time.Since(started) < 30*time.Second {
		time.Sleep(20 * time.Millisecond)
		settled = batchSvc.GetQueue()
	}
	t.Logf("native batch latency: %v", time.Since(started))
	if settled.CompletedCount != 1 || len(settled.Items) != 1 || settled.Items[0].Result == nil {
		t.Fatalf("expected 1 completed native batch item, got %+v", settled)
	}
	item := settled.Items[0]
	segJSON, _ := json.Marshal(item.Result.Segments)
	t.Logf("SenseVoice real transcription: selectedText=%q hasRealTimestamps=%v segments=%s",
		item.Result.SelectedText, item.HasRealTimestamps, string(segJSON))

	// 验证临时解码目录已无残留文件
	if entries, err := os.ReadDir(batchTemp); err == nil && len(entries) > 0 {
		t.Fatalf("expected batch temp dir cleaned up, found %d files", len(entries))
	}

	if strings.TrimSpace(item.Result.SelectedText) == "" {
		t.Fatal("empty native transcription")
	}
	mdPath := filepath.Join(tmp, "out.md")
	if err := os.WriteFile(mdPath, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	md, err := batchSvc.ExportItemSubtitle(item.ID, SubtitleFormatMarkdown, mdPath)
	if err != nil || md.OutputPath != filepath.Join(tmp, "out-1.md") {
		t.Fatalf("Markdown collision: %+v %v", md, err)
	}
	if b, err := os.ReadFile(mdPath); err != nil || string(b) != "original" {
		t.Fatalf("original changed: %v", err)
	}
	if b, err := os.ReadFile(md.OutputPath); err != nil || !strings.Contains(string(b), item.Result.SelectedText) {
		t.Fatalf("missing Markdown transcription: %v", err)
	}
	// 4. 校验真实时间戳与字幕导出
	if item.HasRealTimestamps {
		srtOut := filepath.Join(tmp, "out.srt")
		vttOut := filepath.Join(tmp, "out.vtt")
		srtRes, err := batchSvc.ExportItemSubtitle(item.ID, SubtitleFormatSRT, srtOut)
		if err != nil || !srtRes.HasRealTimestamps {
			t.Fatalf("ExportItemSubtitle SRT failed: res=%+v err=%v", srtRes, err)
		}
		vttRes, err := batchSvc.ExportItemSubtitle(item.ID, SubtitleFormatVTT, vttOut)
		if err != nil || !vttRes.HasRealTimestamps {
			t.Fatalf("ExportItemSubtitle VTT failed: res=%+v err=%v", vttRes, err)
		}
		srtBytes, _ := os.ReadFile(srtOut)
		vttBytes, _ := os.ReadFile(vttOut)
		t.Logf("Exported SRT:\n%s", string(srtBytes))
		t.Logf("Exported VTT:\n%s", string(vttBytes))
	} else {
		// 若模型未返回有效时间戳，必须拒绝导出 SRT/VTT
		if _, err := batchSvc.ExportItemSubtitle(item.ID, SubtitleFormatSRT, filepath.Join(tmp, "should-fail.srt")); err == nil {
			t.Fatal("expected TIMESTAMPS_UNAVAILABLE when HasRealTimestamps=false")
		}
	}

	// 5. 划词朗读真实 Kokoro 合成集成测试（可信 AX 选区替身直读，不触真实剪贴板/选区）
	selReader := &stubSelReader{text: "这是划词朗读的真实合成测试。", target: selTrustedTarget(4242)}
	selSvc := NewSelectionTTSService(synthSvc, SelectionTTSOptions{TextReader: selReader})
	selSnap, err := selSvc.SpeakSelection(SelectionTTSRequest{
		Model: KokoroModelID,
		Voice: "zf_001",
	})
	if err != nil {
		t.Fatalf("native SelectionTTS SpeakSelection failed: %v", err)
	}
	if selSnap.State != "speaking" || selSnap.ClipboardRestored || !strings.Contains(selSnap.PreviewText, "划词朗读") {
		t.Fatalf("unexpected native SelectionTTS snapshot: %+v", selSnap)
	}
	deadline := time.Now().Add(30 * time.Second)
	for selSvc.GetState().State == "speaking" && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if state := selSvc.GetState(); state.State != "idle" || state.Error != nil {
		t.Fatalf("selection playback did not complete: %+v", state)
	}
	stream := playback.LatestStream()
	if stream == nil || len(stream.Bytes()) == 0 {
		t.Fatal("no selection audio reached playback")
	}
	t.Logf("selection PCM: %d bytes", len(stream.Bytes()))
	if _, err := selSvc.SpeakSelection(SelectionTTSRequest{Model: KokoroModelID, Voice: "zf_001"}); err != nil {
		t.Fatal(err)
	}
	if err := selSvc.StopSpeaking(); err != nil {
		t.Fatalf("StopSpeaking failed: %v", err)
	}
}
