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
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// TextMode 表示桌面端文本处理模式。
type TextMode string

const (
	TextModeRaw     TextMode = "raw"
	TextModeFast    TextMode = "fast"
	TextModeSmart   TextMode = "smart"
	TextModeRewrite TextMode = "rewrite"
)

const (
	styleUnspecified = ""
	styleConcise     = "concise"
	styleFormal      = "formal"
	styleCasual      = "casual"
)

func isValidStyle(style string) bool {
	switch style {
	case styleUnspecified, styleConcise, styleFormal, styleCasual:
		return true
	default:
		return false
	}
}

const defaultRewriteTimeout = 15 * time.Second

// StyleOption 描述智能润色模式支持的风格选项（对应 Core 封闭集合）。
type StyleOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// RewriteCapabilities 描述当前文本处理能力与本地 LLM 可用性。
type RewriteCapabilities struct {
	DefaultMode      TextMode         `json:"defaultMode"`
	Modes            []TextMode       `json:"modes"`
	Styles           []StyleOption    `json:"styles"`
	ServiceConnected bool             `json:"serviceConnected"`
	LLMAvailable     bool             `json:"llmAvailable"`
	LLMStatus        CapabilityStatus `json:"llmStatus"`
	LLMModelID       string           `json:"llmModelId,omitempty"`
	Reason           string           `json:"reason,omitempty"`
}

// ProcessTextRequest 描述一次文本处理请求。
type ProcessTextRequest struct {
	TaskID         string   `json:"taskId,omitempty"`
	Text           string   `json:"text"`
	Mode           TextMode `json:"mode"`
	Style          string   `json:"style,omitempty"`
	Purpose        string   `json:"purpose,omitempty"`
	VocabularyID   string   `json:"vocabularyId,omitempty"`
	ProtectedTerms []string `json:"protectedTerms,omitempty"`
	TimeoutMs      int      `json:"timeoutMs,omitempty"`
}

// TextChange 描述确定性规范化阶段发生的一处文本变更。
type TextChange struct {
	RuleID    string `json:"ruleId"`
	StartByte int    `json:"startByte"`
	EndByte   int    `json:"endByte"`
	Before    string `json:"before"`
	After     string `json:"after"`
}

// ProcessTextResult 描述文本处理的完整结果，始终保留原文并标明实际生效模式与降级原因。
type ProcessTextResult struct {
	Model          string       `json:"model,omitempty"`
	TaskID         string       `json:"taskId"`
	RequestedMode  TextMode     `json:"requestedMode"`
	ActualMode     TextMode     `json:"actualMode"`
	RawText        string       `json:"rawText"`
	NormalizedText string       `json:"normalizedText"`
	RewrittenText  string       `json:"rewrittenText,omitempty"`
	SelectedText   string       `json:"selectedText"`
	Changes        []TextChange `json:"changes,omitempty"`
	Warnings       []string     `json:"warnings"`
	FallbackReason string       `json:"fallbackReason,omitempty"`
	LLMInvoked     bool         `json:"llmInvoked"`
	DurationMs     int64        `json:"durationMs"`
}

// RewriteService 提供桌面端 UI04 与语音输入最终阶段的文本处理能力。
// 铁律：默认 Fast；Raw/Fast 绝对零 LLM 调用；Smart/Rewrite 仅用户显式选择，失败/超时/校验不通过时安全回退。
type RewriteService struct {
	runtime *RuntimeService
	http    *http.Client

	mu    sync.Mutex
	tasks map[string]context.CancelFunc
}

