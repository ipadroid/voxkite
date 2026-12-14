package httpapi

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
)

type embeddingFake struct {
	request  speech.EmbeddingRequest
	ctx      context.Context
	response speech.EmbeddingResponse
	err      error
	calls    int
}

func (f *embeddingFake) Embed(ctx context.Context, req speech.EmbeddingRequest) (speech.EmbeddingResponse, error) {
	f.calls++
	f.ctx = ctx
	f.request = req
	return f.response, f.err
}
func embeddingRequest(h http.Handler, method, path, body, content, token string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", content)
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}
func TestEmbeddingHandlerValidation(t *testing.T) {
	f := &embeddingFake{}
	h := EmbeddingHandler(EmbeddingOptions{Auth: rewriteAuth, Runtime: f})
	valid := `{"model":"m","profile":"raw-v1","input":["hello"]}`
	cases := []struct {
		name, method, path, body, content, token string
		status                                   int
	}{
		{"path", "POST", "/v1/embeddings", valid, "application/json", "allowed", 404}, {"method", "GET", "/v1/embedding/encode", valid, "application/json", "allowed", 405},
		{"no auth", "POST", "/v1/embedding/encode", valid, "application/json", "", 401}, {"scope", "POST", "/v1/embedding/encode", valid, "application/json", "bad", 403},
		{"media", "POST", "/v1/embedding/encode", valid, "text/plain", "allowed", 415}, {"unknown", "POST", "/v1/embedding/encode", `{"model":"m","profile":"raw-v1","input":["x"],"extra":1}`, "application/json", "allowed", 400},
		{"missing profile", "POST", "/v1/embedding/encode", `{"model":"m","input":["x"]}`, "application/json", "allowed", 400}, {"null item", "POST", "/v1/embedding/encode", `{"model":"m","profile":"raw-v1","input":[null]}`, "application/json", "allowed", 400},
		{"null dimensions", "POST", "/v1/embedding/encode", `{"model":"m","profile":"raw-v1","input":["x"],"dimensions":null}`, "application/json", "allowed", 400},
		{"nul", "POST", "/v1/embedding/encode", `{"model":"m","profile":"raw-v1","input":["\u0000"]}`, "application/json", "allowed", 400}, {"blank", "POST", "/v1/embedding/encode", `{"model":"m","profile":"raw-v1","input":[" \t"]}`, "application/json", "allowed", 400},
		{"utf8", "POST", "/v1/embedding/encode", "{\"model\":\"m\",\"profile\":\"raw-v1\",\"input\":[\"\xff\"]}", "application/json", "allowed", 400},
		{"too many", "POST", "/v1/embedding/encode", `{"model":"m","profile":"raw-v1","input":["a","a","a","a","a","a","a","a","a"]}`, "application/json", "allowed", 400},
		{"item limit", "POST", "/v1/embedding/encode", `{"model":"m","profile":"raw-v1","input":["` + strings.Repeat("x", 16385) + `"]}`, "application/json", "allowed", 400},
		{"total limit", "POST", "/v1/embedding/encode", `{"model":"m","profile":"raw-v1","input":["` + strings.Repeat("x", 16384) + `","` + strings.Repeat("x", 16384) + `","` + strings.Repeat("x", 16384) + `","` + strings.Repeat("x", 16384) + `","x"]}`, "application/json", "allowed", 400},
		{"body limit", "POST", "/v1/embedding/encode", strings.Repeat("x", 128*1024+1), "application/json", "allowed", 413},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := embeddingRequest(h, tc.method, tc.path, tc.body, tc.content, tc.token)
			if w.Code != tc.status {
				t.Fatalf("status %d body %s", w.Code, w.Body.String())
			}
		})
	}
	if f.calls != 0 {
		t.Fatalf("runtime called %d times", f.calls)
	}
}
func TestEmbeddingHandlerResponse(t *testing.T) {
	f := &embeddingFake{response: speech.EmbeddingResponse{Model: "m", Version: "v", VectorSpaceID: "space", Profile: speech.EmbeddingRawV1, Dimensions: 1, Embeddings: [][]float32{{0.5}}}}
	h := EmbeddingHandler(EmbeddingOptions{Auth: rewriteAuth, Runtime: f})
	body := `{"model":"m","profile":"raw-v1","input":["hello"],"dimensions":1}`
	type key struct{}
	r := httptest.NewRequest("POST", "/v1/embedding/encode", strings.NewReader(body))
	r = r.WithContext(context.WithValue(r.Context(), key{}, "marker"))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer allowed")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var got speech.EmbeddingResponse
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.VectorSpaceID != "space" || strings.Contains(w.Body.String(), "usage") || f.request.Input[0] != "hello" || f.ctx.Value(key{}) != "marker" {
		t.Fatalf("response %d %s request %+v", w.Code, w.Body.String(), f.request)
	}
	f.err = speech.NewError(speech.CodeUnavailable, "secret provider detail")
	w = embeddingRequest(h, "POST", "/v1/embedding/encode", body, "application/json", "allowed")
	if w.Code != 503 || strings.Contains(w.Body.String(), "secret") || strings.Contains(w.Body.String(), "hello") {
		t.Fatalf("error %d %s", w.Code, w.Body.String())
	}
	f.err = nil
	f.response.Embeddings = [][]float32{{float32(math.NaN())}}
	w = embeddingRequest(h, "POST", "/v1/embedding/encode", body, "application/json", "allowed")
	if w.Code != 503 || strings.Contains(w.Body.String(), "embeddings") {
		t.Fatalf("marshal failure %d %s", w.Code, w.Body.String())
	}
	h = EmbeddingHandler(EmbeddingOptions{Auth: rewriteAuth})
	w = embeddingRequest(h, "POST", "/v1/embedding/encode", body, "application/json", "allowed")
	if w.Code != 503 {
		t.Fatalf("nil runtime: %d", w.Code)
	}
}

func TestEmbeddingHandlerStreamingBodyLimit(t *testing.T) {
	f := &embeddingFake{}
	h := EmbeddingHandler(EmbeddingOptions{Auth: rewriteAuth, Runtime: f})
	r := httptest.NewRequest(http.MethodPost, "/v1/embedding/encode", strings.NewReader(strings.Repeat("x", 128*1024+1)))
	r.ContentLength = -1
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer allowed")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusRequestEntityTooLarge || f.calls != 0 {
		t.Fatalf("status %d, calls %d, body %s", w.Code, f.calls, w.Body.String())
	}
}

func TestEmbeddingHandlerAcceptsSingleString(t *testing.T) {
	runtime := &embeddingFake{}
	h := EmbeddingHandler(EmbeddingOptions{Auth: rewriteAuth, Runtime: runtime})
	body := `{"model":"m","profile":"raw-v1","input":" hello "}`
	w := embeddingRequest(h, http.MethodPost, "/v1/embedding/encode", body, "application/json", "allowed")
	if w.Code != http.StatusOK || len(runtime.request.Input) != 1 || runtime.request.Input[0] != " hello " {
		t.Fatalf("status %d, received %#v", w.Code, runtime.request.Input)
	}
}
