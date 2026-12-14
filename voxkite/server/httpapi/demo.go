package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// DemoOptions supplies the loopback --web-demo-only model listing and LLM
// comparison handlers. A nil DemoOptions (or nil fields) keeps the routes
// unmounted: these handlers exist only for the local demo page and are not
// part of the public API contract.
type DemoOptions struct {
	// Models returns the actually installed and usable models per task.
	Models func(ctx context.Context) (DemoModels, error)
	// LLM runs direct generation on a selected installed model. It returns
	// the model's native answer text; errors must already be sanitized
	// speech errors (only their code is exposed).
	LLM DemoLLMGenerator
}

// DemoLLMGenerator is the generation seam of the demo LLM panel.
type DemoLLMGenerator interface {
	Generate(ctx context.Context, modelID, prompt string) (string, error)
}

// DemoModel describes one selectable installed model. It carries no path.
type DemoModel struct {
	ID        string           `json:"id"`
	Task      string           `json:"task"`
	Version   string           `json:"version,omitempty"`
	Provider  string           `json:"provider,omitempty"`
	Voices    []string         `json:"voices,omitempty"`
	Default   bool             `json:"default,omitempty"`
	Streaming speech.Streaming `json:"streaming,omitempty"`
}

// DemoModels groups the selectable models by task.
type DemoModels struct {
	ASR       []DemoModel `json:"asr"`
	TTS       []DemoModel `json:"tts"`
	Embedding []DemoModel `json:"embedding"`
	LLM       []DemoModel `json:"llm"`
	// LLMUnavailableReason explains, in page language, why no generation
	// model can be offered (for example a missing llama.cpp runtime). It
	// is empty when direct generation is available.
	LLMUnavailableReason string `json:"llm_unavailable_reason,omitempty"`
}

func (m *DemoModels) normalize() {
	if m.ASR == nil {
		m.ASR = []DemoModel{}
	}
	if m.TTS == nil {
		m.TTS = []DemoModel{}
	}
	if m.Embedding == nil {
		m.Embedding = []DemoModel{}
	}
	if m.LLM == nil {
		m.LLM = []DemoModel{}
	}
}

// Paths of the demo-only routes, mounted only under --web-demo.
const (
	demoModelsPath      = "/v1/demo/models"
	demoLLMGeneratePath = "/v1/demo/llm/generate"
	demoMaxRequestBytes = 64 << 10
	demoMaxPromptRunes  = 4096
	demoMaxPromptBytes  = 16 << 10
)

// DemoHandler returns the demo-only handler. Authentication (inference
// scope) and the origin policy are applied by ServiceHandler.
func DemoHandler(opts DemoOptions) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case demoModelsPath:
			if r.Method != http.MethodGet {
				w.Header().Set("Allow", http.MethodGet)
				writeError(w, r, http.StatusMethodNotAllowed, speech.CodeInvalidArgument, "method not allowed")
				return
			}
			if opts.Models == nil {
				writeError(w, r, http.StatusServiceUnavailable, speech.CodeUnavailable, "service unavailable")
				return
			}
			models, err := opts.Models(r.Context())
			if err != nil {
				writeDemoError(w, r, err)
				return
			}
			models.normalize()
			writeDemoJSON(w, r, models)
		case demoLLMGeneratePath:
			if r.Method != http.MethodPost {
				w.Header().Set("Allow", http.MethodPost)
				writeError(w, r, http.StatusMethodNotAllowed, speech.CodeInvalidArgument, "method not allowed")
				return
			}
			if opts.LLM == nil {
				writeError(w, r, http.StatusServiceUnavailable, speech.CodeUnavailable, "service unavailable")
				return
			}
			if !isJSONContentType(r.Header.Get("Content-Type")) {
				writeError(w, r, http.StatusUnsupportedMediaType, speech.CodeUnsupported, messageForCode(speech.CodeUnsupported))
				return
			}
			var req struct {
				Model  string `json:"model"`
				Prompt string `json:"prompt"`
			}
			decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, demoMaxRequestBytes))
			decoder.DisallowUnknownFields()
			if err := decoder.Decode(&req); err != nil {
				writeError(w, r, http.StatusBadRequest, speech.CodeInvalidArgument, messageForCode(speech.CodeInvalidArgument))
				return
			}
			if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
				writeError(w, r, http.StatusBadRequest, speech.CodeInvalidArgument, messageForCode(speech.CodeInvalidArgument))
				return
			}
			modelID := strings.TrimSpace(req.Model)
			if modelID == "" || !utf8.ValidString(req.Prompt) || strings.TrimSpace(req.Prompt) == "" ||
				len(req.Prompt) > demoMaxPromptBytes || len([]rune(req.Prompt)) > demoMaxPromptRunes {
				writeError(w, r, http.StatusBadRequest, speech.CodeInvalidArgument, messageForCode(speech.CodeInvalidArgument))
				return
			}
			text, err := opts.LLM.Generate(r.Context(), modelID, req.Prompt)
			if err != nil {
				writeDemoError(w, r, err)
				return
			}
			writeDemoJSON(w, r, struct {
				Model string `json:"model"`
				Text  string `json:"text"`
			}{Model: modelID, Text: text})
		default:
			writeError(w, r, http.StatusNotFound, speech.CodeModelNotFound, "no such endpoint")
		}
	})
}

func writeDemoJSON(w http.ResponseWriter, r *http.Request, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, speech.CodeInternal, "internal server error")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

// writeDemoError exposes only the fixed code/message of a speech error; the
// underlying error text (which may name local paths) never reaches the page.
func writeDemoError(w http.ResponseWriter, r *http.Request, err error) {
	code := speech.CodeOf(err)
	if !code.Valid() {
		code = speech.CodeInternal
	}
	writeError(w, r, statusForCode(code), code, messageForCode(code))
}