// NewRewriteService 构造 RewriteService 实例。
func NewRewriteService(runtime *RuntimeService) *RewriteService {
	return &RewriteService{
		runtime: runtime,
		http: &http.Client{
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		tasks: make(map[string]context.CancelFunc),
	}
}

// GetCapabilities 从 RuntimeService.Snapshot() 实时查询文本处理与本地 LLM 可用性。
func (s *RewriteService) GetCapabilities() RewriteCapabilities {
	caps := RewriteCapabilities{
		DefaultMode: TextModeFast,
		Modes:       []TextMode{TextModeRaw, TextModeFast, TextModeSmart, TextModeRewrite},
		Styles: []StyleOption{
			{Value: styleUnspecified, Label: "自然"},
			{Value: styleFormal, Label: "正式"},
			{Value: styleConcise, Label: "简洁"},
			{Value: styleCasual, Label: "日常"},
		},
		LLMStatus: CapabilityUnknown,
	}
	if s.runtime == nil {
		caps.Reason = "运行时服务未初始化"
		return caps
	}

	snap := s.runtime.Snapshot()
	if snap.ConnState != ConnConnected {
		caps.ServiceConnected = false
		caps.LLMAvailable = false
		caps.LLMStatus = CapabilityUnknown
		caps.Reason = "本地 AI 服务未连接"
		return caps
	}
	caps.ServiceConnected = true

	managed := snap.Ownership == OwnershipManaged
	target := ""
	s.runtime.mu.RLock()
	if c := s.runtime.client; c != nil {
		target = strings.TrimSpace(c.cleanupModel)
	}
	if target == "" && managed {
		target = strings.TrimSpace(s.runtime.cleanupModel)
	}
	s.runtime.mu.RUnlock()

	var llmModels []ModelResidencyInfo
	for _, m := range snap.Models {
		if strings.EqualFold(strings.TrimSpace(m.Task), "llm") && (target == "" || m.ID == target) {
			llmModels = append(llmModels, m)
		}
	}
	if len(llmModels) > 0 {
		for _, m := range llmModels {
			if isLoadedState(m.State) {
				caps.LLMAvailable = true
				caps.LLMStatus = CapabilityAvailable
				caps.LLMModelID = m.ID
				return caps
			}
		}
		for _, m := range llmModels {
			if isBusyState(m.State) {
				caps.LLMAvailable = false
				caps.LLMStatus = CapabilityLoading
				caps.LLMModelID = m.ID
				caps.Reason = "本地 LLM 模型正在加载或下载"
				return caps
			}
		}
		for _, m := range llmModels {
			if isRewriteErrorState(m.State) {
				caps.LLMAvailable = false
				caps.LLMStatus = CapabilityError
				caps.LLMModelID = m.ID
				caps.Reason = "本地 LLM 模型状态异常，无法使用"
				return caps
			}
		}
		if managed {
			cacheDir := s.runtime.GetModelCacheDir()
			for _, m := range llmModels {
				if strings.EqualFold(strings.TrimSpace(m.Verification), "blocked") || isExplicitlyMissingState(m.State) {
					continue
				}
				if hasGGUFWeightOnDisk(cacheDir, m.ID, m.Version) {
					caps.LLMAvailable = true
					caps.LLMStatus = CapabilityAvailable
					caps.LLMModelID = m.ID
					return caps
				}
			}
			caps.LLMAvailable = false
			caps.LLMStatus = CapabilityMissing
			caps.LLMModelID = llmModels[0].ID
			caps.Reason = "本地 LLM 模型权重文件缺失或未安装"
			return caps
		}
		for _, m := range llmModels {
			if strings.EqualFold(strings.TrimSpace(m.Verification), "verified") &&
				!isExplicitlyMissingState(m.State) && !isRewriteErrorState(m.State) {
				caps.LLMAvailable = true
				caps.LLMStatus = CapabilityAvailable
				caps.LLMModelID = m.ID
				return caps
			}
		}
		caps.LLMAvailable = false
		caps.LLMStatus = CapabilityMissing
		caps.LLMModelID = llmModels[0].ID
		caps.Reason = "本地 LLM 模型未安装或未通过校验"
		return caps
	}

	// 若 Snapshot.Models 为空（如精简测试快照），外部服务可回退读取 Capabilities.Text；
	// 受管模式严禁仅凭目录/能力标记判定可用，必须核对实际绑定模型的本地权重文件。
	if snap.Capabilities.Text.ModelID != "" && snap.Capabilities.Text.Status == CapabilityAvailable {
		modelID := target
		if modelID == "" {
			modelID = snap.Capabilities.Text.ModelID
		}
		if !managed || hasGGUFWeightOnDisk(s.runtime.GetModelCacheDir(), modelID, "") {
			caps.LLMAvailable = true
			caps.LLMStatus = CapabilityAvailable
			caps.LLMModelID = modelID
			return caps
		}
		caps.LLMAvailable = false
		caps.LLMStatus = CapabilityMissing
		caps.LLMModelID = modelID
		caps.Reason = "本地 LLM 模型权重文件缺失或未安装"
		return caps
	}

	caps.LLMAvailable = false
	caps.LLMStatus = CapabilityMissing
	if target != "" {
		caps.LLMModelID = target
	}
	caps.Reason = "未检测到本地 LLM 模型，智能纠错/润色将安全回退"
	return caps
}

func isRewriteErrorState(state string) bool {
	switch strings.ToUpper(strings.TrimSpace(state)) {
	case "ERROR", "FAILED", "BLOCKED", "CORRUPTED":
		return true
	default:
		return false
	}
}

func isExplicitlyMissingState(state string) bool {
	switch strings.ToUpper(strings.TrimSpace(state)) {
	case "MISSING", "NOT_INSTALLED":
		return true
	default:
		return false
	}
}

func isSafeModelPathSegment(seg string) bool {
	if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, ".") {
		return false
	}
	return !strings.ContainsAny(seg, "/\\\n\r\t\x00")
}

