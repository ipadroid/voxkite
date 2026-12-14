package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"unicode/utf8"

	"github.com/ipadroid/voxkite/internal/transcript"
	"github.com/ipadroid/voxkite/pkg/rewrite"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/middleware"
)

// TextProcessor applies the text post-processing policy to a request.
//
// The interface keeps the endpoint independent of the concrete processor:
// the processor of internal/transcript satisfies it, and a test double may
// replace it. The endpoint never changes the text itself: it validates the
// request and hands the input to the processor.
type TextProcessor interface {
	Process(ctx context.Context, in transcript.Input) (transcript.Result, error)
}

// RewriteOptions supplies authentication and the text cleanup processor.
//
// The processor is the injection point of the endpoint. A nil processor
// means that the text cleanup is not enabled: the endpoint answers 503
// UNAVAILABLE instead of pretending that the text was cleaned up.
type RewriteOptions struct {
	Auth middleware.Authenticator
	// Processor runs the post-processing of a request. It may be nil.
	Processor TextProcessor
}

// rewriteResponse is the answer of a successful rewrite.
//
// The field names are the ones of the contract: the raw text, the cleaned
// text, the suggestion of the model and the warnings of the pipeline.
type rewriteResponse struct {
	RawText        string   `json:"raw_text"`
	NormalizedText string   `json:"normalized_text"`
	RewrittenText  string   `json:"rewritten_text"`
	SelectedText   string   `json:"selected_text"`
	Warnings       []string `json:"warnings"`
}

// RewriteHandler serves the endpoint that cleans up a transcript.
//
// The transport rules are the ones of the normalize endpoint: the content
// type must be application/json, the body must hold a UTF-8 encoded JSON
// object, the body is bounded and the credential must grant the inference
// scope. A field that holds null or a value that is not a string is
// refused; an unknown field is ignored.
//
// The endpoint only accepts the modes smart and rewrite. A request with the
// purpose assessment is refused with 422 ASSESSMENT_POLICY before the
// processor runs, so neither the normalizer nor the rewriter is called. An
// unknown style is refused with 400 INVALID_ARGUMENT before the processor
// runs as well, so no request reaches the model.
//
// The output limit of the rewriter is not part of the contract of this
// endpoint: it stays at the default of the provider.
func RewriteHandler(opts RewriteOptions) http.Handler {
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
		mode, _, valid := readString("mode", true)
		if !valid {
			writeError(w, r, 400, speech.CodeInvalidArgument, "invalid request")
			return
		}
		style, _, valid := readString("style", false)
		if !valid {
			writeError(w, r, 400, speech.CodeInvalidArgument, "invalid request")
			return
		}
		purpose, _, valid := readString("purpose", false)
		if !valid {
			writeError(w, r, 400, speech.CodeInvalidArgument, "invalid request")
			return
		}
		// The endpoint serves the modes that run the rewriter. The raw and
		// the fast mode are served by the normalization endpoint.
		switch speech.Mode(mode) {
		case speech.ModeSmart, speech.ModeRewrite:
		default:
			writeError(w, r, 400, speech.CodeInvalidArgument, "invalid request")
			return
		}
		// The assessment policy: an assessment transcript is never cleaned
		// up, so the request is refused before the processor runs.
		switch speech.Purpose(purpose) {
		case "", speech.PurposeGeneral:
		case speech.PurposeAssessment:
			writeError(w, r, 422, speech.CodeAssessmentPolicy, "assessment policy prohibits rewriting")
			return
		default:
			writeError(w, r, 400, speech.CodeInvalidArgument, "invalid request")
			return
		}
		// The style is a closed set: an unknown style is refused before
		// the processor runs, so no request reaches the model.
		if !rewrite.Style(style).Valid() {
			writeError(w, r, 400, speech.CodeInvalidArgument, "invalid request")
			return
		}
		if opts.Processor == nil {
			writeError(w, r, 503, speech.CodeUnavailable, "service unavailable")
			return
		}
		result, err := opts.Processor.Process(r.Context(), transcript.Input{
			Text:      text,
			Mode:      speech.Mode(mode),
			Purpose:   speech.Purpose(purpose),
			Style:     rewrite.Style(style),
			MaxOutput: 0,
		})
		if err != nil {
			code := speech.CodeOf(err)
			writeError(w, r, statusForCode(code), code, messageForCode(code))
			return
		}
		response := rewriteResponse{
			RawText:        result.Raw,
			NormalizedText: result.Normalized,
			RewrittenText:  result.Rewritten,
			SelectedText:   result.Selected,
			Warnings:       result.Warnings,
		}
		if response.RawText == "" {
			response.RawText = text
		}
		if response.Warnings == nil {
			response.Warnings = []string{}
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
		if r.URL.Path != "/v1/text/rewrite" {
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
