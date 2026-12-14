package middleware

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/ipadroid/voxkite/pkg/speech"
)

const (
	// HomePlaceholder replaces the home directory of the user in a log line.
	HomePlaceholder = "$HOME"
	// UserPlaceholder replaces the name of the user in a path of a log line.
	UserPlaceholder = "$USER"
	// SecretPlaceholder replaces a credential in a log line.
	SecretPlaceholder = "[redacted]"
)

var (
	// bearerPattern finds a bearer credential in a text.
	bearerPattern = regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9\-._~+/]+=*`)
	// ticketPattern finds a WebSocket ticket in a text.
	ticketPattern = regexp.MustCompile(`ticket\.[A-Za-z0-9._~-]+`)
)

// Redactor removes the private local paths and the credentials from a text
// before it reaches a log sink.
//
// The home directory of the user becomes a fixed placeholder and the name of
// the user becomes a placeholder wherever it is an element of a path, so that
// no log line holds a path of the local machine that carries the name of the
// user. A registered secret, a bearer credential and a WebSocket ticket never
// reach a log.
//
// A redactor is safe for concurrent use.
type Redactor struct {
	// home is the home directory of the user, cleaned. It is empty when the
	// home directory is unknown.
	home string
	// user is the name of the user, which is the last element of the home
	// directory. It is empty when the home directory is unknown.
	user string
	// secrets are the strings that never reach a log.
	secrets []string
}

// NewRedactor creates a redactor for the given home directory.
//
// An empty home directory selects the home directory of the current user. The
// secrets are the additional strings that never reach a log, for example a
// bearer token.
func NewRedactor(home string, secrets []string) *Redactor {
	if home == "" {
		if detected, err := os.UserHomeDir(); err == nil {
			home = detected
		}
	}
	if home != "" {
		home = filepath.Clean(home)
		if home == "/" {
			// The root directory is not a private path, and replacing it
			// would destroy every absolute path of the log.
			home = ""
		}
	}
	kept := make([]string, 0, len(secrets))
	for _, secret := range secrets {
		if secret == "" {
			continue
		}
		kept = append(kept, secret)
	}
	user := ""
	if home != "" {
		base := filepath.Base(home)
		if base != "." && base != string(filepath.Separator) {
			user = base
		}
	}
	return &Redactor{home: home, user: user, secrets: kept}
}

// Home returns the home directory that the redactor replaces.
func (r *Redactor) Home() string {
	if r == nil {
		return ""
	}
	return r.home
}

// User returns the name of the user that the redactor replaces.
func (r *Redactor) User() string {
	if r == nil {
		return ""
	}
	return r.user
}

// Redact removes the credentials and the private local paths from s.
//
// The registered secrets become SecretPlaceholder, a bearer credential and a
// WebSocket ticket are cut, the home directory of the user becomes
// HomePlaceholder and the name of the user becomes UserPlaceholder wherever
// it is an element of a path.
func (r *Redactor) Redact(s string) string {
	if r == nil || s == "" {
		return s
	}
	for _, secret := range r.secrets {
		s = strings.ReplaceAll(s, secret, SecretPlaceholder)
	}
	s = bearerPattern.ReplaceAllString(s, "Bearer "+SecretPlaceholder)
	s = ticketPattern.ReplaceAllString(s, "ticket."+SecretPlaceholder)
	if r.home != "" {
		s = strings.ReplaceAll(s, r.home, HomePlaceholder)
	}
	if r.user != "" {
		s = replacePathElement(s, r.user, UserPlaceholder)
	}
	return s
}

// replacePathElement replaces every element of a path of s that equals name.
//
// Only a whole element is replaced, so a longer name that starts with the
// name of the user, such as the directory of another account, stays intact,
// and a word of a message that happens to hold the name is left alone.
func replacePathElement(s, name, placeholder string) string {
	sep := string(filepath.Separator)
	needle := sep + name
	var b strings.Builder
	for {
		i := strings.Index(s, needle)
		if i < 0 {
			b.WriteString(s)
			return b.String()
		}
		end := i + len(needle)
		if end < len(s) && isNameByte(s[end]) {
			// The element continues, so this is not the name of the user.
			b.WriteString(s[:end])
			s = s[end:]
			continue
		}
		b.WriteString(s[:i])
		b.WriteString(sep + placeholder)
		s = s[end:]
	}
}

// isNameByte reports whether c may continue an element of a path.
func isNameByte(c byte) bool {
	switch {
	case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		return true
	case c == '_', c == '-', c == '.':
		return true
	default:
		return false
	}
}

// RedactingHandler is a slog handler that redacts the records before they
// reach the inner handler.
type RedactingHandler struct {
	// inner receives the redacted records.
	inner slog.Handler
	// redactor removes the credentials and the private local paths.
	redactor *Redactor
}

// NewRedactingHandler wraps a handler so that every record is redacted
// before it reaches it.
func NewRedactingHandler(inner slog.Handler, redactor *Redactor) slog.Handler {
	if inner == nil {
		inner = slog.NewTextHandler(os.Stderr, nil)
	}
	return &RedactingHandler{inner: inner, redactor: redactor}
}

// Enabled reports whether the inner handler accepts the level.
func (h *RedactingHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.inner.Enabled(ctx, level)
}

// Handle redacts the record and hands it to the inner handler.
func (h *RedactingHandler) Handle(ctx context.Context, record slog.Record) error {
	out := slog.NewRecord(record.Time, record.Level, h.redactor.Redact(record.Message), record.PC)
	record.Attrs(func(attr slog.Attr) bool {
		out.AddAttrs(h.redactAttr(attr))
		return true
	})
	return h.inner.Handle(ctx, out)
}

// WithAttrs redacts the attributes and returns a handler that holds them.
func (h *RedactingHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	redacted := make([]slog.Attr, 0, len(attrs))
	for _, attr := range attrs {
		redacted = append(redacted, h.redactAttr(attr))
	}
	return &RedactingHandler{inner: h.inner.WithAttrs(redacted), redactor: h.redactor}
}

// WithGroup returns a handler that groups the records that follow.
func (h *RedactingHandler) WithGroup(name string) slog.Handler {
	return &RedactingHandler{inner: h.inner.WithGroup(name), redactor: h.redactor}
}

// redactAttr redacts the strings of an attribute.
//
// A group is redacted attribute by attribute. An attribute that holds a group
// as a value is redacted as a group too, because the standard library keeps
// such a value as it is. The other kinds hold no path and no credential, so
// they are kept as they are.
func (h *RedactingHandler) redactAttr(attr slog.Attr) slog.Attr {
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
	case slog.KindAny:
		switch value := attr.Value.Any().(type) {
		case slog.Attr:
			return slog.Group(attr.Key, h.redactAttr(value))
		case []slog.Attr:
			redacted := make([]any, 0, len(value))
			for _, member := range value {
				redacted = append(redacted, h.redactAttr(member))
			}
			return slog.Group(attr.Key, redacted...)
		default:
			// The text of the value may hold a path or a credential: it is
			// written as a redacted string.
			return slog.String(attr.Key, h.redactor.Redact(fmt.Sprintf("%+v", value)))
		}
	default:
		return attr
	}
}

// LogError logs an error by its fixed code.
//
// The error text is never written: it may hold a local path or a credential.
// Only the code of the contract is recorded.
//
// See Voxkite-design/docs/SECURITY.md, "日志脱敏".
func LogError(logger *slog.Logger, err error, message string) {
	if logger == nil {
		return
	}
	logger.Error(message, "code", speech.CodeOf(err))
}
