package httpapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/middleware"
)

// OpenAI 兼容通用 LLM 路由常量。
const (
	ChatCompletionsPath       = "/v1/chat/completions"
	openAIChatCompletionsPath = "/openai/v1/chat/completions"
	ResponsesPath             = "/v1/responses"
	openAIResponsesPath       = "/openai/v1/responses"

	llmMaxRequestBytes = 512 << 10
)

// LLMChatMessage 表示通用对话请求中的单条消息。
type LLMChatMessage struct {
	Role    string
	Content string
}

// LLMChatRequest 表示从 HTTP 协议层解析出的通用 LLM 推理请求。
type LLMChatRequest struct {
	Model       string
	Messages    []LLMChatMessage
	Temperature *float64
	TopP        *float64
	MaxTokens   int
	Stop        []string
	Stream      bool
}

// LLMUsage 记录单次推理的 token 用量。
type LLMUsage struct {
	PromptTokens     int
	CompletionTokens int
	TotalTokens      int
}

// LLMChatResponse 表示非流式或流式汇总后的推理结果。
type LLMChatResponse struct {
	ID           string
	Model        string
	Created      int64
	Content      string
	FinishReason string
	Usage        LLMUsage
}

// LLMStreamDelta 表示流式推理的单个增量片段。
type LLMStreamDelta struct {
	ID           string
	Model        string
	Created      int64
	Role         string
	Content      string
	FinishReason string
	Usage        *LLMUsage
}

// LLMChatRuntime 是 HTTP API 层与底层推理运行时之间的解耦接口。
type LLMChatRuntime interface {
	Complete(ctx context.Context, req LLMChatRequest) (LLMChatResponse, error)
	Stream(ctx context.Context, req LLMChatRequest, onDelta func(LLMStreamDelta) error) (LLMChatResponse, error)
}

func llmOpenAIHandler(llm LLMChatRuntime) http.Handler {
	return middleware.LimitBody(llmMaxRequestBytes)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			writeError(w, r, http.StatusMethodNotAllowed, speech.CodeInvalidArgument, "method not allowed")
			return
		}
		if !isJSONContentType(r.Header.Get("Content-Type")) {
			writeError(w, r, http.StatusUnsupportedMediaType, speech.CodeUnsupported, "unsupported content type")
			return
		}
		body, err := io.ReadAll(r.Body)
		_ = r.Body.Close()
		if err != nil || !utf8.Valid(body) {
			writeError(w, r, http.StatusBadRequest, speech.CodeInvalidArgument, messageForCode(speech.CodeInvalidArgument))
			return
		}

		switch r.URL.Path {
		case ChatCompletionsPath, openAIChatCompletionsPath:
			req, ok := parseChatCompletionsRequest(body)
			if !ok {
				writeError(w, r, http.StatusBadRequest, speech.CodeInvalidArgument, messageForCode(speech.CodeInvalidArgument))
				return
			}
			if llm == nil {
				writeError(w, r, http.StatusServiceUnavailable, speech.CodeUnavailable, messageForCode(speech.CodeUnavailable))
				return
			}
			if req.Stream {
				serveChatCompletionsStream(w, r, llm, req)
			} else {
				serveChatCompletions(w, r, llm, req)
			}
		case ResponsesPath, openAIResponsesPath:
			req, ok := parseResponsesRequest(body)
			if !ok {
				writeError(w, r, http.StatusBadRequest, speech.CodeInvalidArgument, messageForCode(speech.CodeInvalidArgument))
				return
			}
			if llm == nil {
				writeError(w, r, http.StatusServiceUnavailable, speech.CodeUnavailable, messageForCode(speech.CodeUnavailable))
				return
			}
			if req.Stream {
				serveResponsesStream(w, r, llm, req)
			} else {
				serveResponses(w, r, llm, req)
			}
		default:
			writeError(w, r, http.StatusNotFound, speech.CodeModelNotFound, "no such endpoint")
		}
	}))
}

func decodeSingleJSON(body []byte, dst any) bool {
	dec := json.NewDecoder(bytes.NewReader(body))
	if err := dec.Decode(dst); err != nil {
		return false
	}
	var trailing any
	return dec.Decode(&trailing) == io.EOF
}

