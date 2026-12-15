package services

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ipadroid/voxkite/apps/desktop/audio"
	"github.com/ipadroid/voxkite/apps/desktop/platform"
	"github.com/ipadroid/voxkite/pkg/client"
	"github.com/ipadroid/voxkite/pkg/speech"
)

const (
	// DefaultMaxWAVBytes 限制单次文件转写 WAV 大小上限（100 MiB），防止资源耗尽。
	DefaultMaxWAVBytes int64 = 100 * 1024 * 1024
)

// ASRSegment 表示带有真实采样时间线的识别分段（无时间戳时 StartMs/EndMs 为 nil，绝不伪造）。
type ASRSegment struct {
	SegmentID   int    `json:"segmentId"`
	Revision    int    `json:"revision"`
	StartSample int64  `json:"startSample"`
	EndSample   int64  `json:"endSample"`
	StartMs     *int64 `json:"startMs,omitempty"`
	EndMs       *int64 `json:"endMs,omitempty"`
	Text        string `json:"text"`
	Language    string `json:"language,omitempty"`
}

// ASRTextEvent 对应 asr.partial / asr.final / asr.completed 统一事件载荷。
type ASRTextEvent struct {
	SessionID      string       `json:"sessionId"`
	TaskID         string       `json:"taskId,omitempty"`
	Generation     uint64       `json:"generation"`
	Kind           string       `json:"kind"` // partial / final / completed / canceled
	Revision       int          `json:"revision"`
	SegmentID      int          `json:"segmentId"`
	Text           string       `json:"text"`
	RawText        string       `json:"rawText,omitempty"`
	NormalizedText string       `json:"normalizedText,omitempty"`
	RewrittenText  string       `json:"rewrittenText,omitempty"`
	SelectedText   string       `json:"selectedText,omitempty"`
	Mode           string       `json:"mode,omitempty"`
	StartSample    int64        `json:"startSample,omitempty"`
	EndSample      int64        `json:"endSample,omitempty"`
	Segments       []ASRSegment `json:"segments,omitempty"`
	Warnings       []string     `json:"warnings,omitempty"`
}

// TaskProgressEvent 对应 task.updated / task.failed 事件载荷。
type TaskProgressEvent struct {
	TaskID   string        `json:"taskId"`
	Kind     string        `json:"kind"`  // asr.file / asr.realtime
	Stage    string        `json:"stage"` // validating / uploading / transcribing / completed / canceled / failed
	Progress int           `json:"progress"`
	Terminal bool          `json:"terminal"`
	Message  string        `json:"message,omitempty"`
	Error    *ServiceError `json:"error,omitempty"`
}

// RealtimeStartRequest 配置实时麦克风语音识别会话。
type RealtimeStartRequest struct {
	CaptionMode     string `json:"captionMode,omitempty"`
	CaptionStyle    string `json:"captionStyle,omitempty"`
	CaptionFontSize int    `json:"captionFontSize,omitempty"`
	CaptionOpacity  int    `json:"captionOpacity,omitempty"`
	CaptionLines    int    `json:"captionLines,omitempty"`
	Captions        bool   `json:"captions,omitempty"`
	DeviceID        string `json:"deviceId"`
	Model           string `json:"model"`
	Language        string `json:"language"`
	Mode            string `json:"mode"` // 默认 fast；实时期间不调用 LLM
	Purpose         string `json:"purpose"`
}

// TranscribeFileRequest 配置文件转写任务。
type TranscribeFileRequest struct {
	FilePath string `json:"filePath"`
	Model    string `json:"model"`
	Language string `json:"language"`
	Mode     string `json:"mode"` // 默认 fast
}

// TranscribeFileResult 保存文件转写完成后的完整结构化文本与分段。
type TranscribeFileResult struct {
	TaskID         string       `json:"taskId"`
	FilePath       string       `json:"filePath"`
	RawText        string       `json:"rawText"`
	NormalizedText string       `json:"normalizedText,omitempty"`
	RewrittenText  string       `json:"rewrittenText,omitempty"`
	SelectedText   string       `json:"selectedText"`
	Mode           string       `json:"mode"`
	Segments       []ASRSegment `json:"segments"`
	Warnings       []string     `json:"warnings"`
}

// SpeechClient 抽象用于测试注入与真实 pkg/client 的 ASR 调用契约。
type SpeechClient interface {
	NewSession(ctx context.Context, cfg speech.SessionConfig) (speech.Session, error)
	Transcribe(ctx context.Context, in speech.TranscribeRequest) (speech.Transcript, error)
}

type speechClientFactory func() (SpeechClient, error)

type realtimeSessionHandle struct {
	captions    platform.CaptionWindow
	stopping    bool
	sessionID   string
	generation  uint64
	stream      audio.CaptureStream
	session     speech.Session
	cancelCtx   context.CancelFunc
	feedDone    chan struct{}
	stopCapture func() error
	eventDone   chan struct{}

	mu        sync.Mutex
	canceled  bool
	finished  bool
	completed *ASRTextEvent
	err       error
}

type fileTaskHandle struct {
	taskID string
	cancel context.CancelFunc
	done   chan struct{}
}

// SpeechService 提供实时 ASR 会话与 WAV 文件转写能力。
type SpeechService struct {
	early         *earlyInput
	runtime       *RuntimeService
	audio         *AudioService
	clientFactory speechClientFactory
	maxWAVBytes   int64

	mu         sync.Mutex
	generation uint64
	taskSeq    atomic.Uint64
	activeRT   *realtimeSessionHandle
	fileTasks  map[string]*fileTaskHandle
	fileResult map[string]*TranscribeFileResult

	onLevel func(AudioLevelEvent)
	onASR   func(eventName string, payload ASRTextEvent)
	onTask  func(eventName string, payload TaskProgressEvent)
}

