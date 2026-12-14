package services

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// EventBatchUpdated 是批量转写队列状态变化时推送到前端的事件名。
	EventBatchUpdated = "batch.updated"

	// ErrCodeDecoderUnavailable 表示本机未安装可用的音视频解码器。
	ErrCodeDecoderUnavailable = "DECODER_UNAVAILABLE"
	// ErrCodeDecodeFailed 表示受控转码过程失败。
	ErrCodeDecodeFailed = "DECODE_FAILED"
	// ErrCodeFileTooLarge 表示输入音视频超过大小上限。
	ErrCodeFileTooLarge = "FILE_TOO_LARGE"
	// ErrCodeFileChanged 表示文件已在入队后被替换或修改，须以新文件重新入队。
	ErrCodeFileChanged = "FILE_CHANGED"

	// DefaultMaxBatchMediaBytes 限制单个媒体文件最大体积（500 MiB）。
	DefaultMaxBatchMediaBytes int64 = 500 * 1024 * 1024
	// DefaultBatchItemTimeout 限制单个媒体文件解码+转写的总超时。
	DefaultBatchItemTimeout = 5 * time.Minute
	// DefaultBatchConcurrency 默认串行调度，避免同时打爆本地 Core 音频预算。
	DefaultBatchConcurrency = 1
	// MaxBatchConcurrency 允许的最大队列并发上限。
	MaxBatchConcurrency = 2
)

// BatchItemStatus 描述单个批量队列任务的状态。
type BatchItemStatus string

const (
	BatchStatusPending      BatchItemStatus = "pending"
	BatchStatusDecoding     BatchItemStatus = "decoding"
	BatchStatusTranscribing BatchItemStatus = "transcribing"
	BatchStatusCompleted    BatchItemStatus = "completed"
	BatchStatusFailed       BatchItemStatus = "failed"
	BatchStatusCanceled     BatchItemStatus = "canceled"
)

// MediaDecoder 定义将非 WAV 音视频受控转码为 16kHz 单声道 PCM16 WAV 的接口。
type MediaDecoder interface {
	DecodeToWAV(ctx context.Context, inputPath string, outDir string) (wavPath string, cleanup func(), err error)
}

// ControlledMediaDecoder 使用 exec.CommandContext 直接调用本机已安装的 ffmpeg 或 afconvert（无任何 shell 拼接）。
type ControlledMediaDecoder struct {
	ffmpegPath    string
	afconvertPath string
}

// NewControlledMediaDecoder 探测本机可用的受控解码器二进制。
func NewControlledMediaDecoder() *ControlledMediaDecoder {
	d := &ControlledMediaDecoder{}
	if p, err := exec.LookPath("ffmpeg"); err == nil {
		d.ffmpegPath = p
	}
	if p, err := exec.LookPath("afconvert"); err == nil {
		d.afconvertPath = p
	}
	return d
}