// hasGGUFWeightOnDisk 仅在受信任的绝对缓存目录下按模型与版本核对非空 .gguf 常规权重文件。
func hasGGUFWeightOnDisk(cacheDir, modelID, version string) bool {
	cacheDir = strings.TrimSpace(cacheDir)
	modelID = strings.TrimSpace(modelID)
	version = strings.TrimSpace(version)
	if cacheDir == "" || !filepath.IsAbs(cacheDir) || !isSafeModelPathSegment(modelID) {
		return false
	}
	modelDir := filepath.Join(filepath.Clean(cacheDir), modelID)
	modelInfo, err := os.Lstat(modelDir)
	if err != nil || !modelInfo.IsDir() || modelInfo.Mode()&os.ModeSymlink != 0 {
		return false
	}
	base := modelDir
	if version != "" {
		if !isSafeModelPathSegment(version) {
			return false
		}
		base = filepath.Join(modelDir, version)
		verInfo, err := os.Lstat(base)
		if err != nil || !verInfo.IsDir() || verInfo.Mode()&os.ModeSymlink != 0 {
			return false
		}
	}
	found := false
	walkErr := filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d == nil {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if path != base && (strings.HasPrefix(name, ".") || d.Type()&os.ModeSymlink != 0) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || strings.HasPrefix(name, ".") {
			return nil
		}
		if !strings.HasSuffix(strings.ToLower(name), ".gguf") {
			return nil
		}
		fi, statErr := d.Info()
		if statErr != nil {
			return statErr
		}
		if fi.Size() > 0 {
			found = true
			return fs.SkipAll
		}
		return nil
	})
	if walkErr != nil && !errors.Is(walkErr, fs.SkipAll) {
		return false
	}
	return found
}

// Cancel 取消正在执行的文本处理任务。
func (s *RewriteService) Cancel(taskID string) bool {
	if strings.TrimSpace(taskID) == "" {
		return false
	}
	s.mu.Lock()
	cancel, ok := s.tasks[taskID]
	s.mu.Unlock()
	if !ok || cancel == nil {
		return false
	}
	cancel()
	return true
}

// ProcessText 执行文本处理（供 Wails 前端调用）。
func (s *RewriteService) ProcessText(req ProcessTextRequest) (ProcessTextResult, error) {
	return s.ProcessTextContext(context.Background(), req)
}

