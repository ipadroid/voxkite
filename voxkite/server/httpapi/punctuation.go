package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/ipadroid/voxkite/pkg/rewrite"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/middleware"
)

// Punctuator 对已确认文本执行本地标点推理，仅在原文字基础上安全补入标点。
type Punctuator interface {
	Punctuate(ctx context.Context, req speech.PunctuationRequest) (speech.PunctuationResponse, error)
}

// PunctuateOptions 配置 POST /v1/text/punctuate 的鉴权与推理入口。
type PunctuateOptions struct {
	Auth       middleware.Authenticator
	Punctuator Punctuator
}

// PunctuateHandler 提供 POST /v1/text/punctuate 端点。
func PunctuateHandler(opts PunctuateOptions) http.Handler {
	inner := middleware.RequireScopes(opts.Auth, middleware.ScopeInference)(middleware.LimitBody(64 * 1024)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || media != "application/json" {
			writeError(w, r, http.StatusUnsupportedMediaType, speech.CodeUnsupported, "unsupported content type")
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			writeError(w, r, http.StatusBadRequest, speech.CodeInvalidArgument, "invalid request")
			return
		}
		if !utf8.Valid(body) {
			writeError(w, r, http.StatusBadRequest, speech.CodeInvalidArgument, "invalid request")
			return
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(body, &fields); err != nil || fields == nil {
			writeError(w, r, http.StatusBadRequest, speech.CodeInvalidArgument, "invalid request")
			return
		}
		readString := func(key string, required bool) (string, bool, bool) {
			raw, exists := fields[key]
			if !exists {
				return "", false, !required
			}
			var value string
			if string(raw) == "null" || json.Unmarshal(raw, &value) != nil {
				return "", true, false
			}
			return value, true, true
		}
		text, _, valid := readString("text", true)
		if !valid {
			writeError(w, r, http.StatusBadRequest, speech.CodeInvalidArgument, "invalid request")
			return
		}
		purpose, _, valid := readString("purpose", false)
		if !valid {
			writeError(w, r, http.StatusBadRequest, speech.CodeInvalidArgument, "invalid request")
			return
		}
		switch speech.Purpose(purpose) {
		case "":
			purpose = string(speech.PurposeGeneral)
		case speech.PurposeGeneral:
		case speech.PurposeAssessment:
			writeError(w, r, http.StatusUnprocessableEntity, speech.CodeAssessmentPolicy, "assessment policy prohibits punctuation")
			return
		default:
			writeError(w, r, http.StatusBadRequest, speech.CodeInvalidArgument, "invalid request")
			return
		}
		if !utf8.ValidString(text) || strings.ContainsRune(text, '\x00') || strings.TrimSpace(text) == "" || utf8.RuneCountInString(text) > speech.MaxPunctuationRunes {
			writeError(w, r, http.StatusBadRequest, speech.CodeInvalidArgument, "invalid request")
			return
		}
		if opts.Punctuator == nil {
			writeError(w, r, http.StatusServiceUnavailable, speech.CodeUnavailable, "service unavailable")
			return
		}
		req := speech.PunctuationRequest{
			Text:    text,
			Purpose: speech.Purpose(purpose),
		}
		resp, err := opts.Punctuator.Punctuate(r.Context(), req)
		if err != nil {
			code := speech.CodeOf(err)
			writeError(w, r, statusForCode(code), code, messageForCode(code))
			return
		}
		safeText, ok := rewrite.ProjectPunctuation(req.Text, resp.Text)
		if !ok {
			writeError(w, r, http.StatusInternalServerError, speech.CodeInternal, "internal error")
			return
		}
		payload, err := json.Marshal(speech.PunctuationResponse{Text: safeText})
		if err != nil {
			writeError(w, r, http.StatusInternalServerError, speech.CodeInternal, "internal error")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if _, err = w.Write(payload); err != nil {
			return
		}
	})))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/text/punctuate" {
			writeError(w, r, http.StatusNotFound, speech.CodeModelNotFound, "no such endpoint")
			return
		}
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			writeError(w, r, http.StatusMethodNotAllowed, speech.CodeInvalidArgument, "method not allowed")
			return
		}
		inner.ServeHTTP(w, r)
	})
}