// DecodeToWAV 将指定音视频文件转码为 16kHz 单声道 PCM16 WAV，并返回强制清理临时文件的回调。
func (d *ControlledMediaDecoder) DecodeToWAV(ctx context.Context, inputPath string, outDir string) (string, func(), error) {
	if d.ffmpegPath == "" && d.afconvertPath == "" {
		return "", func() {}, &ServiceError{
			Code:    ErrCodeDecoderUnavailable,
			Message: "未检测到可用的本机解码器（ffmpeg 或 macOS afconvert），仅支持直接转写 PCM16 WAV 文件",
		}
	}
	if err := os.MkdirAll(outDir, 0700); err != nil {
		return "", func() {}, &ServiceError{
			Code:    ErrCodeDecodeFailed,
			Message: fmt.Sprintf("创建受控临时目录失败: %v", err),
		}
	}
	tmpFile, err := os.CreateTemp(outDir, "decode-*.wav")
	if err != nil {
		return "", func() {}, &ServiceError{
			Code:    ErrCodeDecodeFailed,
			Message: fmt.Sprintf("创建临时 WAV 文件失败: %v", err),
		}
	}
	wavPath := tmpFile.Name()
	_ = tmpFile.Close()
	cleanup := func() {
		_ = os.Remove(wavPath)
	}

	ext := strings.ToLower(filepath.Ext(inputPath))
	isVideoContainer := ext == ".mp4" || ext == ".mov" || ext == ".mkv" || ext == ".webm" || ext == ".avi"

	var cmd *exec.Cmd
	if d.ffmpegPath != "" {
		// 优先使用 ffmpeg（支持全量常见音视频容器并严格输出标准 PCM S16LE WAV），禁止 shell 拼接
		cmd = exec.CommandContext(ctx, d.ffmpegPath,
			"-nostdin",
			"-hide_banner",
			"-loglevel", "error",
			"-y",
			"-i", inputPath,
			"-vn",
			"-acodec", "pcm_s16le",
			"-ar", "16000",
			"-ac", "1",
			wavPath,
		)
	} else if d.afconvertPath != "" && !isVideoContainer {
		// 无 ffmpeg 时使用 macOS 原生 afconvert 转码常见音频格式
		_ = os.Remove(wavPath)
		cmd = exec.CommandContext(ctx, d.afconvertPath,
			"-f", "WAVE",
			"-d", "LEI16@16000",
			"-c", "1",
			inputPath,
			wavPath,
		)
	} else {
		cleanup()
		return "", func() {}, &ServiceError{
			Code:    ErrCodeDecoderUnavailable,
			Message: fmt.Sprintf("当前格式 %s 需要 ffmpeg 解码器，但本机未安装 ffmpeg", ext),
		}
	}

	output, runErr := cmd.CombinedOutput()
	if runErr != nil {
		cleanup()
		if errors.Is(ctx.Err(), context.Canceled) {
			return "", func() {}, &ServiceError{Code: "CANCELED", Message: "解码已取消"}
		}
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "", func() {}, &ServiceError{Code: "DEADLINE_EXCEEDED", Message: "媒体解码超时", Retryable: true}
		}
		detail := strings.TrimSpace(string(output))
		if len(detail) > 240 {
			detail = detail[:240]
		}
		return "", func() {}, &ServiceError{
			Code:      ErrCodeDecodeFailed,
			Message:   "音视频解码失败，请确认文件未损坏且受本机解码器支持",
			Retryable: false,
			Detail:    detail,
		}
	}

	if _, err := ValidateWAVFile(wavPath, DefaultMaxWAVBytes); err != nil {
		cleanup()
		return "", func() {}, err
	}
	return wavPath, cleanup, nil
}

// BatchEnqueueRequest 描述向批量转写队列添加文件的请求。
type BatchEnqueueRequest struct {
	FilePaths []string `json:"filePaths"`
	Model     string   `json:"model,omitempty"`
	Language  string   `json:"language,omitempty"`
	Mode      string   `json:"mode,omitempty"`
}

// BatchQueueItem 描述单个批量转写任务的实时状态与结果摘要。
type BatchQueueItem struct {
	ID                string                `json:"id"`
	FilePath          string                `json:"filePath"`
	FileName          string                `json:"fileName"`
	FileSize          int64                 `json:"fileSize"`
	Model             string                `json:"model"`
	Language          string                `json:"language,omitempty"`
	Mode              string                `json:"mode"`
	Status            BatchItemStatus       `json:"status"`
	Progress          int                   `json:"progress"`
	Decoded           bool                  `json:"decoded"`
	HasRealTimestamps bool                  `json:"hasRealTimestamps"`
	Result            *TranscribeFileResult `json:"result,omitempty"`
	Error             *ServiceError         `json:"error,omitempty"`
	CreatedAt         time.Time             `json:"createdAt"`
	UpdatedAt         time.Time             `json:"updatedAt"`
}

// BatchQueueSnapshot 汇总整个批量转写队列的当前快照。
type BatchQueueSnapshot struct {
	Running        bool             `json:"running"`
	MaxConcurrency int              `json:"maxConcurrency"`
	TotalCount     int              `json:"totalCount"`
	PendingCount   int              `json:"pendingCount"`
	ActiveCount    int              `json:"activeCount"`
	CompletedCount int              `json:"completedCount"`
	FailedCount    int              `json:"failedCount"`
	CanceledCount  int              `json:"canceledCount"`
	Items          []BatchQueueItem `json:"items"`
	UpdatedAt      time.Time        `json:"updatedAt"`
}

