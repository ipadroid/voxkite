package services

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

const (
	// EmbeddingProfileRawV1 原样编码输入文本。
	EmbeddingProfileRawV1 = "raw-v1"
	// EmbeddingProfileRetrievalQueryV1 面向检索查询的向量编码配置。
	EmbeddingProfileRetrievalQueryV1 = "retrieval-query-v1"
	// EmbeddingProfileRetrievalDocumentV1 面向检索文档的向量编码配置。
	EmbeddingProfileRetrievalDocumentV1 = "retrieval-document-v1"
)

const (
	defaultEmbeddingTimeout = 30 * time.Second
	maxVectorPreviewDims    = 16
)

var desktopAppVersion = "dev" // Set by the packaged build linker.

var bearerPattern = regexp.MustCompile(`(?i)(bearer\s+)[A-Za-z0-9._~+/=-]+`)

// EndpointInfo 描述当前本地 AI 服务的接入端点、所有权与外部开发入口状态。
type EndpointInfo struct {
	Endpoint           string    `json:"endpoint"`
	ConnState          ConnState `json:"connState"`
	Ownership          Ownership `json:"ownership"`
	ExternalAccess     bool      `json:"externalAccess"`
	LoopbackOnly       bool      `json:"loopbackOnly"`
	PreferredPort      int       `json:"preferredPort,omitempty"`
	ActualPort         int       `json:"actualPort,omitempty"`
	PortFallbackNotice string    `json:"portFallbackNotice,omitempty"`
	AccessMode         string    `json:"accessMode"`
	AccessSummary      string    `json:"accessSummary"`
	ReadOnlyReason     string    `json:"readOnlyReason,omitempty"`
}

// DeveloperServiceInfo 描述开发者中心本地服务端口配置与实际运行状态。
type DeveloperServiceInfo struct {
	Endpoint           EndpointInfo `json:"endpoint"`
	ConfiguredPort     int          `json:"configuredPort"`
	PreferredPort      int          `json:"preferredPort"`
	ActualPort         int          `json:"actualPort"`
	PortFallbackNotice string       `json:"portFallbackNotice,omitempty"`
}

// TokenSummary 向前端展示脱敏后的凭据摘要，绝不暴露明文令牌或完整敏感路径。
type TokenSummary struct {
	Available       bool   `json:"available"`
	InferenceMasked string `json:"inferenceMasked"`
	AdminMasked     string `json:"adminMasked"`
	TokenFileLabel  string `json:"tokenFileLabel"`
	CanRotate       bool   `json:"canRotate"`
	RestartRequired bool   `json:"restartRequired,omitempty"`
	Notice          string `json:"notice,omitempty"`
}

// EmbeddingEncodeRequest 描述一次 Embedding 编码请求。
type EmbeddingEncodeRequest struct {
	Model      string   `json:"model"`
	Input      []string `json:"input"`
	Profile    string   `json:"profile"`
	Dimensions int      `json:"dimensions,omitempty"`
}

// EmbeddingUsageInfo 记录实际分词器统计的 token 用量。
type EmbeddingUsageInfo struct {
	PromptTokens int `json:"promptTokens"`
	TotalTokens  int `json:"totalTokens"`
}

// EmbeddingVectorResult 描述单条输入编码后的有限浮点向量与预览。
type EmbeddingVectorResult struct {
	InputIndex    int       `json:"inputIndex"`
	Dimensions    int       `json:"dimensions"`
	VectorPreview []float64 `json:"vectorPreview"`
	Vector        []float64 `json:"vector"`
	Norm          float64   `json:"norm"`
}

// EmbeddingEncodeResult 描述 Embedding 编码接口的结构化返回结果。
type EmbeddingEncodeResult struct {
	ResolvedModel string                  `json:"resolvedModel"`
	Version       string                  `json:"version"`
	VectorSpaceID string                  `json:"vectorSpaceId"`
	Profile       string                  `json:"profile"`
	Dimensions    int                     `json:"dimensions"`
	Vectors       []EmbeddingVectorResult `json:"vectors"`
	Usage         *EmbeddingUsageInfo     `json:"usage,omitempty"`
}

