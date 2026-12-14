package speech

import (
	"encoding/json"
	"testing"
)

func TestEmbeddingProfiles(t *testing.T) {
	for _, profile := range []EmbeddingProfile{EmbeddingRawV1, EmbeddingRetrievalQueryV1, EmbeddingRetrievalDocumentV1} {
		if !profile.Valid() {
			t.Fatalf("profile %q must be valid", profile)
		}
	}
	for _, profile := range []EmbeddingProfile{"", "retrieval-v2"} {
		if profile.Valid() {
			t.Fatalf("profile %q must be rejected", profile)
		}
	}
}

func TestEmbeddingResponseWireShape(t *testing.T) {
	response := EmbeddingResponse{
		Model: "embed", Version: "test", VectorSpaceID: "vxs1:test",
		Profile: EmbeddingRawV1, Dimensions: 2, Embeddings: [][]float32{{1, 0}},
	}
	body, err := json.Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"model":"embed","version":"test","vector_space_id":"vxs1:test","profile":"raw-v1","dimensions":2,"embeddings":[[1,0]]}`
	if string(body) != want {
		t.Fatalf("response = %s, want %s", body, want)
	}
	response.Usage = &EmbeddingUsage{PromptTokens: 3, TotalTokens: 3}
	body, err = json.Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	want = `{"model":"embed","version":"test","vector_space_id":"vxs1:test","profile":"raw-v1","dimensions":2,"embeddings":[[1,0]],"usage":{"prompt_tokens":3,"total_tokens":3}}`
	if string(body) != want {
		t.Fatalf("response = %s, want %s", body, want)
	}
}
