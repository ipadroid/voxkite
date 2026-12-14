package services

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/ipadroid/voxkite/apps/desktop/audio"
)

const (
	// KokoroModelID 是本轮已验证的默认本地 TTS 模型标识。
	KokoroModelID = "kokoro-int8-multi-lang-v1_1"
	// KokoroSampleRate 是 Kokoro 模型的原生输出采样率。
	KokoroSampleRate = 24000

	// DefaultMaxTTSTextBytes 限制单次合成文本最大字节数（20KB）。
	DefaultMaxTTSTextBytes = 20 * 1024
	// DefaultTTSChunkBytes 控制长文本按句段拆分时的单段最大字节数。
	DefaultTTSChunkBytes = 360
	// DefaultMinTTSSpeed / DefaultMaxTTSSpeed 定义合法语速倍率范围。
	DefaultMinTTSSpeed = 0.5
	DefaultMaxTTSSpeed = 2.0
)

// kokoroVoiceNames 与 Core providers/sherpa/tts_capabilities.go 保持完全一致，绝不虚构未验证音色。
var kokoroVoiceNames = [...]string{
	"af_maple", "af_sol", "bf_vale",
	"zf_001", "zf_002", "zf_003", "zf_004", "zf_005",
	"zf_006", "zf_007", "zf_008", "zf_017",
	"zf_018", "zf_019", "zf_021", "zf_022",
	"zf_023", "zf_024", "zf_026", "zf_027",
	"zf_028", "zf_032", "zf_036", "zf_038",
	"zf_039", "zf_040", "zf_042", "zf_043",
	"zf_044", "zf_046", "zf_047", "zf_048",
	"zf_049", "zf_051", "zf_059", "zf_060",
	"zf_067", "zf_070", "zf_071", "zf_072",
	"zf_073", "zf_074", "zf_075", "zf_076",
	"zf_077", "zf_078", "zf_079", "zf_083",
	"zf_084", "zf_085", "zf_086", "zf_087",
	"zf_088", "zf_090", "zf_092", "zf_093",
	"zf_094", "zf_099",
	"zm_009", "zm_010",
	"zm_011", "zm_012", "zm_013", "zm_014",
	"zm_015", "zm_016", "zm_020", "zm_025",
	"zm_029", "zm_030", "zm_031", "zm_033",
	"zm_034", "zm_035", "zm_037", "zm_041",
	"zm_045", "zm_050", "zm_052", "zm_053",
	"zm_054", "zm_055", "zm_056", "zm_057",
	"zm_058", "zm_061", "zm_062", "zm_063",
	"zm_064", "zm_065", "zm_066", "zm_068",
	"zm_069", "zm_080", "zm_081", "zm_082",
	"zm_089", "zm_091", "zm_095", "zm_096",
	"zm_097", "zm_098", "zm_100",
}

// TTSModelInfo 描述已安装 TTS 模型的真实能力与约束。
type TTSModelInfo struct {
	ID           string   `json:"id"`
	Version      string   `json:"version"`
	State        string   `json:"state"`
	SampleRate   int      `json:"sampleRate"`
	MinSpeed     float64  `json:"minSpeed"`
	MaxSpeed     float64  `json:"maxSpeed"`
	DefaultSpeed float64  `json:"defaultSpeed"`
	VoiceCount   int      `json:"voiceCount"`
	Languages    []string `json:"languages"`
}

// TTSVoiceInfo 描述单个已安装音色的元数据。
type TTSVoiceInfo struct {
	ID         string `json:"id"`
	ModelID    string `json:"modelId"`
	Name       string `json:"name"`
	Language   string `json:"language"`
	Gender     string `json:"gender"`
	SampleRate int    `json:"sampleRate"`
}

// TTSVoicesResult 返回当前运行时真实可用的 TTS 模型与音色列表。
type TTSVoicesResult struct {
	Installed bool           `json:"installed"`
	Models    []TTSModelInfo `json:"models"`
	Voices    []TTSVoiceInfo `json:"voices"`
	Reason    string         `json:"reason,omitempty"`
}

// SynthesizeRequest 描述一次语音合成/试听/导出请求。
type SynthesizeRequest struct {
	Text     string  `json:"text"`
	Model    string  `json:"model,omitempty"`
	Voice    string  `json:"voice"`
	Speed    float64 `json:"speed,omitempty"`
	DeviceID string  `json:"deviceId,omitempty"`
}

// TTSProgressEvent 对应 tts.progress 事件载荷，独立区分合成状态与播放状态。
type TTSProgressEvent struct {
	TaskID      string        `json:"taskId"`
	SynthState  string        `json:"synthState"` // idle / synthesizing / completed / canceled / error
	PlayState   string        `json:"playState"`  // idle / playing / stopped / error
	ChunkIndex  int           `json:"chunkIndex"`
	TotalChunks int           `json:"totalChunks"`
	PlayedBytes uint64        `json:"playedBytes"`
	TotalBytes  uint64        `json:"totalBytes"`
	SampleRate  int           `json:"sampleRate"`
	DurationMs  int64         `json:"durationMs"`
	Error       *ServiceError `json:"error,omitempty"`
}