// NewSpeechService 构造 SpeechService 实例。
func NewSpeechService(rt *RuntimeService, audioSvc *AudioService) *SpeechService {
	s := &SpeechService{
		runtime:     rt,
		audio:       audioSvc,
		maxWAVBytes: DefaultMaxWAVBytes,
		fileTasks:   make(map[string]*fileTaskHandle),
		fileResult:  make(map[string]*TranscribeFileResult),
	}
	s.clientFactory = s.defaultClientFactory
	return s
}

func (s *SpeechService) defaultClientFactory() (SpeechClient, error) {
	if s.runtime == nil {
		return nil, &ServiceError{Code: "UNAVAILABLE", Message: "运行时服务未初始化", Retryable: true}
	}
	s.runtime.mu.RLock()
	rc := s.runtime.client
	s.runtime.mu.RUnlock()
	if rc == nil {
		return nil, &ServiceError{Code: "UNAVAILABLE", Message: "本地服务未连接，请先启动或连接 Voxkite Daemon", Retryable: true}
	}
	cli, err := client.New(client.Options{
		Endpoint:       rc.Endpoint(),
		RequestTimeout: 120 * time.Second,
		Token: func(context.Context) (string, error) {
			return rc.tokens.Inference, nil
		},
	})
	if err != nil {
		return nil, mapSpeechError(err)
	}
	return cli, nil
}

// SetCallbacks 注册实时电平、ASR 文本与任务进度事件回调。
func (s *SpeechService) SetCallbacks(
	onLevel func(AudioLevelEvent),
	onASR func(eventName string, payload ASRTextEvent),
	onTask func(eventName string, payload TaskProgressEvent),
) {
	s.mu.Lock()
	s.onLevel = onLevel
	s.onASR = onASR
	s.onTask = onTask
	s.mu.Unlock()
}

func (s *SpeechService) resolveASRModel(requested string) (string, error) {
	model := strings.TrimSpace(requested)
	if model != "" {
		return model, nil
	}
	if s.runtime == nil {
		return "", &ServiceError{Code: "MODEL_NOT_FOUND", Message: "未找到可用的语音识别模型，请先安装并加载 ASR 模型", Retryable: false}
	}
	if id := s.runtime.audioDefaults().ASRModel; id != "" {
		return id, nil
	}
	snap := s.runtime.currentSnapshot()
	if len(snap.Models) == 0 && snap.Capabilities.ASR.ModelID == "" {
		snap = s.runtime.Snapshot()
	}
	if snap.Capabilities.ASR.ModelID != "" && snap.Capabilities.ASR.Status == CapabilityAvailable {
		return snap.Capabilities.ASR.ModelID, nil
	}
	// 其次在已加载/可用模型列表中查找 ASR 模型
	for _, m := range snap.Models {
		if m.Task == "asr" && (m.State == "loaded" || m.State == "ready" || m.State == "installed") {
			return m.ID, nil
		}
	}
	for _, m := range snap.Models {
		if m.Task == "asr" {
			return m.ID, nil
		}
	}
	return "", &ServiceError{
		Code:      "MODEL_NOT_FOUND",
		Message:   "未检测到可用的 ASR 模型，请先前往模型管理下载并加载语音识别模型",
		Retryable: false,
	}
}

func parseSpeechMode(raw string) (speech.Mode, error) {
	m := strings.TrimSpace(strings.ToLower(raw))
	if m == "" {
		return speech.ModeFast, nil
	}
	mode := speech.Mode(m)
	if !mode.Valid() {
		return "", &ServiceError{Code: "INVALID_ARGUMENT", Message: "不支持的文本处理模式: " + raw}
	}
	return mode, nil
}

// isStreamingASRModel 判断模型 ID 是否为真流式（online transducer）字幕模型。
func isStreamingASRModel(id string) bool {
	switch strings.TrimSpace(id) {
	case "zipformer-streaming-zh-en",
		"x-asr-160ms-streaming-zipformer-zh-en-punct-int8",
		"x-asr-480ms-streaming-zipformer-zh-en-punct-int8":
		return true
	default:
		return false
	}
}