// BatchServiceOptions 配置 BatchTranscriptionService 的可选依赖与安全上限。
type BatchServiceOptions struct {
	Decoder        MediaDecoder
	TempDir        string
	MaxFileBytes   int64
	ItemTimeout    time.Duration
	MaxConcurrency int
}

type batchItemRuntime struct {
	item   BatchQueueItem
	cancel context.CancelFunc
	// fileInfo 为最近一次入队/重试校验时的文件指纹（同一文件、尺寸、修改时间），
	// 解码前复核据此拦截排队期间被替换/删除/超限的文件。仅在 mu 保护下写入。
	fileInfo os.FileInfo
}

// validateBatchInputFile 是入队、重试与解码前共用的单一输入校验（存在、常规文件、非空、不超限）。
func (s *BatchTranscriptionService) validateBatchInputFile(path string) (os.FileInfo, *ServiceError) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, &ServiceError{Code: "NOT_FOUND", Message: fmt.Sprintf("文件不存在或不可读: %s", filepath.Base(path))}
	}
	if info.IsDir() {
		return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: "不支持直接传入目录，请选择音视频文件"}
	}
	if !info.Mode().IsRegular() {
		return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: "仅支持常规音视频文件"}
	}
	if info.Size() == 0 {
		return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: "音频文件为空"}
	}
	if info.Size() > s.maxFileBytes {
		return nil, &ServiceError{Code: ErrCodeFileTooLarge, Message: fmt.Sprintf("文件体积超过上限（最大 %d MiB）", s.maxFileBytes/(1024*1024))}
	}
	return info, nil
}

// validateBatchFingerprint 在共用校验基础上比对入队指纹：文件被替换（inode/尺寸/修改时间变化）
// 时返回 FILE_CHANGED，调用方必须在进入解码器之前拦截。
func (s *BatchTranscriptionService) validateBatchFingerprint(path string, expected os.FileInfo) *ServiceError {
	info, svcErr := s.validateBatchInputFile(path)
	if svcErr != nil {
		return svcErr
	}
	if expected != nil && (!os.SameFile(info, expected) || info.Size() != expected.Size() || !info.ModTime().Equal(expected.ModTime())) {
		return &ServiceError{Code: ErrCodeFileChanged, Message: "文件已在入队后被替换或修改，请重新添加后转写", Retryable: true}
	}
	return nil
}

// BatchTranscriptionService 提供受控并发的多文件音视频批量转写与字幕导出队列管理。
type BatchTranscriptionService struct {
	speech         *SpeechService
	decoder        MediaDecoder
	tempDir        string
	maxFileBytes   int64
	itemTimeout    time.Duration
	maxConcurrency int

	mu          sync.Mutex
	items       []*batchItemRuntime
	activeCount int
	closed      bool
	seq         atomic.Uint64
	emit        func(eventName string, payload any)
	notifyCh    chan struct{}
	stopCh      chan struct{}
	wg          sync.WaitGroup
}

// NewBatchTranscriptionService 构造 BatchTranscriptionService 并启动受控后台调度协程。
func NewBatchTranscriptionService(speechSvc *SpeechService, opts BatchServiceOptions) *BatchTranscriptionService {
	dec := opts.Decoder
	if dec == nil {
		dec = NewControlledMediaDecoder()
	}
	tmpDir := strings.TrimSpace(opts.TempDir)
	if tmpDir == "" {
		tmpDir = filepath.Join(os.TempDir(), "voxkite-batch-decode")
	}
	maxBytes := opts.MaxFileBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBatchMediaBytes
	}
	timeout := opts.ItemTimeout
	if timeout <= 0 {
		timeout = DefaultBatchItemTimeout
	}
	conc := opts.MaxConcurrency
	if conc <= 0 {
		conc = DefaultBatchConcurrency
	}
	if conc > MaxBatchConcurrency {
		conc = MaxBatchConcurrency
	}

	svc := &BatchTranscriptionService{
		speech:         speechSvc,
		decoder:        dec,
		tempDir:        tmpDir,
		maxFileBytes:   maxBytes,
		itemTimeout:    timeout,
		maxConcurrency: conc,
		notifyCh:       make(chan struct{}, 1),
		stopCh:         make(chan struct{}),
	}
	svc.wg.Add(1)
	go svc.schedulerLoop()
	return svc
}

