package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/middleware"
)

// ModelReadOptions supplies the authorization and in-memory model data.
type ModelReadOptions struct {
	Auth    middleware.Authenticator
	Catalog *model.Catalog
	Status  func(context.Context, string) (model.Status, error)
	// CallableModels reports local model IDs available to OpenAI-compatible inference.
	CallableModels func(context.Context) ([]string, error)
}

type modelSummary struct {
	ID           string             `json:"id"`
	Version      string             `json:"version"`
	Provider     string             `json:"provider"`
	Task         string             `json:"task"`
	Verification model.Verification `json:"verification"`
	Capabilities []string           `json:"capabilities"`
}
type modelResidency struct {
	ID        string           `json:"id"`
	State     model.ModelState `json:"state"`
	RefCount  int              `json:"ref_count"`
	LoadedAt  *time.Time       `json:"loaded_at,omitempty"`
	LastUsed  *time.Time       `json:"last_used,omitempty"`
	ErrorCode speech.Code      `json:"error_code,omitempty"`
	Retryable *bool            `json:"retryable,omitempty"`
}

var modelReadID = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// ModelReadHandler serves the read-only model catalog and residency routes.
func ModelReadHandler(opts ModelReadOptions) http.Handler {
	list := middleware.RequireScopes(opts.Auth, middleware.ScopeInference)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if opts.Catalog == nil {
			writeError(w, r, 503, speech.CodeUnavailable, "service unavailable")
			return
		}
		models := make([]modelSummary, 0, len(opts.Catalog.Entries))
		for _, e := range opts.Catalog.Entries {
			caps := append([]string{}, e.Capabilities...)
			models = append(models, modelSummary{e.ID, e.Version, e.Provider, e.Task, e.Verification, caps})
		}
		writeModelReadJSON(w, r, struct {
			Models []modelSummary `json:"models"`
		}{models})
	}))
	status := middleware.RequireScopes(opts.Auth, middleware.ScopeAdmin)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if opts.Catalog == nil {
			writeError(w, r, 503, speech.CodeUnavailable, "service unavailable")
			return
		}
		id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/models/"), "/status")
		found := false
		for _, e := range opts.Catalog.Entries {
			if e.ID == id {
				found = true
				break
			}
		}
		if !found {
			writeError(w, r, 404, speech.CodeModelNotFound, "model not found")
			return
		}
		if opts.Status == nil {
			writeError(w, r, 503, speech.CodeUnavailable, "service unavailable")
			return
		}
		s, err := opts.Status(r.Context(), id)
		if r.Context().Err() != nil {
			return
		}
		if err != nil {
			code := speech.CodeOf(err)
			if !code.Valid() {
				code = speech.CodeInternal
			}
			writeError(w, r, statusForCode(code), code, messageForCode(code))
			return
		}
		result := modelResidency{ID: id, State: s.State, RefCount: s.RefCount}
		if !s.LoadedAt.IsZero() {
			result.LoadedAt = &s.LoadedAt
		}
		if !s.LastUsed.IsZero() {
			result.LastUsed = &s.LastUsed
		}
		var typed *speech.Error
		if errors.As(s.LastErr, &typed) && typed != nil && typed.Code.Valid() {
			result.ErrorCode = typed.Code
			result.Retryable = &s.Retryable
		}
		writeModelReadJSON(w, r, result)
	}))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		isList := path == "/v1/models"
		isStatus := false
		if strings.HasPrefix(path, "/v1/models/") && strings.HasSuffix(path, "/status") {
			id := strings.TrimSuffix(strings.TrimPrefix(path, "/v1/models/"), "/status")
			escaped := strings.ToLower(r.URL.EscapedPath())
			isStatus = modelReadID.MatchString(id) && !strings.Contains(escaped, "%2f") && !strings.Contains(escaped, "%5c")
		}
		if !isList && !isStatus {
			writeError(w, r, 404, speech.CodeModelNotFound, "no such endpoint")
			return
		}
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			writeError(w, r, 405, speech.CodeInvalidArgument, "method not allowed")
			return
		}
		if isList {
			list.ServeHTTP(w, r)
		} else {
			status.ServeHTTP(w, r)
		}
	})
}

func writeModelReadJSON(w http.ResponseWriter, r *http.Request, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		writeError(w, r, 500, speech.CodeInternal, "internal server error")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(body); err != nil {
		return
	}
}