// StartRealtime 启动实时麦克风语音识别会话（单会话互斥；实时期间不调用 LLM）。
func (s *SpeechService) StartRealtime(req RealtimeStartRequest) (TaskRef, error) {
	return s.startRealtime(context.Background(), req)
}
func (s *SpeechService) startRealtime(parent context.Context, req RealtimeStartRequest) (TaskRef, error) {
	early, _ := parent.Value(captureKey{}).(*earlyInput)
	if early != nil && early.owner != s {
		return TaskRef{}, context.Canceled
	}
	if s.audio == nil {
		return TaskRef{}, &ServiceError{Code: "UNAVAILABLE", Message: "音频服务未初始化"}
	}
	if req.Captions {
		switch req.CaptionMode {
		case "", "streaming":
			req.Language = ""
			if !isStreamingASRModel(req.Model) {
				req.Model = s.runtime.audioDefaults().CaptionModel
			}
			if req.Model == "" {
				req.Model = "zipformer-streaming-zh-en"
			}
		case "segmented":
			if isStreamingASRModel(req.Model) {
				return TaskRef{}, &ServiceError{Code: "INVALID_ARGUMENT", Message: "分段字幕需要离线识别模型"}
			}
		default:
			return TaskRef{}, &ServiceError{Code: "INVALID_ARGUMENT", Message: "未知字幕模式"}
		}
		req.Mode = string(speech.ModeRaw)
		req.Purpose = string(speech.PurposeGeneral)
	}
	mode, err := parseSpeechMode(req.Mode)
	if err != nil {
		return TaskRef{}, err
	}
	purpose := speech.Purpose(strings.TrimSpace(req.Purpose))
	if purpose == "" {
		purpose = speech.PurposeGeneral
	}
	if err := speech.ValidatePurposeMode(purpose, mode); err != nil {
		return TaskRef{}, mapSpeechError(err)
	}

	s.mu.Lock()
	if s.early != early || s.activeRT != nil || len(s.fileTasks) > 0 {
		s.mu.Unlock()
		return TaskRef{}, &ServiceError{
			Code:      "BUSY",
			Message:   "当前已有语音识别或文件转写任务正在运行，请等待完成或取消后再试",
			Retryable: true,
		}
	}
	s.mu.Unlock()

	// 若试音正在进行，先释放麦克风
	if s.audio.IsMicTesting() {
		_ = s.audio.StopMicTest()
	}

	modelID, err := s.resolveASRModel(req.Model)
	if err != nil {
		return TaskRef{}, err
	}
	cli, err := s.clientFactory()
	if err != nil {
		return TaskRef{}, err
	}

	// The WebSocket creation deadline covers the handshake, not a cold model load.
	if s.runtime != nil && s.runtime.needsASRLoad(modelID) {
		switch modelID {
		case "parakeet-tdt-0.6b-v3-int8",
			"zipformer-streaming-zh-en",
			"x-asr-160ms-streaming-zipformer-zh-en-punct-int8",
			"x-asr-480ms-streaming-zipformer-zh-en-punct-int8",
			"sensevoice-int8",
			"x-asr-zipformer-zh-en-punct-int8":
			// A cold status endpoint can report MODEL_NOT_READY while the
			// inference route can still load the model or explain a policy refusal.
			if _, err := NewModelService(ModelServiceOptions{Runtime: s.runtime}).LoadModel(modelID); err != nil && mapSpeechError(err).Code != "MODEL_NOT_READY" {
				return TaskRef{}, err
			}
		}
	}
	if err := parent.Err(); err != nil {
		return TaskRef{}, err
	}
	ctx, cancel := context.WithCancel(parent)
	sessionCfg := speech.SessionConfig{
		Model:    modelID,
		Language: strings.TrimSpace(req.Language),
		Mode:     mode,
		Purpose:  purpose,
		Format:   speech.FormatPCM16Mono16k,
	}
	if req.Captions && req.CaptionMode != "segmented" {
		sessionCfg.Streaming = speech.StreamingTrue
		sessionCfg.Preview = true
	}
	wsSession, err := cli.NewSession(ctx, sessionCfg)
	if err != nil {
		cancel()
		return TaskRef{}, mapSpeechError(err)
	}

	var stream audio.CaptureStream
	if early != nil {
		stream = early
	} else {
		stream, err = s.audio.OpenCapture(req.DeviceID)
	}
	if err != nil {
		cancel()
		_ = wsSession.Cancel()
		return TaskRef{}, mapAudioError(err)
	}

	s.mu.Lock()
	if s.early != early || s.activeRT != nil || len(s.fileTasks) > 0 {
		s.mu.Unlock()
		cancel()
		_ = stream.Stop()
		_ = wsSession.Cancel()
		return TaskRef{}, &ServiceError{Code: "BUSY", Message: "语音识别会话并发冲突", Retryable: true}
	}
	s.generation++
	gen := s.generation
	sessionID := fmt.Sprintf("rt-%d-%d", gen, s.taskSeq.Add(1))
	handle := &realtimeSessionHandle{
		sessionID:   sessionID,
		generation:  gen,
		stream:      stream,
		session:     wsSession,
		cancelCtx:   cancel,
		feedDone:    make(chan struct{}),
		eventDone:   make(chan struct{}),
		stopCapture: sync.OnceValue(stream.Stop),
	}
	if req.Captions {
		handle.captions = platform.OpenCaptions(func() {
			// StopRealtime owns terminal reporting for both ordinary and caption sessions.
			_, _ = s.StopRealtime(sessionID)
		}, platform.CaptionOptions{Style: req.CaptionStyle, FontSize: req.CaptionFontSize, Opacity: req.CaptionOpacity, Lines: req.CaptionLines})
		if handle.captions == nil {
			s.mu.Unlock()
			cancel()
			_ = stream.Stop()
			_ = wsSession.Cancel()
			return TaskRef{}, &ServiceError{Code: "UNSUPPORTED", Message: "当前平台不支持悬浮字幕"}
		}
	}
	s.early = nil
	s.activeRT = handle
	s.mu.Unlock()

	go s.pumpRealtimeAudio(ctx, handle)
	go s.pumpRealtimeEvents(handle)

	return TaskRef{
		Model:     modelID,
		TaskID:    sessionID,
		SessionID: sessionID,
	}, nil
}

// The audio pump must never call a public close method that waits for itself.
// Record the first error before interrupting the transport: its cancellation
// must not replace a precise capture/feed error with a generic WS error.
func (h *realtimeSessionHandle) fail(err error) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.canceled || h.finished || h.err != nil {
		return false
	}
	h.err = err
	return true
}