// SetEmitFunc 注册 Wails 事件回调（推送 EventBatchUpdated）。
func (s *BatchTranscriptionService) SetEmitFunc(fn func(eventName string, payload any)) {
	s.mu.Lock()
	s.emit = fn
	s.mu.Unlock()
}

// Close 停止队列调度并取消所有进行中的任务，清理受控临时目录。
func (s *BatchTranscriptionService) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	for _, rt := range s.items {
		if rt.cancel != nil {
			rt.cancel()
		}
	}
	close(s.stopCh)
	s.mu.Unlock()
	s.wg.Wait()
	_ = os.RemoveAll(s.tempDir)
}

// EnqueueFiles 将一批音视频文件路径加入批量转写队列并触发调度。
func (s *BatchTranscriptionService) EnqueueFiles(req BatchEnqueueRequest) (BatchQueueSnapshot, error) {
	if s.speech == nil {
		return BatchQueueSnapshot{}, &ServiceError{Code: "UNAVAILABLE", Message: "语音识别服务未初始化"}
	}
	if len(req.FilePaths) == 0 {
		return BatchQueueSnapshot{}, &ServiceError{Code: "INVALID_ARGUMENT", Message: "请至少选择一个音视频文件"}
	}
	mode := strings.TrimSpace(req.Mode)
	if mode == "" {
		mode = "fast"
	}
	if _, err := parseSpeechMode(mode); err != nil {
		return BatchQueueSnapshot{}, err
	}

	now := time.Now().UTC()
	if strings.TrimSpace(req.Model) == "" && s.speech.runtime != nil {
		id, err := s.speech.resolveASRModel("")
		if err != nil {
			return BatchQueueSnapshot{}, err
		}
		req.Model = id
	}
	added := make([]*batchItemRuntime, 0, len(req.FilePaths))
	for _, rawPath := range req.FilePaths {
		cleaned := strings.TrimSpace(rawPath)
		if cleaned == "" {
			continue
		}
		absPath, err := filepath.Abs(cleaned)
		if err != nil {
			absPath = cleaned
		}
		var fileSize int64
		info, initErr := s.validateBatchInputFile(absPath)
		if initErr == nil {
			fileSize = info.Size()
		}

		status := BatchStatusPending
		progress := 0
		if initErr != nil {
			status = BatchStatusFailed
			progress = 100
		}

		id := fmt.Sprintf("batch-%d", s.seq.Add(1))
		added = append(added, &batchItemRuntime{
			fileInfo: info,
			item: BatchQueueItem{
				ID:        id,
				FilePath:  absPath,
				FileName:  filepath.Base(absPath),
				FileSize:  fileSize,
				Model:     strings.TrimSpace(req.Model),
				Language:  strings.TrimSpace(req.Language),
				Mode:      mode,
				Status:    status,
				Progress:  progress,
				Error:     initErr,
				CreatedAt: now,
				UpdatedAt: now,
			},
		})
	}

	if len(added) == 0 {
		return BatchQueueSnapshot{}, &ServiceError{Code: "INVALID_ARGUMENT", Message: "未提供有效的文件路径"}
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return BatchQueueSnapshot{}, &ServiceError{Code: "UNAVAILABLE", Message: "批量转写服务已关闭"}
	}
	s.items = append(s.items, added...)
	snap := s.snapshotLocked()
	s.mu.Unlock()

	s.emitSnapshot(snap)
	s.triggerSchedule()
	return snap, nil
}

// GetQueue 返回当前批量转写队列快照。
func (s *BatchTranscriptionService) GetQueue() BatchQueueSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshotLocked()
}

