// Package embedding implements local embedding backends.
package embedding

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"github.com/ipadroid/voxkite/pkg/speech"
)

const maxResponse = 4 << 20

// Allow room for profile prefixes above Core's 64 KiB raw input limit.
const maxFormattedBatch = 128 << 10

// LlamaCPPOptions supplies a caller-owned, already started llama-server endpoint.
// Release, when set, transfers one explicit release operation to Close.
type LlamaCPPOptions struct {
	Endpoint   string
	APIKey     string
	Release    func() error
	dimensions int
}

// LlamaCPP is a local embedding adapter. It does not start a process.
type LlamaCPP struct {
	endpoint   string
	key        string
	dimensions int
	client     *http.Client
	release    func() error
	once       sync.Once
	closeErr   error
}

var _ speech.EmbeddingModel = (*LlamaCPP)(nil)

// NewLlamaCPP creates an adapter for an HTTP endpoint on a literal loopback IP.
func NewLlamaCPP(o LlamaCPPOptions) (*LlamaCPP, error) {
	u, err := url.Parse(o.Endpoint)
	if err != nil || u.Scheme != "http" || u.User != nil || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") || !net.ParseIP(u.Hostname()).IsLoopback() || strings.ContainsAny(o.APIKey, "\r\n") {
		return nil, speech.NewError(speech.CodeInvalidArgument, "invalid local endpoint or credentials")
	}
	if o.dimensions == 0 {
		o.dimensions = 1024
	}
	return &LlamaCPP{dimensions: o.dimensions, endpoint: "http://" + u.Host, key: o.APIKey, release: o.Release, client: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

// Capabilities reports the native dimension and Core-supported profiles.
func (m *LlamaCPP) Capabilities() speech.EmbeddingCapabilities {
	return speech.EmbeddingCapabilities{NativeDimensions: m.dimensions, Dimensions: []int{m.dimensions}, Profiles: []speech.EmbeddingProfile{speech.EmbeddingRawV1, speech.EmbeddingRetrievalQueryV1, speech.EmbeddingRetrievalDocumentV1}}
}

func (m *LlamaCPP) post(ctx context.Context, path string, payload any, result any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return speech.NewError(speech.CodeInternal, "encode request failed")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.endpoint+path, bytes.NewReader(body))
	if err != nil {
		return speech.NewError(speech.CodeInternal, "create request failed")
	}
	req.Header.Set("Content-Type", "application/json")
	if m.key != "" {
		req.Header.Set("Authorization", "Bearer "+m.key)
	}
	resp, err := m.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return speech.NewError(speech.CodeUnavailable, "embedding endpoint unavailable")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return speech.NewError(speech.CodeUnavailable, "embedding endpoint rejected request")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return speech.NewError(speech.CodeUnavailable, "embedding response read failed")
	}
	if len(data) > maxResponse || json.Unmarshal(data, result) != nil {
		return speech.NewError(speech.CodeInternal, "invalid embedding response")
	}
	return nil
}

// CountTokens counts the IDs returned by /tokenize for the already formatted input.
// The pinned server embedding endpoint adds special tokens and parses them
// from input text; other server builds require independent verification.
func (m *LlamaCPP) CountTokens(ctx context.Context, formatted string) (int, error) {
	if len(formatted) > 64*1024 {
		return 0, speech.NewError(speech.CodeResourceExhausted, "input limit exceeded")
	}
	var result struct {
		Tokens []*int `json:"tokens"`
	}
	if err := m.post(ctx, "/tokenize", map[string]any{"content": formatted, "add_special": true, "parse_special": true}, &result); err != nil {
		return 0, err
	}
	if len(result.Tokens) == 0 {
		return 0, speech.NewError(speech.CodeInternal, "invalid token response")
	}
	for _, id := range result.Tokens {
		if id == nil || *id < 0 {
			return 0, speech.NewError(speech.CodeInternal, "invalid token response")
		}
	}
	return len(result.Tokens), nil
}

// Encode sends one bounded batch of already formatted inputs and orders results by index.
func (m *LlamaCPP) Encode(ctx context.Context, formatted []string) ([][]float32, error) {
	if len(formatted) == 0 || len(formatted) > 8 {
		return nil, speech.NewError(speech.CodeInvalidArgument, "invalid batch size")
	}
	size := 0
	for _, s := range formatted {
		if len(s) > maxFormattedBatch-size {
			return nil, speech.NewError(speech.CodeResourceExhausted, "input limit exceeded")
		}
		size += len(s)
	}
	var result struct {
		Data []struct {
			Index     *int              `json:"index"`
			Embedding []json.RawMessage `json:"embedding"`
		} `json:"data"`
	}
	if err := m.post(ctx, "/v1/embeddings", map[string]any{"input": formatted, "encoding_format": "float"}, &result); err != nil {
		return nil, err
	}
	if len(result.Data) != len(formatted) {
		return nil, speech.NewError(speech.CodeInternal, "invalid embedding batch")
	}
	vectors := make([][]float32, len(formatted))
	for _, entry := range result.Data {
		if entry.Index == nil || *entry.Index < 0 || *entry.Index >= len(vectors) || vectors[*entry.Index] != nil || len(entry.Embedding) != m.dimensions {
			return nil, speech.NewError(speech.CodeInternal, "invalid embedding shape")
		}
		vector := make([]float32, len(entry.Embedding))
		for i, raw := range entry.Embedding {
			var v float32
			if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) || json.Unmarshal(raw, &v) != nil || math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
				return nil, speech.NewError(speech.CodeInternal, "invalid embedding value")
			}
			vector[i] = v
		}
		vectors[*entry.Index] = vector
	}
	return vectors, nil
}

// Close invokes the optional transferred release once. The caller drains active
// requests before calling Close.
func (m *LlamaCPP) Close() error {
	m.once.Do(func() {
		if m.release != nil && m.release() != nil {
			m.closeErr = speech.NewError(speech.CodeInternal, "embedding release failed")
		}
	})
	return m.closeErr
}
