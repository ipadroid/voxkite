package llamacpp

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// ChatDefaultTimeout 是单次通用 LLM 推理的默认超时上限（含冷启动等待）。
const ChatDefaultTimeout = 120 * time.Second

// ChatMessage 表示通用对话消息中的一条记录。
type ChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// ChatRequest 表示通用纯 LLM 推理请求参数。
type ChatRequest struct {
	Model       string
	Messages    []ChatMessage
	Temperature *float64
	TopP        *float64
	MaxTokens   int
	Stop        []string
	Stream      bool
}

// ChatUsage 记录单次推理的 token 用量统计。
type ChatUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// ChatResponse 表示通用纯 LLM 推理的结构化结果。
type ChatResponse struct {
	ID           string
	Model        string
	Created      int64
	Content      string
	FinishReason string
	Usage        ChatUsage
}

// ChatStreamDelta 表示流式推理过程中的单个增量片段。
type ChatStreamDelta struct {
	ID           string
	Model        string
	Created      int64
	Role         string
	Content      string
	FinishReason string
	Usage        *ChatUsage
}

// ChatOptions 配置通用 LLM 执行服务。
type ChatOptions struct {
	// RuntimeDir 为包含 llama-server 可执行文件的目录。
	RuntimeDir string
	// Threads 为托管服务使用的 CPU 线程数。
	Threads int
	// CtxSize 为托管服务的上下文窗口大小。
	CtxSize int
	// IdleUnload 为空闲自动卸载超时，与常驻模式配置联动。
	IdleUnload time.Duration
	// Timeout 限制单次请求总时长（含排队与冷启动），非正值使用 ChatDefaultTimeout。
	Timeout time.Duration
	// ResolveModel 根据 modelID 解析本地已校验 GGUF 路径，禁止接受任意路径或自动下载。
	ResolveModel func(ctx context.Context, modelID string) (string, error)
	// Schedule 可选调度器封装，为 nil 时直接执行。
	Schedule func(context.Context, func(context.Context) error) error
	// WorkerPath 可选 Darwin 独立属主路径。
	WorkerPath string
}

// ChatService 基于 internal/llmruntime.Supervisor 托管本机 llama-server，
// 提供并发安全、按需懒加载与模型切换能力的通用 LLM 推理服务。
type ChatService struct {
	opts    ChatOptions
	timeout time.Duration
	client  *http.Client
	sem     chan struct{}

	mu        sync.Mutex
	current   string
	server    Server
	loadedAt  time.Time
	lastUsed  time.Time
	refCount  int
	closed    bool
	retireErr error
	newServer func(Options) (Server, error)
}

// NewChatService 创建通用 LLM 推理服务实例，不会立即启动子进程。
func NewChatService(opts ChatOptions) (*ChatService, error) {
	if opts.ResolveModel == nil {
		return nil, speech.NewError(speech.CodeInvalidArgument, "chat service needs a model resolver")
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = ChatDefaultTimeout
	}
	return &ChatService{
		opts:      opts,
		timeout:   timeout,
		client:    &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		sem:       make(chan struct{}, 1),
		newServer: func(o Options) (Server, error) { return newManagedServer(o) },
	}, nil
}

// Complete 执行非流式对话补全并返回完整结构化响应。
func (s *ChatService) Complete(ctx context.Context, req ChatRequest) (ChatResponse, error) {
	req.Stream = false
	return s.run(ctx, req, nil)
}

// Stream 执行流式对话补全，实时回调增量片段并在结束时返回汇总响应。
func (s *ChatService) Stream(ctx context.Context, req ChatRequest, onDelta func(ChatStreamDelta) error) (ChatResponse, error) {
	req.Stream = true
	return s.run(ctx, req, onDelta)
}

// Validate 只验证指定 LLM 模型的原加载准入（解析与本地校验），不会启动服务。
func (s *ChatService) Validate(ctx context.Context, modelID string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	modelID = strings.TrimSpace(modelID)
	if modelID == "" {
		return speech.NewError(speech.CodeInvalidArgument, "chat model is required")
	}
	if err := ctx.Err(); err != nil {
		return wrapContextErr(err)
	}
	if s.isClosedOrRetired() {
		return speech.NewError(speech.CodeUnavailable, "chat service is closed")
	}
	_, err := s.opts.ResolveModel(ctx, modelID)
	return err
}