// CancelItem 取消单个队列项（支持取消排队中或正在解码/转写的任务）。
func (s *BatchTranscriptionService) CancelItem(itemID string) error {
	s.mu.Lock()
	var target *batchItemRuntime
	for _, rt := range s.items {
		if rt.item.ID == itemID {
			target = rt
			break
		}
	}
	if target == nil {
		s.mu.Unlock()
		return &ServiceError{Code: "NOT_FOUND", Message: "未找到指定的批量任务"}
	}
	switch target.item.Status {
	case BatchStatusPending:
		target.item.Status = BatchStatusCanceled
		target.item.Progress = 100
		target.item.UpdatedAt = time.Now().UTC()
		target.item.Error = &ServiceError{Code: "CANCELED", Message: "任务已取消"}
	case BatchStatusDecoding, BatchStatusTranscribing:
		if target.cancel != nil {
			target.cancel()
		}
	default:
		s.mu.Unlock()
		return nil
	}
	snap := s.snapshotLocked()
	s.mu.Unlock()
	s.emitSnapshot(snap)
	return nil
}

// CancelAll 取消所有排队中与运行中的队列项。
func (s *BatchTranscriptionService) CancelAll() error {
	s.mu.Lock()
	now := time.Now().UTC()
	for _, rt := range s.items {
		switch rt.item.Status {
		case BatchStatusPending:
			rt.item.Status = BatchStatusCanceled
			rt.item.Progress = 100
			rt.item.UpdatedAt = now
			rt.item.Error = &ServiceError{Code: "CANCELED", Message: "任务已取消"}
		case BatchStatusDecoding, BatchStatusTranscribing:
			if rt.cancel != nil {
				rt.cancel()
			}
		}
	}
	snap := s.snapshotLocked()
	s.mu.Unlock()
	s.emitSnapshot(snap)
	return nil
}

// RetryItem 将失败或已取消的任务重新放回队列执行；重试前复用入队校验复核当前文件，
// 超限/缺失/已变更时直接失败并上报，绝不把不合格文件送入解码器。
func (s *BatchTranscriptionService) RetryItem(itemID string) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return &ServiceError{Code: "UNAVAILABLE", Message: "批量转写服务已关闭"}
	}
	var target *batchItemRuntime
	for _, rt := range s.items {
		if rt.item.ID == itemID {
			target = rt
			break
		}
	}
	if target == nil {
		s.mu.Unlock()
		return &ServiceError{Code: "NOT_FOUND", Message: "未找到指定的批量任务"}
	}
	if target.item.Status != BatchStatusFailed && target.item.Status != BatchStatusCanceled {
		s.mu.Unlock()
		return &ServiceError{Code: "INVALID_ARGUMENT", Message: "仅失败或已取消的任务支持重试"}
	}
	path := target.item.FilePath
	s.mu.Unlock()

	info, svcErr := s.validateBatchInputFile(path)

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return &ServiceError{Code: "UNAVAILABLE", Message: "批量转写服务已关闭"}
	}
	// Another retry may have committed while this request was checking the file.
	// Keep the old worker's deferred cleanup attached to its own attempt.
	index := -1
	for i, rt := range s.items {
		if rt.item.ID == itemID {
			if rt != target {
				s.mu.Unlock()
				return &ServiceError{Code: "BUSY", Message: "任务已重新提交"}
			}
			index = i
			break
		}
	}
	if index < 0 {
		s.mu.Unlock()
		return &ServiceError{Code: "NOT_FOUND", Message: "未找到指定的批量任务"}
	}
	target = &batchItemRuntime{item: target.item}
	s.items[index] = target
	if svcErr != nil {
		target.item.Status = BatchStatusFailed
		target.item.Progress = 100
		target.item.Error = svcErr
		target.item.Result = nil
		target.item.Decoded = false
		target.item.HasRealTimestamps = false
		target.item.UpdatedAt = time.Now().UTC()
		target.fileInfo = nil
		snap := s.snapshotLocked()
		s.mu.Unlock()
		s.emitSnapshot(snap)
		return svcErr
	}
	target.fileInfo = info
	target.item.FileSize = info.Size()
	target.item.FileName = filepath.Base(path)
	target.item.Status = BatchStatusPending
	target.item.Progress = 0
	target.item.Error = nil
	target.item.Result = nil
	target.item.Decoded = false
	target.item.HasRealTimestamps = false
	target.item.UpdatedAt = time.Now().UTC()
	snap := s.snapshotLocked()
	s.mu.Unlock()

	s.emitSnapshot(snap)
	s.triggerSchedule()
	return nil
}

