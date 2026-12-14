package main

import (
	"context"
	"log/slog"

	"github.com/ipadroid/voxkite/internal/workerhost"
)

// redactHandler redacts the strings of the records of a logger.
//
// The native libraries of a worker write the absolute path of their model
// files into the standard error of the process, and those paths carry the name
// of the user. Every string of a record is therefore redacted before it
// reaches the sink: the home directory of the user becomes a placeholder and
// the name of the user becomes a placeholder wherever it is an element of a
// path. See ADR 0001-Q.
type redactHandler struct {
	// inner receives the redacted records.
	inner slog.Handler
	// redactor removes the private local paths from the records.
	redactor *workerhost.Redactor
}

// Enabled reports whether the inner handler accepts the level.
func (h *redactHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.inner.Enabled(ctx, level)
}

// Handle redacts the record and hands it to the inner handler.
func (h *redactHandler) Handle(ctx context.Context, record slog.Record) error {
	out := slog.NewRecord(record.Time, record.Level, h.redactor.Redact(record.Message), record.PC)
	record.Attrs(func(attr slog.Attr) bool {
		out.AddAttrs(h.redactAttr(attr))
		return true
	})
	return h.inner.Handle(ctx, out)
}

// WithAttrs redacts the attributes and returns a handler that holds them.
func (h *redactHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	redacted := make([]slog.Attr, 0, len(attrs))
	for _, attr := range attrs {
		redacted = append(redacted, h.redactAttr(attr))
	}
	return &redactHandler{inner: h.inner.WithAttrs(redacted), redactor: h.redactor}
}

// WithGroup returns a handler that groups the records that follow.
func (h *redactHandler) WithGroup(name string) slog.Handler {
	return &redactHandler{inner: h.inner.WithGroup(name), redactor: h.redactor}
}

// redactAttr redacts the strings of an attribute.
//
// A group is redacted attribute by attribute. The other kinds hold no path,
// so they are kept as they are.
func (h *redactHandler) redactAttr(attr slog.Attr) slog.Attr {
	switch attr.Value.Kind() {
	case slog.KindString:
		return slog.String(attr.Key, h.redactor.Redact(attr.Value.String()))
	case slog.KindGroup:
		group := attr.Value.Group()
		redacted := make([]any, 0, len(group))
		for _, member := range group {
			redacted = append(redacted, h.redactAttr(member))
		}
		return slog.Group(attr.Key, redacted...)
	default:
		return attr
	}
}
