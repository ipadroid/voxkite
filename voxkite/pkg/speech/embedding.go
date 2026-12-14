package speech

import "context"

// EmbeddingProfile names an input format whose behavior is versioned.
type EmbeddingProfile string

const (
	// EmbeddingRawV1 encodes the caller's input as supplied.
	EmbeddingRawV1 EmbeddingProfile = "raw-v1"
	// EmbeddingRetrievalQueryV1 formats a query for document retrieval.
	EmbeddingRetrievalQueryV1 EmbeddingProfile = "retrieval-query-v1"
	// EmbeddingRetrievalDocumentV1 formats a document for the same retrieval space.
	EmbeddingRetrievalDocumentV1 EmbeddingProfile = "retrieval-document-v1"
)

// Valid reports whether the profile is part of the embedding contract.
func (p EmbeddingProfile) Valid() bool {
	switch p {
	case EmbeddingRawV1, EmbeddingRetrievalQueryV1, EmbeddingRetrievalDocumentV1:
		return true
	default:
		return false
	}
}

// EmbeddingRuntime is an optional capability of a started Runtime.
type EmbeddingRuntime interface {
	// Embed encodes a batch atomically in input order. Input remains owned by
	// the caller. A successful result owns its vectors. An error returns no
	// partial vectors.
	Embed(ctx context.Context, request EmbeddingRequest) (EmbeddingResponse, error)
}

// EmbeddingRequest selects one verified local model and input profile.
type EmbeddingRequest struct {
	Model string   `json:"model"`
	Input []string `json:"input"`
	// Dimensions is zero for the verified native dimension.
	Dimensions int              `json:"dimensions,omitempty"`
	Profile    EmbeddingProfile `json:"profile"`
}

// EmbeddingResponse identifies the vector space and contains vectors in input order.
type EmbeddingResponse struct {
	Model         string           `json:"model"`
	Version       string           `json:"version"`
	VectorSpaceID string           `json:"vector_space_id"`
	Profile       EmbeddingProfile `json:"profile"`
	Dimensions    int              `json:"dimensions"`
	Embeddings    [][]float32      `json:"embeddings"`
	// Usage is omitted when the runtime cannot verify token counts.
	Usage *EmbeddingUsage `json:"usage,omitempty"`
}

// EmbeddingUsage holds actual tokenizer counts for the batch.
type EmbeddingUsage struct {
	PromptTokens int `json:"prompt_tokens"`
	TotalTokens  int `json:"total_tokens"`
}

// EmbeddingCapabilities describes the verified profiles and dimensions of a model.
type EmbeddingCapabilities struct {
	// NativeDimensions is the provider output dimension before optional reduction.
	NativeDimensions int `json:"native_dimensions"`
	// Dimensions lists the output dimensions that have passed validation.
	Dimensions []int              `json:"dimensions"`
	Profiles   []EmbeddingProfile `json:"profiles"`
}

// EmbeddingProvider loads embedding models from resolved local specifications.
type EmbeddingProvider interface {
	// Name is the stable provider identifier.
	Name() string
	// Load opens a model described by the verified catalog.
	Load(ctx context.Context, spec ModelSpec) (EmbeddingModel, error)
}

// EmbeddingModel is a loaded encoder used serially by the scheduler.
type EmbeddingModel interface {
	// Capabilities reports the verified profiles and dimensions for this build.
	Capabilities() EmbeddingCapabilities
	// CountTokens uses the same tokenizer and special tokens as Encode.
	CountTokens(ctx context.Context, formatted string) (int, error)
	// Encode takes already formatted text and returns native vectors in order.
	Encode(ctx context.Context, formatted []string) ([][]float32, error)
	// Close releases the model after its active work has returned.
	Close() error
}