// RemoveItem 从队列中移除非运行中的任务项。
func (s *BatchTranscriptionService) RemoveItem(itemID string) error {
	s.mu.Lock()
	next := make([]*batchItemRuntime, 0, len(s.items))
	found := false
	for _, rt := range s.items {
		if rt.item.ID == itemID {
			if rt.item.Status == BatchStatusDecoding || rt.item.Status == BatchStatusTranscribing {
				s.mu.Unlock()
				return &ServiceError{Code: "BUSY", Message: "运行中的任务请先取消后再移除", Retryable: true}
			}
			found = true
			continue
		}
		next = append(next, rt)
	}
	if !found {
		s.mu.Unlock()
		return &ServiceError{Code: "NOT_FOUND", Message: "未找到指定的批量任务"}
	}
	s.items = next
	snap := s.snapshotLocked()
	s.mu.Unlock()
	s.emitSnapshot(snap)
	return nil
}

// ClearCompleted 清理所有已完成、失败或已取消的历史队列项。
func (s *BatchTranscriptionService) ClearCompleted() BatchQueueSnapshot {
	s.mu.Lock()
	next := make([]*batchItemRuntime, 0, len(s.items))
	for _, rt := range s.items {
		if rt.item.Status == BatchStatusPending || rt.item.Status == BatchStatusDecoding || rt.item.Status == BatchStatusTranscribing {
			next = append(next, rt)
		}
	}
	s.items = next
	snap := s.snapshotLocked()
	s.mu.Unlock()
	s.emitSnapshot(snap)
	return snap
}

// FormatItemSubtitle 生成指定已完成队列项的字幕或文本内容（用于预览或复制）。
func (s *BatchTranscriptionService) FormatItemSubtitle(itemID string, format string) (SubtitleFormatResult, error) {
	item, err := s.getCompletedItem(itemID)
	if err != nil {
		return SubtitleFormatResult{}, err
	}
	return FormatSubtitles(SubtitleExportRequest{
		Title:    item.FileName,
		Format:   format,
		Model:    item.Model,
		Mode:     item.Mode,
		FullText: item.Result.SelectedText,
		Segments: item.Result.Segments,
	})
}

// ExportItemSubtitle 将指定已完成队列项导出为 TXT / Markdown / SRT / WebVTT 文件。
func (s *BatchTranscriptionService) ExportItemSubtitle(itemID string, format string, outPath string) (SubtitleExportResult, error) {
	item, err := s.getCompletedItem(itemID)
	if err != nil {
		return SubtitleExportResult{}, err
	}
	return ExportSubtitles(SubtitleExportRequest{
		Title:    item.FileName,
		Format:   format,
		Model:    item.Model,
		Mode:     item.Mode,
		FullText: item.Result.SelectedText,
		Segments: item.Result.Segments,
	}, outPath)
}

// ExportBatchSubtitles 将多个已完成的队列项批量导出到指定目录。
func (s *BatchTranscriptionService) ExportBatchSubtitles(itemIDs []string, format string, outDir string) ([]SubtitleExportResult, error) {
	cleanDir := strings.TrimSpace(outDir)
	if cleanDir == "" {
		return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: "导出目录不能为空"}
	}
	normFmt := normalizeSubtitleFormat(format)
	if normFmt == "" {
		return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: fmt.Sprintf("不支持的导出格式 %q", format)}
	}
	if len(itemIDs) == 0 {
		s.mu.Lock()
		for _, rt := range s.items {
			if rt.item.Status == BatchStatusCompleted {
				itemIDs = append(itemIDs, rt.item.ID)
			}
		}
		s.mu.Unlock()
	}
	if len(itemIDs) == 0 {
		return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: "没有可导出的已完成任务"}
	}
	// 先预判整批可导出性（格式/时间戳），任一项失败则整批不落盘；
	// 随后逐项导出时由 ExportSubtitles 自动编号防覆盖，并逐项报告最终路径。
	for _, id := range itemIDs {
		if _, err := s.getCompletedItem(id); err != nil {
			return nil, err
		}
		if _, err := s.FormatItemSubtitle(id, normFmt); err != nil {
			return nil, err
		}
	}
	results := make([]SubtitleExportResult, 0, len(itemIDs))
	for _, id := range itemIDs {
		item, err := s.getCompletedItem(id)
		if err != nil {
			return results, err
		}
		base := strings.TrimSuffix(item.FileName, filepath.Ext(item.FileName))
		if base == "" {
			base = item.ID
		}
		outPath := filepath.Join(cleanDir, base+"."+normFmt)
		res, err := s.ExportItemSubtitle(id, normFmt, outPath)
		if err != nil {
			return results, err
		}
		results = append(results, res)
	}
	return results, nil
}