// ExportWAVResult 描述成功导出的 WAV 文件真实属性。
type ExportWAVResult struct {
	TaskID       string `json:"taskId"`
	OutputPath   string `json:"outputPath"`
	BytesWritten int64  `json:"bytesWritten"`
	SampleRate   int    `json:"sampleRate"`
	Channels     int    `json:"channels"`
	DurationMs   int64  `json:"durationMs"`
}

type speechSynthesisTask struct {
	taskID    string
	cancel    context.CancelFunc
	done      chan struct{}
	mu        sync.Mutex
	stream    audio.PlaybackStream
	canceled  bool
	synthDone bool
}

// SynthesisService 负责 TTS 音色查询、长文本分段合成、malgo 有界队列流式播放、取消与 WAV 原子导出。
type SynthesisService struct {
	runtime          *RuntimeService
	playbackProvider audio.PlaybackProvider
	httpClient       *http.Client
	chunkMaxBytes    int

	mu                sync.Mutex
	activeTask        *speechSynthesisTask
	exportCancel      map[string]context.CancelFunc
	onProgress        func(TTSProgressEvent)
	progressListeners []func(TTSProgressEvent)
	lastProgress      *TTSProgressEvent
	taskSeq           atomic.Uint64
	selectedOutID     string
}

// NewSynthesisService 构造 SynthesisService 实例。
func NewSynthesisService(rt *RuntimeService, provider audio.PlaybackProvider) *SynthesisService {
	if provider == nil {
		provider = audio.NewMalgoPlaybackProvider()
	}
	return &SynthesisService{
		runtime:          rt,
		playbackProvider: provider,
		httpClient: &http.Client{
			Timeout: 60 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		chunkMaxBytes: DefaultTTSChunkBytes,
		exportCancel:  make(map[string]context.CancelFunc),
	}
}

// SetProgressCallback 注册 tts.progress 事件回调（供 Wails 事件总线绑定）。
func (s *SynthesisService) SetProgressCallback(cb func(TTSProgressEvent)) {
	s.mu.Lock()
	s.onProgress = cb
	s.mu.Unlock()
}

// AddProgressListener 追加注册进度监听（不替换主回调）：划词朗读据此按任务 ID 追踪终态，
// 主窗口普通 TTS 与 D04 试听的既有回调语义保持不变。
func (s *SynthesisService) AddProgressListener(cb func(TTSProgressEvent)) {
	if cb == nil {
		return
	}
	s.mu.Lock()
	s.progressListeners = append(s.progressListeners, cb)
	s.mu.Unlock()
}

// LastProgressForTask 返回指定任务的最新进度（不存在或已被新任务进度覆盖时返回 false），
// 供启动方在登记任务 ID 后回放可能已发生的终态，避免竞态下悬停 speaking。
func (s *SynthesisService) LastProgressForTask(taskID string) (TTSProgressEvent, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lastProgress != nil && s.lastProgress.TaskID == taskID {
		return *s.lastProgress, true
	}
	return TTSProgressEvent{}, false
}

// ListOutputDevices 枚举本机可用的音频输出设备。
func (s *SynthesisService) ListOutputDevices() ([]audio.Device, error) {
	devices, err := s.playbackProvider.ListOutputDevices()
	if err != nil {
		return nil, mapAudioError(err)
	}
	return devices, nil
}

// SelectOutputDevice 设置默认音频输出设备 ID（空字符串表示系统默认）。
func (s *SynthesisService) SelectOutputDevice(id string) error {
	if id != "" {
		devices, err := s.playbackProvider.ListOutputDevices()
		if err != nil {
			return mapAudioError(err)
		}
		found := false
		for _, d := range devices {
			if d.ID == id {
				found = true
				break
			}
		}
		if !found {
			return &ServiceError{
				Code:      "INVALID_ARGUMENT",
				Message:   "所选音频输出设备不存在或已断开",
				Retryable: false,
				Detail:    id,
			}
		}
	}
	s.mu.Lock()
	s.selectedOutID = id
	s.mu.Unlock()
	return nil
}

// ListVoices 根据 RuntimeService 当前真实已安装 TTS 模型动态返回可用音色列表。
func (s *SynthesisService) ListVoices(modelID string) (TTSVoicesResult, error) {
	if s.runtime == nil {
		return TTSVoicesResult{
			Installed: false,
			Models:    []TTSModelInfo{},
			Voices:    []TTSVoiceInfo{},
			Reason:    "运行时服务未初始化",
		}, nil
	}

	snap := s.runtime.Snapshot()
	if snap.ConnState != ConnConnected && len(snap.Models) == 0 {
		return TTSVoicesResult{
			Installed: false,
			Models:    []TTSModelInfo{},
			Voices:    []TTSVoiceInfo{},
			Reason:    "未连接本地 AI 服务，无法读取已安装 TTS 模型",
		}, nil
	}

	targetID := strings.TrimSpace(modelID)
	models := make([]TTSModelInfo, 0)
	voices := make([]TTSVoiceInfo, 0)

	for _, m := range snap.Models {
		if m.Task != "tts" {
			continue
		}
		if targetID != "" && m.ID != targetID {
			continue
		}
		// 仅暴露未缺失的真实已安装模型。
		if snap.Ownership == OwnershipManaged && (m.ID == KokoroModelID || m.ID == "kokoro-multi-lang-v1_1") && strings.EqualFold(m.State, "absent") {
			// A cold model has no lifecycle entry until first load. Check the store marker.
			if info, err := os.Lstat(filepath.Join(s.runtime.GetModelCacheDir(), m.ID, "v1_1", ".installed")); err != nil || !info.Mode().IsRegular() {
				continue
			}
		}
		if strings.EqualFold(m.State, "missing") || strings.EqualFold(m.State, "uninstalled") {
			continue
		}
		modelInfo, modelVoices := buildTTSModelAndVoices(m)
		models = append(models, modelInfo)
		voices = append(voices, modelVoices...)
	}

	if len(models) == 0 {
		reason := snap.Capabilities.TTS.Reason
		if reason == "" {
			reason = "未安装本地 TTS 模型，请先前往模型管理安装语音合成模型"
		}
		return TTSVoicesResult{
			Installed: false,
			Models:    []TTSModelInfo{},
			Voices:    []TTSVoiceInfo{},
			Reason:    reason,
		}, nil
	}

	return TTSVoicesResult{
		Installed: true,
		Models:    models,
		Voices:    voices,
	}, nil
}

// SynthesizeAndPlay 校验请求、按句段顺序合成并边合成边送入 malgo 有界队列播放。
func (s *SynthesisService) SynthesizeAndPlay(req SynthesizeRequest) (TaskRef, error) {
	client, modelID, voiceID, speed, chunks, err := s.prepareRequest(req)
	if err != nil {
		return TaskRef{}, err
	}

	deviceID := strings.TrimSpace(req.DeviceID)
	if deviceID == "" {
		s.mu.Lock()
		deviceID = s.selectedOutID
		s.mu.Unlock()
	}

	// 单会话互斥：启动新播放前取消并等待已有活动任务停止。
	_ = s.CancelSynthesis("")

	taskID := s.nextTaskID("tts")
	ctx, cancel := context.WithCancel(context.Background())
	task := &speechSynthesisTask{
		taskID: taskID,
		cancel: cancel,
		done:   make(chan struct{}),
	}

	s.mu.Lock()
	s.activeTask = task
	s.mu.Unlock()

	s.emitProgress(TTSProgressEvent{
		TaskID:      taskID,
		SynthState:  "synthesizing",
		PlayState:   "idle",
		ChunkIndex:  0,
		TotalChunks: len(chunks),
	})

	go s.runSynthesizeAndPlay(ctx, task, client, modelID, voiceID, speed, deviceID, chunks)

	return TaskRef{TaskID: taskID}, nil
}

func (s *SynthesisService) runSynthesizeAndPlay(
	ctx context.Context,
	task *speechSynthesisTask,
	client *RuntimeClient,
	modelID, voiceID string,
	speed float64,
	deviceID string,
	chunks []string,
) {
	defer close(task.done)
	defer func() {
		task.mu.Lock()
		stream := task.stream
		task.stream = nil
		task.mu.Unlock()
		if stream != nil {
			_ = stream.Stop()
		}
		s.mu.Lock()
		if s.activeTask == task {
			s.activeTask = nil
		}
		s.mu.Unlock()
	}()

	var (
		stream     audio.PlaybackStream
		format     audio.PlaybackFormat
		totalBytes uint64
		playState  = "idle"
	)

	for i, chunk := range chunks {
		if ctx.Err() != nil {
			s.emitCanceled(task.taskID, i, len(chunks), totalBytes, format)
			return
		}

		wavBytes, err := s.callSpeechEndpoint(ctx, client, modelID, voiceID, speed, chunk)
		if err != nil {
			if ctx.Err() != nil || task.isCanceled() {
				s.emitCanceled(task.taskID, i, len(chunks), totalBytes, format)
				return
			}
			s.emitError(task.taskID, "error", playState, i+1, len(chunks), totalBytes, format, err)
			return
		}

		chunkFmt, pcm, err := audio.ParseWAVPCM16(wavBytes)
		if err != nil {
			s.emitError(task.taskID, "error", playState, i+1, len(chunks), totalBytes, format, &ServiceError{
				Code:      "INTERNAL",
				Message:   "服务端返回的 WAV 音频格式无效",
				Retryable: false,
				Detail:    err.Error(),
			})
			return
		}

		if stream == nil {
			format = chunkFmt
			opened, openErr := s.playbackProvider.OpenPlayback(deviceID, format)
			if openErr != nil {
				s.emitError(task.taskID, "error", "error", i+1, len(chunks), totalBytes, format, mapAudioError(openErr))
				return
			}
			task.mu.Lock()
			if task.canceled || ctx.Err() != nil {
				task.mu.Unlock()
				_ = opened.Stop()
				s.emitCanceled(task.taskID, i+1, len(chunks), totalBytes, format)
				return
			}
			task.stream = opened
			task.mu.Unlock()
			stream = opened
			playState = "playing"
		} else if chunkFmt != format {
			s.emitError(task.taskID, "error", "error", i+1, len(chunks), totalBytes, format, &ServiceError{
				Code:      "INTERNAL",
				Message:   "分段合成返回了不一致的音频采样率或声道格式",
				Retryable: false,
			})
			return
		}

		totalBytes += uint64(len(pcm))
		if err := stream.Write(ctx, pcm); err != nil {
			if task.isCanceled() || ctx.Err() != nil || errors.Is(err, audio.ErrPlaybackStopped) {
				s.emitCanceled(task.taskID, i+1, len(chunks), totalBytes, format)
				return
			}
			s.emitError(task.taskID, "error", "error", i+1, len(chunks), totalBytes, format, mapAudioError(err))
			return
		}

		stats := stream.Stats()
		s.emitProgress(TTSProgressEvent{
			TaskID:      task.taskID,
			SynthState:  "synthesizing",
			PlayState:   "playing",
			ChunkIndex:  i + 1,
			TotalChunks: len(chunks),
			PlayedBytes: stats.PlayedBytes,
			TotalBytes:  totalBytes,
			SampleRate:  format.SampleRate,
			DurationMs:  pcmDurationMs(totalBytes, format),
		})
	}

	task.mu.Lock()
	task.synthDone = true
	task.mu.Unlock()

	if stream != nil {
		// 合成已全部完成，但播放仍在排空队列中：明确区分 synthState=completed 与 playState=playing。
		s.emitProgress(TTSProgressEvent{
			TaskID:      task.taskID,
			SynthState:  "completed",
			PlayState:   "playing",
			ChunkIndex:  len(chunks),
			TotalChunks: len(chunks),
			PlayedBytes: stream.Stats().PlayedBytes,
			TotalBytes:  totalBytes,
			SampleRate:  format.SampleRate,
			DurationMs:  pcmDurationMs(totalBytes, format),
		})

		if err := stream.Drain(ctx); err != nil {
			if task.isCanceled() || ctx.Err() != nil || errors.Is(err, audio.ErrPlaybackStopped) {
				s.emitCanceledWithSynthState(task.taskID, "completed", len(chunks), len(chunks), stream.Stats().PlayedBytes, totalBytes, format)
				return
			}
			s.emitError(task.taskID, "completed", "error", len(chunks), len(chunks), totalBytes, format, mapAudioError(err))
			return
		}
	}

	s.emitProgress(TTSProgressEvent{
		TaskID:      task.taskID,
		SynthState:  "completed",
		PlayState:   "idle",
		ChunkIndex:  len(chunks),
		TotalChunks: len(chunks),
		PlayedBytes: totalBytes,
		TotalBytes:  totalBytes,
		SampleRate:  format.SampleRate,
		DurationMs:  pcmDurationMs(totalBytes, format),
	})
}

// CancelSynthesis 取消指定（或当前活动）的合成/导出任务，并立即停止关联播放。
func (s *SynthesisService) CancelSynthesis(taskID string) error {
	id := strings.TrimSpace(taskID)

	s.mu.Lock()
	if id != "" {
		if cancelExport, ok := s.exportCancel[id]; ok {
			cancelExport()
			s.mu.Unlock()
			return nil
		}
	}
	task := s.activeTask
	if task != nil && id != "" && task.taskID != id {
		task = nil
	}
	s.mu.Unlock()

	if task == nil {
		return nil
	}

	task.mu.Lock()
	task.canceled = true
	stream := task.stream
	task.mu.Unlock()

	task.cancel()
	if stream != nil {
		_ = stream.Stop()
	}
	<-task.done
	return nil
}

// StopPlayback 立即停止当前音频播放并清空有界队列；若合成仍在进行则联动取消，防止后续句段漏播。
func (s *SynthesisService) StopPlayback() error {
	s.mu.Lock()
	task := s.activeTask
	s.mu.Unlock()
	s.stopSynthesisTask(task)
	return nil
}

// StopPlaybackForTask 仅当指定任务仍是当前活动任务时才停止并返回 true；
// 旧任务迟到的停止请求绝不误停新任务（返回 false 且无副作用）。
func (s *SynthesisService) StopPlaybackForTask(taskID string) bool {
	id := strings.TrimSpace(taskID)
	if id == "" {
		return false
	}
	s.mu.Lock()
	task := s.activeTask
	s.mu.Unlock()
	if task == nil || task.taskID != id {
		return false
	}
	s.stopSynthesisTask(task)
	return true
}

func (s *SynthesisService) stopSynthesisTask(task *speechSynthesisTask) {
	if task == nil {
		return
	}
	task.mu.Lock()
	task.canceled = true
	stream := task.stream
	task.mu.Unlock()

	task.cancel()
	if stream != nil {
		_ = stream.Stop()
	}
	<-task.done
}

// ExportWAV 将文本按句段顺序合成并原子写入完整合法的 RIFF/WAVE PCM16 文件。
// 任何取消或失败均会清理临时文件，绝不将不完整文件冒充成功。
func (s *SynthesisService) ExportWAV(req SynthesizeRequest, outPath string) (ExportWAVResult, error) {
	cleanOut := strings.TrimSpace(outPath)
	if cleanOut == "" {
		return ExportWAVResult{}, &ServiceError{
			Code:      "INVALID_ARGUMENT",
			Message:   "导出文件路径不能为空",
			Retryable: false,
		}
	}

	client, modelID, voiceID, speed, chunks, err := s.prepareRequest(req)
	if err != nil {
		return ExportWAVResult{}, err
	}

	absOut, err := filepath.Abs(cleanOut)
	if err != nil {
		return ExportWAVResult{}, &ServiceError{
			Code:      "INVALID_ARGUMENT",
			Message:   "导出路径无效",
			Detail:    err.Error(),
			Retryable: false,
		}
	}
	parentDir := filepath.Dir(absOut)
	if err := os.MkdirAll(parentDir, 0o755); err != nil {
		return ExportWAVResult{}, &ServiceError{
			Code:      "INTERNAL",
			Message:   "无法创建导出目录",
			Detail:    err.Error(),
			Retryable: false,
		}
	}

	taskID := s.nextTaskID("tts-export")
	ctx, cancel := context.WithCancel(context.Background())
	s.mu.Lock()
	s.exportCancel[taskID] = cancel
	s.mu.Unlock()
	defer func() {
		cancel()
		s.mu.Lock()
		delete(s.exportCancel, taskID)
		s.mu.Unlock()
	}()

	tmpFile, err := os.CreateTemp(parentDir, ".voxkite-tts-*.wav.tmp")
	if err != nil {
		return ExportWAVResult{}, &ServiceError{
			Code:      "INTERNAL",
			Message:   "无法创建临时导出文件",
			Detail:    err.Error(),
			Retryable: false,
		}
	}
	tmpPath := tmpFile.Name()
	committed := false
	defer func() {
		if !committed {
			_ = tmpFile.Close()
			_ = os.Remove(tmpPath)
		}
	}()

	// 预留 44 字节 WAV 文件头占位，待所有句段写完后再回填真实大小。
	var zeroHeader [44]byte
	if _, err := tmpFile.Write(zeroHeader[:]); err != nil {
		return ExportWAVResult{}, &ServiceError{
			Code:      "INTERNAL",
			Message:   "写入临时音频文件失败",
			Detail:    err.Error(),
			Retryable: false,
		}
	}

	var (
		format       audio.PlaybackFormat
		hasFormat    bool
		totalPCMSize uint64
	)

	for i, chunk := range chunks {
		if ctx.Err() != nil {
			return ExportWAVResult{}, &ServiceError{
				Code:      "CANCELED",
				Message:   "音频导出已取消",
				Retryable: true,
			}
		}

		wavBytes, err := s.callSpeechEndpoint(ctx, client, modelID, voiceID, speed, chunk)
		if err != nil {
			return ExportWAVResult{}, err
		}

		chunkFmt, pcm, err := audio.ParseWAVPCM16(wavBytes)
		if err != nil {
			return ExportWAVResult{}, &ServiceError{
				Code:      "INTERNAL",
				Message:   "服务端返回的 WAV 音频格式无效",
				Detail:    err.Error(),
				Retryable: false,
			}
		}

		if !hasFormat {
			format = chunkFmt
			hasFormat = true
		} else if chunkFmt != format {
			return ExportWAVResult{}, &ServiceError{
				Code:      "INTERNAL",
				Message:   fmt.Sprintf("第 %d 段音频格式与前段不一致", i+1),
				Retryable: false,
			}
		}

		if totalPCMSize+uint64(len(pcm)) > uint64(^uint32(0)-36) {
			return ExportWAVResult{}, &ServiceError{
				Code:      "INVALID_ARGUMENT",
				Message:   "合成音频总长度超出 WAV 容器上限",
				Retryable: false,
			}
		}

		if _, err := tmpFile.Write(pcm); err != nil {
			return ExportWAVResult{}, &ServiceError{
				Code:      "INTERNAL",
				Message:   "写入 PCM 音频数据失败",
				Detail:    err.Error(),
				Retryable: false,
			}
		}
		totalPCMSize += uint64(len(pcm))
	}

	if !hasFormat || totalPCMSize == 0 {
		return ExportWAVResult{}, &ServiceError{
			Code:      "INTERNAL",
			Message:   "未生成有效音频数据",
			Retryable: false,
		}
	}

	if _, err := tmpFile.Seek(0, io.SeekStart); err != nil {
		return ExportWAVResult{}, &ServiceError{
			Code:      "INTERNAL",
			Message:   "回写 WAV 文件头失败",
			Detail:    err.Error(),
			Retryable: false,
		}
	}
	if err := audio.WriteWAVHeader(tmpFile, format, uint32(totalPCMSize)); err != nil {
		return ExportWAVResult{}, &ServiceError{
			Code:      "INTERNAL",
			Message:   "生成 WAV 文件头失败",
			Detail:    err.Error(),
			Retryable: false,
		}
	}
	if err := tmpFile.Sync(); err != nil {
		return ExportWAVResult{}, &ServiceError{
			Code:      "INTERNAL",
			Message:   "同步导出文件到磁盘失败",
			Detail:    err.Error(),
			Retryable: false,
		}
	}
	if err := tmpFile.Close(); err != nil {
		return ExportWAVResult{}, &ServiceError{
			Code:      "INTERNAL",
			Message:   "关闭临时导出文件失败",
			Detail:    err.Error(),
			Retryable: false,
		}
	}
	if err := os.Rename(tmpPath, absOut); err != nil {
		return ExportWAVResult{}, &ServiceError{
			Code:      "INTERNAL",
			Message:   "原子替换目标 WAV 文件失败",
			Detail:    err.Error(),
			Retryable: false,
		}
	}
	committed = true

	return ExportWAVResult{
		TaskID:       taskID,
		OutputPath:   absOut,
		BytesWritten: int64(44 + totalPCMSize),
		SampleRate:   format.SampleRate,
		Channels:     format.Channels,
		DurationMs:   pcmDurationMs(totalPCMSize, format),
	}, nil
}

func (s *SynthesisService) prepareRequest(req SynthesizeRequest) (
	client *RuntimeClient,
	modelID string,
	voiceID string,
	speed float64,
	chunks []string,
	err error,
) {
	trimmedText := strings.TrimSpace(req.Text)
	if trimmedText == "" {
		return nil, "", "", 0, nil, &ServiceError{
			Code:      "INVALID_ARGUMENT",
			Message:   "请输入需要合成的文本内容",
			Retryable: false,
		}
	}
	if len(req.Text) > DefaultMaxTTSTextBytes {
		return nil, "", "", 0, nil, &ServiceError{
			Code:      "INVALID_ARGUMENT",
			Message:   fmt.Sprintf("文本长度超出 %d 字节上限", DefaultMaxTTSTextBytes),
			Retryable: false,
		}
	}

	speed = req.Speed
	if speed == 0 {
		speed = 1.0
	}
	if speed < DefaultMinTTSSpeed || speed > DefaultMaxTTSSpeed {
		return nil, "", "", 0, nil, &ServiceError{
			Code:      "INVALID_ARGUMENT",
			Message:   fmt.Sprintf("语速必须在 %.1f 到 %.1f 之间", DefaultMinTTSSpeed, DefaultMaxTTSSpeed),
			Retryable: false,
		}
	}

	client, err = s.currentClient()
	if err != nil {
		return nil, "", "", 0, nil, err
	}

	voicesRes, err := s.ListVoices(req.Model)
	if err != nil {
		return nil, "", "", 0, nil, err
	}
	if !voicesRes.Installed || len(voicesRes.Models) == 0 {
		return nil, "", "", 0, nil, &ServiceError{
			Code:      "MODEL_NOT_FOUND",
			Message:   voicesRes.Reason,
			Retryable: false,
		}
	}

	modelID = strings.TrimSpace(req.Model)
	if modelID == "" {
		modelID = voicesRes.Models[0].ID
	}
	voiceID = strings.TrimSpace(req.Voice)
	if voiceID == "" {
		return nil, "", "", 0, nil, &ServiceError{
			Code:      "INVALID_ARGUMENT",
			Message:   "请选择语音合成音色",
			Retryable: false,
		}
	}

	voiceValid := false
	for _, v := range voicesRes.Voices {
		if v.ID == voiceID && v.ModelID == modelID {
			voiceValid = true
			break
		}
	}
	if !voiceValid && len(voicesRes.Voices) > 0 {
		return nil, "", "", 0, nil, &ServiceError{
			Code:      "INVALID_ARGUMENT",
			Message:   fmt.Sprintf("当前模型 %s 不支持音色 %s", modelID, voiceID),
			Retryable: false,
		}
	}

	chunks = splitSpeechChunks(trimmedText, s.chunkMaxBytes)
	if len(chunks) == 0 {
		return nil, "", "", 0, nil, &ServiceError{
			Code:      "INVALID_ARGUMENT",
			Message:   "文本分段结果为空",
			Retryable: false,
		}
	}
	return client, modelID, voiceID, speed, chunks, nil
}

func (s *SynthesisService) currentClient() (*RuntimeClient, error) {
	if s.runtime == nil {
		return nil, &ServiceError{
			Code:      "UNAVAILABLE",
			Message:   "运行时服务未初始化",
			Retryable: true,
		}
	}
	s.runtime.mu.RLock()
	client := s.runtime.client
	s.runtime.mu.RUnlock()
	if client == nil {
		return nil, &ServiceError{
			Code:      "UNAVAILABLE",
			Message:   "未连接本地 AI 服务",
			Retryable: true,
		}
	}
	return client, nil
}

func (s *SynthesisService) callSpeechEndpoint(
	ctx context.Context,
	client *RuntimeClient,
	modelID, voiceID string,
	speed float64,
	input string,
) ([]byte, error) {
	if !validToken(client.tokens.Inference) {
		return nil, &ServiceError{
			Code:      "UNAUTHENTICATED",
			Message:   "缺少有效的推理访问令牌",
			Retryable: false,
		}
	}

	reqBody := struct {
		Input          string  `json:"input"`
		Model          string  `json:"model,omitempty"`
		Voice          string  `json:"voice"`
		Speed          float64 `json:"speed,omitempty"`
		ResponseFormat string  `json:"response_format,omitempty"`
	}{
		Input:          input,
		Model:          modelID,
		Voice:          voiceID,
		Speed:          speed,
		ResponseFormat: "wav",
	}
	rawJSON, err := json.Marshal(reqBody)
	if err != nil {
		return nil, &ServiceError{
			Code:      "INTERNAL",
			Message:   "序列化合成请求失败",
			Detail:    err.Error(),
			Retryable: false,
		}
	}

	targetURL := client.baseURL.JoinPath("/v1/audio/speech").String()
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(rawJSON))
	if err != nil {
		return nil, &ServiceError{
			Code:      "INTERNAL",
			Message:   "构造合成请求失败",
			Detail:    err.Error(),
			Retryable: false,
		}
	}
	httpReq.Header.Set("Authorization", "Bearer "+client.tokens.Inference)
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := s.httpClient.Do(httpReq)
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return nil, &ServiceError{Code: "CANCELED", Message: "语音合成已取消", Retryable: true}
		}
		return nil, &ServiceError{
			Code:      "UNAVAILABLE",
			Message:   "调用语音合成服务失败",
			Detail:    err.Error(),
			Retryable: true,
		}
	}
	defer resp.Body.Close()

	// 上限 32 MiB，与 server/httpapi/speech.go defaultSpeechOutputBytes 对齐。
	data, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return nil, &ServiceError{Code: "CANCELED", Message: "语音合成已取消", Retryable: true}
		}
		return nil, &ServiceError{
			Code:      "INTERNAL",
			Message:   "读取合成音频响应失败",
			Detail:    err.Error(),
			Retryable: true,
		}
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, decodeAPIError(resp.StatusCode, data)
	}
	return data, nil
}