// CosineSimilarityResult 描述进程内余弦相似度计算结果。
type CosineSimilarityResult struct {
	Similarity    float64 `json:"similarity"`
	VectorSpaceID string  `json:"vectorSpaceId"`
	Dimensions    int     `json:"dimensions"`
}

// DiagnosticsModelInfo 是脱敏诊断包中的模型状态摘要。
type DiagnosticsModelInfo struct {
	ID           string `json:"id"`
	Version      string `json:"version"`
	Provider     string `json:"provider"`
	Task         string `json:"task"`
	Verification string `json:"verification"`
	State        string `json:"state"`
	RefCount     int    `json:"refCount"`
	ErrorCode    string `json:"errorCode,omitempty"`
}

// DiagnosticsReport 描述可预览并导出的脱敏诊断信息（不含 Token、原文、PCM、剪贴板与用户敏感全路径）。
type DiagnosticsReport struct {
	GeneratedAt       time.Time              `json:"generatedAt"`
	AppVersion        string                 `json:"appVersion"`
	OS                string                 `json:"os"`
	Arch              string                 `json:"arch"`
	ServiceVersion    string                 `json:"serviceVersion"`
	ConnState         ConnState              `json:"connState"`
	Ownership         Ownership              `json:"ownership"`
	ExternalAccess    bool                   `json:"externalAccess"`
	EndpointSanitized string                 `json:"endpointSanitized"`
	Healthy           bool                   `json:"healthy"`
	Ready             bool                   `json:"ready"`
	Capabilities      CapabilitySet          `json:"capabilities"`
	Models            []DiagnosticsModelInfo `json:"models"`
	Resources         ResourceSnapshot       `json:"resources"`
	LastError         *ServiceError          `json:"lastError,omitempty"`
	RedactionPolicy   string                 `json:"redactionPolicy"`
}

// DeveloperService 提供 UI08/UI08b 开发者中心所需的端点管理、凭据安全、Embedding Playground 与脱敏诊断导出能力。
type DeveloperService struct {
	runtime     *RuntimeService
	preferences *PreferenceService
	http        *http.Client
}

