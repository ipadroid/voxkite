package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"unicode/utf8"

	"github.com/ipadroid/voxkite/internal/transcript"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/middleware"
)

// NormalizeOptions supplies authentication and trusted normalizer configuration.
type NormalizeOptions struct {
	Auth             middleware.Authenticator
	Default          *transcript.Normalizer
	LookupNormalizer func(context.Context, string) (*transcript.Normalizer, bool)
}

type normalizeChange struct {
	RuleID    string `json:"rule_id"`
	StartByte int    `json:"start_byte"`
	EndByte   int    `json:"end_byte"`
	Before    string `json:"before"`
	After     string `json:"after"`
}

// NormalizeHandler serves the deterministic text normalization endpoint.
func NormalizeHandler(opts NormalizeOptions) http.Handler {
	inner := middleware.RequireScopes(opts.Auth, middleware.ScopeInference)(middleware.LimitBody(64 * 1024)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || media != "application/json" {
			writeError(w, r, 415, speech.CodeUnsupported, "unsupported content type")
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			writeError(w, r, 400, speech.CodeInvalidArgument, "invalid request")
			return
		}
		if !utf8.Valid(body) {
			writeError(w, r, 400, speech.CodeInvalidArgument, "invalid request")
			return
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(body, &fields); err != nil || fields == nil {
			writeError(w, r, 400, speech.CodeInvalidArgument, "invalid request")
			return
		}
		readString := func(key string, required bool) (string, bool, bool) {
			raw, exists := fields[key]
			if !exists {
				return "", false, !required
			}
			var value string
			if string(raw) == "null" || json.Unmarshal(raw, &value) != nil {
				return "", true, false
			}
			return value, true, true
		}
		text, _, valid := readString("text", true)
		if !valid {
			writeError(w, r, 400, speech.CodeInvalidArgument, "invalid request")
			return
		}
		vocabulary, hasVocabulary, valid := readString("vocabulary_id", false)
		if !valid {
			writeError(w, r, 400, speech.CodeInvalidArgument, "invalid request")
			return
		}
		purpose, _, valid := readString("purpose", false)
		if !valid {
			writeError(w, r, 400, speech.CodeInvalidArgument, "invalid request")
			return
		}
		if err := speech.ValidatePurposeMode(speech.Purpose(purpose), speech.ModeFast); err != nil {
			if speech.CodeOf(err) == speech.CodeAssessmentPolicy {
				writeError(w, r, 422, speech.CodeAssessmentPolicy, "assessment policy prohibits normalization")
			} else {
				writeError(w, r, 400, speech.CodeInvalidArgument, "invalid request")
			}
			return
		}
		normalizer := opts.Default
		if hasVocabulary {
			if opts.LookupNormalizer == nil {
				writeError(w, r, 404, speech.CodeModelNotFound, "normalizer not found")
				return
			}
			var found bool
			normalizer, found = opts.LookupNormalizer(r.Context(), vocabulary)
			if !found || normalizer == nil {
				writeError(w, r, 404, speech.CodeModelNotFound, "normalizer not found")
				return
			}
		}
		if normalizer == nil {
			writeError(w, r, 503, speech.CodeUnavailable, "service unavailable")
			return
		}
		normalized, changes, err := normalizer.NormalizeChecked(text)
		if err != nil {
			writeError(w, r, 400, speech.CodeInvalidArgument, "invalid request")
			return
		}
		response := struct {
			RawText        string            `json:"raw_text"`
			NormalizedText string            `json:"normalized_text"`
			Changes        []normalizeChange `json:"changes,omitempty"`
		}{RawText: text, NormalizedText: normalized}
		for _, c := range changes {
			response.Changes = append(response.Changes, normalizeChange{c.Rule, c.Start, c.End, c.Before, c.After})
		}
		payload, err := json.Marshal(response)
		if err != nil {
			writeError(w, r, 503, speech.CodeUnavailable, "service unavailable")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if _, err = w.Write(payload); err != nil {
			return
		}
	})))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/text/normalize" {
			writeError(w, r, 404, speech.CodeModelNotFound, "no such endpoint")
			return
		}
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			writeError(w, r, 405, speech.CodeInvalidArgument, "method not allowed")
			return
		}
		inner.ServeHTTP(w, r)
	})
}
