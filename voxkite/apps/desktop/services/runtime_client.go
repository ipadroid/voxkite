package services

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// TokenPair 保存 Voxkite Daemon 所需的双 Scope 令牌。
type TokenPair struct {
	Inference string `json:"inference"`
	Admin     string `json:"admin"`
}

// LoadCredentialsFile 安全读取 0600 权限的 credentials.json，提取 inference 与 admin 令牌。
func LoadCredentialsFile(path string) (TokenPair, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return TokenPair{}, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return TokenPair{}, fmt.Errorf("credentials file %s has unsafe permissions", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return TokenPair{}, err
	}
	defer f.Close()

	after, err := f.Stat()
	if err != nil || !after.Mode().IsRegular() || after.Mode().Perm()&0077 != 0 || !os.SameFile(info, after) {
		return TokenPair{}, fmt.Errorf("credentials file %s changed during read", path)
	}

	data, err := io.ReadAll(io.LimitReader(f, 8192))
	if err != nil {
		return TokenPair{}, err
	}
	var pair TokenPair
	if err := json.Unmarshal(data, &pair); err != nil {
		return TokenPair{}, fmt.Errorf("invalid credentials json: %w", err)
	}
	if !validToken(pair.Inference) || !validToken(pair.Admin) {
		return TokenPair{}, errors.New("credentials missing valid inference or admin token")
	}
	return pair, nil
}

func validToken(t string) bool {
	if t == "" {
		return false
	}
	return !strings.ContainsFunc(t, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	})
}

// RuntimeClient 封装与本地 Voxkite Daemon 的 HTTP 通信，严格区分 Inference 与 Admin Scope。
type RuntimeClient struct {
	cleanupModel string
	baseURL      *url.URL
	http         *http.Client
	tokens       TokenPair
}

// NewRuntimeClient 创建一个仅允许访问 loopback 的 RuntimeClient。
func NewRuntimeClient(endpoint string, tokens TokenPair) (*RuntimeClient, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u == nil || u.Hostname() == "" || u.User != nil {
		return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: "无效的服务地址"}
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: "不支持的协议"}
	}
	ip := net.ParseIP(u.Hostname())
	if !strings.EqualFold(u.Hostname(), "localhost") && (ip == nil || !ip.IsLoopback()) {
		return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: "仅允许连接本机 loopback 地址"}
	}
	hc := &http.Client{
		Timeout: 5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return &RuntimeClient{
		baseURL: u,
		http:    hc,
		tokens:  tokens,
	}, nil
}

// Endpoint 返回规范化后的服务端点。
func (c *RuntimeClient) Endpoint() string {
	return c.baseURL.String()
}

// ProbeHealth 调用无鉴权的 /healthz 探针。
func (c *RuntimeClient) ProbeHealth(ctx context.Context) error {
	return c.probe(ctx, "/healthz")
}

// ProbeReady 调用无鉴权的 /readyz 探针。
func (c *RuntimeClient) ProbeReady(ctx context.Context) error {
	return c.probe(ctx, "/readyz")
}

func (c *RuntimeClient) probe(ctx context.Context, path string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL.JoinPath(path).String(), nil)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return &ServiceError{Code: "UNAVAILABLE", Message: "无法连接本地 AI 服务", Retryable: true, Detail: err.Error()}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return &ServiceError{Code: "UNAVAILABLE", Message: fmt.Sprintf("服务探针 %s 返回 %d", path, resp.StatusCode), Retryable: true}
	}
	return nil
}

type apiModelSummary struct {
	ID           string   `json:"id"`
	Version      string   `json:"version"`
	Provider     string   `json:"provider"`
	Task         string   `json:"task"`
	Verification string   `json:"verification"`
	Capabilities []string `json:"capabilities"`
}