// Load 验证并加载指定 LLM 模型，确保对应的托管 llama-server 启动就绪。
func (s *ChatService) Load(ctx context.Context, modelID string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	modelID = strings.TrimSpace(modelID)
	if modelID == "" {
		return speech.NewError(speech.CodeInvalidArgument, "chat model is required")
	}
	if err := ctx.Err(); err != nil {
		return wrapContextErr(err)
	}

	reqCtx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()

	select {
	case s.sem <- struct{}{}:
		defer func() { <-s.sem }()
	case <-reqCtx.Done():
		return wrapContextErr(reqCtx.Err())
	}

	if s.isClosedOrRetired() {
		return speech.NewError(speech.CodeUnavailable, "chat service is closed")
	}

	loadFn := func(runCtx context.Context) error {
		server, err := s.ensureServer(runCtx, modelID)
		if err != nil {
			return err
		}
		if _, err := server.Acquire(runCtx); err != nil {
			_ = s.retireServer()
			if runCtx.Err() != nil {
				return wrapContextErr(runCtx.Err())
			}
			return speech.NewError(speech.CodeUnavailable, "llm server is unavailable")
		}
		now := time.Now()
		s.mu.Lock()
		if s.server == server && s.current == modelID {
			if s.loadedAt.IsZero() {
				s.loadedAt = now
			}
			s.lastUsed = now
		}
		s.mu.Unlock()
		if releaseErr := server.Release(); releaseErr != nil {
			return speech.WrapError(speech.CodeUnavailable, releaseErr, "llm server release failed")
		}
		return nil
	}

	if s.opts.Schedule == nil {
		return loadFn(reqCtx)
	}
	return s.opts.Schedule(reqCtx, loadFn)
}

// Unload 卸载当前驻留的 LLM 模型并停止对应的托管 llama-server。
// 若模型当前存在活跃请求则返回 CodeModelNotReady；若未加载则幂等返回 nil。
func (s *ChatService) Unload(ctx context.Context, modelID string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	modelID = strings.TrimSpace(modelID)
	if modelID == "" {
		return speech.NewError(speech.CodeInvalidArgument, "chat model is required")
	}
	if err := ctx.Err(); err != nil {
		return wrapContextErr(err)
	}

	// 非阻塞获取信号量：若正在推理，立即判断是否为目标模型并拒绝卸载，避免长时间阻塞管理接口。
	select {
	case s.sem <- struct{}{}:
		defer func() { <-s.sem }()
	default:
		s.mu.Lock()
		closed := s.closed
		inUse := s.server != nil && s.current == modelID
		s.mu.Unlock()
		if closed {
			return speech.NewError(speech.CodeUnavailable, "chat service is closed")
		}
		if inUse {
			return speech.NewError(speech.CodeModelNotReady, "model %q is in use", modelID)
		}
		return nil
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return speech.NewError(speech.CodeUnavailable, "chat service is closed")
	}
	if s.server == nil || s.current != modelID {
		s.mu.Unlock()
		return nil
	}
	if s.refCount > 0 {
		s.mu.Unlock()
		return speech.NewError(speech.CodeModelNotReady, "model %q is in use", modelID)
	}
	s.mu.Unlock()

	return s.retireServer()
}

// Status 返回指定 LLM 模型当前的驻留状态、引用计数与时间戳。
func (s *ChatService) Status(modelID string) (state string, refCount int, loadedAt, lastUsed time.Time) {
	modelID = strings.TrimSpace(modelID)
	s.mu.Lock()
	defer s.mu.Unlock()
	if modelID == "" || s.closed || s.retireErr != nil || s.server == nil || s.current != modelID {
		return "ABSENT", 0, time.Time{}, time.Time{}
	}
	if live, ok := s.server.(interface {
		residency() (bool, int, time.Time, time.Time)
	}); ok {
		running, _, liveLoadedAt, liveLastUsed := live.residency()
		if !running {
			return "ABSENT", 0, time.Time{}, time.Time{}
		}
		if liveLoadedAt.IsZero() {
			liveLoadedAt = s.loadedAt
		}
		if liveLastUsed.IsZero() {
			liveLastUsed = s.lastUsed
		}
		return "READY", s.refCount, liveLoadedAt, liveLastUsed
	}
	return "READY", s.refCount, s.loadedAt, s.lastUsed
}

