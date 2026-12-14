package middleware

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// decodeError decodes the error body of a response.
func decodeError(t *testing.T, rec *httptest.ResponseRecorder) speech.ErrorBody {
	t.Helper()
	var envelope struct {
		Error speech.ErrorBody `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("the error body is not a valid envelope: %v (body %q)", err, rec.Body.String())
	}
	return envelope.Error
}

// okHandler is a handler that accepts every request.
func okHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
}

// currentUserName returns the name of the user that runs the test.
//
// It falls back to the last element of the home directory when the user
// database is not readable.
func currentUserName(t *testing.T) string {
	t.Helper()
	if current, err := user.Current(); err == nil && current.Username != "" {
		return current.Username
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatalf("the home directory is unknown: %v", err)
	}
	return filepath.Base(home)
}

// homeDir returns the home directory of the user that runs the test.
func homeDir(t *testing.T) string {
	t.Helper()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatalf("the home directory is unknown: %v", err)
	}
	return home
}

// staticAuth returns an authenticator that knows the two credentials of the
// tests.
func staticAuth() Authenticator {
	return func(ctx context.Context, token string) (Scopes, error) {
		switch token {
		case "inference-token":
			return NewScopes(ScopeInference), nil
		case "admin-token":
			return NewScopes(ScopeAdmin), nil
		default:
			return nil, speech.NewError(speech.CodeUnauthenticated, "invalid credential")
		}
	}
}

// assertBody holds the body of a response as a string.
func assertBody(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	return strings.TrimSpace(rec.Body.String())
}

// contains reports whether the text holds the part.
func contains(text, part string) bool {
	return strings.Contains(text, part)
}

// mustNotMatch fails the test when the text matches the pattern.
func mustNotMatch(t *testing.T, pattern, text string) {
	t.Helper()
	expression, err := regexp.Compile(pattern)
	if err != nil {
		t.Fatalf("the pattern %q is not valid: %v", pattern, err)
	}
	if expression.MatchString(text) {
		t.Fatalf("the text matches the pattern %q: %s", pattern, text)
	}
}

// speechErrorWithPath returns an error whose text holds a local path.
func speechErrorWithPath() error {
	return speech.NewError(speech.CodeInternal, "the model of /private/var/models is missing")
}