func (t *speechSynthesisTask) isCanceled() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.canceled
}

func (s *SynthesisService) nextTaskID(prefix string) string {
	var raw [4]byte
	_, _ = rand.Read(raw[:])
	return fmt.Sprintf("%s-%d-%s", prefix, s.taskSeq.Add(1), hex.EncodeToString(raw[:]))
}

func (s *SynthesisService) emitProgress(ev TTSProgressEvent) {
	s.mu.Lock()
	cb := s.onProgress
	listeners := append([]func(TTSProgressEvent){}, s.progressListeners...)
	copyEv := ev
	s.lastProgress = &copyEv
	s.mu.Unlock()
	if cb != nil {
		cb(ev)
	}
	for _, listener := range listeners {
		listener(ev)
	}
}

func (s *SynthesisService) emitCanceled(taskID string, chunkIdx, totalChunks int, totalBytes uint64, format audio.PlaybackFormat) {
	s.emitCanceledWithSynthState(taskID, "canceled", chunkIdx, totalChunks, 0, totalBytes, format)
}

func (s *SynthesisService) emitCanceledWithSynthState(
	taskID, synthState string,
	chunkIdx, totalChunks int,
	playedBytes, totalBytes uint64,
	format audio.PlaybackFormat,
) {
	s.emitProgress(TTSProgressEvent{
		TaskID:      taskID,
		SynthState:  synthState,
		PlayState:   "stopped",
		ChunkIndex:  chunkIdx,
		TotalChunks: totalChunks,
		PlayedBytes: playedBytes,
		TotalBytes:  totalBytes,
		SampleRate:  format.SampleRate,
		DurationMs:  pcmDurationMs(totalBytes, format),
	})
}

