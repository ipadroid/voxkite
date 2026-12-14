// Package speech defines the public Voxkite SDK contract: the Runtime and
// Session interfaces, shared DTOs, typed errors and the audio budget contract.
//
// This package is pure Go. It must never import a native (CGO) package, a
// transport implementation or a server package.
package speech

import (
	"context"
	"errors"
	"fmt"
)

// Code is a stable, machine-readable error code. Values are part of the public
// wire contract and must not be renamed without an ADR.
type Code string

// Error codes. The set is closed: new codes require an ADR.
const (
	CodeInvalidArgument   Code = "INVALID_ARGUMENT"
	CodeUnsupported       Code = "UNSUPPORTED"
	CodeModelNotFound     Code = "MODEL_NOT_FOUND"
	CodeModelNotReady     Code = "MODEL_NOT_READY"
	CodeResourceExhausted Code = "RESOURCE_EXHAUSTED"
	CodeBackpressure      Code = "BACKPRESSURE"
	CodeDeadlineExceeded  Code = "DEADLINE_EXCEEDED"
	CodeCanceled          Code = "CANCELED"
	CodeWorkerLost        Code = "WORKER_LOST"
	CodeInternal          Code = "INTERNAL"
	CodeUnauthenticated   Code = "UNAUTHENTICATED"
	CodeForbidden         Code = "FORBIDDEN"
	CodeSlowConsumer      Code = "SLOW_CONSUMER"
	CodeUnavailable       Code = "UNAVAILABLE"
	CodeAssessmentPolicy  Code = "ASSESSMENT_POLICY"
)

// AllCodes lists every defined code in declaration order.
var AllCodes = []Code{
	CodeInvalidArgument,
	CodeUnsupported,
	CodeModelNotFound,
	CodeModelNotReady,
	CodeResourceExhausted,
	CodeBackpressure,
	CodeDeadlineExceeded,
	CodeCanceled,
	CodeWorkerLost,
	CodeInternal,
	CodeUnauthenticated,
	CodeForbidden,
	CodeSlowConsumer,
	CodeUnavailable,
	CodeAssessmentPolicy,
}

// Retryable reports whether a caller may retry a request that failed with c
// without changing its parameters.
func (c Code) Retryable() bool {
	switch c {
	case CodeResourceExhausted, CodeBackpressure, CodeDeadlineExceeded,
		CodeWorkerLost, CodeUnavailable, CodeSlowConsumer:
		return true
	default:
		return false
	}
}

// Valid reports whether c is a defined code.
func (c Code) Valid() bool {
	for _, k := range AllCodes {
		if k == c {
			return true
		}
	}
	return false
}

// Error is the typed error returned by every Voxkite API. Cause is kept for
// logs and errors.Is/As; it must never carry audio, transcript text, tokens
// or private local paths in Message.
type Error struct {
	Code      Code
	Message   string
	Retryable bool
	RequestID string
	Cause     error
}

// Error implements error.
func (e *Error) Error() string {
	if e == nil {
		return "<nil>"
	}
	if e.Cause != nil {
		return fmt.Sprintf("%s: %s: %v", e.Code, e.Message, e.Cause)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

// Unwrap returns the wrapped cause, if any.
func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// Is reports whether target is an *Error carrying the same Code. This makes
// errors.Is(err, ErrUnsupported) true for any UNSUPPORTED error, regardless
// of message or cause.
func (e *Error) Is(target error) bool {
	if e == nil {
		return false
	}
	var t *Error
	if errors.As(target, &t) {
		return t.Code == e.Code
	}
	return false
}

// NewError builds an *Error whose Retryable flag is derived from code.
// The message is formatted with fmt.Sprintf semantics.
func NewError(code Code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...), Retryable: code.Retryable()}
}

// WrapError builds an *Error that wraps cause. A nil cause is allowed.
func WrapError(code Code, cause error, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...), Retryable: code.Retryable(), Cause: cause}
}

// WithRequestID returns a copy of err with RequestID set. If err is not an
// *Error it is wrapped as INTERNAL. A nil err yields nil.
func WithRequestID(err error, id string) error {
	if err == nil {
		return nil
	}
	var e *Error
	if !errors.As(err, &e) {
		return &Error{Code: CodeInternal, Message: err.Error(), RequestID: id, Cause: err}
	}
	c := *e
	c.RequestID = id
	return &c
}

// CodeOf maps any error to a Code. It returns "" for a nil error. Errors that
// are not *Error and do not wrap a context error map to INTERNAL.
func CodeOf(err error) Code {
	if err == nil {
		return ""
	}
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	switch {
	case errors.Is(err, context.Canceled):
		return CodeCanceled
	case errors.Is(err, context.DeadlineExceeded):
		return CodeDeadlineExceeded
	default:
		return CodeInternal
	}
}

// Retryable reports whether err is retryable. Unknown errors are not.
func Retryable(err error) bool {
	var e *Error
	if errors.As(err, &e) {
		return e.Retryable
	}
	return false
}

// Sentinel errors for errors.Is comparisons. Each compares equal to any
// *Error with the same Code.
var (
	ErrInvalidArgument   = NewError(CodeInvalidArgument, "invalid argument")
	ErrUnsupported       = NewError(CodeUnsupported, "unsupported capability")
	ErrModelNotFound     = NewError(CodeModelNotFound, "model not found")
	ErrModelNotReady     = NewError(CodeModelNotReady, "model not ready")
	ErrResourceExhausted = NewError(CodeResourceExhausted, "resource exhausted")
	ErrBackpressure      = NewError(CodeBackpressure, "backpressure")
	ErrDeadlineExceeded  = NewError(CodeDeadlineExceeded, "deadline exceeded")
	ErrCanceled          = NewError(CodeCanceled, "canceled")
	ErrWorkerLost        = NewError(CodeWorkerLost, "worker lost")
	ErrInternal          = NewError(CodeInternal, "internal error")
	ErrUnauthenticated   = NewError(CodeUnauthenticated, "unauthenticated")
	ErrForbidden         = NewError(CodeForbidden, "forbidden")
	ErrSlowConsumer      = NewError(CodeSlowConsumer, "slow consumer")
	ErrUnavailable       = NewError(CodeUnavailable, "unavailable")
	ErrAssessmentPolicy  = NewError(CodeAssessmentPolicy, "assessment sessions must use mode=raw")
)

// ErrAudioAdmissionUnknown identifies an interrupted remote Feed whose
// progress could not be determined. The session is closed and the audio must
// never be replayed automatically. Match this error with errors.Is.
var ErrAudioAdmissionUnknown = errors.New("audio admission outcome unknown")