// Close 优雅停止当前托管的 llama-server，支持幂等调用。
func (s *ChatService) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	if s.server == nil {
		return s.retireErr
	}
	err := errors.Join(s.retireErr, s.server.Close())
	s.server = nil
	s.current = ""
	s.loadedAt = time.Time{}
	s.lastUsed = time.Time{}
	s.refCount = 0
	return err
}

func (s *ChatService) run(ctx context.Context, req ChatRequest, onDelta func(ChatStreamDelta) error) (ChatResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	modelID := strings.TrimSpace(req.Model)
	if modelID == "" {
		return ChatResponse{}, speech.NewError(speech.CodeInvalidArgument, "chat model is required")
	}
	if len(req.Messages) == 0 {
		return ChatResponse{}, speech.NewError(speech.CodeInvalidArgument, "chat messages must not be empty")
	}
	req.Model = modelID

	if err := ctx.Err(); err != nil {
		return ChatResponse{}, wrapContextErr(err)
	}

	reqCtx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()

	// 使用信号量串行化单机推理与模型切换，避免并发请求互相破坏模型状态。
	select {
	case s.sem <- struct{}{}:
		defer func() { <-s.sem }()
	case <-reqCtx.Done():
		return ChatResponse{}, wrapContextErr(reqCtx.Err())
	}

	if s.isClosedOrRetired() {
		return ChatResponse{}, speech.NewError(speech.CodeUnavailable, "chat service is closed")
	}

	if s.opts.Schedule == nil {
		return s.executeSerialized(reqCtx, req, onDelta)
	}
	var resp ChatResponse
	err := s.opts.Schedule(reqCtx, func(runCtx context.Context) error {
		var runErr error
		resp, runErr = s.executeSerialized(runCtx, req, onDelta)
		return runErr
	})
	return resp, err
}

func (s *ChatService) isClosedOrRetired() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed || s.retireErr != nil
}

func (s *ChatService) executeSerialized(ctx context.Context, req ChatRequest, onDelta func(ChatStreamDelta) error) (ChatResponse, error) {
	server, err := s.ensureServer(ctx, req.Model)
	if err != nil {
		return ChatResponse{}, err
	}
	endpoint, err := server.Acquire(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return ChatResponse{}, wrapContextErr(ctx.Err())
		}
		return ChatResponse{}, speech.NewError(speech.CodeUnavailable, "llm server is unavailable")
	}
	now := time.Now()
	s.mu.Lock()
	if s.server == server && s.current == req.Model {
		if s.loadedAt.IsZero() {
			s.loadedAt = now
		}
		s.lastUsed = now
		s.refCount++
	}
	s.mu.Unlock()

	var resp ChatResponse
	if req.Stream {
		resp, err = s.postStream(ctx, endpoint, req, onDelta)
	} else {
		resp, err = s.postComplete(ctx, endpoint, req)
	}

	releaseErr := server.Release()
	s.mu.Lock()
	if s.refCount > 0 {
		s.refCount--
	}
	if s.server == server && s.current == req.Model {
		s.lastUsed = time.Now()
	}
	s.mu.Unlock()
	if err != nil && ctx.Err() != nil {
		// 请求取消时后台 llama-server 可能仍在解码，主动退役实例防止残留占用。
		err = errors.Join(err, s.retireServer())
	}
	if releaseErr != nil {
		err = errors.Join(err, speech.WrapError(speech.CodeUnavailable, releaseErr, "llm server release failed"))
	}
	return resp, err
}