func parseChatCompletionsRequest(body []byte) (LLMChatRequest, bool) {
	var raw struct {
		Model               string          `json:"model"`
		Messages            json.RawMessage `json:"messages"`
		Temperature         *float64        `json:"temperature"`
		TopP                *float64        `json:"top_p"`
		MaxTokens           *int            `json:"max_tokens"`
		MaxCompletionTokens *int            `json:"max_completion_tokens"`
		Stop                json.RawMessage `json:"stop"`
		Stream              bool            `json:"stream"`
	}
	if !decodeSingleJSON(body, &raw) {
		return LLMChatRequest{}, false
	}
	modelID := strings.TrimSpace(raw.Model)
	if modelID == "" || strings.ContainsRune(modelID, 0) {
		return LLMChatRequest{}, false
	}
	msgs, ok := parseMessageArray(raw.Messages, false)
	if !ok || len(msgs) == 0 {
		return LLMChatRequest{}, false
	}
	if !validSamplingParams(raw.Temperature, raw.TopP) {
		return LLMChatRequest{}, false
	}
	maxTokens := 0
	if raw.MaxTokens != nil {
		if *raw.MaxTokens <= 0 {
			return LLMChatRequest{}, false
		}
		maxTokens = *raw.MaxTokens
	}
	if raw.MaxCompletionTokens != nil {
		if *raw.MaxCompletionTokens <= 0 {
			return LLMChatRequest{}, false
		}
		maxTokens = *raw.MaxCompletionTokens
	}
	stop, ok := parseStop(raw.Stop)
	if !ok {
		return LLMChatRequest{}, false
	}
	return LLMChatRequest{
		Model:       modelID,
		Messages:    msgs,
		Temperature: raw.Temperature,
		TopP:        raw.TopP,
		MaxTokens:   maxTokens,
		Stop:        stop,
		Stream:      raw.Stream,
	}, true
}

func parseResponsesRequest(body []byte) (LLMChatRequest, bool) {
	var raw struct {
		Model           string          `json:"model"`
		Input           json.RawMessage `json:"input"`
		Instructions    string          `json:"instructions"`
		Temperature     *float64        `json:"temperature"`
		TopP            *float64        `json:"top_p"`
		MaxOutputTokens *int            `json:"max_output_tokens"`
		Stream          bool            `json:"stream"`
	}
	if !decodeSingleJSON(body, &raw) {
		return LLMChatRequest{}, false
	}
	modelID := strings.TrimSpace(raw.Model)
	if modelID == "" || strings.ContainsRune(modelID, 0) {
		return LLMChatRequest{}, false
	}
	if len(bytes.TrimSpace(raw.Input)) == 0 || string(bytes.TrimSpace(raw.Input)) == "null" {
		return LLMChatRequest{}, false
	}
	var msgs []LLMChatMessage
	if instr := strings.TrimSpace(raw.Instructions); instr != "" {
		msgs = append(msgs, LLMChatMessage{Role: "system", Content: instr})
	}
	var textInput string
	if err := json.Unmarshal(raw.Input, &textInput); err == nil {
		if textInput == "" {
			return LLMChatRequest{}, false
		}
		msgs = append(msgs, LLMChatMessage{Role: "user", Content: textInput})
	} else {
		parsed, ok := parseMessageArray(raw.Input, true)
		if !ok || len(parsed) == 0 {
			return LLMChatRequest{}, false
		}
		msgs = append(msgs, parsed...)
	}
	if !validSamplingParams(raw.Temperature, raw.TopP) {
		return LLMChatRequest{}, false
	}
	maxTokens := 0
	if raw.MaxOutputTokens != nil {
		if *raw.MaxOutputTokens <= 0 {
			return LLMChatRequest{}, false
		}
		maxTokens = *raw.MaxOutputTokens
	}
	return LLMChatRequest{
		Model:       modelID,
		Messages:    msgs,
		Temperature: raw.Temperature,
		TopP:        raw.TopP,
		MaxTokens:   maxTokens,
		Stream:      raw.Stream,
	}, true
}

func parseMessageArray(raw json.RawMessage, allowInputText bool) ([]LLMChatMessage, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil, false
	}
	var items []struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	}
	if err := json.Unmarshal(trimmed, &items); err != nil || len(items) == 0 {
		return nil, false
	}
	out := make([]LLMChatMessage, 0, len(items))
	for _, item := range items {
		switch item.Role {
		case "system", "developer", "user", "assistant":
		default:
			return nil, false
		}
		content, ok := parseMessageContent(item.Content, allowInputText)
		if !ok {
			return nil, false
		}
		out = append(out, LLMChatMessage{Role: item.Role, Content: content})
	}
	return out, true
}

func parseMessageContent(raw json.RawMessage, allowInputText bool) (string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return "", false
	}
	var text string
	if err := json.Unmarshal(trimmed, &text); err == nil {
		return text, true
	}
	var parts []struct {
		Type string  `json:"type"`
		Text *string `json:"text"`
	}
	if err := json.Unmarshal(trimmed, &parts); err != nil || len(parts) == 0 {
		return "", false
	}
	var b strings.Builder
	for _, part := range parts {
		if part.Text == nil {
			return "", false
		}
		if part.Type != "text" && (!allowInputText || part.Type != "input_text") {
			return "", false
		}
		b.WriteString(*part.Text)
	}
	return b.String(), true
}