// ListModels 使用 Inference Token 调用 GET /v1/models。
func (c *RuntimeClient) ListModels(ctx context.Context) ([]ModelResidencyInfo, error) {
	var body struct {
		Models []apiModelSummary `json:"models"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "/v1/models", c.tokens.Inference, &body); err != nil {
		return nil, err
	}
	out := make([]ModelResidencyInfo, 0, len(body.Models))
	for _, m := range body.Models {
		out = append(out, ModelResidencyInfo{
			ID:           m.ID,
			Version:      m.Version,
			Provider:     m.Provider,
			Task:         m.Task,
			Verification: m.Verification,
			Capabilities: m.Capabilities,
			State:        "unknown",
		})
	}
	return out, nil
}

type apiModelResidency struct {
	ID        string     `json:"id"`
	State     string     `json:"state"`
	RefCount  int        `json:"ref_count"`
	LoadedAt  *time.Time `json:"loaded_at,omitempty"`
	LastUsed  *time.Time `json:"last_used,omitempty"`
	ErrorCode string     `json:"error_code,omitempty"`
	Retryable *bool      `json:"retryable,omitempty"`
}

// ModelStatus 使用 Admin Token 调用 GET /v1/models/{id}/status。
func (c *RuntimeClient) ModelStatus(ctx context.Context, id string) (apiModelResidency, error) {
	var out apiModelResidency
	if err := c.doJSON(ctx, http.MethodGet, "/v1/models/"+url.PathEscape(id)+"/status", c.tokens.Admin, &out); err != nil {
		return apiModelResidency{}, err
	}
	return out, nil
}

// A quiet realtime session can retain a model without holding any audio buffers.
// Require an explicit zero reference count before an ordinary managed shutdown.
func (c *RuntimeClient) checkASRIdle(ctx context.Context) error {
	models, err := c.ListModels(ctx)
	if err != nil {
		return err
	}
	for _, m := range models {
		// The catalogue includes optional LLMs whose status endpoint is
		// unavailable without llama.cpp. Only ASR owns realtime sessions.
		if m.Task != "asr" && m.Task != "asr_online" {
			continue
		}
		var status struct {
			ID       string `json:"id"`
			State    string `json:"state"`
			RefCount *int   `json:"ref_count"`
		}
		if err := c.doJSON(ctx, http.MethodGet, "/v1/models/"+url.PathEscape(m.ID)+"/status", c.tokens.Admin, &status); err != nil {
			return err
		}
		if status.ID != m.ID || m.ID == "" || status.RefCount == nil || *status.RefCount < 0 || status.State == "" {
			return &ServiceError{Code: "UNAVAILABLE", Message: "无法确认模型占用，已拒绝停止", Retryable: true}
		}
		if *status.RefCount > 0 || isBusyState(status.State) {
			return &ServiceError{Code: "BUSY", Message: "模型正在使用或切换，请稍后再停止", Retryable: true}
		}
	}
	return nil
}

// LoadModel 使用 Admin Token 调用 POST /v1/models/{id}/load。
func (c *RuntimeClient) LoadModel(ctx context.Context, id string) (string, error) {
	var out struct {
		OperationID string `json:"operation_id"`
	}
	if err := c.doJSON(ctx, http.MethodPost, "/v1/models/"+url.PathEscape(id)+"/load", c.tokens.Admin, &out); err != nil {
		return "", err
	}
	return out.OperationID, nil
}

// UnloadModel 使用 Admin Token 调用 POST /v1/models/{id}/unload。
func (c *RuntimeClient) UnloadModel(ctx context.Context, id string) (string, error) {
	var out struct {
		OperationID string `json:"operation_id"`
	}
	if err := c.doJSON(ctx, http.MethodPost, "/v1/models/"+url.PathEscape(id)+"/unload", c.tokens.Admin, &out); err != nil {
		return "", err
	}
	return out.OperationID, nil
}

// apiAudioBudget 是 Core /v1/system/resources 的真实 snake_case 预算结构（私有 HTTP 结构，勿与前端 DTO 混用）。
type apiAudioBudget struct {
	TotalBytes    int64            `json:"total_bytes"`
	UsedBytes     int64            `json:"used_bytes"`
	FreeBytes     int64            `json:"free_bytes"`
	ByCategory    map[string]int64 `json:"by_category"`
	UncappedBytes int64            `json:"uncapped_bytes"`
	GlobalBytes   int64            `json:"global_bytes"`
	ActiveLeases  *int64           `json:"active_leases"`
	Rejected      int64            `json:"rejected"`
}

type apiResourceResponse struct {
	AudioBudget *apiAudioBudget `json:"audio_budget"`
	Metrics     []struct {
		Name   string            `json:"name"`
		Type   string            `json:"type"`
		Labels map[string]string `json:"labels"`
		Value  *float64          `json:"value,omitempty"`
		Count  *uint64           `json:"count,omitempty"`
	} `json:"metrics"`
}

// SystemResources 使用 Admin Token 调用 GET /v1/system/resources。
func (c *RuntimeClient) SystemResources(ctx context.Context) (ResourceSnapshot, error) {
	var raw apiResourceResponse
	if err := c.doJSON(ctx, http.MethodGet, "/v1/system/resources", c.tokens.Admin, &raw); err != nil {
		return ResourceSnapshot{}, err
	}
	if raw.AudioBudget == nil || raw.AudioBudget.ActiveLeases == nil {
		return ResourceSnapshot{}, &ServiceError{
			Code:      "UNAVAILABLE",
			Message:   "本地 AI 服务未返回完整的音频租约信息，已拒绝将其视为零占用",
			Retryable: true,
		}
	}
	budget := raw.AudioBudget
	if budget.TotalBytes < 0 || budget.UsedBytes < 0 || budget.FreeBytes < 0 || budget.UncappedBytes < 0 || budget.GlobalBytes < 0 || *budget.ActiveLeases < 0 || budget.Rejected < 0 {
		return ResourceSnapshot{}, &ServiceError{
			Code:      "INTERNAL",
			Message:   "本地 AI 服务返回的音频预算无效",
			Retryable: true,
		}
	}
	for _, v := range budget.ByCategory {
		if v < 0 {
			return ResourceSnapshot{}, &ServiceError{
				Code:      "INTERNAL",
				Message:   "本地 AI 服务返回的音频预算无效",
				Retryable: true,
			}
		}
	}
	res := ResourceSnapshot{
		AudioBudget: AudioBudgetInfo{
			TotalBytes:    budget.TotalBytes,
			UsedBytes:     budget.UsedBytes,
			FreeBytes:     budget.FreeBytes,
			ByCategory:    budget.ByCategory,
			UncappedBytes: budget.UncappedBytes,
			GlobalBytes:   budget.GlobalBytes,
			ActiveLeases:  *budget.ActiveLeases,
			Rejected:      budget.Rejected,
		},
		ActiveTasks:     *budget.ActiveLeases,
		PerformanceMode: "balanced",
		CollectedAt:     time.Now(),
	}
	// 从真实指标中提取可观测的活动任务或内存指标；采集不到的保持 nil（未知）。
	for _, m := range raw.Metrics {
		if m.Value == nil {
			continue
		}
		switch m.Name {
		case "voxkite_active_sessions", "voxkite_inflight_requests":
			if int64(*m.Value) > res.ActiveTasks {
				res.ActiveTasks = int64(*m.Value)
			}
		case "process_resident_memory_bytes":
			v := int64(*m.Value)
			if v >= 0 {
				res.MemoryBytes = &v
			}
		case "voxkite_cpu_percent":
			v := *m.Value
			if v >= 0 {
				res.CPUPercent = &v
			}
		}
	}
	return res, nil
}

// Punctuate 使用 Inference Token 调用 POST /v1/text/punctuate 为已确认字幕段补充标点。
func (c *RuntimeClient) Punctuate(ctx context.Context, req speech.PunctuationRequest) (speech.PunctuationResponse, error) {
	if req.Purpose == speech.PurposeAssessment {
		return speech.PunctuationResponse{}, &ServiceError{Code: "INVALID_ARGUMENT", Message: "评测模式禁止使用字幕标点"}
	}
	if strings.TrimSpace(req.Text) == "" {
		return speech.PunctuationResponse{}, &ServiceError{Code: "INVALID_ARGUMENT", Message: "标点文本不能为空"}
	}
	if req.Purpose == "" {
		req.Purpose = speech.PurposeGeneral
	}
	var resp speech.PunctuationResponse
	if err := c.doJSONWithBody(ctx, http.MethodPost, "/v1/text/punctuate", c.tokens.Inference, req, &resp); err != nil {
		return speech.PunctuationResponse{}, err
	}
	return resp, nil
}

func (c *RuntimeClient) doJSON(ctx context.Context, method, path, token string, dst any) error {
	return c.doJSONWithBody(ctx, method, path, token, nil, dst)
}

func (c *RuntimeClient) doJSONWithBody(ctx context.Context, method, path, token string, reqBody, dst any) error {
	if !validToken(token) {
		return &ServiceError{Code: "UNAUTHENTICATED", Message: "缺少有效的访问令牌"}
	}
	var bodyReader io.Reader
	if reqBody != nil {
		encoded, err := json.Marshal(reqBody)
		if err != nil {
			return &ServiceError{Code: "INTERNAL", Message: "序列化请求失败", Detail: err.Error()}
		}
		bodyReader = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL.JoinPath(path).String(), bodyReader)
	if err != nil {
		return &ServiceError{Code: "INTERNAL", Message: "构造请求失败", Detail: err.Error()}
	}
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := c.http.Do(req)
	if err != nil {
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

func decodeAPIError(status int, body []byte) *ServiceError {
	var parsed struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.Unmarshal(body, &parsed)
	code := parsed.Error.Code
	if code == "" {
		switch status {
		case http.StatusUnauthorized:
			code = "UNAUTHENTICATED"
		case http.StatusForbidden:
			code = "FORBIDDEN"
		case http.StatusNotFound:
			code = "NOT_FOUND"
		case http.StatusConflict:
			code = "BUSY"
		case http.StatusServiceUnavailable:
			code = "UNAVAILABLE"
		default:
			code = "INTERNAL"
		}
	}
	msg := parsed.Error.Message
	if msg == "" {
		msg = fmt.Sprintf("服务返回状态码 %d", status)
	}
	return &ServiceError{
		Code:      code,
		Message:   msg,
		Retryable: status == http.StatusServiceUnavailable || status == http.StatusTooManyRequests,
	}
}