// ProcessTextContext 执行文本处理，支持外部传入 context（供 D06 语音输入最终阶段调用）。
func (s *RewriteService) ProcessTextContext(parent context.Context, req ProcessTextRequest) (ProcessTextResult, error) {
	start := time.Now()
	if parent == nil {
		parent = context.Background()
	}

	mode := req.Mode
	if mode == "" {
		mode = TextModeFast
	}

	taskID := strings.TrimSpace(req.TaskID)
	if taskID == "" {
		taskID = newTaskID()
	}

	switch mode {
	case TextModeRaw, TextModeFast, TextModeSmart, TextModeRewrite:
	default:
		return ProcessTextResult{}, &ServiceError{
			Code:    "INVALID_ARGUMENT",
			Message: fmt.Sprintf("不支持的文本处理模式: %s", mode),
		}
	}

	if mode == TextModeRewrite && !isValidStyle(req.Style) {
		return ProcessTextResult{}, &ServiceError{
			Code:    "INVALID_ARGUMENT",
			Message: fmt.Sprintf("不支持的润色风格: %s", req.Style),
		}
	}

	// 评估用途强制原始文本输出，禁止后处理。
	if req.Purpose == "assessment" && mode != TextModeRaw {
		return ProcessTextResult{
			TaskID:         taskID,
			RequestedMode:  mode,
			ActualMode:     TextModeRaw,
			RawText:        req.Text,
			NormalizedText: req.Text,
			SelectedText:   req.Text,
			Warnings:       []string{"评估用途禁止文本改写，已保留原始文本"},
			FallbackReason: "ASSESSMENT_POLICY",
			LLMInvoked:     false,
			DurationMs:     time.Since(start).Milliseconds(),
		}, nil
	}

	// Raw 模式：直接返回原文，零 HTTP / 零 LLM 调用。
	if mode == TextModeRaw {
		return ProcessTextResult{
			TaskID:         taskID,
			RequestedMode:  TextModeRaw,
			ActualMode:     TextModeRaw,
			RawText:        req.Text,
			NormalizedText: req.Text,
			SelectedText:   req.Text,
			Warnings:       []string{},
			LLMInvoked:     false,
			DurationMs:     time.Since(start).Milliseconds(),
		}, nil
	}

	timeout := defaultRewriteTimeout
	if req.TimeoutMs > 0 {
		timeout = time.Duration(req.TimeoutMs) * time.Millisecond
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	s.registerTask(taskID, cancel)
	defer func() {
		s.unregisterTask(taskID)
		cancel()
	}()

	client, err := s.currentClient()
	if err != nil {
		if mode == TextModeFast {
			return ProcessTextResult{
				TaskID:         taskID,
				RequestedMode:  mode,
				ActualMode:     TextModeRaw,
				RawText:        req.Text,
				NormalizedText: req.Text,
				SelectedText:   req.Text,
				Warnings:       []string{"本地服务未连接，已保留原文"},
				FallbackReason: "本地 AI 服务未连接",
				LLMInvoked:     false,
				DurationMs:     time.Since(start).Milliseconds(),
			}, err
		}
		return ProcessTextResult{
			TaskID:         taskID,
			RequestedMode:  mode,
			ActualMode:     TextModeRaw,
			RawText:        req.Text,
			NormalizedText: req.Text,
			SelectedText:   req.Text,
			Warnings:       []string{"本地 AI 服务未连接，已安全回退为原文"},
			FallbackReason: "本地 AI 服务未连接",
			LLMInvoked:     false,
			DurationMs:     time.Since(start).Milliseconds(),
		}, nil
	}

	// Fast 模式：仅调用 /v1/text/normalize，绝对零 LLM 调用。
	if mode == TextModeFast {
		normResp, normErr := s.callNormalize(ctx, client, req)
		if normErr != nil {
			if errors.Is(normErr, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
				return ProcessTextResult{}, &ServiceError{
					Code:      "CANCELLED",
					Message:   "文本处理已取消",
					Retryable: true,
				}
			}
			return ProcessTextResult{
				TaskID:         taskID,
				RequestedMode:  TextModeFast,
				ActualMode:     TextModeRaw,
				RawText:        req.Text,
				NormalizedText: req.Text,
				SelectedText:   req.Text,
				Warnings:       []string{"快速纠错请求失败，已保留原文"},
				FallbackReason: normErr.Error(),
				LLMInvoked:     false,
				DurationMs:     time.Since(start).Milliseconds(),
			}, normErr
		}
		return ProcessTextResult{
			TaskID:         taskID,
			RequestedMode:  TextModeFast,
			ActualMode:     TextModeFast,
			RawText:        req.Text,
			NormalizedText: normResp.NormalizedText,
			SelectedText:   normResp.NormalizedText,
			Changes:        normResp.Changes,
			Warnings:       []string{},
			LLMInvoked:     false,
			DurationMs:     time.Since(start).Milliseconds(),
		}, nil
	}

	// Smart / Rewrite 模式：仅在用户显式选择时调用 /v1/text/rewrite，并做好安全回退。
	rewriteResp, rewriteErr := s.callRewrite(ctx, client, req, mode)
	if rewriteErr != nil {
		// 若用户主动取消，则直接中止并返回 CANCELLED，不掩盖取消状态。
		if errors.Is(ctx.Err(), context.Canceled) {
			return ProcessTextResult{}, &ServiceError{
				Code:      "CANCELLED",
				Message:   "文本处理已取消",
				Retryable: true,
			}
		}

		reason := classifyFallbackReason(rewriteErr)
		return s.fallbackToFastOrRaw(parent, client, req, taskID, mode, reason, true, start), nil
	}

	warnings := append([]string(nil), rewriteResp.Warnings...)
	if warnings == nil {
		warnings = []string{}
	}

	// 保护字段与非空校验：禁止覆盖或丢失用户保护词汇。
	if missing := findMissingProtectedTerms(req.Text, rewriteResp.SelectedText, req.ProtectedTerms); len(missing) > 0 {
		reason := fmt.Sprintf("保护词汇未保留 (%s)，已安全回退", strings.Join(missing, ", "))
		warnings = append(warnings, reason)
		return s.buildSafeFallbackFromRewrite(req, taskID, mode, rewriteResp, reason, warnings, start), nil
	}
	if strings.TrimSpace(req.Text) != "" && strings.TrimSpace(rewriteResp.SelectedText) == "" {
		reason := "模型返回结果为空，已安全回退"
		warnings = append(warnings, reason)
		return s.buildSafeFallbackFromRewrite(req, taskID, mode, rewriteResp, reason, warnings, start), nil
	}

	// 若 Core 自身已触发保护降级（warnings 非空且 selected 等于 normalized 或 raw），如实标注实际模式。
	actualMode := mode
	fallbackReason := ""
	if len(warnings) > 0 && rewriteResp.SelectedText != rewriteResp.RewrittenText {
		if rewriteResp.NormalizedText != "" && rewriteResp.SelectedText == rewriteResp.NormalizedText {
			actualMode = TextModeFast
			fallbackReason = warnings[0]
		} else if rewriteResp.SelectedText == req.Text {
			actualMode = TextModeRaw
			fallbackReason = warnings[0]
		}
	}

	normText := rewriteResp.NormalizedText
	if normText == "" {
		normText = req.Text
	}

	return ProcessTextResult{
		TaskID:         taskID,
		RequestedMode:  mode,
		ActualMode:     actualMode,
		Model:          client.cleanupModel,
		RawText:        req.Text,
		NormalizedText: normText,
		RewrittenText:  rewriteResp.RewrittenText,
		SelectedText:   rewriteResp.SelectedText,
		Warnings:       warnings,
		FallbackReason: fallbackReason,
		LLMInvoked:     true,
		DurationMs:     time.Since(start).Milliseconds(),
	}, nil
}

func (s *RewriteService) buildSafeFallbackFromRewrite(
	req ProcessTextRequest,
	taskID string,
	requestedMode TextMode,
	resp apiRewriteResponse,
	reason string,
	warnings []string,
	start time.Time,
) ProcessTextResult {
	if resp.NormalizedText != "" && len(findMissingProtectedTerms(req.Text, resp.NormalizedText, req.ProtectedTerms)) == 0 {
		return ProcessTextResult{
			TaskID:         taskID,
			RequestedMode:  requestedMode,
			ActualMode:     TextModeFast,
			RawText:        req.Text,
			NormalizedText: resp.NormalizedText,
			RewrittenText:  resp.RewrittenText,
			SelectedText:   resp.NormalizedText,
			Warnings:       warnings,
			FallbackReason: reason,
			LLMInvoked:     true,
			DurationMs:     time.Since(start).Milliseconds(),
		}
	}
	return ProcessTextResult{
		TaskID:         taskID,
		RequestedMode:  requestedMode,
		ActualMode:     TextModeRaw,
		RawText:        req.Text,
		NormalizedText: req.Text,
		RewrittenText:  resp.RewrittenText,
		SelectedText:   req.Text,
		Warnings:       warnings,
		FallbackReason: reason,
		LLMInvoked:     true,
		DurationMs:     time.Since(start).Milliseconds(),
	}
}

func (s *RewriteService) fallbackToFastOrRaw(
	parent context.Context,
	client *RuntimeClient,
	req ProcessTextRequest,
	taskID string,
	requestedMode TextMode,
	reason string,
	llmInvoked bool,
	start time.Time,
) ProcessTextResult {
	// 尝试以短超时执行确定性 Fast 规范化作为安全回退。
	fbCtx, fbCancel := context.WithTimeout(parent, 3*time.Second)
	defer fbCancel()

	if normResp, err := s.callNormalize(fbCtx, client, req); err == nil {
		return ProcessTextResult{
			TaskID:         taskID,
			RequestedMode:  requestedMode,
			ActualMode:     TextModeFast,
			RawText:        req.Text,
			NormalizedText: normResp.NormalizedText,
			SelectedText:   normResp.NormalizedText,
			Changes:        normResp.Changes,
			Warnings:       []string{reason},
			FallbackReason: reason,
			LLMInvoked:     llmInvoked,
			DurationMs:     time.Since(start).Milliseconds(),
		}
	}

	return ProcessTextResult{
		TaskID:         taskID,
		RequestedMode:  requestedMode,
		ActualMode:     TextModeRaw,
		RawText:        req.Text,
		NormalizedText: req.Text,
		SelectedText:   req.Text,
		Warnings:       []string{reason},
		FallbackReason: reason,
		LLMInvoked:     llmInvoked,
		DurationMs:     time.Since(start).Milliseconds(),
	}
}

func (s *RewriteService) currentClient() (*RuntimeClient, error) {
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

type apiNormalizeResponse struct {
	RawText        string `json:"raw_text"`
	NormalizedText string `json:"normalized_text"`
	Changes        []struct {
		RuleID    string `json:"rule_id"`
		StartByte int    `json:"start_byte"`
		EndByte   int    `json:"end_byte"`
		Before    string `json:"before"`
		After     string `json:"after"`
	} `json:"changes"`
}

type normalizeParsed struct {
	NormalizedText string
	Changes        []TextChange
}

func (s *RewriteService) callNormalize(ctx context.Context, client *RuntimeClient, req ProcessTextRequest) (normalizeParsed, error) {
	payload := map[string]string{
		"text": req.Text,
	}
	if req.VocabularyID != "" {
		payload["vocabulary_id"] = req.VocabularyID
	}
	if req.Purpose != "" {
		payload["purpose"] = req.Purpose
	}

	var raw apiNormalizeResponse
	if err := s.postInferenceJSON(ctx, client, "/v1/text/normalize", payload, &raw); err != nil {
		return normalizeParsed{}, err
	}

	out := normalizeParsed{
		NormalizedText: raw.NormalizedText,
		Changes:        make([]TextChange, 0, len(raw.Changes)),
	}
	for _, c := range raw.Changes {
		out.Changes = append(out.Changes, TextChange{
			RuleID:    c.RuleID,
			StartByte: c.StartByte,
			EndByte:   c.EndByte,
			Before:    c.Before,
			After:     c.After,
		})
	}
	return out, nil
}

type apiRewriteResponse struct {
	RawText        string   `json:"raw_text"`
	NormalizedText string   `json:"normalized_text"`
	RewrittenText  string   `json:"rewritten_text"`
	SelectedText   string   `json:"selected_text"`
	Warnings       []string `json:"warnings"`
}

func (s *RewriteService) callRewrite(ctx context.Context, client *RuntimeClient, req ProcessTextRequest, mode TextMode) (apiRewriteResponse, error) {
	payload := map[string]string{
		"text": req.Text,
		"mode": string(mode),
	}
	if mode == TextModeRewrite && req.Style != "" {
		payload["style"] = req.Style
	}
	if req.Purpose != "" {
		payload["purpose"] = req.Purpose
	}

	var raw apiRewriteResponse
	if err := s.postInferenceJSON(ctx, client, "/v1/text/rewrite", payload, &raw); err != nil {
		return apiRewriteResponse{}, err
	}
	return raw, nil
}

func (s *RewriteService) postInferenceJSON(ctx context.Context, client *RuntimeClient, path string, bodyObj any, dst any) error {
	if !validToken(client.tokens.Inference) {
		return &ServiceError{Code: "UNAUTHENTICATED", Message: "缺少有效的 inference 访问令牌"}
	}
	rawBody, err := json.Marshal(bodyObj)
	if err != nil {
		return &ServiceError{Code: "INTERNAL", Message: "序列化请求失败", Detail: err.Error()}
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, client.baseURL.JoinPath(path).String(), bytes.NewReader(rawBody))
	if err != nil {
		return &ServiceError{Code: "INTERNAL", Message: "构造请求失败", Detail: err.Error()}
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+client.tokens.Inference)

	resp, err := s.http.Do(httpReq)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
			return context.Canceled
		}
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return context.DeadlineExceeded
		}
		return &ServiceError{Code: "UNAVAILABLE", Message: "请求本地 AI 服务失败", Retryable: true, Detail: err.Error()}
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return &ServiceError{Code: "INTERNAL", Message: "读取服务响应失败", Retryable: true}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return decodeAPIError(resp.StatusCode, data)
	}
	if dst != nil && len(data) > 0 {
		if err := json.Unmarshal(data, dst); err != nil {
			return &ServiceError{Code: "INTERNAL", Message: "解析服务响应失败", Detail: err.Error()}
		}
	}
	return nil
}