func (h *realtimeSessionHandle) interrupt(err error) {
	// Explicit cancellation owns its own RPC. Do not race Cancel with another
	// terminal operation if the capture read notices the cancellation first.
	if h.fail(err) {
		h.cancelCtx()
		_ = h.session.Close()
	}
}

func (s *SpeechService) pumpRealtimeAudio(ctx context.Context, h *realtimeSessionHandle) {
	defer close(h.feedDone)

	throttler := audio.NewLevelThrottler(audio.DefaultLevelInterval)
	buf := make([]byte, 640) // 20ms @ 16kHz PCM16
	var lastOverflow uint64

	for {
		n, err := h.stream.Read(ctx, buf)
		if n > 0 {
			stats := h.stream.Stats()
			if throttler.Allow() {
				metrics := audio.ComputePCM16Level(buf[:n], audio.DefaultBarCount)
				s.emitLevel(AudioLevelEvent{
					SessionID:     h.sessionID,
					RMS:           metrics.RMS,
					Peak:          metrics.Peak,
					DB:            metrics.DB,
					Bars:          metrics.Bars,
					OverflowCount: stats.OverflowCount,
					DroppedBytes:  stats.DroppedBytes,
				})
			}
			if stats.OverflowCount > lastOverflow {
				lastOverflow = stats.OverflowCount
				s.emitTask(EventTaskUpdated, TaskProgressEvent{
					TaskID:   h.sessionID,
					Kind:     "asr.realtime",
					Stage:    "recording",
					Progress: 0,
					Message:  fmt.Sprintf("音频缓冲溢出 %d 次（已丢弃 %d 字节）", stats.OverflowCount, stats.DroppedBytes),
				})
			}

			h.mu.Lock()
			canceled := h.canceled
			h.mu.Unlock()
			if canceled {
				return
			}

			frame := speech.AudioFrame{
				Format: speech.FormatPCM16Mono16k,
				Data:   buf[:n],
			}
			if feedErr := feedWithBackpressure(ctx, h.session, frame); feedErr != nil {
				h.interrupt(feedErr)
				return
			}
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				h.interrupt(mapAudioError(err))
			} else {
				// Early dictation intentionally stops before the recognizer is ready.
				// It must still be allowed to drain on key-up.
				_, early := h.stream.(*earlyInput)
				h.mu.Lock()
				unexpected := !early && !h.stopping && !h.canceled && !h.finished && h.err == nil
				h.mu.Unlock()
				if unexpected {
					h.interrupt(mapAudioError(audio.ErrDeviceUnavailable))
				}
			}
			return
		}
	}
}

func (s *SpeechService) pumpRealtimeEvents(h *realtimeSessionHandle) {
	defer close(h.eventDone)
	// The event pump is the single retirement owner. Never clear activeRT or
	// expose a terminal event while a native stream can still collect frames.
	defer func() {
		h.mu.Lock()
		if !h.canceled && !h.stopping && !h.finished && h.err == nil {
			h.err = &ServiceError{Code: "UNAVAILABLE", Message: "录音连接已中断，请重试", Retryable: true}
		}
		h.mu.Unlock()
		h.cancelCtx()
		if err := h.stopCapture(); err != nil {
			h.fail(mapAudioError(err))
		}
		<-h.feedDone
		if h.captions != nil {
			h.captions.Close()
		}
		h.mu.Lock()
		failed, completed, canceled := h.err, h.completed, h.canceled
		h.mu.Unlock()
		s.mu.Lock()
		if s.activeRT == h {
			s.activeRT = nil
		}
		s.mu.Unlock()
		if canceled {
			return
		}
		if failed != nil {
			s.emitTask(EventTaskFailed, TaskProgressEvent{TaskID: h.sessionID, Kind: "asr.realtime", Stage: "failed", Terminal: true, Error: mapSpeechError(failed)})
		} else if completed != nil {
			s.emitASR(EventASRCompleted, *completed)
		}
	}()

	for ev := range h.session.Events() {
		h.mu.Lock()
		canceled := h.canceled
		h.mu.Unlock()
		if canceled {
			continue
		}

		switch ev.Type {
		case speech.EventTranscriptPartial:
			if seg, ok := ev.Payload.(speech.Segment); ok {
				if h.captions != nil {
					h.captions.Update(seg.Text, false)
				}
				s.emitASR(EventASRPartial, ASRTextEvent{
					SessionID:   h.sessionID,
					Generation:  h.generation,
					Kind:        "partial",
					Revision:    seg.Revision,
					SegmentID:   seg.SegmentID,
					Text:        seg.Text,
					StartSample: seg.StartSample,
					EndSample:   seg.EndSample,
				})
			}
		case speech.EventTranscriptFinal:
			if seg, ok := ev.Payload.(speech.Segment); ok {
				if h.captions != nil {
					h.captions.Update(seg.Text, true)
				}
				s.emitASR(EventASRFinal, ASRTextEvent{
					SessionID:   h.sessionID,
					Generation:  h.generation,
					Kind:        "final",
					Revision:    seg.Revision,
					SegmentID:   seg.SegmentID,
					Text:        seg.Text,
					StartSample: seg.StartSample,
					EndSample:   seg.EndSample,
				})
			}
		case speech.EventSessionCompleted:
			if tr, ok := ev.Payload.(speech.Transcript); ok {
				completed := transcriptToASREvent(h.sessionID, "", h.generation, tr)
				h.mu.Lock()
				h.completed = &completed
				h.finished = true
				h.mu.Unlock()
				return
			}
		case speech.EventSessionCanceled:
			// A local CancelRealtime already owns the canceled state. An unsolicited
			// server cancellation instead must release the UI's recording state.
			h.fail(&ServiceError{Code: "CANCELED", Message: "录音已中断", Retryable: true})
			return
		case speech.EventError:
			if ep, ok := ev.Payload.(speech.ErrorPayload); ok && ep.Terminal {
				svcErr := &ServiceError{
					Code:      string(ep.Error.Code),
					Message:   ep.Error.Message,
					Retryable: ep.Error.Retryable,
				}
				h.fail(svcErr)
				return
			}
		}
	}
}

