package httpapi

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestOpenAIEmbeddings(t *testing.T) {
	f := &embeddingFake{response: speech.EmbeddingResponse{
		Model: "resolved", Version: "v1", VectorSpaceID: "space", Dimensions: 2, Profile: speech.EmbeddingRawV1,
		Embeddings: [][]float32{{0.5, -1}, {1, 0}}, Usage: &speech.EmbeddingUsage{PromptTokens: 9, TotalTokens: 9},
	}}
	h := ServiceHandler(ServiceOptions{AllowedHosts: []string{"example.com"}, Auth: rewriteAuth, Embedding: f})
	for _, tc := range []struct {
		body   string
		status int
	}{
		{`{"model":"m","input":["one","two"]}`, 200},
		{`{"model":"m","input":["one","two"],"encoding_format":"base64","dimensions":2}`, 200},
		{`{"model":"m","input":[1,2]}`, 400},
		{`{"model":"m","input":"hi","profile":"raw-v1"}`, 400},
		{`{"model":"m","input":"hi","encoding_format":null}`, 400},
	} {
		w := embeddingRequest(h, http.MethodPost, "/openai/v1/embeddings", tc.body, "application/json", "allowed")
		if w.Code != tc.status {
			t.Fatalf("%s: %d %s", tc.body, w.Code, w.Body.String())
		}
		if w.Code != 200 {
			continue
		}
		var result struct {
			Object, Model string
			Data          []struct {
				Object    string
				Index     int
				Embedding json.RawMessage
			}
			Usage speech.EmbeddingUsage
		}
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		want := `[0.5,-1]`
		if f.request.Dimensions == 2 {
			want = "\"" + base64.StdEncoding.EncodeToString([]byte{0, 0, 0, 63, 0, 0, 128, 191}) + "\""
		}
		if result.Object != "list" || result.Model != "resolved" || len(result.Data) != 2 || result.Data[0].Object != "embedding" || result.Data[0].Index != 0 || result.Data[1].Index != 1 || string(result.Data[0].Embedding) != want || result.Usage.PromptTokens != 9 || result.Usage.TotalTokens != 9 || f.request.Profile != speech.EmbeddingRawV1 || w.Header().Get("X-Voxkite-Vector-Space-ID") != "space" || w.Header().Get("X-Voxkite-Model-Version") != "v1" {
			t.Fatalf("invalid result %s headers %v request %+v", w.Body.String(), w.Header(), f.request)
		}
	}
	f.response.Usage = nil
	w := embeddingRequest(h, http.MethodPost, "/openai/v1/embeddings", `{"model":"m","input":["one","two"]}`, "application/json", "allowed")
	if w.Code != 503 {
		t.Fatalf("unverified usage: %d %s", w.Code, w.Body.String())
	}
	w = embeddingRequest(h, http.MethodPost, "/openai/v1/embeddings", `{"model":"m","input":"hi"}`, "application/json", "")
	if w.Code != 401 {
		t.Fatalf("auth: %d %s", w.Code, w.Body.String())
	}
}
