package middleware

import (
	"bufio"
	"errors"
	"io"
	"net"
	"net/http"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// LimitBody returns the middleware that refuses the requests whose body is
// larger than the limit.
//
// A request that declares a length above the limit is refused before the
// body is read. A request that does not declare a length, a chunked upload
// for example, is read through a bounded reader: the read fails as soon as
// the limit is passed and the response becomes 413.
//
// The middleware never buffers the body: it holds at most the limit and one
// byte more, and it never reads the body of the request itself.
//
// The limit of the contract is 32MiB (server.max_upload_bytes). A limit of
// zero or less means that no limit is applied.
func LimitBody(limit int64) Middleware {
	return func(next http.Handler) http.Handler {
		if limit <= 0 {
			return next
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.ContentLength > limit {
				WriteError(w, r, http.StatusRequestEntityTooLarge, speech.CodeResourceExhausted, "request body too large")
				return
			}
			if r.Body == nil {
				next.ServeHTTP(w, r)
				return
			}
			body := &limitedBody{body: http.MaxBytesReader(serverWriter(w), r.Body, limit)}
			r.Body = body
			next.ServeHTTP(&limitWriter{ResponseWriter: w, request: r, body: body}, r)
		})
	}
}

// limitedBody is the body of a request that is read through a bounded
// reader. It records that the limit was passed.
type limitedBody struct {
	// body is the bounded reader.
	body io.ReadCloser
	// overflow reports that the limit was passed.
	overflow bool
}

// Read reads from the bounded reader and records an overflow.
func (b *limitedBody) Read(p []byte) (int, error) {
	n, err := b.body.Read(p)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			b.overflow = true
		}
	}
	return n, err
}

// Close closes the body of the request.
func (b *limitedBody) Close() error {
	return b.body.Close()
}

// limitWriter is the writer of a request that has a bounded body.
//
// It replaces the answer of the handler with 413 when the handler read more
// than the limit and did not commit a response yet.
type limitWriter struct {
	// ResponseWriter is the writer of the server.
	http.ResponseWriter
	// request is the request that is served.
	request *http.Request
	// body is the bounded body of the request.
	body *limitedBody
	// replaced reports that the middleware already wrote its overflow response.
	replaced bool
	// wrote reports that a status was written.
	wrote bool
}

// WriteHeader writes the status of the response.
//
// A request whose body passed the limit is answered with 413 when the
// handler did not commit a response yet.
func (w *limitWriter) WriteHeader(code int) {
	if w.wrote {
		return
	}
	w.wrote = true
	if w.body != nil && w.body.overflow {
		w.replaced = true
		WriteError(w.ResponseWriter, w.request, http.StatusRequestEntityTooLarge, speech.CodeResourceExhausted, "request body too large")
		return
	}
	w.ResponseWriter.WriteHeader(code)
}

// Write writes the body of the response.
//
// The payload of a request that passed the limit is dropped: the error body
// of the 413 is already written.
func (w *limitWriter) Write(p []byte) (int, error) {
	if !w.wrote {
		w.WriteHeader(http.StatusOK)
	}
	if w.replaced {
		return len(p), nil
	}
	return w.ResponseWriter.Write(p)
}

// Flush sends the buffered data of the response, when the writer of the
// server supports it.
func (w *limitWriter) Flush() {
	_ = w.FlushError()
}

// FlushError commits the response and reports the underlying flush error.
func (w *limitWriter) FlushError() error {
	if !w.wrote {
		w.WriteHeader(http.StatusOK)
	}
	return http.NewResponseController(w.ResponseWriter).Flush()
}

// Hijack hands the connection over to the caller, when the writer of the
// server supports it.
func (w *limitWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hijacker, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, ErrHijackUnsupported
	}
	return hijacker.Hijack()
}

// Unwrap returns the writer of the server, so that the response controller
// of net/http reaches the optional interfaces of it.
func (w *limitWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}
