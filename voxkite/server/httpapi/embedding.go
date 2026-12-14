package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/middleware"
)

// EmbeddingOptions supplies authentication and the optional embedding runtime.
type EmbeddingOptions struct {
	Auth    middleware.Authenticator
	Runtime speech.EmbeddingRuntime
}

// EmbeddingHandler serves the native embedding encode endpoint independently.
func EmbeddingHandler(opts EmbeddingOptions) http.Handler {
	return embeddingHandler(opts, "/v1/embedding/encode")
}

func embeddingHandler(opts EmbeddingOptions, path string) http.Handler {
	compat := path == openAIEmbeddingsPath
	inner := middleware.RequireScopes(opts.Auth, middleware.ScopeInference)(middleware.LimitBody(128 * 1024)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		invalid := func() { writeError(w, r, http.StatusBadRequest, speech.CodeInvalidArgument, "invalid request") }
		media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || media != "application/json" {
			writeError(w, r, http.StatusUnsupportedMediaType, speech.CodeUnsupported, "unsupported content type")
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil || !utf8.Valid(body) {
			invalid()
			return
		}
		var fields struct {
			Model      *string         `json:"model"`
			Profile    json.RawMessage `json:"profile"`
			Input      json.RawMessage `json:"input"`
			Dimensions json.RawMessage `json:"dimensions"`
			Encoding   json.RawMessage `json:"encoding_format"`
		}
		decoder := json.NewDecoder(bytes.NewReader(body))
		decoder.DisallowUnknownFields()
		if err = decoder.Decode(&fields); err != nil {
			invalid()
			return
		}
		var trailing any
		if decoder.Decode(&trailing) != io.EOF {
			invalid()
			return
		}
		encoding := "float"
		profile := speech.EmbeddingRawV1
		if compat {
			if fields.Profile != nil || (fields.Encoding != nil &&
				(json.Unmarshal(fields.Encoding, &encoding) != nil || string(fields.Encoding) == "null" ||
					(encoding != "float" && encoding != "base64"))) {
				invalid()
				return
			}
		} else {
			if fields.Encoding != nil || json.Unmarshal(fields.Profile, &profile) != nil || string(fields.Profile) == "null" || !profile.Valid() {
				invalid()
				return
			}
		}
		if fields.Model == nil || strings.TrimSpace(*fields.Model) == "" || strings.ContainsRune(*fields.Model, 0) {
			invalid()
			return
		}
		var inputs []*string
		if err := json.Unmarshal(fields.Input, &inputs); err != nil {
			var single string
			if err := json.Unmarshal(fields.Input, &single); err != nil {
				invalid()
				return
			}
			inputs = []*string{&single}
		}
		if len(inputs) == 0 || len(inputs) > 8 {
			invalid()
			return
		}
		req := speech.EmbeddingRequest{Model: *fields.Model, Profile: profile}
		if fields.Dimensions != nil {
			if string(fields.Dimensions) == "null" || json.Unmarshal(fields.Dimensions, &req.Dimensions) != nil || req.Dimensions < 0 {
				invalid()
				return
			}
		}
		total := 0
		for _, s := range inputs {
			if s == nil || strings.TrimSpace(*s) == "" || strings.ContainsRune(*s, 0) || len(*s) > 16*1024 {
				invalid()
				return
			}
			total += len(*s)
			if total > 64*1024 {
				invalid()
				return
			}
			req.Input = append(req.Input, *s)
		}
		if opts.Runtime == nil {
			writeError(w, r, http.StatusServiceUnavailable, speech.CodeUnavailable, "service unavailable")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
		defer cancel()
		result, err := opts.Runtime.Embed(ctx, req)
		if err != nil {
			code := speech.CodeOf(err)
			writeError(w, r, statusForCode(code), code, messageForCode(code))
			return
		}
		var response any = result
		if compat {
			response, err = openAIEmbeddingResult(result, req, encoding)
			if err != nil {
				writeError(w, r, http.StatusServiceUnavailable, speech.CodeUnavailable, "service unavailable")
				return
			}
		}
		payload, err := json.Marshal(response)
		if err != nil {
			writeError(w, r, http.StatusServiceUnavailable, speech.CodeUnavailable, "service unavailable")
			return
		}
		if compat {
			w.Header().Set("X-Voxkite-Vector-Space-ID", result.VectorSpaceID)
			w.Header().Set("X-Voxkite-Model-Version", result.Version)
		}
		w.Header().Set("Content-Type", "application/json")
		if _, err = w.Write(payload); err != nil {
			return
		}
	})))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != path {
			writeError(w, r, http.StatusNotFound, speech.CodeModelNotFound, "no such endpoint")
			return
		}
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			writeError(w, r, http.StatusMethodNotAllowed, speech.CodeInvalidArgument, "method not allowed")
			return
		}
		inner.ServeHTTP(w, r)
	})
}