// StopRealtime 停止采集并排空尾段音频，等待服务端完成终态识别后返回结果。
func (s *SpeechService) StopRealtime(sessionID string) (ASRTextEvent, error) {
	s.mu.Lock()
	h := s.activeRT
	s.mu.Unlock()
	if h == nil || (sessionID != "" && h.sessionID != sessionID) {
		return ASRTextEvent{}, &ServiceError{Code: "INVALID_ARGUMENT", Message: "当前没有匹配的活跃录音会话"}
	}

	h.mu.Lock()
	if h.stopping || h.canceled || h.err != nil || h.finished {
		h.mu.Unlock()
		return ASRTextEvent{}, &ServiceError{Code: "BUSY", Message: "录音已在结束中"}
	}
	h.stopping = true
	h.mu.Unlock()
	// 1. 停止麦克风并等待泵协程将环形缓冲尾段数据全部 Feed 完毕
	if stopErr := h.stopCapture(); stopErr != nil {
		h.interrupt(mapAudioError(stopErr))
	}
	<-h.feedDone
	h.mu.Lock()
	pumpErr := h.err
	h.mu.Unlock()
	if pumpErr != nil {
		<-h.eventDone
		return ASRTextEvent{}, mapSpeechError(pumpErr)
	}

	// 2. 调用 session.Finish 排空服务端队列并拿到完整 Transcript
	finishCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	tr, err := h.session.Finish(finishCtx)
	if err != nil {
		h.fail(err)
		_ = h.session.Close()
	}
	h.cancelCtx()
	<-h.eventDone

	h.mu.Lock()
	completed, terminalErr := h.completed, h.err
	h.mu.Unlock()
	if terminalErr != nil {
		return ASRTextEvent{}, mapSpeechError(terminalErr)
	}
	if err != nil {
		return ASRTextEvent{}, mapSpeechError(err)
	}
	if completed != nil {
		return *completed, nil
	}
	ev := transcriptToASREvent(h.sessionID, "", h.generation, tr)
	s.emitASR(EventASRCompleted, ev)
	return ev, nil
}

// CancelRealtime 立即释放麦克风与会话资源，且不提交任何识别结果。
func (s *SpeechService) CancelRealtime(sessionID string) error {
	s.mu.Lock()
	h := s.activeRT
	s.mu.Unlock()
	if h == nil || (sessionID != "" && h.sessionID != sessionID) {
		return nil
	}

	h.mu.Lock()
	if h.err != nil || h.finished {
		h.mu.Unlock()
		<-h.eventDone
		return nil
	}
	if h.stopping || h.canceled {
		h.mu.Unlock()
		return nil
	}
	h.canceled = true
	h.mu.Unlock()

	stopErr := h.stopCapture()
	h.cancelCtx()
	cancelErr := h.session.Cancel()

	<-h.feedDone
	<-h.eventDone
	if stopErr != nil {
		return mapAudioError(stopErr)
	}
	if cancelErr != nil {
		return mapSpeechError(cancelErr)
	}
	return nil
}

// TranscribeFile 校验本地 WAV (RIFF PCM16) 文件并流式上传转写。
func (s *SpeechService) TranscribeFile(req TranscribeFileRequest) (TaskRef, error) {
	cleanPath := strings.TrimSpace(req.FilePath)
	if cleanPath == "" {
		return TaskRef{}, &ServiceError{Code: "INVALID_ARGUMENT", Message: "请选择需要转写的 WAV 音频文件"}
	}
	mode, err := parseSpeechMode(req.Mode)
	if err != nil {
		return TaskRef{}, err
	}

	fileSize, err := ValidateWAVFile(cleanPath, s.maxWAVBytes)
	if err != nil {
		return TaskRef{}, err
	}

	s.mu.Lock()
	if s.early != nil || s.activeRT != nil || len(s.fileTasks) > 0 {
		s.mu.Unlock()
		return TaskRef{}, &ServiceError{
			Code:      "BUSY",
			Message:   "当前已有录音或转写任务正在运行，请稍后再试",
			Retryable: true,
		}
	}
	s.mu.Unlock()

	modelID, err := s.resolveASRModel(req.Model)
	if err != nil {
		return TaskRef{}, err
	}
	if _, err := s.clientFactory(); err != nil {
		return TaskRef{}, err
	}

	taskID := fmt.Sprintf("file-%d", s.taskSeq.Add(1))
	ctx, cancel := context.WithCancel(context.Background())
	handle := &fileTaskHandle{
		taskID: taskID,
		cancel: cancel,
		done:   make(chan struct{}),
	}

	s.mu.Lock()
	if s.early != nil || s.activeRT != nil || len(s.fileTasks) > 0 {
		s.mu.Unlock()
		cancel()
		return TaskRef{}, &ServiceError{Code: "BUSY", Message: "任务并发冲突", Retryable: true}
	}
	s.fileTasks[taskID] = handle
	s.mu.Unlock()

	go s.runFileTranscription(ctx, handle, cleanPath, fileSize, modelID, strings.TrimSpace(req.Language), mode)

	return TaskRef{TaskID: taskID}, nil
}

