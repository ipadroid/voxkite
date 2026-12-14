package workerhost

import (
	"os"
	"path/filepath"
	"strings"
)

// HomePlaceholder replaces the home directory of the user in a log line.
const HomePlaceholder = "$HOME"

// UserPlaceholder replaces the name of the user in a path of a log line.
const UserPlaceholder = "$USER"

// SecretPlaceholder replaces a registered secret in a log line.
const SecretPlaceholder = "[redacted]"

// Redactor removes the private local paths and the registered secrets from a
// text before it reaches a log sink.
//
// The native libraries of the worker write the absolute path of the model
// files into the standard error of the process, and those paths carry the
// name of the user. The redactor replaces the home directory of the user
// with a fixed placeholder and the name of the user wherever it is an
// element of a path, so that no log line holds a path of the local machine
// that carries the name of the user.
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
// An empty home directory selects the home directory of the current user.
// The secrets are the additional strings that never reach a log, for example
// a token or a ticket.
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

// Redact removes the private local paths and the registered secrets from s.
//
// The home directory of the user is replaced by HomePlaceholder, and the name
// of the user is replaced by UserPlaceholder wherever it is an element of a
// path. A secret is replaced by SecretPlaceholder.
func (r *Redactor) Redact(s string) string {
	if r == nil || s == "" {
		return s
	}
	if r.home != "" {
		s = strings.ReplaceAll(s, r.home, HomePlaceholder)
	}
	if r.user != "" {
		s = replacePathElement(s, r.user, UserPlaceholder)
	}
	for _, secret := range r.secrets {
		s = strings.ReplaceAll(s, secret, SecretPlaceholder)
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