// NewDeveloperService 构造 DeveloperService 实例。
func NewDeveloperService(runtimeSvc *RuntimeService) *DeveloperService {
	return &DeveloperService{
		runtime: runtimeSvc,
		http: &http.Client{
			Timeout: defaultEmbeddingTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

// SetPreferenceService 注入 PreferenceService，用于自定义服务端口持久化。
func (s *DeveloperService) SetPreferenceService(prefSvc *PreferenceService) {
	s.preferences = prefSvc
}

// GetEndpointInfo 读取当前真实服务端点、所有权与外部接入语义。
func (s *DeveloperService) GetEndpointInfo() EndpointInfo {
	if s.runtime == nil {
		return EndpointInfo{
			ConnState:     ConnDisconnected,
			Ownership:     OwnershipNone,
			LoopbackOnly:  true,
			AccessMode:    "disconnected",
			AccessSummary: "本地 AI 服务未初始化",
		}
	}
	snap := s.runtime.Snapshot()
	return buildEndpointInfo(snap)
}

func buildEndpointInfo(snap RuntimeSnapshot) EndpointInfo {
	actualPort := snap.ActualPort
	if actualPort == 0 && snap.Endpoint != "" {
		actualPort = parsePortFromEndpoint(snap.Endpoint)
	}
	info := EndpointInfo{
		Endpoint:           snap.Endpoint,
		ConnState:          snap.ConnState,
		Ownership:          snap.Ownership,
		ExternalAccess:     snap.ExternalAccess,
		LoopbackOnly:       true,
		PreferredPort:      snap.PreferredPort,
		ActualPort:         actualPort,
		PortFallbackNotice: snap.PortFallbackNotice,
	}

	if snap.ConnState != ConnConnected && snap.Ownership == OwnershipNone {
		info.AccessMode = "disconnected"
		info.AccessSummary = "本地 AI 服务未连接"
		return info
	}

	if snap.Ownership == OwnershipExternal {
		info.ExternalAccess = true
		info.AccessMode = "loopback_external"
		info.AccessSummary = "已连接外部独立服务（本机 loopback 开放，桌面端仅只读查看）"
		info.ReadOnlyReason = "当前连接的是外部独立服务，桌面端无权修改外部接入开关或轮换外部凭据"
		return info
	}

	if snap.ExternalAccess {
		info.AccessMode = "loopback_external"
		info.AccessSummary = "已开启本机 loopback 外部开发端口，外部脚本可通过 Bearer Token 接入"
	} else {
		info.AccessMode = "desktop_internal"
		info.AccessSummary = "仅桌面内部连接（优先绑定本机 loopback 首选端口与私有凭据，外部开发端口未开放）"
	}
	return info
}

// SetServicePort 更新首选本地服务端口（0 表示恢复默认 9981，其余须在 1024–65535），
// 同步持久化至偏好设置并在受管模式下重启本地服务生效。
func (s *DeveloperService) SetServicePort(port int) (DeveloperServiceInfo, error) {
	if port != 0 && (port < 1024 || port > 65535) {
		return DeveloperServiceInfo{}, &ServiceError{
			Code:    "INVALID_ARGUMENT",
			Message: "服务端口须为 0（默认 9981）或 1024–65535 之间的整数",
		}
	}
	if s.runtime == nil {
		return DeveloperServiceInfo{}, &ServiceError{Code: "UNAVAILABLE", Message: "运行时服务未初始化"}
	}

	snap, err := s.runtime.SetServicePort(port)
	if err != nil {
		return DeveloperServiceInfo{
			Endpoint:           buildEndpointInfo(snap),
			ConfiguredPort:     port,
			PreferredPort:      snap.PreferredPort,
			ActualPort:         snap.ActualPort,
			PortFallbackNotice: snap.PortFallbackNotice,
		}, err
	}

	if s.preferences != nil {
		prefs, getErr := s.preferences.GetPreferences()
		if getErr != nil {
			return DeveloperServiceInfo{
				Endpoint:           buildEndpointInfo(snap),
				ConfiguredPort:     port,
				PreferredPort:      snap.PreferredPort,
				ActualPort:         snap.ActualPort,
				PortFallbackNotice: snap.PortFallbackNotice,
			}, getErr
		}
		prefs.General.ServicePort = port
		if _, saveErr := s.preferences.SavePreferences(prefs); saveErr != nil {
			return DeveloperServiceInfo{
				Endpoint:           buildEndpointInfo(snap),
				ConfiguredPort:     port,
				PreferredPort:      snap.PreferredPort,
				ActualPort:         snap.ActualPort,
				PortFallbackNotice: snap.PortFallbackNotice,
			}, saveErr
		}
	}

	epInfo := buildEndpointInfo(snap)
	return DeveloperServiceInfo{
		Endpoint:           epInfo,
		ConfiguredPort:     port,
		PreferredPort:      epInfo.PreferredPort,
		ActualPort:         epInfo.ActualPort,
		PortFallbackNotice: epInfo.PortFallbackNotice,
	}, nil
}

// SetExternalAccess 切换受管 Daemon 的外部开发接入模式；关闭时切回随机空闲端口 + 私有 0600 凭据。
func (s *DeveloperService) SetExternalAccess(enabled bool) (EndpointInfo, error) {
	if s.runtime == nil {
		return EndpointInfo{}, &ServiceError{Code: "UNAVAILABLE", Message: "运行时服务未初始化"}
	}
	snap := s.runtime.Snapshot()
	if snap.Ownership == OwnershipExternal {
		return buildEndpointInfo(snap), &ServiceError{
			Code:    "FORBIDDEN",
			Message: "当前连接的是外部独立服务，桌面端无权切换外部接入模式",
		}
	}

	if snap.Ownership == OwnershipManaged {
		if snap.ExternalAccess == enabled {
			return buildEndpointInfo(snap), nil
		}
		if _, err := s.runtime.StopManaged(); err != nil {
			return buildEndpointInfo(s.runtime.Snapshot()), err
		}
	}

	nextSnap, err := s.runtime.StartManaged(enabled)
	if err != nil {
		return buildEndpointInfo(nextSnap), err
	}
	return buildEndpointInfo(nextSnap), nil
}

// GetTokenSummary 返回当前凭据的脱敏掩码摘要（绝不返回明文 Token）。
func (s *DeveloperService) GetTokenSummary() (TokenSummary, error) {
	if s.runtime == nil {
		return TokenSummary{}, &ServiceError{Code: "UNAVAILABLE", Message: "运行时服务未初始化"}
	}

	tokens, tokenFile, ownership, err := s.readCurrentTokens()
	if err != nil {
		return TokenSummary{
			Available: false,
			Notice:    "当前未连接到可用凭据，请先启动或连接本地 AI 服务",
		}, nil
	}

	label := "桌面私有凭据 (0600)"
	if ownership == OwnershipExternal || strings.HasSuffix(tokenFile, "credentials.json") && !strings.HasSuffix(tokenFile, "managed-credentials.json") {
		label = "标准用户配置凭据 (0600)"
	}

	canRotate := ownership == OwnershipManaged && tokenFile != ""
	notice := "Token 仅在内存中脱敏展示，不会写入日志、诊断包或前端持久化存储"
	if ownership == OwnershipExternal {
		notice = "当前为外部独立服务，仅支持查看脱敏摘要与按需复制"
	}

	return TokenSummary{
		Available:       true,
		InferenceMasked: maskToken(tokens.Inference),
		AdminMasked:     maskToken(tokens.Admin),
		TokenFileLabel:  label,
		CanRotate:       canRotate,
		Notice:          notice,
	}, nil
}

// RotateTokens 生成新的 32-byte base64url 凭据并原子写回 0600 文件；受管服务自动重启生效或提示需重启。
func (s *DeveloperService) RotateTokens() (TokenSummary, error) {
	if s.runtime == nil {
		return TokenSummary{}, &ServiceError{Code: "UNAVAILABLE", Message: "运行时服务未初始化"}
	}

	s.runtime.mu.RLock()
	ownership := s.runtime.snapshot.Ownership
	tokenFile := s.runtime.tokenFile
	s.runtime.mu.RUnlock()

	if ownership == OwnershipExternal {
		return TokenSummary{}, &ServiceError{
			Code:    "FORBIDDEN",
			Message: "外部独立服务的凭据由外部进程管理，桌面端禁止直接轮换",
		}
	}
	if tokenFile == "" {
		return TokenSummary{}, &ServiceError{
			Code:      "UNAVAILABLE",
			Message:   "当前未找到受管凭据文件，请先启动受管服务",
			Retryable: true,
		}
	}

	newPair, err := generateTokenPair()
	if err != nil {
		return TokenSummary{}, &ServiceError{
			Code:    "INTERNAL",
			Message: "生成新凭据失败",
			Detail:  sanitizeText(err.Error()),
		}
	}

	if err := writeCredentialsFileAtomic(tokenFile, newPair); err != nil {
		return TokenSummary{}, &ServiceError{
			Code:    "INTERNAL",
			Message: "写入凭据文件失败",
			Detail:  sanitizeText(err.Error()),
		}
	}

	restartRequired := false
	notice := "凭据已轮换并重启受管服务生效"
	if ownership == OwnershipManaged {
		if _, restartErr := s.runtime.RestartManaged(); restartErr != nil {
			restartRequired = true
			notice = fmt.Sprintf("新凭据已写入 0600 文件，但受管服务未能立即重启（%s），请稍后手动重启服务生效", restartErr.Error())
		}
	} else {
		restartRequired = true
		notice = "新凭据已写入 0600 文件，将在下次启动服务时生效"
	}

	summary, err := s.GetTokenSummary()
	if err != nil {
		return TokenSummary{}, err
	}
	summary.RestartRequired = restartRequired
	summary.Notice = notice
	return summary, nil
}

// CopyToken 按显式请求的 scope（inference 或 admin）返回当前明文令牌，供前端一次性写入剪贴板。
func (s *DeveloperService) CopyToken(scope string) (string, error) {
	if s.runtime == nil {
		return "", &ServiceError{Code: "UNAVAILABLE", Message: "运行时服务未初始化"}
	}
	normScope := strings.ToLower(strings.TrimSpace(scope))
	if normScope != "inference" && normScope != "admin" {
		return "", &ServiceError{
			Code:    "INVALID_ARGUMENT",
			Message: "不支持的令牌作用域，仅支持 inference 或 admin",
		}
	}

	tokens, _, _, err := s.readCurrentTokens()
	if err != nil {
		return "", &ServiceError{
			Code:      "UNAVAILABLE",
			Message:   "当前无可用凭据，请先启动或连接本地 AI 服务",
			Retryable: true,
		}
	}

	if normScope == "admin" {
		return tokens.Admin, nil
	}
	return tokens.Inference, nil
}

// EncodeEmbedding 调用真实 Daemon 的 POST /v1/embedding/encode（使用 inference token），校验并返回有限浮点向量。
func (s *DeveloperService) EncodeEmbedding(req EmbeddingEncodeRequest) (EmbeddingEncodeResult, error) {
	if s.runtime == nil {
		return EmbeddingEncodeResult{}, &ServiceError{Code: "UNAVAILABLE", Message: "运行时服务未初始化"}
	}

	modelID := strings.TrimSpace(req.Model)
	if modelID == "" {
		return EmbeddingEncodeResult{}, &ServiceError{Code: "INVALID_ARGUMENT", Message: "请选择 Embedding 模型"}
	}
	profile := strings.TrimSpace(req.Profile)
	if !isValidEmbeddingProfile(profile) {
		return EmbeddingEncodeResult{}, &ServiceError{
			Code:    "INVALID_ARGUMENT",
			Message: "不支持的 Embedding profile，必须为 raw-v1、retrieval-query-v1 或 retrieval-document-v1",
		}
	}
	if req.Dimensions < 0 {
		return EmbeddingEncodeResult{}, &ServiceError{Code: "INVALID_ARGUMENT", Message: "向量维度不能为负数"}
	}
	if len(req.Input) == 0 {
		return EmbeddingEncodeResult{}, &ServiceError{Code: "INVALID_ARGUMENT", Message: "请输入至少一条待编码文本"}
	}
	cleanInputs := make([]string, 0, len(req.Input))
	for _, item := range req.Input {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" {
			return EmbeddingEncodeResult{}, &ServiceError{Code: "INVALID_ARGUMENT", Message: "待编码文本不能为空"}
		}
		cleanInputs = append(cleanInputs, item)
	}

	s.runtime.mu.RLock()
	client := s.runtime.client
	s.runtime.mu.RUnlock()
	if client == nil {
		return EmbeddingEncodeResult{}, &ServiceError{
			Code:      "UNAVAILABLE",
			Message:   "当前未连接本地 AI 服务",
			Retryable: true,
		}
	}
	if !validToken(client.tokens.Inference) {
		return EmbeddingEncodeResult{}, &ServiceError{
			Code:    "UNAUTHENTICATED",
			Message: "缺少有效的 inference 访问令牌",
		}
	}

	payload := struct {
		Model      string   `json:"model"`
		Profile    string   `json:"profile"`
		Input      []string `json:"input"`
		Dimensions int      `json:"dimensions,omitempty"`
	}{
		Model:      modelID,
		Profile:    profile,
		Input:      cleanInputs,
		Dimensions: req.Dimensions,
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return EmbeddingEncodeResult{}, &ServiceError{Code: "INTERNAL", Message: "构造 Embedding 请求失败"}
	}

	ctx, cancel := context.WithTimeout(context.Background(), defaultEmbeddingTimeout)
	defer cancel()

	endpointURL := client.baseURL.JoinPath("/v1/embedding/encode").String()
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpointURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return EmbeddingEncodeResult{}, &ServiceError{Code: "INTERNAL", Message: "创建 HTTP 请求失败"}
	}
	httpReq.Header.Set("Authorization", "Bearer "+client.tokens.Inference)
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := s.http.Do(httpReq)
	if err != nil {
		return EmbeddingEncodeResult{}, &ServiceError{
			Code:      "UNAVAILABLE",
			Message:   "调用 Embedding 服务失败",
			Retryable: true,
			Detail:    sanitizeText(err.Error()),
		}
	}
	defer resp.Body.Close()

	respData, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return EmbeddingEncodeResult{}, &ServiceError{Code: "INTERNAL", Message: "读取 Embedding 响应失败", Retryable: true}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return EmbeddingEncodeResult{}, decodeAPIError(resp.StatusCode, respData)
	}

	var rawResp struct {
		Model         string      `json:"model"`
		Version       string      `json:"version"`
		VectorSpaceID string      `json:"vector_space_id"`
		Profile       string      `json:"profile"`
		Dimensions    int         `json:"dimensions"`
		Embeddings    [][]float64 `json:"embeddings"`
		Usage         *struct {
			PromptTokens int `json:"prompt_tokens"`
			TotalTokens  int `json:"total_tokens"`
		} `json:"usage,omitempty"`
	}
	if err := json.Unmarshal(respData, &rawResp); err != nil {
		return EmbeddingEncodeResult{}, &ServiceError{Code: "INTERNAL", Message: "解析 Embedding 响应失败"}
	}

	if strings.TrimSpace(rawResp.VectorSpaceID) == "" {
		return EmbeddingEncodeResult{}, &ServiceError{Code: "INVALID_VECTOR", Message: "服务端未返回有效的 VectorSpaceID"}
	}
	if len(rawResp.Embeddings) == 0 || len(rawResp.Embeddings) != len(cleanInputs) {
		return EmbeddingEncodeResult{}, &ServiceError{Code: "INVALID_VECTOR", Message: "返回的向量数量与输入条数不匹配"}
	}

	vectors := make([]EmbeddingVectorResult, 0, len(rawResp.Embeddings))
	resolvedDims := rawResp.Dimensions
	for idx, vec := range rawResp.Embeddings {
		if len(vec) == 0 {
			return EmbeddingEncodeResult{}, &ServiceError{Code: "INVALID_VECTOR", Message: fmt.Sprintf("第 %d 条向量为空", idx+1)}
		}
		if resolvedDims == 0 {
			resolvedDims = len(vec)
		}
		if len(vec) != resolvedDims {
			return EmbeddingEncodeResult{}, &ServiceError{Code: "INVALID_VECTOR", Message: "返回向量维度与声明维度不一致"}
		}
		norm, err := validateVectorFiniteAndNonZero(vec)
		if err != nil {
			return EmbeddingEncodeResult{}, err
		}

		previewLen := min(len(vec), maxVectorPreviewDims)
		preview := append([]float64(nil), vec[:previewLen]...)
		copied := append([]float64(nil), vec...)
		vectors = append(vectors, EmbeddingVectorResult{
			InputIndex:    idx,
			Dimensions:    len(vec),
			VectorPreview: preview,
			Vector:        copied,
			Norm:          norm,
		})
	}

	var usage *EmbeddingUsageInfo
	if rawResp.Usage != nil {
		usage = &EmbeddingUsageInfo{
			PromptTokens: rawResp.Usage.PromptTokens,
			TotalTokens:  rawResp.Usage.TotalTokens,
		}
	}

	resolvedModel := rawResp.Model
	if resolvedModel == "" {
		resolvedModel = modelID
	}
	resolvedProfile := rawResp.Profile
	if resolvedProfile == "" {
		resolvedProfile = profile
	}

	return EmbeddingEncodeResult{
		ResolvedModel: resolvedModel,
		Version:       rawResp.Version,
		VectorSpaceID: rawResp.VectorSpaceID,
		Profile:       resolvedProfile,
		Dimensions:    resolvedDims,
		Vectors:       vectors,
		Usage:         usage,
	}, nil
}

