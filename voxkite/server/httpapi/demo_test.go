package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/middleware"
)

type demoFakeLLM struct {
	err    error
	model  string
	prompt string
	calls  int
}

func (f *demoFakeLLM) Generate(_ context.Context, modelID, prompt string) (string, error) {
	f.calls++
	f.model = modelID
	f.prompt = prompt
	if f.err != nil {
		return "", f.err
	}
	return "native answer", nil
}

func demoServiceHandler(t *testing.T, llm DemoLLMGenerator) http.Handler {
	t.Helper()
	auth := func(_ context.Context, token string) (middleware.Scopes, error) {
		if token == "inference" {
			return middleware.NewScopes(middleware.ScopeInference), nil
		}
		if token == "admin" {
			return middleware.NewScopes(middleware.ScopeAdmin), nil
		}
		return nil, speech.ErrUnauthenticated
	}
	demo := &DemoOptions{
		Models: func(context.Context) (DemoModels, error) {
			return DemoModels{
				ASR:       []DemoModel{{ID: "sensevoice-int8", Task: "asr", Default: true}},
				TTS:       []DemoModel{{ID: "kokoro-int8-multi-lang-v1_1", Task: "tts", Voices: []string{"af_maple"}, Default: true}},
				Embedding: []DemoModel{{ID: "qwen3-embedding-0.6b-q8_0", Task: "embedding", Default: true}},
				LLM:       []DemoModel{{ID: "qwen3-0.6b-q4-k-m", Task: "llm", Default: true}},
			}, nil
		},
		LLM: llm,
	}
	return ServiceHandler(ServiceOptions{
		AllowedHosts:   []string{"example.test"},
		AllowedOrigins: []string{"https://app.test"},
		Auth:           auth,
		Demo:           demo,
	})
}

func demoRequest(h http.Handler, method, path, token, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://example.test"+path, strings.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestDemoRoutesRequireDemoAndInference(t *testing.T) {
	// Without Demo options the routes do not exist.
	plain := ServiceHandler(ServiceOptions{AllowedHosts: []string{"example.test"}, AllowedOrigins: []string{"https://app.test"}, Auth: resourceAuth})
	if w := demoRequest(plain, "GET", demoModelsPath, "inference", ""); w.Code != http.StatusNotFound {
		t.Fatalf("no-demo models: %d", w.Code)
	}
	h := demoServiceHandler(t, &demoFakeLLM{})
	if w := demoRequest(h, "GET", demoModelsPath, "", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("no token: %d", w.Code)
	}
	if w := demoRequest(h, "GET", demoModelsPath, "admin", ""); w.Code != http.StatusForbidden {
		t.Fatalf("admin scope: %d", w.Code)
	}
	w := demoRequest(h, "GET", demoModelsPath, "inference", "")
	if w.Code != http.StatusOK {
		t.Fatalf("models: %d %s", w.Code, w.Body.String())
	}
	var models DemoModels
	if err := json.Unmarshal(w.Body.Bytes(), &models); err != nil {
		t.Fatal(err)
	}
	if len(models.ASR) != 1 || len(models.TTS) != 1 || len(models.TTS[0].Voices) != 1 || len(models.LLM) != 1 {
		t.Fatalf("models: %+v", models)
	}
	if w := demoRequest(h, "POST", demoModelsPath, "inference", "{}"); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("models POST: %d", w.Code)
	}
}

func TestDemoLLMGenerateValidationAndErrors(t *testing.T) {
	llm := &demoFakeLLM{}
	h := demoServiceHandler(t, llm)
	w := demoRequest(h, "POST", demoLLMGeneratePath, "inference", `{"model":"qwen3-0.6b-q4-k-m","prompt":"你好"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("generate: %d %s", w.Code, w.Body.String())
	}
	var resp struct {
		Model string `json:"model"`
		Text  string `json:"text"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Model != "qwen3-0.6b-q4-k-m" || resp.Text != "native answer" || llm.prompt != "你好" {
		t.Fatalf("resp: %+v llm=%+v", resp, llm)
	}
	for _, tc := range []struct {
		body string
		want int
	}{
		{`{"model":"","prompt":"x"}`, http.StatusBadRequest},
		{`{"model":"m","prompt":""}`, http.StatusBadRequest},
		{`{"model":"m","prompt":"x","path":"/etc/passwd"}`, http.StatusBadRequest},
		{`{"model":"m","prompt":"x"} {"extra":1}`, http.StatusBadRequest},
		{`not json`, http.StatusBadRequest},
	} {
		if w := demoRequest(h, "POST", demoLLMGeneratePath, "inference", tc.body); w.Code != tc.want {
			t.Fatalf("%s: %d want %d (%s)", tc.body, w.Code, tc.want, w.Body.String())
		}
	}
	// A generator error with a private path must surface only its code.
	llm.err = errors.Join(speech.NewError(speech.CodeModelNotFound, "model not found"), errors.New("/Users/secret/model.gguf missing"))
	w = demoRequest(h, "POST", demoLLMGeneratePath, "inference", `{"model":"missing","prompt":"x"}`)
	if w.Code != http.StatusNotFound || strings.Contains(w.Body.String(), "secret") || strings.Contains(w.Body.String(), "/Users") {
		t.Fatalf("sanitized: %d %s", w.Code, w.Body.String())
	}
	if w := demoRequest(h, "GET", demoLLMGeneratePath, "inference", ""); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("generate GET: %d", w.Code)
	}
}
