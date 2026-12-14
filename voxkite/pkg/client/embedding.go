package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// Embed sends a bounded batch to the native embedding endpoint.
func (c *Client) Embed(ctx context.Context, in speech.EmbeddingRequest) (speech.EmbeddingResponse, error) {
	var zero speech.EmbeddingResponse
	ctx, cancel := c.requestContext(ctx)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	invalid := func() (speech.EmbeddingResponse, error) {
		return zero, speech.NewError(speech.CodeInvalidArgument, "invalid embedding request")
	}
	if strings.TrimSpace(in.Model) == "" || len(in.Model) > 4096 || !utf8.ValidString(in.Model) || strings.ContainsRune(in.Model, 0) || !in.Profile.Valid() || in.Dimensions < 0 || len(in.Input) == 0 || len(in.Input) > 8 {
		return invalid()
	}
	total := 0
	for _, s := range in.Input {
		total += len(s)
		if len(s) > 16*1024 || strings.TrimSpace(s) == "" || !utf8.ValidString(s) || strings.ContainsRune(s, 0) {
			return invalid()
		}
	}
	if total > 64*1024 {
		return invalid()
	}
	body, err := json.Marshal(in)
	if err != nil || len(body) > 128*1024 {
		return invalid()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpointURL("v1/embedding/encode").String(), bytes.NewReader(body))
	if err != nil {
		return zero, speech.NewError(speech.CodeInternal, "request failed")
	}
	req.Header.Set("Content-Type", "application/json")
	if err = c.authorize(req); err != nil {
		return zero, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return zero, ctx.Err()
		}
		if errors.Is(err, context.Canceled) {
			return zero, context.Canceled
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return zero, context.DeadlineExceeded
		}
		return zero, speech.NewError(speech.CodeUnavailable, "connection failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		err = decodeHTTPError(resp)
		if ctx.Err() != nil {
			return zero, ctx.Err()
		}
		return zero, err
	}
	var raw json.RawMessage
	err = readJSON(resp.Body, &raw)
	if ctx.Err() != nil {
		return zero, ctx.Err()
	}
	bad := func() (speech.EmbeddingResponse, error) {
		return zero, speech.NewError(speech.CodeInternal, "invalid response")
	}
	var fields map[string]json.RawMessage
	var result speech.EmbeddingResponse
	if err != nil || json.Unmarshal(raw, &fields) != nil || json.Unmarshal(raw, &result) != nil {
		return bad()
	}
	for _, key := range []string{"model", "version", "vector_space_id", "profile", "dimensions", "embeddings"} {
		if len(fields[key]) == 0 || string(fields[key]) == "null" {
			return bad()
		}
	}
	if result.Model != in.Model || strings.TrimSpace(result.Version) == "" || strings.TrimSpace(result.VectorSpaceID) == "" || result.Profile != in.Profile || result.Dimensions <= 0 || (in.Dimensions != 0 && result.Dimensions != in.Dimensions) || len(result.Embeddings) != len(in.Input) {
		return bad()
	}
	var vectors [][]json.RawMessage
	if json.Unmarshal(fields["embeddings"], &vectors) != nil || len(vectors) != len(in.Input) {
		return bad()
	}
	for i, v := range result.Embeddings {
		if len(v) != result.Dimensions || len(vectors[i]) != result.Dimensions {
			return bad()
		}
		for j, n := range v {
			if string(vectors[i][j]) == "null" || math.IsNaN(float64(n)) || math.IsInf(float64(n), 0) {
				return bad()
			}
		}
	}
	if u, ok := fields["usage"]; ok {
		var f map[string]json.RawMessage
		if string(u) == "null" || json.Unmarshal(u, &f) != nil || result.Usage == nil || len(f["prompt_tokens"]) == 0 || string(f["prompt_tokens"]) == "null" || len(f["total_tokens"]) == 0 || string(f["total_tokens"]) == "null" || result.Usage.PromptTokens < 0 || result.Usage.TotalTokens < 0 {
			return bad()
		}
	}
	return result, nil
}