// ComputeCosineSimilarity 在进程内计算两个同空间向量的余弦相似度；跨空间或无效向量显式报错拒绝。
func (s *DeveloperService) ComputeCosineSimilarity(vecA, vecB []float64, spaceA, spaceB string) (CosineSimilarityResult, error) {
	sa := strings.TrimSpace(spaceA)
	sb := strings.TrimSpace(spaceB)
	if sa == "" || sb == "" || sa != sb {
		return CosineSimilarityResult{}, &ServiceError{
			Code:    "VECTOR_SPACE_MISMATCH",
			Message: "向量空间标识（VectorSpaceID）不一致或缺失，禁止跨空间计算相似度",
		}
	}
	if len(vecA) == 0 || len(vecB) == 0 || len(vecA) != len(vecB) {
		return CosineSimilarityResult{}, &ServiceError{
			Code:    "INVALID_VECTOR",
			Message: "向量为空或维度不匹配，无法计算余弦相似度",
		}
	}

	var dot, normSqA, normSqB float64
	for i := range vecA {
		a := vecA[i]
		b := vecB[i]
		if math.IsNaN(a) || math.IsInf(a, 0) || math.IsNaN(b) || math.IsInf(b, 0) {
			return CosineSimilarityResult{}, &ServiceError{
				Code:    "INVALID_VECTOR",
				Message: "向量包含非有限浮点数（NaN/Inf），拒绝计算",
			}
		}
		dot += a * b
		normSqA += a * a
		normSqB += b * b
	}
	if normSqA == 0 || normSqB == 0 || math.IsInf(normSqA, 0) || math.IsInf(normSqB, 0) {
		return CosineSimilarityResult{}, &ServiceError{
			Code:    "INVALID_VECTOR",
			Message: "存在零向量或溢出向量，无法计算余弦相似度",
		}
	}

	sim := dot / (math.Sqrt(normSqA) * math.Sqrt(normSqB))
	if math.IsNaN(sim) || math.IsInf(sim, 0) {
		return CosineSimilarityResult{}, &ServiceError{
			Code:    "INVALID_VECTOR",
			Message: "余弦相似度计算结果非有限数值",
		}
	}
	if sim > 1.0 {
		sim = 1.0
	} else if sim < -1.0 {
		sim = -1.0
	}

	return CosineSimilarityResult{
		Similarity:    sim,
		VectorSpaceID: sa,
		Dimensions:    len(vecA),
	}, nil
}