func (s *SynthesisService) emitError(
	taskID, synthState, playState string,
	chunkIdx, totalChunks int,
	totalBytes uint64,
	format audio.PlaybackFormat,
	err error,
) {
	se := toServiceError(err)
	s.emitProgress(TTSProgressEvent{
		TaskID:      taskID,
		SynthState:  synthState,
		PlayState:   playState,
		ChunkIndex:  chunkIdx,
		TotalChunks: totalChunks,
		TotalBytes:  totalBytes,
		SampleRate:  format.SampleRate,
		DurationMs:  pcmDurationMs(totalBytes, format),
		Error:       se,
	})
}

func toServiceError(err error) *ServiceError {
	if err == nil {
		return nil
	}
	var se *ServiceError
	if errors.As(err, &se) {
		return se
	}
	return &ServiceError{
		Code:      "INTERNAL",
		Message:   err.Error(),
		Retryable: false,
	}
}

func pcmDurationMs(pcmBytes uint64, format audio.PlaybackFormat) int64 {
	if format.SampleRate <= 0 || format.Channels <= 0 || format.BitsPerSample <= 0 {
		return 0
	}
	bytesPerSec := uint64(format.SampleRate * format.Channels * (format.BitsPerSample / 8))
	if bytesPerSec == 0 {
		return 0
	}
	return int64((pcmBytes * 1000) / bytesPerSec)
}