func (s *SpeechService) runFileTranscription(
	ctx context.Context,
	h *fileTaskHandle,
	filePath string,
	fileSize int64,
	modelID string,
	language string,
	mode speech.Mode,
) {
	defer close(h.done)
	// Terminal callbacks can start the next task synchronously. Publish only
	// after closing the input and retiring this task from the admission check.
	var result *ASRTextEvent
	var terminal TaskProgressEvent
	defer func() {
		if result != nil {
			s.emitASR(EventASRCompleted, *result)
		}
		if terminal.Terminal {
			event := EventTaskUpdated
			if terminal.Error != nil {
				event = EventTaskFailed
			}
			s.emitTask(event, terminal)
		}
	}()
	defer h.cancel()
	defer func() {
		s.mu.Lock()
		delete(s.fileTasks, h.taskID)
		s.mu.Unlock()
	}()

	s.emitTask(EventTaskUpdated, TaskProgressEvent{
		TaskID:   h.taskID,
		Kind:     "asr.file",
		Stage:    "uploading",
		Progress: 0,
	})

	f, err := os.Open(filePath)
	if err != nil {
		terminal = TaskProgressEvent{
			TaskID:   h.taskID,
			Kind:     "asr.file",
			Stage:    "failed",
			Terminal: true,
			Error:    &ServiceError{Code: "INVALID_ARGUMENT", Message: "无法打开音频文件", Detail: err.Error()},
		}
		return
	}
	defer f.Close()

	cli, err := s.clientFactory()
	if err != nil {
		terminal = TaskProgressEvent{
			TaskID:   h.taskID,
			Kind:     "asr.file",
			Stage:    "failed",
			Terminal: true,
			Error:    mapSpeechError(err),
		}
		return
	}

	pr := &progressReader{
		r:     f,
		total: fileSize,
		onProgress: func(pct int) {
			stage := "uploading"
			if pct >= 95 {
				pct = 95
				stage = "transcribing"
			}
			s.emitTask(EventTaskUpdated, TaskProgressEvent{
				TaskID:   h.taskID,
				Kind:     "asr.file",
				Stage:    stage,
				Progress: pct,
			})
		},
	}

	tr, err := cli.Transcribe(ctx, speech.TranscribeRequest{
		Audio:    pr,
		Model:    modelID,
		Language: language,
		Mode:     mode,
		Purpose:  speech.PurposeGeneral,
	})
	if err != nil {
		if errors.Is(err, context.Canceled) || ctx.Err() != nil {
			terminal = TaskProgressEvent{
				TaskID:   h.taskID,
				Kind:     "asr.file",
				Stage:    "canceled",
				Terminal: true,
				Message:  "文件转写已取消",
			}
			return
		}
		terminal = TaskProgressEvent{
			TaskID:   h.taskID,
			Kind:     "asr.file",
			Stage:    "failed",
			Terminal: true,
			Error:    mapSpeechError(err),
		}
		return
	}

	s.mu.Lock()
	s.generation++
	gen := s.generation
	res := &TranscribeFileResult{
		TaskID:         h.taskID,
		FilePath:       filePath,
		RawText:        tr.RawText,
		NormalizedText: tr.NormalizedText,
		RewrittenText:  tr.RewrittenText,
		SelectedText:   tr.SelectedText,
		Mode:           string(tr.Mode),
		Segments:       convertSegments(tr.Segments),
		Warnings:       append([]string(nil), tr.Warnings...),
	}
	s.fileResult[h.taskID] = res
	s.mu.Unlock()

	ev := transcriptToASREvent("", h.taskID, gen, tr)
	result = &ev
	terminal = TaskProgressEvent{
		TaskID:   h.taskID,
		Kind:     "asr.file",
		Stage:    "completed",
		Progress: 100,
		Terminal: true,
	}
}

// CancelFileTask 取消指定的文件转写任务。
func (s *SpeechService) CancelFileTask(taskID string) error {
	s.mu.Lock()
	h, ok := s.fileTasks[taskID]
	s.mu.Unlock()
	if !ok {
		return nil
	}
	h.cancel()
	<-h.done
	return nil
}

// GetFileTaskResult 查询已完成的文件转写结果。
func (s *SpeechService) GetFileTaskResult(taskID string) (*TranscribeFileResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, ok := s.fileResult[taskID]
	if !ok {
		return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: "未找到对应的文件转写结果"}
	}
	return res, nil
}

// ExportText 将识别文本安全导出为本地 UTF-8 TXT 文件。
func (s *SpeechService) ExportText(path, content string) error {
	clean := strings.TrimSpace(path)
	if clean == "" {
		return &ServiceError{Code: "INVALID_ARGUMENT", Message: "导出路径不能为空"}
	}
	if info, err := os.Stat(clean); err == nil && info.IsDir() {
		return &ServiceError{Code: "INVALID_ARGUMENT", Message: "导出路径不能是目录"}
	}
	if err := os.MkdirAll(filepath.Dir(clean), 0o755); err != nil {
		return &ServiceError{Code: "INTERNAL", Message: "创建导出目录失败", Detail: err.Error()}
	}
	if err := os.WriteFile(clean, []byte(content), 0o644); err != nil {
		return &ServiceError{Code: "INTERNAL", Message: "写入导出文件失败", Detail: err.Error()}
	}
	return nil
}