// BuildDiagnosticsPreview 生成脱敏后的诊断报告预览，绝不含 Token、用户原文、PCM、剪贴板或敏感全路径。
func (s *DeveloperService) BuildDiagnosticsPreview() DiagnosticsReport {
	var snap RuntimeSnapshot
	if s.runtime != nil {
		snap = s.runtime.Snapshot()
	} else {
		snap = RuntimeSnapshot{
			ConnState:    ConnDisconnected,
			Ownership:    OwnershipNone,
			Capabilities: defaultUnknownCapabilities(),
		}
	}

	models := make([]DiagnosticsModelInfo, 0, len(snap.Models))
	for _, m := range snap.Models {
		models = append(models, DiagnosticsModelInfo{
			ID:           m.ID,
			Version:      m.Version,
			Provider:     m.Provider,
			Task:         m.Task,
			Verification: m.Verification,
			State:        m.State,
			RefCount:     m.RefCount,
			ErrorCode:    m.ErrorCode,
		})
	}

	var lastErr *ServiceError
	if snap.LastError != nil {
		lastErr = &ServiceError{
			Code:      snap.LastError.Code,
			Message:   sanitizeText(snap.LastError.Message),
			Retryable: snap.LastError.Retryable,
			Detail:    sanitizeText(snap.LastError.Detail),
		}
	}

	caps := snap.Capabilities
	caps.ASR.Reason = sanitizeText(caps.ASR.Reason)
	caps.TTS.Reason = sanitizeText(caps.TTS.Reason)
	caps.Text.Reason = sanitizeText(caps.Text.Reason)
	caps.Embedding.Reason = sanitizeText(caps.Embedding.Reason)
	caps.VAD.Reason = sanitizeText(caps.VAD.Reason)

	return DiagnosticsReport{
		GeneratedAt:       time.Now().UTC(),
		AppVersion:        desktopAppVersion,
		OS:                runtime.GOOS,
		Arch:              runtime.GOARCH,
		ServiceVersion:    snap.Version,
		ConnState:         snap.ConnState,
		Ownership:         snap.Ownership,
		ExternalAccess:    snap.ExternalAccess,
		EndpointSanitized: sanitizeEndpoint(snap.Endpoint),
		Healthy:           snap.Healthy,
		Ready:             snap.Ready,
		Capabilities:      caps,
		Models:            models,
		Resources:         snap.Resources,
		LastError:         lastErr,
		RedactionPolicy:   "已自动脱敏：不包含 API Token、原始音频 PCM、转写/输入正文、剪贴板内容或用户个人目录全路径",
	}
}