func (s *ChatService) ensureServer(ctx context.Context, modelID string) (Server, error) {
	s.mu.Lock()
	if s.closed || s.retireErr != nil {
		s.mu.Unlock()
		return nil, speech.NewError(speech.CodeUnavailable, "chat service is closed")
	}
	if modelID == s.current && s.server != nil {
		srv := s.server
		s.mu.Unlock()
		return srv, nil
	}
	s.mu.Unlock()

	// 先解析并校验目标模型，失败时保留当前已加载实例。
	path, err := s.opts.ResolveModel(ctx, modelID)
	if err != nil {
		return nil, err
	}

	if err := s.retireServer(); err != nil {
		return nil, speech.NewError(speech.CodeUnavailable, "previous llm server did not stop")
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.retireErr != nil {
		return nil, speech.NewError(speech.CodeUnavailable, "chat service is closed")
	}
	server, err := s.newServer(Options{
		Mode:       ModeManaged,
		Model:      modelID,
		ModelPath:  path,
		RuntimeDir: s.opts.RuntimeDir,
		Threads:    s.opts.Threads,
		CtxSize:    s.opts.CtxSize,
		IdleUnload: s.opts.IdleUnload,
		WorkerPath: s.opts.WorkerPath,
	})
	if err != nil {
		return nil, speech.NewError(speech.CodeUnavailable, "llm server is unavailable")
	}
	s.server = server
	s.current = modelID
	return server, nil
}

func (s *ChatService) retireServer() error {
	s.mu.Lock()
	srv := s.server
	s.server = nil
	s.current = ""
	s.loadedAt = time.Time{}
	s.lastUsed = time.Time{}
	s.refCount = 0
	s.mu.Unlock()
	if srv == nil {
		return nil
	}
	if err := srv.Close(); err != nil {
		s.mu.Lock()
		s.retireErr = err
		s.mu.Unlock()
		return err
	}
	return nil
}

type llamaStreamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

type llamaChatRequest struct {
	Model         string              `json:"model"`
	Messages      []ChatMessage       `json:"messages"`
	Temperature   *float64            `json:"temperature,omitempty"`
	TopP          *float64            `json:"top_p,omitempty"`
	MaxTokens     int                 `json:"max_tokens,omitempty"`
	Stop          []string            `json:"stop,omitempty"`
	Stream        bool                `json:"stream"`
	StreamOptions *llamaStreamOptions `json:"stream_options,omitempty"`
}

type llamaChatResponse struct {
	ID      string `json:"id"`
	Model   string `json:"model"`
	Created int64  `json:"created"`
	Choices []struct {
		Index   int `json:"index"`
		Message struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage ChatUsage `json:"usage"`
}

type llamaChatChunk struct {
	ID      string `json:"id"`
	Model   string `json:"model"`
	Created int64  `json:"created"`
	Choices []struct {
		Index int `json:"index"`
		Delta struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"delta"`
		FinishReason *string `json:"finish_reason"`
	} `json:"choices"`
	Usage *ChatUsage `json:"usage"`
}

func (s *ChatService) buildHTTPRequest(ctx context.Context, endpoint Endpoint, req ChatRequest) (*http.Request, error) {
	payload := llamaChatRequest{
		Model:       req.Model,
		Messages:    req.Messages,
		Temperature: req.Temperature,
		TopP:        req.TopP,
		MaxTokens:   req.MaxTokens,
		Stop:        req.Stop,
		Stream:      req.Stream,
	}
	if req.Stream {
		payload.StreamOptions = &llamaStreamOptions{IncludeUsage: true}
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, speech.NewError(speech.CodeInternal, "chat request cannot be encoded")
	}
	url := strings.TrimRight(endpoint.BaseURL, "/") + "/v1/chat/completions"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, speech.NewError(speech.CodeInternal, "chat request cannot be built")
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if req.Stream {
		httpReq.Header.Set("Accept", "text/event-stream")
	} else {
		httpReq.Header.Set("Accept", "application/json")
	}
	if endpoint.APIKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+endpoint.APIKey)
	}
	return httpReq, nil
}

func (s *ChatService) postComplete(ctx context.Context, endpoint Endpoint, req ChatRequest) (ChatResponse, error) {
	httpReq, err := s.buildHTTPRequest(ctx, endpoint, req)
	if err != nil {
		return ChatResponse{}, err
	}
	resp, err := s.client.Do(httpReq)
	if err != nil {
		if ctx.Err() != nil {
			return ChatResponse{}, wrapContextErr(ctx.Err())
		}
		return ChatResponse{}, speech.NewError(speech.CodeUnavailable, "llm server cannot be reached")
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBytes+1))
	if err != nil {
		if ctx.Err() != nil {
			return ChatResponse{}, wrapContextErr(ctx.Err())
		}
		return ChatResponse{}, speech.NewError(speech.CodeUnavailable, "llm response cannot be read")
	}
	if len(raw) > MaxResponseBytes {
		return ChatResponse{}, speech.NewError(speech.CodeUnavailable, "llm response is too large")
	}
	if resp.StatusCode != http.StatusOK {
		return ChatResponse{}, speech.NewError(speech.CodeUnavailable, "llm server answered with an error status")
	}
	var payload llamaChatResponse
	if err := json.Unmarshal(raw, &payload); err != nil || len(payload.Choices) == 0 {
		return ChatResponse{}, speech.NewError(speech.CodeUnavailable, "llm response is not valid")
	}
	id := payload.ID
	if id == "" {
		id = newChatID("chatcmpl-")
	}
	model := payload.Model
	if model == "" {
		model = req.Model
	}
	created := payload.Created
	if created == 0 {
		created = time.Now().Unix()
	}
	finishReason := payload.Choices[0].FinishReason
	if finishReason == "" {
		finishReason = "stop"
	}
	return ChatResponse{
		ID:           id,
		Model:        model,
		Created:      created,
		Content:      payload.Choices[0].Message.Content,
		FinishReason: finishReason,
		Usage:        payload.Usage,
	}, nil
}

func (s *ChatService) postStream(ctx context.Context, endpoint Endpoint, req ChatRequest, onDelta func(ChatStreamDelta) error) (ChatResponse, error) {
	httpReq, err := s.buildHTTPRequest(ctx, endpoint, req)
	if err != nil {
		return ChatResponse{}, err
	}
	resp, err := s.client.Do(httpReq)
	if err != nil {
		if ctx.Err() != nil {
			return ChatResponse{}, wrapContextErr(ctx.Err())
		}
		return ChatResponse{}, speech.NewError(speech.CodeUnavailable, "llm server cannot be reached")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return ChatResponse{}, speech.NewError(speech.CodeUnavailable, "llm server answered with an error status")
	}

	out := ChatResponse{
		ID:      newChatID("chatcmpl-"),
		Model:   req.Model,
		Created: time.Now().Unix(),
	}
	var content strings.Builder
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), MaxResponseBytes)

	for scanner.Scan() {
		line := strings.TrimRight(scanner.Text(), "\r")
		if line == "" || strings.HasPrefix(line, ":") {
			continue
		}
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" {
			continue
		}
		if data == "[DONE]" {
			break
		}
		var chunk llamaChatChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			return ChatResponse{}, speech.NewError(speech.CodeUnavailable, "llm stream chunk is not valid")
		}
		if chunk.ID != "" {
			out.ID = chunk.ID
		}
		if chunk.Model != "" {
			out.Model = chunk.Model
		}
		if chunk.Created != 0 {
			out.Created = chunk.Created
		}
		if chunk.Usage != nil {
			out.Usage = *chunk.Usage
		}
		delta := ChatStreamDelta{
			ID:      out.ID,
			Model:   out.Model,
			Created: out.Created,
			Usage:   chunk.Usage,
		}
		if len(chunk.Choices) > 0 {
			c := chunk.Choices[0]
			delta.Role = c.Delta.Role
			delta.Content = c.Delta.Content
			if c.Delta.Content != "" {
				content.WriteString(c.Delta.Content)
			}
			if c.FinishReason != nil && *c.FinishReason != "" {
				delta.FinishReason = *c.FinishReason
				out.FinishReason = *c.FinishReason
			}
		}
		if onDelta != nil {
			if err := onDelta(delta); err != nil {
				return ChatResponse{}, err
			}
		}
	}
	if err := scanner.Err(); err != nil {
		if ctx.Err() != nil {
			return ChatResponse{}, wrapContextErr(ctx.Err())
		}
		return ChatResponse{}, speech.NewError(speech.CodeUnavailable, "llm stream read failed")
	}
	out.Content = content.String()
	if out.FinishReason == "" {
		out.FinishReason = "stop"
	}
	return out, nil
}

func wrapContextErr(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return speech.WrapError(speech.CodeDeadlineExceeded, err, "chat request timed out")
	}
	return speech.WrapError(speech.CodeCanceled, err, "chat request was canceled")
}

func newChatID(prefix string) string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return prefix + hex.EncodeToString(b[:])
}