func (s *BatchTranscriptionService) getCompletedItem(itemID string) (BatchQueueItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, rt := range s.items {
		if rt.item.ID == itemID {
			if rt.item.Status != BatchStatusCompleted || rt.item.Result == nil {
				return BatchQueueItem{}, &ServiceError{Code: "INVALID_ARGUMENT", Message: "该任务尚未完成转写，无法导出"}
			}
			return rt.item, nil
		}
	}
	return BatchQueueItem{}, &ServiceError{Code: "NOT_FOUND", Message: "未找到指定的批量任务"}
}

func (s *BatchTranscriptionService) triggerSchedule() {
	select {
	case s.notifyCh <- struct{}{}:
	default:
	}
}

func (s *BatchTranscriptionService) schedulerLoop() {
	defer s.wg.Done()
	for {
		s.dispatchAvailable()
		select {
		case <-s.stopCh:
			return
		case <-s.notifyCh:
		}
	}
}

func (s *BatchTranscriptionService) dispatchAvailable() {
	for {
		s.mu.Lock()
		if s.closed || s.activeCount >= s.maxConcurrency {
			s.mu.Unlock()
			return
		}
		var next *batchItemRuntime
		for _, rt := range s.items {
			if rt.item.Status == BatchStatusPending {
				next = rt
				break
			}
		}
		if next == nil {
			s.mu.Unlock()
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), s.itemTimeout)
		next.cancel = cancel
		next.item.Status = BatchStatusDecoding
		next.item.Progress = 15
		next.item.UpdatedAt = time.Now().UTC()
		s.activeCount++
		snap := s.snapshotLocked()
		s.mu.Unlock()

		s.emitSnapshot(snap)
		s.wg.Add(1)
		go s.runItem(ctx, cancel, next)
	}
}

func (s *BatchTranscriptionService) runItem(ctx context.Context, cancel context.CancelFunc, rt *batchItemRuntime) {
	defer s.wg.Done()
	defer cancel()
	defer func() {
		s.mu.Lock()
		if s.activeCount > 0 {
			s.activeCount--
		}
		rt.cancel = nil
		snap := s.snapshotLocked()
		s.mu.Unlock()
		s.emitSnapshot(snap)
		s.triggerSchedule()
	}()

	// 解码前复用入队校验并比对指纹：排队期间被替换/删除/超限的文件在此拦截，
	// 绝不进入解码器；失败项收尾后调度器继续处理后续队列项。
	s.mu.Lock()
	inputPath := rt.item.FilePath
	expectedInfo := rt.fileInfo
	s.mu.Unlock()
	if svcErr := s.validateBatchFingerprint(inputPath, expectedInfo); svcErr != nil {
		s.finishItemError(rt, svcErr)
		return
	}

	wavPath := rt.item.FilePath
	decoded := false
	var cleanup func()

	// 仅对标准 16kHz 单声道 PCM16 WAV 直通；其余 WAV（如双声道/44.1kHz/48kHz/非标准块）与非 WAV 均走受控解码器安全转码，退出时清理临时文件
	isDirectWAV := strings.EqualFold(filepath.Ext(rt.item.FilePath), ".wav") && isStandard16kMonoPCM16WAV(rt.item.FilePath)
	if !isDirectWAV {
		var err error
		wavPath, cleanup, err = s.decoder.DecodeToWAV(ctx, rt.item.FilePath, s.tempDir)
		if cleanup != nil {
			defer cleanup()
		}
		if err != nil {
			s.finishItemError(rt, err)
			return
		}
		decoded = true
	}

	s.mu.Lock()
	if ctx.Err() != nil {
		s.mu.Unlock()
		s.finishItemError(rt, ctx.Err())
		return
	}
	rt.item.Status = BatchStatusTranscribing
	rt.item.Progress = 55
	rt.item.Decoded = decoded
	rt.item.UpdatedAt = time.Now().UTC()
	snap := s.snapshotLocked()
	s.mu.Unlock()
	s.emitSnapshot(snap)

	res, err := s.speech.TranscribeWAVSync(ctx, TranscribeFileRequest{
		FilePath: wavPath,
		Model:    rt.item.Model,
		Language: rt.item.Language,
		Mode:     rt.item.Mode,
	})
	if err != nil {
		s.finishItemError(rt, err)
		return
	}

	s.mu.Lock()
	rt.item.Status = BatchStatusCompleted
	rt.item.Progress = 100
	rt.item.Result = res
	rt.item.HasRealTimestamps = HasValidTimestamps(res.Segments)
	rt.item.Error = nil
	rt.item.UpdatedAt = time.Now().UTC()
	s.mu.Unlock()
}

