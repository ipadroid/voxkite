package middleware

import (
	"bufio"
	"log/slog"
	"net"
	"net/http"
	"time"
)

// Logger writes one line per request.
//
// The line holds the identifier, the method, the path, the status, the
// duration and the size of the response. It never holds the Authorization
// header, a cookie, the query string, the body, a ticket or the raw
// subprotocol of a WebSocket upgrade, and the path never holds a local path
// that carries the name of the user.
//
// A failed request also holds the fixed error code of the contract. The
// error text is never written.
type Logger struct {
	// slog receives the lines.
	slog *slog.Logger
	// redactor removes the credentials and the private local paths.
	redactor *Redactor
}

// NewLogger returns a logger that writes to lg.
//
// A nil logger selects the default one of the standard library and a nil
// redactor selects the redactor of the current user.
func NewLogger(lg *slog.Logger, redactor *Redactor) *Logger {
	if lg == nil {
		lg = slog.Default()
	}
	if redactor == nil {
		redactor = NewRedactor("", nil)
	}
	return &Logger{slog: lg, redactor: redactor}
}

// RequestLogger returns the middleware that logs the requests.
//
// It is the shorthand of NewLogger(logger, redactor).Middleware.
func RequestLogger(lg *slog.Logger, redactor *Redactor) Middleware {
	return NewLogger(lg, redactor).Middleware
}

// Middleware returns the middleware that logs the requests.
func (l *Logger) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		recorder := &responseRecorder{ResponseWriter: w}
		next.ServeHTTP(recorder, r)
		l.log(r, recorder, time.Since(start))
	})
}

// log writes the line of the request.
func (l *Logger) log(r *http.Request, recorder *responseRecorder, elapsed time.Duration) {
	status := recorder.status
	if status == 0 {
		status = http.StatusOK
	}
	attrs := []any{
		"request_id", l.redactor.Redact(RequestIDFromContext(r.Context())),
		"method", r.Method,
		"path", l.redactor.Redact(r.URL.Path),
		"status", status,
		"duration_ms", elapsed.Milliseconds(),
		"bytes", recorder.bytes,
	}
	switch {
	case status >= http.StatusInternalServerError:
		attrs = append(attrs, "code", codeForStatus(status))
		l.slog.Error("http request", attrs...)
	case status >= http.StatusBadRequest:
		attrs = append(attrs, "code", codeForStatus(status))
		l.slog.Warn("http request", attrs...)
	default:
		l.slog.Info("http request", attrs...)
	}
}

// responseRecorder counts the bytes of a response and keeps the optional
// interfaces of the writer of the server.
type responseRecorder struct {
	// ResponseWriter is the writer of the server.
	http.ResponseWriter
	// status is the status of the response. It is zero when the handler
	// wrote nothing.
	status int
	// bytes is the number of bytes of the response.
	bytes int
}

// WriteHeader writes the status of the response.
func (w *responseRecorder) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
		w.ResponseWriter.WriteHeader(code)
	}
}

// Write writes the body of the response.
func (w *responseRecorder) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	n, err := w.ResponseWriter.Write(p)
	w.bytes += n
	return n, err
}

// Flush sends the buffered data of the response, when the writer of the
// server supports it.
func (w *responseRecorder) Flush() {
	_ = w.FlushError()
}

// FlushError commits the response and reports the underlying flush error.
func (w *responseRecorder) FlushError() error {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	return http.NewResponseController(w.ResponseWriter).Flush()
}

// Hijack hands the connection over to the caller, when the writer of the
// server supports it.
func (w *responseRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hijacker, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, ErrHijackUnsupported
	}
	return hijacker.Hijack()
}

// Unwrap returns the writer of the server, so that the response controller
// of net/http reaches the optional interfaces of it.
func (w *responseRecorder) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}