func validSamplingParams(temp, topP *float64) bool {
	if temp != nil {
		if math.IsNaN(*temp) || math.IsInf(*temp, 0) || *temp < 0 || *temp > 2 {
			return false
		}
	}
	if topP != nil {
		if math.IsNaN(*topP) || math.IsInf(*topP, 0) || *topP <= 0 || *topP > 1 {
			return false
		}
	}
	return true
}

func parseStop(raw json.RawMessage) ([]string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, true
	}
	if string(trimmed) == "null" {
		return nil, false
	}
	var single string
	if err := json.Unmarshal(trimmed, &single); err == nil {
		return []string{single}, true
	}
	var list []string
	if err := json.Unmarshal(trimmed, &list); err == nil {
		return list, true
	}
	return nil, false
}

func serveChatCompletions(w http.ResponseWriter, r *http.Request, llm LLMChatRuntime, req LLMChatRequest) {
	resp, err := llm.Complete(r.Context(), req)
	if err != nil {
		writeLLMError(w, r, err)
		return
	}
	payload := openAIChatCompletionPayload(resp, req.Model)
	writeLLMJSON(w, r, payload)
}

func serveChatCompletionsStream(w http.ResponseWriter, r *http.Request, llm LLMChatRuntime, req LLMChatRequest) {
	rc := http.NewResponseController(w)
	started := false
	ensureStarted := func() {
		if started {
			return
		}
		started = true
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.WriteHeader(http.StatusOK)
	}

	id := newOpenAIID("chatcmpl-")
	created := time.Now().Unix()
	sentFinish := false

	resp, err := llm.Stream(r.Context(), req, func(delta LLMStreamDelta) error {
		ensureStarted()
		if delta.ID != "" {
			id = delta.ID
		}
		if delta.Created != 0 {
			created = delta.Created
		}
		modelName := delta.Model
		if modelName == "" {
			modelName = req.Model
		}
		var finishPtr *string
		if delta.FinishReason != "" {
			f := delta.FinishReason
			finishPtr = &f
			sentFinish = true
		}
		chunk := map[string]any{
			"id":      id,
			"object":  "chat.completion.chunk",
			"created": created,
			"model":   modelName,
			"choices": []map[string]any{
				{
					"index":         0,
					"delta":         chatDeltaMap(delta.Role, delta.Content),
					"finish_reason": finishPtr,
				},
			},
		}
		if err := writeSSEData(w, rc, "", chunk); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		if !started {
			writeLLMError(w, r, err)
		}
		return
	}
	ensureStarted()
	if resp.ID != "" {
		id = resp.ID
	}
	if resp.Created != 0 {
		created = resp.Created
	}
	modelName := resp.Model
	if modelName == "" {
		modelName = req.Model
	}
	if !sentFinish {
		finish := resp.FinishReason
		if finish == "" {
			finish = "stop"
		}
		finalChunk := map[string]any{
			"id":      id,
			"object":  "chat.completion.chunk",
			"created": created,
			"model":   modelName,
			"choices": []map[string]any{
				{
					"index":         0,
					"delta":         map[string]any{},
					"finish_reason": finish,
				},
			},
			"usage": map[string]any{
				"prompt_tokens":     resp.Usage.PromptTokens,
				"completion_tokens": resp.Usage.CompletionTokens,
				"total_tokens":      resp.Usage.TotalTokens,
			},
		}
		_ = writeSSEData(w, rc, "", finalChunk)
	}
	_, _ = io.WriteString(w, "data: [DONE]\n\n")
	_ = rc.Flush()
}

func chatDeltaMap(role, content string) map[string]any {
	m := map[string]any{}
	if role != "" {
		m["role"] = role
	}
	if content != "" {
		m["content"] = content
	}
	return m
}

func openAIChatCompletionPayload(resp LLMChatResponse, fallbackModel string) map[string]any {
	id := resp.ID
	if id == "" {
		id = newOpenAIID("chatcmpl-")
	}
	modelName := resp.Model
	if modelName == "" {
		modelName = fallbackModel
	}
	created := resp.Created
	if created == 0 {
		created = time.Now().Unix()
	}
	finish := resp.FinishReason
	if finish == "" {
		finish = "stop"
	}
	return map[string]any{
		"id":      id,
		"object":  "chat.completion",
		"created": created,
		"model":   modelName,
		"choices": []map[string]any{
			{
				"index": 0,
				"message": map[string]any{
					"role":    "assistant",
					"content": resp.Content,
				},
				"finish_reason": finish,
			},
		},
		"usage": map[string]any{
			"prompt_tokens":     resp.Usage.PromptTokens,
			"completion_tokens": resp.Usage.CompletionTokens,
			"total_tokens":      resp.Usage.TotalTokens,
		},
	}
}

func serveResponses(w http.ResponseWriter, r *http.Request, llm LLMChatRuntime, req LLMChatRequest) {
	resp, err := llm.Complete(r.Context(), req)
	if err != nil {
		writeLLMError(w, r, err)
		return
	}
	respID := newOpenAIID("resp_")
	msgID := newOpenAIID("msg_")
	payload := openAIResponsePayload(respID, msgID, resp, req.Model)
	writeLLMJSON(w, r, payload)
}

func serveResponsesStream(w http.ResponseWriter, r *http.Request, llm LLMChatRuntime, req LLMChatRequest) {
	rc := http.NewResponseController(w)
	respID := newOpenAIID("resp_")
	msgID := newOpenAIID("msg_")
	created := time.Now().Unix()
	started := false
	ensureCreated := func(modelName string) error {
		if started {
			return nil
		}
		started = true
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.WriteHeader(http.StatusOK)
		return writeSSEData(w, rc, "response.created", map[string]any{
			"type": "response.created",
			"response": map[string]any{
				"id":         respID,
				"object":     "response",
				"created_at": created,
				"status":     "in_progress",
				"model":      modelName,
				"output":     []any{},
			},
		})
	}

	resp, err := llm.Stream(r.Context(), req, func(delta LLMStreamDelta) error {
		modelName := delta.Model
		if modelName == "" {
			modelName = req.Model
		}
		if delta.Created != 0 {
			created = delta.Created
		}
		if err := ensureCreated(modelName); err != nil {
			return err
		}
		if delta.Content == "" {
			return nil
		}
		return writeSSEData(w, rc, "response.output_text.delta", map[string]any{
			"type":          "response.output_text.delta",
			"item_id":       msgID,
			"output_index":  0,
			"content_index": 0,
			"delta":         delta.Content,
		})
	})
	if err != nil {
		if !started {
			writeLLMError(w, r, err)
		}
		return
	}
	modelName := resp.Model
	if modelName == "" {
		modelName = req.Model
	}
	if resp.Created != 0 {
		created = resp.Created
	}
	if err := ensureCreated(modelName); err != nil {
		return
	}
	_ = writeSSEData(w, rc, "response.output_text.done", map[string]any{
		"type":          "response.output_text.done",
		"item_id":       msgID,
		"output_index":  0,
		"content_index": 0,
		"text":          resp.Content,
	})
	completedResp := openAIResponsePayload(respID, msgID, resp, req.Model)
	completedResp["created_at"] = created
	_ = writeSSEData(w, rc, "response.completed", map[string]any{
		"type":     "response.completed",
		"response": completedResp,
	})
}

func openAIResponsePayload(respID, msgID string, resp LLMChatResponse, fallbackModel string) map[string]any {
	modelName := resp.Model
	if modelName == "" {
		modelName = fallbackModel
	}
	created := resp.Created
	if created == 0 {
		created = time.Now().Unix()
	}
	return map[string]any{
		"id":         respID,
		"object":     "response",
		"created_at": created,
		"status":     "completed",
		"model":      modelName,
		"output": []map[string]any{
			{
				"id":     msgID,
				"type":   "message",
				"status": "completed",
				"role":   "assistant",
				"content": []map[string]any{
					{
						"type":        "output_text",
						"text":        resp.Content,
						"annotations": []any{},
					},
				},
			},
		},
		"output_text": resp.Content,
		"usage": map[string]any{
			"input_tokens":  resp.Usage.PromptTokens,
			"output_tokens": resp.Usage.CompletionTokens,
			"total_tokens":  resp.Usage.TotalTokens,
		},
	}
}

func writeSSEData(w http.ResponseWriter, rc *http.ResponseController, event string, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if event != "" {
		if _, err := fmt.Fprintf(w, "event: %s\n", event); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(w, "data: %s\n\n", raw); err != nil {
		return err
	}
	return rc.Flush()
}

func writeLLMJSON(w http.ResponseWriter, r *http.Request, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, speech.CodeInternal, "internal server error")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

func writeLLMError(w http.ResponseWriter, r *http.Request, err error) {
	code := speech.CodeOf(err)
	if !code.Valid() {
		code = speech.CodeInternal
	}
	writeError(w, r, statusForCode(code), code, messageForCode(code))
}

func newOpenAIID(prefix string) string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return prefix + hex.EncodeToString(b[:])
}
