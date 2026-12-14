// Package embedding implements the provider-independent embedding core.
package embedding

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// Artifact identifies a verified model artifact using its manifest path and digest.
type Artifact struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

// Identity contains the resolved, verified identity of a loaded model.
type Identity struct {
	Model, Version, EngineBuild, Tokenizer, Templates, Pooling, Projection, Normalization string
	Artifacts                                                                             []Artifact
}

// Limits restricts resource use; zero selects the default. Maximum limits may only be lowered.
// Microbatch limits the number of inputs per Encode call; its default is one.
type Limits struct{ MaxBatch, MaxBytesPerText, MaxBytes, MaxTokensPerText, MaxTokens, Microbatch int }

// Core validates requests and outputs for one resolved model. The caller serializes use of the model.
type Core struct {
	identity Identity
	model    speech.EmbeddingModel
	limits   Limits
}

// ArtifactDigest hashes artifacts in canonical path order without modifying the input.
func ArtifactDigest(artifacts []Artifact) (string, error) {
	if len(artifacts) == 0 {
		return "", errors.New("no artifacts")
	}
	a := append([]Artifact(nil), artifacts...)
	sort.Slice(a, func(i, j int) bool { return a[i].Path < a[j].Path })
	for i, v := range a {
		if v.Path == "" || !utf8.ValidString(v.Path) || strings.Contains(v.Path, "\\") || (i > 0 && a[i-1].Path == v.Path) || len(v.SHA256) != 64 || strings.ToLower(v.SHA256) != v.SHA256 {
			return "", errors.New("invalid artifact")
		}
		if _, err := hex.DecodeString(v.SHA256); err != nil {
			return "", fmt.Errorf("invalid artifact digest: %w", err)
		}
	}
	b, err := json.Marshal(a)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// SpaceID calculates the frozen vector-space identity for a profile and output dimension.
func SpaceID(id Identity, dimensions int, profile speech.EmbeddingProfile) (string, error) {
	if !profile.Valid() || dimensions <= 0 {
		return "", errors.New("invalid space parameters")
	}
	digest, err := ArtifactDigest(id.Artifacts)
	if err != nil {
		return "", err
	}
	for _, v := range []string{id.Model, id.Version, id.EngineBuild, id.Tokenizer, id.Templates, id.Pooling, id.Projection, id.Normalization} {
		if v == "" || !utf8.ValidString(v) {
			return "", errors.New("invalid identity")
		}
	}
	family := "retrieval-v1"
	if profile == speech.EmbeddingRawV1 {
		family = "raw-v1"
	}
	v := struct {
		Schema         string `json:"schema"`
		Model          string `json:"model"`
		Version        string `json:"version"`
		ArtifactDigest string `json:"artifact_digest"`
		EngineBuild    string `json:"engine_build"`
		Tokenizer      string `json:"tokenizer"`
		Templates      string `json:"templates"`
		Pooling        string `json:"pooling"`
		Projection     string `json:"projection"`
		Normalization  string `json:"normalization"`
		Dimensions     int    `json:"dimensions"`
		ProfileFamily  string `json:"profile_family"`
	}{"vxs1", id.Model, id.Version, digest, id.EngineBuild, id.Tokenizer, id.Templates, id.Pooling, id.Projection, id.Normalization, dimensions, family}
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return "vxs1:" + hex.EncodeToString(sum[:]), nil
}

// New constructs a core from a resolved identity and its loaded model.
func New(id Identity, model speech.EmbeddingModel, limits Limits) (*Core, error) {
	if model == nil || (id.Templates != "qwen3-embedding-v1" && id.Templates != "embeddinggemma-v1") || id.Normalization != "l2-f32-v1" {
		return nil, errors.New("unsupported model configuration")
	}
	if _, err := SpaceID(id, 1, speech.EmbeddingRawV1); err != nil {
		return nil, err
	}
	defaults := []int{8, 16 * 1024, 64 * 1024, 1024, 4096, 1}
	vals := []*int{&limits.MaxBatch, &limits.MaxBytesPerText, &limits.MaxBytes, &limits.MaxTokensPerText, &limits.MaxTokens}
	for i, p := range vals {
		if *p == 0 {
			*p = defaults[i]
		} else if *p < 0 || *p > defaults[i] {
			return nil, errors.New("invalid limits")
		}
	}
	if limits.Microbatch == 0 {
		limits.Microbatch = 1
	} else if limits.Microbatch < 0 || limits.Microbatch > limits.MaxBatch {
		return nil, errors.New("invalid microbatch limit")
	}
	id.Artifacts = append([]Artifact(nil), id.Artifacts...)
	return &Core{id, model, limits}, nil
}

// Embed validates and encodes the complete request atomically in input order.
func (c *Core) Embed(ctx context.Context, req speech.EmbeddingRequest) (speech.EmbeddingResponse, error) {
	var empty speech.EmbeddingResponse
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if req.Model != c.identity.Model || !req.Profile.Valid() || len(req.Input) == 0 {
		return empty, speech.NewError(speech.CodeInvalidArgument, "invalid request")
	}
	if len(req.Input) > c.limits.MaxBatch {
		return empty, speech.NewError(speech.CodeResourceExhausted, "batch limit exceeded")
	}
	cap := c.model.Capabilities()
	if cap.NativeDimensions <= 0 {
		return empty, errors.New("invalid native dimension")
	}
	supported := false
	for _, p := range cap.Profiles {
		if p == req.Profile {
			supported = true
		}
	}
	if !supported {
		return empty, speech.NewError(speech.CodeUnsupported, "unsupported profile")
	}
	dim := req.Dimensions
	if dim == 0 {
		dim = cap.NativeDimensions
	}
	supported = false
	for _, d := range cap.Dimensions {
		if d == dim {
			supported = true
		}
	}
	if !supported || dim <= 0 || dim > cap.NativeDimensions {
		return empty, speech.NewError(speech.CodeUnsupported, "unsupported dimension")
	}
	formatted := make([]string, len(req.Input))
	totalBytes := 0
	for i, s := range req.Input {
		if !utf8.ValidString(s) || strings.ContainsRune(s, 0) || strings.TrimSpace(s) == "" {
			return empty, speech.NewError(speech.CodeInvalidArgument, "invalid text")
		}
		if len(s) > c.limits.MaxBytesPerText {
			return empty, speech.NewError(speech.CodeResourceExhausted, "text bytes exceeded")
		}
		totalBytes += len(s)
		if totalBytes > c.limits.MaxBytes {
			return empty, speech.NewError(speech.CodeResourceExhausted, "batch bytes exceeded")
		}
		formatted[i] = formatInput(c.identity.Templates, req.Profile, s)
	}
	total := 0
	for _, s := range formatted {
		if err := ctx.Err(); err != nil {
			return empty, err
		}
		n, err := c.model.CountTokens(ctx, s)
		if err != nil {
			return empty, err
		}
		if err = ctx.Err(); err != nil {
			return empty, err
		}
		if n <= 0 {
			return empty, speech.NewError(speech.CodeInternal, "invalid token count")
		}
		if n > c.limits.MaxTokensPerText || n > c.limits.MaxTokens-total {
			return empty, speech.NewError(speech.CodeResourceExhausted, "token limit exceeded")
		}
		total += n
	}
	space, err := SpaceID(c.identity, dim, req.Profile)
	if err != nil {
		return empty, err
	}
	result := make([][]float32, 0, len(formatted))
	for start := 0; start < len(formatted); start += c.limits.Microbatch {
		if err := ctx.Err(); err != nil {
			return empty, err
		}
		end := start + c.limits.Microbatch
		if end > len(formatted) {
			end = len(formatted)
		}
		vectors, err := c.model.Encode(ctx, append([]string(nil), formatted[start:end]...))
		if err != nil {
			return empty, err
		}
		if err = ctx.Err(); err != nil {
			return empty, err
		}
		if len(vectors) != end-start {
			return empty, errors.New("invalid vector count")
		}
		for _, v := range vectors {
			if len(v) != cap.NativeDimensions {
				return empty, errors.New("invalid vector shape")
			}
			for _, x := range v {
				if math.IsNaN(float64(x)) || math.IsInf(float64(x), 0) {
					return empty, errors.New("non-finite vector")
				}
			}
			norm := 0.0
			for _, x := range v[:dim] {
				norm += float64(x) * float64(x)
			}
			if norm == 0 || math.IsInf(norm, 0) {
				return empty, errors.New("invalid vector norm")
			}
			norm = math.Sqrt(norm)
			out := make([]float32, dim)
			for i, x := range v[:dim] {
				out[i] = float32(float64(x) / norm)
			}
			result = append(result, out)
		}
	}
	return speech.EmbeddingResponse{Model: c.identity.Model, Version: c.identity.Version, VectorSpaceID: space, Profile: req.Profile, Dimensions: dim, Embeddings: result, Usage: &speech.EmbeddingUsage{PromptTokens: total, TotalTokens: total}}, nil
}

func formatInput(template string, profile speech.EmbeddingProfile, text string) string {
	if template == "embeddinggemma-v1" {
		switch profile {
		case speech.EmbeddingRetrievalQueryV1:
			return "task: search result | query: " + text
		case speech.EmbeddingRetrievalDocumentV1:
			return "title: none | text: " + text
		}
	} else if profile == speech.EmbeddingRetrievalQueryV1 {
		return "Instruct: Given a search query, retrieve relevant passages that answer the query\nQuery:" + text
	}
	return text
}
