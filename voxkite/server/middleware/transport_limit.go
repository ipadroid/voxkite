package middleware

import (
	"bufio"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// LimitUploadTime limits the total time spent receiving a request body. It
// clears its deadline at EOF or after closing an unread body, so processing
// after the upload and subsequent requests on the connection are not limited.
// A nonpositive duration or an absent body passes through unchanged. The
// middleware is intended for non-upgrade routes.
func LimitUploadTime(max time.Duration) Middleware {
	return func(next http.Handler) http.Handler {
		if max <= 0 {
			return next
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Body == nil || r.Body == http.NoBody {
				next.ServeHTTP(w, r)
				return
			}
			deadline := time.Now().Add(max)
			if d, ok := r.Context().Deadline(); ok && d.Before(deadline) {
				deadline = d
			}
			controller := http.NewResponseController(w)
			if err := controller.SetReadDeadline(deadline); err != nil {
				WriteError(w, r, http.StatusInternalServerError, speech.CodeInternal, "internal error")
				return
			}
			body := &uploadDeadlineBody{ReadCloser: r.Body, controller: controller}
			r.Body = body
			defer body.Close()
			writer := &uploadDeadlineWriter{ResponseWriter: w, request: r, body: body}
			next.ServeHTTP(writer, r)
			if body.expired && !writer.wrote {
				writer.WriteHeader(http.StatusRequestTimeout)
			}
		})
	}
}

type uploadDeadlineBody struct {
	io.ReadCloser
	controller *http.ResponseController
	clearOnce  sync.Once
	closeOnce  sync.Once
	closeErr   error
	expired    bool
}

func (b *uploadDeadlineBody) clear() {
	// There is no response-independent way to report a cleanup failure after
	// the handler has committed its response. Preserve the body's read result.
	b.clearOnce.Do(func() { _ = b.controller.SetReadDeadline(time.Time{}) })
}

func (b *uploadDeadlineBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if errors.Is(err, os.ErrDeadlineExceeded) {
		b.expired = true
	}
	if err == io.EOF {
		b.clear()
	}
	return n, err
}

func (b *uploadDeadlineBody) Close() error {
	b.closeOnce.Do(func() {
		// net/http can drain unread bytes in Close. Keep the deadline set
		// until this drain has finished.
		b.closeErr = b.ReadCloser.Close()
		b.clear()
	})
	return b.closeErr
}

// uploadDeadlineWriter replaces an uncommitted response after a socket read
// deadline, while preserving responses already committed by the handler.
type uploadDeadlineWriter struct {
	http.ResponseWriter
	request  *http.Request
	body     *uploadDeadlineBody
	wrote    bool
	replaced bool
}

func (w *uploadDeadlineWriter) WriteHeader(code int) {
	if w.wrote {
		return
	}
	if code >= 100 && code < 200 && code != http.StatusSwitchingProtocols {
		w.ResponseWriter.WriteHeader(code)
		return
	}
	w.wrote = true
	limited, overflow := w.request.Body.(*limitedBody)
	if w.body.expired && !(overflow && limited.overflow) {
		w.replaced = true
		header := w.ResponseWriter.Header()
		header.Del("Content-Length")
		header.Del("Content-Encoding")
		header.Del("Content-Disposition")
		WriteError(w.ResponseWriter, w.request, http.StatusRequestTimeout, speech.CodeDeadlineExceeded, "upload deadline exceeded")
		return
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *uploadDeadlineWriter) Write(p []byte) (int, error) {
	if !w.wrote {
		w.WriteHeader(http.StatusOK)
	}
	if w.replaced {
		return len(p), nil
	}
	return w.ResponseWriter.Write(p)
}

func (w *uploadDeadlineWriter) Flush() {
	_ = w.FlushError()
}

// FlushError commits the response and reports the underlying flush error.
func (w *uploadDeadlineWriter) FlushError() error {
	if !w.wrote {
		w.WriteHeader(http.StatusOK)
	}
	return http.NewResponseController(w.ResponseWriter).Flush()
}

func (w *uploadDeadlineWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, ErrHijackUnsupported
	}
	conn, rw, err := h.Hijack()
	if err == nil {
		w.wrote = true
	}
	return conn, rw, err
}

func (w *uploadDeadlineWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