// ValidateWAVFile 严格校验本地 WAV 文件是否为合法的 RIFF PCM16 格式且未超过大小上限。
func ValidateWAVFile(path string, maxBytes int64) (int64, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxWAVBytes
	}
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, &ServiceError{Code: "INVALID_ARGUMENT", Message: "音频文件不存在"}
		}
		return 0, &ServiceError{Code: "INVALID_ARGUMENT", Message: "无法访问音频文件", Detail: err.Error()}
	}
	if info.IsDir() {
		return 0, &ServiceError{Code: "INVALID_ARGUMENT", Message: "不能选择目录作为音频文件"}
	}
	if info.Size() <= 44 {
		return 0, &ServiceError{Code: "INVALID_ARGUMENT", Message: "无效的 WAV 文件（文件过小或为空）"}
	}
	if info.Size() > maxBytes {
		return 0, &ServiceError{
			Code:    "INVALID_ARGUMENT",
			Message: fmt.Sprintf("WAV 文件大小超过上限（最大支持 %d MB）", maxBytes/(1024*1024)),
		}
	}
	if !strings.EqualFold(filepath.Ext(path), ".wav") {
		return 0, &ServiceError{Code: "UNSUPPORTED", Message: "P0 仅支持 .wav (RIFF PCM16) 音频文件"}
	}

	f, err := os.Open(path)
	if err != nil {
		return 0, &ServiceError{Code: "INVALID_ARGUMENT", Message: "无法读取音频文件", Detail: err.Error()}
	}
	defer f.Close()

	var header [12]byte
	if _, err := io.ReadFull(f, header[:]); err != nil {
		return 0, &ServiceError{Code: "INVALID_ARGUMENT", Message: "WAV 文件头不完整"}
	}
	if string(header[0:4]) != "RIFF" || string(header[8:12]) != "WAVE" {
		return 0, &ServiceError{Code: "INVALID_ARGUMENT", Message: "文件不是有效的 RIFF/WAVE 格式"}
	}

	var hasFmt, hasData bool
	for {
		var chunkHdr [8]byte
		_, err := io.ReadFull(f, chunkHdr[:])
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			break
		}
		if err != nil {
			return 0, &ServiceError{Code: "INVALID_ARGUMENT", Message: "读取 WAV chunk 失败", Detail: err.Error()}
		}
		chunkID := string(chunkHdr[0:4])
		chunkSize := binary.LittleEndian.Uint32(chunkHdr[4:8])

		if chunkID == "fmt " {
			if chunkSize < 16 || chunkSize > 1024 {
				return 0, &ServiceError{Code: "INVALID_ARGUMENT", Message: "WAV fmt 块格式异常"}
			}
			fmtBuf := make([]byte, chunkSize)
			if _, err := io.ReadFull(f, fmtBuf); err != nil {
				return 0, &ServiceError{Code: "INVALID_ARGUMENT", Message: "WAV fmt 块数据不完整"}
			}
			audioFormat := binary.LittleEndian.Uint16(fmtBuf[0:2])
			channels := binary.LittleEndian.Uint16(fmtBuf[2:4])
			sampleRate := binary.LittleEndian.Uint32(fmtBuf[4:8])
			bitsPerSample := binary.LittleEndian.Uint16(fmtBuf[14:16])
			if audioFormat != 1 || bitsPerSample != 16 {
				return 0, &ServiceError{Code: "UNSUPPORTED", Message: "仅支持 PCM16 编码的 WAV 文件"}
			}
			if channels < 1 || channels > 2 {
				return 0, &ServiceError{Code: "UNSUPPORTED", Message: "仅支持单声道或双声道 WAV 文件"}
			}
			if sampleRate < 8000 || sampleRate > 96000 {
				return 0, &ServiceError{Code: "UNSUPPORTED", Message: "WAV 采样率须在 8kHz 至 96kHz 之间"}
			}
			hasFmt = true
		} else {
			if chunkID == "data" && chunkSize > 0 {
				hasData = true
				break
			}
			skip := int64(chunkSize)
			if chunkSize%2 != 0 {
				skip++
			}
			if _, err := f.Seek(skip, io.SeekCurrent); err != nil {
				return 0, &ServiceError{Code: "INVALID_ARGUMENT", Message: "WAV 文件结构损坏"}
			}
			continue
		}

		if chunkSize%2 != 0 {
			if _, err := f.Seek(1, io.SeekCurrent); err != nil {
				break
			}
		}
	}

	if !hasFmt || !hasData {
		return 0, &ServiceError{Code: "INVALID_ARGUMENT", Message: "WAV 文件缺少有效的 fmt 或 data 音频数据块"}
	}
	return info.Size(), nil
}

type progressReader struct {
	r          io.Reader
	total      int64
	read       int64
	lastPct    int
	onProgress func(int)
}

func (p *progressReader) Read(dst []byte) (int, error) {
	n, err := p.r.Read(dst)
	if n > 0 && p.total > 0 && p.onProgress != nil {
		p.read += int64(n)
		pct := int(p.read * 100 / p.total)
		if pct > 100 {
			pct = 100
		}
		if pct != p.lastPct {
			p.lastPct = pct
			p.onProgress(pct)
		}
	}
	return n, err
}