func classifyFallbackReason(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "智能处理超时，已安全回退"
	}
	var se *ServiceError
	if errors.As(err, &se) {
		switch se.Code {
		case "UNAVAILABLE", "MODEL_NOT_FOUND", "NOT_FOUND":
			return "本地 LLM 模型不可用，已安全回退"
		case "TIMEOUT", "DEADLINE_EXCEEDED":
			return "智能处理超时，已安全回退"
		default:
			return fmt.Sprintf("智能处理失败 (%s)，已安全回退", se.Code)
		}
	}
	return "智能处理失败，已安全回退"
}

func findMissingProtectedTerms(rawText, candidateText string, terms []string) []string {
	if len(terms) == 0 {
		return nil
	}
	var missing []string
	for _, term := range terms {
		t := strings.TrimSpace(term)
		if t == "" {
			continue
		}
		if strings.Contains(rawText, t) && !strings.Contains(candidateText, t) {
			missing = append(missing, t)
		}
	}
	return missing
}

func (s *RewriteService) registerTask(taskID string, cancel context.CancelFunc) {
	s.mu.Lock()
	s.tasks[taskID] = cancel
	s.mu.Unlock()
}

func (s *RewriteService) unregisterTask(taskID string) {
	s.mu.Lock()
	delete(s.tasks, taskID)
	s.mu.Unlock()
}

func newTaskID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("rewrite-%d", time.Now().UnixNano())
	}
	return "rewrite-" + hex.EncodeToString(b[:])
}