func buildTTSModelAndVoices(m ModelResidencyInfo) (TTSModelInfo, []TTSVoiceInfo) {
	if m.ID == KokoroModelID || strings.Contains(m.ID, "kokoro") {
		voices := make([]TTSVoiceInfo, 0, len(kokoroVoiceNames))
		for _, id := range kokoroVoiceNames {
			lang := "zh"
			gender := "female"
			switch {
			case strings.HasPrefix(id, "af_"):
				lang = "en-us"
				gender = "female"
			case strings.HasPrefix(id, "bf_"):
				lang = "en-gb"
				gender = "female"
			case strings.HasPrefix(id, "zm_"):
				lang = "zh"
				gender = "male"
			case strings.HasPrefix(id, "zf_"):
				lang = "zh"
				gender = "female"
			}
			voices = append(voices, TTSVoiceInfo{
				ID:         id,
				ModelID:    m.ID,
				Name:       formatKokoroVoiceDisplayName(id, lang, gender),
				Language:   lang,
				Gender:     gender,
				SampleRate: KokoroSampleRate,
			})
		}
		return TTSModelInfo{
			ID:           m.ID,
			Version:      m.Version,
			State:        m.State,
			SampleRate:   KokoroSampleRate,
			MinSpeed:     DefaultMinTTSSpeed,
			MaxSpeed:     DefaultMaxTTSSpeed,
			DefaultSpeed: 1.0,
			VoiceCount:   len(voices),
			Languages:    []string{"zh", "en-us", "en-gb"},
		}, voices
	}

	return TTSModelInfo{
		ID:           m.ID,
		Version:      m.Version,
		State:        m.State,
		SampleRate:   KokoroSampleRate,
		MinSpeed:     DefaultMinTTSSpeed,
		MaxSpeed:     DefaultMaxTTSSpeed,
		DefaultSpeed: 1.0,
		VoiceCount:   0,
		Languages:    []string{},
	}, []TTSVoiceInfo{}
}