// ExportRedactedDiagnostics 将脱敏后的诊断报告导出为指定路径的 JSON 文件（权限 0600），绝不自动上传。
func (s *DeveloperService) ExportRedactedDiagnostics(outPath string) (string, error) {
	target := strings.TrimSpace(outPath)
	if target == "" {
		return "", &ServiceError{Code: "INVALID_ARGUMENT", Message: "请指定诊断文件导出路径"}
	}
	absPath, err := filepath.Abs(target)
	if err != nil {
		return "", &ServiceError{Code: "INVALID_ARGUMENT", Message: "无效的导出路径"}
	}

	report := s.BuildDiagnosticsPreview()
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return "", &ServiceError{Code: "INTERNAL", Message: "序列化诊断报告失败"}
	}
	data = append(data, '\n')

	dir := filepath.Dir(absPath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", &ServiceError{Code: "INTERNAL", Message: "创建导出目录失败", Detail: sanitizeText(err.Error())}
	}
	if err := writeFileAtomic(absPath, data, 0600); err != nil {
		return "", &ServiceError{Code: "INTERNAL", Message: "写入诊断文件失败", Detail: sanitizeText(err.Error())}
	}
	return absPath, nil
}

func (s *DeveloperService) readCurrentTokens() (TokenPair, string, Ownership, error) {
	s.runtime.mu.RLock()
	client := s.runtime.client
	tokenFile := s.runtime.tokenFile
	ownership := s.runtime.snapshot.Ownership
	s.runtime.mu.RUnlock()

	if tokenFile != "" {
		if pair, err := LoadCredentialsFile(tokenFile); err == nil {
			return pair, tokenFile, ownership, nil
		}
	}
	if client != nil && validToken(client.tokens.Inference) && validToken(client.tokens.Admin) {
		return client.tokens, tokenFile, ownership, nil
	}
	return TokenPair{}, tokenFile, ownership, errors.New("credentials unavailable")
}