func (s *BatchTranscriptionService) finishItemError(rt *batchItemRuntime, err error) {
	svcErr := mapSpeechError(err)
	s.mu.Lock()
	if svcErr != nil && svcErr.Code == "CANCELED" {
		rt.item.Status = BatchStatusCanceled
	} else {
		rt.item.Status = BatchStatusFailed
	}
	rt.item.Progress = 100
	rt.item.Error = svcErr
	rt.item.UpdatedAt = time.Now().UTC()
	s.mu.Unlock()
}

func (s *BatchTranscriptionService) snapshotLocked() BatchQueueSnapshot {
	snap := BatchQueueSnapshot{
		Running:        s.activeCount > 0,
		MaxConcurrency: s.maxConcurrency,
		TotalCount:     len(s.items),
		Items:          make([]BatchQueueItem, 0, len(s.items)),
		UpdatedAt:      time.Now().UTC(),
	}
	for _, rt := range s.items {
		it := rt.item
		snap.Items = append(snap.Items, it)
		switch it.Status {
		case BatchStatusPending:
			snap.PendingCount++
		case BatchStatusDecoding, BatchStatusTranscribing:
			snap.ActiveCount++
		case BatchStatusCompleted:
			snap.CompletedCount++
		case BatchStatusFailed:
			snap.FailedCount++
		case BatchStatusCanceled:
			snap.CanceledCount++
		}
	}
	return snap
}

func (s *BatchTranscriptionService) emitSnapshot(snap BatchQueueSnapshot) {
	s.mu.Lock()
	fn := s.emit
	s.mu.Unlock()
	if fn != nil {
		fn(EventBatchUpdated, snap)
	}
}

// isStandard16kMonoPCM16WAV 检查文件是否为标准 RIFF 16kHz 单声道 PCM16 WAV；非标准 WAV 将自动转码。
func isStandard16kMonoPCM16WAV(path string) bool {
	if _, err := ValidateWAVFile(path, DefaultMaxWAVBytes); err != nil {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()

	var head [44]byte
	if _, err := io.ReadFull(f, head[:]); err != nil {
		return false
	}
	if string(head[0:4]) != "RIFF" || string(head[8:12]) != "WAVE" || string(head[12:16]) != "fmt " {
		return false
	}
	fmtSize := uint32(head[16]) | uint32(head[17])<<8 | uint32(head[18])<<16 | uint32(head[19])<<24
	if fmtSize != 16 {
		return false
	}
	audioFormat := uint16(head[20]) | uint16(head[21])<<8
	channels := uint16(head[22]) | uint16(head[23])<<8
	sampleRate := uint32(head[24]) | uint32(head[25])<<8 | uint32(head[26])<<16 | uint32(head[27])<<24
	bitsPerSample := uint16(head[34]) | uint16(head[35])<<8
	return audioFormat == 1 && channels == 1 && sampleRate == 16000 && bitsPerSample == 16 && string(head[36:40]) == "data"
}