func convertSegments(segs []speech.Segment) []ASRSegment {
	out := make([]ASRSegment, 0, len(segs))
	for _, seg := range segs {
		item := ASRSegment{
			SegmentID:   seg.SegmentID,
			Revision:    seg.Revision,
			StartSample: seg.StartSample,
			EndSample:   seg.EndSample,
			Text:        seg.Text,
			Language:    seg.Language,
		}
		// 仅当服务端返回了有效真实采样偏移时才换算毫秒；绝不根据字符数伪造时间戳
		if seg.EndSample > seg.StartSample || seg.StartSample > 0 {
			startMs := seg.StartSample * 1000 / audio.DefaultSampleRate
			endMs := seg.EndSample * 1000 / audio.DefaultSampleRate
			item.StartMs = &startMs
			item.EndMs = &endMs
		}
		out = append(out, item)
	}
	return out
}

func transcriptToASREvent(sessionID, taskID string, generation uint64, tr speech.Transcript) ASRTextEvent {
	return ASRTextEvent{
		SessionID:      sessionID,
		TaskID:         taskID,
		Generation:     generation,
		Kind:           "completed",
		Text:           tr.SelectedText,
		RawText:        tr.RawText,
		NormalizedText: tr.NormalizedText,
		RewrittenText:  tr.RewrittenText,
		SelectedText:   tr.SelectedText,
		Mode:           string(tr.Mode),
		Segments:       convertSegments(tr.Segments),
		Warnings:       append([]string(nil), tr.Warnings...),
	}
}

func (s *SpeechService) emitLevel(ev AudioLevelEvent) {
	s.mu.Lock()
	cb := s.onLevel
	s.mu.Unlock()
	if cb != nil {
		cb(ev)
	}
}

func (s *SpeechService) emitASR(eventName string, ev ASRTextEvent) {
	s.mu.Lock()
	cb := s.onASR
	s.mu.Unlock()
	if cb != nil {
		cb(eventName, ev)
	}
}

func (s *SpeechService) emitTask(eventName string, ev TaskProgressEvent) {
	s.mu.Lock()
	cb := s.onTask
	s.mu.Unlock()
	if cb != nil {
		cb(eventName, ev)
	}
}

func mapSpeechError(err error) *ServiceError {
	if err == nil {
		return nil
	}
	var svcErr *ServiceError
	if errors.As(err, &svcErr) {
		return svcErr
	}
	var spErr *speech.Error
	if errors.As(err, &spErr) {
		return &ServiceError{
			Code:      string(spErr.Code),
			Message:   spErr.Message,
			Retryable: spErr.Retryable,
			Detail:    spErr.Error(),
		}
	}
	if errors.Is(err, context.Canceled) {
		return &ServiceError{Code: "CANCELED", Message: "操作已取消", Retryable: false}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return &ServiceError{Code: "DEADLINE_EXCEEDED", Message: "识别请求超时，请检查服务负载后重试", Retryable: true}
	}
	return &ServiceError{
		Code:      "INTERNAL",
		Message:   "语音识别请求失败",
		Retryable: false,
		Detail:    err.Error(),
	}
}

// TranscribeWAVSync 同步转写本地合法 WAV (RIFF PCM16) 文件，供批量转写队列受控调度复用。
func (s *SpeechService) TranscribeWAVSync(ctx context.Context, req TranscribeFileRequest) (*TranscribeFileResult, error) {
	cleanPath := strings.TrimSpace(req.FilePath)
	if cleanPath == "" {
		return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: "WAV 文件路径不能为空"}
	}
	mode, err := parseSpeechMode(req.Mode)
	if err != nil {
		return nil, err
	}
	if _, err := ValidateWAVFile(cleanPath, s.maxWAVBytes); err != nil {
		return nil, err
	}
	modelID, err := s.resolveASRModel(req.Model)
	if err != nil {
		return nil, err
	}
	cli, err := s.clientFactory()
	if err != nil {
		return nil, err
	}

	f, err := os.Open(cleanPath)
	if err != nil {
		return nil, &ServiceError{Code: "NOT_FOUND", Message: "无法打开 WAV 文件"}
	}
	defer f.Close()

	tr, err := cli.Transcribe(ctx, speech.TranscribeRequest{
		Model:    modelID,
		Language: strings.TrimSpace(req.Language),
		Mode:     mode,
		Purpose:  speech.PurposeGeneral,
		Audio:    f,
	})
	if err != nil {
		return nil, mapSpeechError(err)
	}
	return &TranscribeFileResult{
		FilePath:       cleanPath,
		RawText:        tr.RawText,
		NormalizedText: tr.NormalizedText,
		RewrittenText:  tr.RewrittenText,
		SelectedText:   tr.SelectedText,
		Mode:           string(tr.Mode),
		Segments:       convertSegments(tr.Segments),
		Warnings:       append([]string(nil), tr.Warnings...),
	}, nil
}

// A buffered utterance can outpace the remote write queue. Retry only a
// definite rejection. An unknown admission may already have consumed PCM.
func feedWithBackpressure(ctx context.Context, session speech.Session, frame speech.AudioFrame) error {
	err := session.Feed(ctx, frame)
	if !errors.Is(err, speech.ErrBackpressure) {
		return err
	}
	retryCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	for wait := 2 * time.Millisecond; errors.Is(err, speech.ErrBackpressure); wait = min(20*time.Millisecond, wait*2) {
		select {
		case <-retryCtx.Done():
			return retryCtx.Err()
		case <-time.After(wait):
		}
		err = session.Feed(retryCtx, frame)
	}
	return err
}
