package protocol

import (
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/ipadroid/voxkite/pkg/speech"
)

const (
	// MaxEmbeddingPayloadBytes bounds the encoding request on the wire.
	MaxEmbeddingPayloadBytes = 128 << 10
	// MaxEmbeddingResultBytes leaves space in the IPC frame for its envelope.
	MaxEmbeddingResultBytes = 512 << 10
)

// RequestCancelPayload identifies the embedding command to cancel on this connection.
type RequestCancelPayload struct {
	TargetRequestID string `json:"target_request_id"`
}

// DecodeEmbedding decodes and bounds a standalone embedding batch.
func (e Envelope) DecodeEmbedding() (speech.EmbeddingRequest, error) {
	var wire struct {
		speech.EmbeddingRequest
		Dimensions json.RawMessage `json:"dimensions"`
	}
	if len(e.Payload) > MaxEmbeddingPayloadBytes {
		return speech.EmbeddingRequest{}, speech.ErrResourceExhausted
	}
	if !utf8.Valid(e.Payload) || json.Unmarshal(e.Payload, &wire) != nil {
		return speech.EmbeddingRequest{}, speech.ErrInvalidArgument
	}
	in := wire.EmbeddingRequest
	if wire.Dimensions != nil && (string(wire.Dimensions) == "null" || json.Unmarshal(wire.Dimensions, &in.Dimensions) != nil) {
		return speech.EmbeddingRequest{}, speech.ErrInvalidArgument
	}
	if !in.Profile.Valid() || in.Dimensions < 0 || len(in.Input) == 0 {
		return speech.EmbeddingRequest{}, speech.ErrInvalidArgument
	}
	if len(in.Model) > 4096 || len(in.Input) > 8 {
		return speech.EmbeddingRequest{}, speech.ErrResourceExhausted
	}
	if strings.TrimSpace(in.Model) == "" || strings.ContainsRune(in.Model, 0) {
		return speech.EmbeddingRequest{}, speech.ErrInvalidArgument
	}
	total := 0
	for _, item := range in.Input {
		total += len(item)
		if len(item) > 16<<10 || total > 64<<10 {
			return speech.EmbeddingRequest{}, speech.ErrResourceExhausted
		}
		if strings.TrimSpace(item) == "" || strings.ContainsRune(item, 0) {
			return speech.EmbeddingRequest{}, speech.ErrInvalidArgument
		}
	}
	return in, nil
}
