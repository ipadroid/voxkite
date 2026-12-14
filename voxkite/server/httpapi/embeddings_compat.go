package httpapi

import (
	"encoding/base64"
	"encoding/binary"
	"math"

	"github.com/ipadroid/voxkite/pkg/speech"
)

const openAIEmbeddingsPath = "/openai/v1/embeddings"

type openAIEmbeddingItem struct {
	Object    string `json:"object"`
	Index     int    `json:"index"`
	Embedding any    `json:"embedding"`
}

type openAIEmbeddingResponse struct {
	Object string                `json:"object"`
	Model  string                `json:"model"`
	Data   []openAIEmbeddingItem `json:"data"`
	Usage  speech.EmbeddingUsage `json:"usage"`
}

func openAIEmbeddingResult(result speech.EmbeddingResponse, req speech.EmbeddingRequest, encoding string) (openAIEmbeddingResponse, error) {
	invalid := openAIEmbeddingResponse{}
	if result.Usage == nil || result.Usage.PromptTokens <= 0 || result.Usage.TotalTokens != result.Usage.PromptTokens ||
		result.Model == "" || result.Version == "" || result.VectorSpaceID == "" || result.Profile != req.Profile ||
		result.Dimensions <= 0 || (req.Dimensions != 0 && result.Dimensions != req.Dimensions) || len(result.Embeddings) != len(req.Input) {
		return invalid, speech.ErrUnavailable
	}
	data := make([]openAIEmbeddingItem, len(result.Embeddings))
	for i, vector := range result.Embeddings {
		if len(vector) != result.Dimensions {
			return invalid, speech.ErrUnavailable
		}
		var raw []byte
		if encoding == "base64" {
			raw = make([]byte, 4*len(vector))
		}
		nonzero := false
		for j, value := range vector {
			if math.IsNaN(float64(value)) || math.IsInf(float64(value), 0) {
				return invalid, speech.ErrUnavailable
			}
			nonzero = nonzero || value != 0
			if raw != nil {
				binary.LittleEndian.PutUint32(raw[4*j:], math.Float32bits(value))
			}
		}
		if !nonzero {
			return invalid, speech.ErrUnavailable
		}
		data[i] = openAIEmbeddingItem{Object: "embedding", Index: i, Embedding: vector}
		if raw != nil {
			data[i].Embedding = base64.StdEncoding.EncodeToString(raw)
		}
	}
	return openAIEmbeddingResponse{Object: "list", Model: result.Model, Data: data, Usage: *result.Usage}, nil
}
