package client

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestEmbedResponse(t *testing.T) {
	response := `{"model":"m","version":"v","vector_space_id":"s","profile":"raw-v1","dimensions":2,"embeddings":[[1,2]]}`
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/base/v1/embedding/encode" {
			t.Error(r.URL.Path)
		}
		w.Write([]byte(response))
	}))
	defer s.Close()
	c, err := New(Options{Endpoint: s.URL + "/base", Token: func(context.Context) (string, error) { return "token", nil }})
	if err != nil {
		t.Fatal(err)
	}
	in := speech.EmbeddingRequest{Model: "m", Input: []string{" text "}, Profile: speech.EmbeddingRawV1, Dimensions: 2}
	out, err := c.Embed(context.Background(), in)
	if err != nil || len(out.Embeddings) != 1 {
		t.Fatalf("%+v %v", out, err)
	}
	response = `{"model":"m","version":"v","vector_space_id":"s","profile":"raw-v1","dimensions":2,"embeddings":[[null,2]]}`
	out, err = c.Embed(context.Background(), in)
	if err == nil || out.Embeddings != nil {
		t.Fatalf("%+v %v", out, err)
	}
}