func formatKokoroVoiceDisplayName(id, lang, gender string) string {
	switch id {
	case "af_maple":
		return "Maple (美式英语 · 女声)"
	case "af_sol":
		return "Sol (美式英语 · 女声)"
	case "bf_vale":
		return "Vale (英式英语 · 女声)"
	default:
		if lang == "zh" {
			if gender == "male" {
				return fmt.Sprintf("%s (中文 · 男声)", id)
			}
			return fmt.Sprintf("%s (中文 · 女声)", id)
		}
		return id
	}
}

// splitSpeechChunks 将长文本按句末标点与换行确定性拆分为不超过 maxChunkBytes 的句段，
// 保证顺序完整、不截断 UTF-8 字符、不丢失非空语句。
func splitSpeechChunks(text string, maxChunkBytes int) []string {
	if maxChunkBytes <= 0 {
		maxChunkBytes = DefaultTTSChunkBytes
	}
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil
	}

	sentences := splitByDelimiters(trimmed, isSentenceTerminator)
	var chunks []string
	var current strings.Builder

	flushCurrent := func() {
		if current.Len() > 0 {
			s := strings.TrimSpace(current.String())
			if s != "" {
				chunks = append(chunks, s)
			}
			current.Reset()
		}
	}

	for _, sent := range sentences {
		if len(sent) > maxChunkBytes {
			flushCurrent()
			subParts := splitOversizedSentence(sent, maxChunkBytes)
			chunks = append(chunks, subParts...)
			continue
		}
		if current.Len() == 0 {
			current.WriteString(sent)
			continue
		}
		if current.Len()+1+len(sent) <= maxChunkBytes {
			current.WriteByte(' ')
			current.WriteString(sent)
		} else {
			flushCurrent()
			current.WriteString(sent)
		}
	}
	flushCurrent()
	return chunks
}

