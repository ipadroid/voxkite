package middleware

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// ErrHijackUnsupported is returned when the writer of the server does not
// support the hijacking of the connection.
var ErrHijackUnsupported = errors.New("middleware: the response writer does not support hijacking")

// Middleware is the shape of a net/http middleware: it wraps a handler and
// returns the handler that replaces it.
type Middleware func(http.Handler) http.Handler

// Chain applies the middlewares around h.
//
// The first middleware of the list is the outermost one: it sees the request
// first and the response last. A nil middleware is skipped.
func Chain(h http.Handler, mws ...Middleware) http.Handler {
	for i := len(mws) - 1; i >= 0; i-- {
		if mws[i] == nil {
			continue
		}
		h = mws[i](h)
	}
	return h
}

// errorEnvelope is the wire form of a failed request.
type errorEnvelope struct {
	Error speech.ErrorBody `json:"error"`
}

type openAIErrorKey struct{}

// OpenAIErrorFormat selects the compatibility error schema before other middleware runs.
func OpenAIErrorFormat(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/openai/v1" || strings.HasPrefix(r.URL.Path, "/openai/v1/") {
			r = r.WithContext(context.WithValue(r.Context(), openAIErrorKey{}, true))
		}
		next.ServeHTTP(w, r)
	})
}

type openAIErrorBody struct {
	Message string  `json:"message"`
	Type    string  `json:"type"`
	Param   *string `json:"param"`
	Code    string  `json:"code"`
}

func openAIError(status int, code speech.Code, message string) openAIErrorBody {
	result := openAIErrorBody{Message: message, Type: "invalid_request_error"}
	switch status {
	case http.StatusUnauthorized:
		result.Type, result.Code = "authentication_error", "invalid_api_key"
	case http.StatusForbidden:
		result.Type, result.Code = "permission_error", "permission_denied"
	case http.StatusNotFound:
		result.Code = "model_not_found"
	case http.StatusConflict:
		result.Code = "model_not_ready"
	case http.StatusRequestEntityTooLarge:
		result.Code = "request_too_large"
	case http.StatusTooManyRequests:
		result.Type, result.Code = "rate_limit_error", "rate_limit_exceeded"
	case http.StatusRequestTimeout, http.StatusGatewayTimeout:
		result.Type, result.Code = "server_error", "timeout"
	case http.StatusServiceUnavailable:
		result.Type, result.Code = "server_error", "service_unavailable"
	default:
		switch {
		case status >= 500:
			result.Type, result.Code = "server_error", "internal_error"
		case code == speech.CodeUnsupported:
			result.Code = "unsupported_parameter"
		default:
			result.Code = "invalid_parameter"
		}
	}
	return result
}

// WriteError writes the error body of a failed request.
//
// The native body carries the request ID (ADR 0001-C). Both formats return
// the ID in a header. The message is fixed text and never echoes request data.
func WriteError(w http.ResponseWriter, r *http.Request, status int, code speech.Code, message string) {
	body := speech.ErrorBody{
		Code:      code,
		Message:   message,
		Retryable: code.Retryable(),
		RequestID: requestIDFor(w, r),
	}
	var envelope any = errorEnvelope{Error: body}
	if r.Context().Value(openAIErrorKey{}) == true {
		envelope = struct {
			Error openAIErrorBody `json:"error"`
		}{openAIError(status, code, message)}
	}
	payload, err := json.Marshal(envelope)
	if err != nil {
		// The envelope holds strings and booleans only: the marshal cannot
		// fail. The branch keeps the function free of a panic.
		payload = []byte(`{"error":{"code":"INTERNAL","message":"internal error","retryable":false}}`)
		status = http.StatusInternalServerError
	}
	header := w.Header()
	header.Set("Content-Type", "application/json")
	header.Set("X-Content-Type-Options", "nosniff")
	header.Del("Content-Length")
	w.WriteHeader(status)
	// The write error cannot be reported: the answer is committed and the
	// client is gone. It is a secondary error.
	_, _ = w.Write(payload)
}

// unwrapper is implemented by the writers of this package that wrap the
// writer of the server.
type unwrapper interface {
	// Unwrap returns the wrapped writer.
	Unwrap() http.ResponseWriter
}

// serverWriter returns the writer of the server behind the wrappers of this
// package.
//
// The bounded reader of the body signals to the server that the request is
// too large, so that the server closes the connection instead of draining
// the rest of the body. Only the writer of the server holds that signal.
func serverWriter(w http.ResponseWriter) http.ResponseWriter {
	for {
		inner, ok := w.(unwrapper)
		if !ok {
			return w
		}
		next := inner.Unwrap()
		if next == nil {
			return w
		}
		w = next
	}
}

// statusForCode maps a fixed error code to the HTTP status of the contract.
func statusForCode(code speech.Code) int {
	switch code {
	case speech.CodeInvalidArgument:
		return http.StatusBadRequest
	case speech.CodeUnauthenticated:
		return http.StatusUnauthorized
	case speech.CodeForbidden:
		return http.StatusForbidden
	case speech.CodeModelNotFound:
		return http.StatusNotFound
	case speech.CodeModelNotReady:
		return http.StatusConflict
	case speech.CodeUnsupported:
		return http.StatusUnprocessableEntity
	case speech.CodeAssessmentPolicy:
		return http.StatusUnprocessableEntity
	case speech.CodeResourceExhausted:
		return http.StatusTooManyRequests
	case speech.CodeBackpressure:
		return http.StatusTooManyRequests
	case speech.CodeDeadlineExceeded:
		return http.StatusGatewayTimeout
	case speech.CodeWorkerLost:
		return http.StatusServiceUnavailable
	case speech.CodeUnavailable:
		return http.StatusServiceUnavailable
	default:
		return http.StatusInternalServerError
	}
}

// codeForStatus maps the HTTP status of a response to the fixed error code
// of the contract. It is used by the request log, which records the code of a
// failed request and never the error text.
func codeForStatus(status int) speech.Code {
	switch status {
	case http.StatusBadRequest:
		return speech.CodeInvalidArgument
	case http.StatusUnauthorized:
		return speech.CodeUnauthenticated
	case http.StatusForbidden:
		return speech.CodeForbidden
	case http.StatusNotFound:
		return speech.CodeModelNotFound
	case http.StatusConflict:
		return speech.CodeModelNotReady
	case http.StatusMethodNotAllowed:
		// The endpoint answers 405 with INVALID_ARGUMENT, so the log holds
		// the code of the body.
		return speech.CodeInvalidArgument
	case http.StatusRequestEntityTooLarge:
		return speech.CodeResourceExhausted
	case http.StatusUnsupportedMediaType:
		return speech.CodeUnsupported
	case http.StatusUnprocessableEntity:
		return speech.CodeInvalidArgument
	case http.StatusTooManyRequests:
		return speech.CodeResourceExhausted
	case http.StatusMisdirectedRequest:
		return speech.CodeInvalidArgument
	case http.StatusGatewayTimeout:
		return speech.CodeDeadlineExceeded
	case http.StatusServiceUnavailable:
		return speech.CodeUnavailable
	default:
		return speech.CodeInternal
	}
}