func isValidEmbeddingProfile(p string) bool {
	switch p {
	case EmbeddingProfileRawV1, EmbeddingProfileRetrievalQueryV1, EmbeddingProfileRetrievalDocumentV1:
		return true
	default:
		return false
	}
}

func validateVectorFiniteAndNonZero(vec []float64) (float64, error) {
	var normSq float64
	for _, v := range vec {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, &ServiceError{
				Code:    "INVALID_VECTOR",
				Message: "服务端返回了非有限浮点数向量（NaN/Inf）",
			}
		}
		normSq += v * v
	}
	if normSq == 0 || math.IsInf(normSq, 0) {
		return 0, &ServiceError{
			Code:    "INVALID_VECTOR",
			Message: "服务端返回了零向量或溢出向量",
		}
	}
	return math.Sqrt(normSq), nil
}

func maskToken(tok string) string {
	trimmed := strings.TrimSpace(tok)
	if trimmed == "" {
		return ""
	}
	if len(trimmed) <= 6 {
		return "vk_••••••••"
	}
	return "vk_••••••••" + trimmed[len(trimmed)-4:]
}

func generateTokenPair() (TokenPair, error) {
	var infBytes, admBytes [32]byte
	if _, err := io.ReadFull(rand.Reader, infBytes[:]); err != nil {
		return TokenPair{}, err
	}
	if _, err := io.ReadFull(rand.Reader, admBytes[:]); err != nil {
		return TokenPair{}, err
	}
	if bytes.Equal(infBytes[:], admBytes[:]) {
		return TokenPair{}, errors.New("generated identical tokens")
	}
	return TokenPair{
		Inference: base64.RawURLEncoding.EncodeToString(infBytes[:]),
		Admin:     base64.RawURLEncoding.EncodeToString(admBytes[:]),
	}, nil
}

func writeCredentialsFileAtomic(path string, pair TokenPair) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	data, err := json.Marshal(pair)
	if err != nil {
		return err
	}
	return writeFileAtomic(path, data, 0600)
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".voxkite-tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func sanitizeEndpoint(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

func sanitizeText(input string) string {
	if input == "" {
		return ""
	}
	out := bearerPattern.ReplaceAllString(input, "${1}[REDACTED]")
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		out = strings.ReplaceAll(out, home, "~")
	}
	if cfg, err := os.UserConfigDir(); err == nil && cfg != "" {
		out = strings.ReplaceAll(out, cfg, "<CONFIG_DIR>")
	}
	return out
}