func splitOversizedSentence(sent string, maxChunkBytes int) []string {
	clauses := splitByDelimiters(sent, isClauseDelimiter)
	var out []string
	var current strings.Builder

	flush := func() {
		if current.Len() > 0 {
			s := strings.TrimSpace(current.String())
			if s != "" {
				out = append(out, s)
			}
			current.Reset()
		}
	}

	for _, clause := range clauses {
		if len(clause) > maxChunkBytes {
			flush()
			out = append(out, splitByUTF8Bytes(clause, maxChunkBytes)...)
			continue
		}
		if current.Len() == 0 {
			current.WriteString(clause)
			continue
		}
		if current.Len()+1+len(clause) <= maxChunkBytes {
			current.WriteByte(' ')
			current.WriteString(clause)
		} else {
			flush()
			current.WriteString(clause)
		}
	}
	flush()
	return out
}

func splitByDelimiters(text string, isDelim func(rune) bool) []string {
	var out []string
	var buf strings.Builder
	for _, r := range text {
		buf.WriteRune(r)
		if isDelim(r) {
			part := strings.TrimSpace(buf.String())
			if part != "" {
				out = append(out, part)
			}
			buf.Reset()
		}
	}
	if part := strings.TrimSpace(buf.String()); part != "" {
		out = append(out, part)
	}
	return out
}

func splitByUTF8Bytes(text string, maxBytes int) []string {
	var out []string
	start := 0
	for start < len(text) {
		end := start + maxBytes
		if end >= len(text) {
			part := strings.TrimSpace(text[start:])
			if part != "" {
				out = append(out, part)
			}
			break
		}
		for end > start && !utf8.RuneStart(text[end]) {
			end--
		}
		if end == start {
			_, size := utf8.DecodeRuneInString(text[start:])
			end = start + size
		}
		part := strings.TrimSpace(text[start:end])
		if part != "" {
			out = append(out, part)
		}
		start = end
	}
	return out
}

func isSentenceTerminator(r rune) bool {
	switch r {
	case '\n', '\r', '。', '！', '？', '.', '!', '?', '；', ';':
		return true
	default:
		return false
	}
}

func isClauseDelimiter(r rune) bool {
	switch r {
	case '，', ',', '、', '：', ':', ' ':
		return true
	default:
		return false
	}
}
