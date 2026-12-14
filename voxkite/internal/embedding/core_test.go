package embedding

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
)

type fakeModel struct {
	counts    []string
	encoded   [][]string
	vectors   [][]float32
	failAt    int
	cancel    context.CancelFunc
	tokens    int
	countErr  error
	encodeErr error
}

func (f *fakeModel) Capabilities() speech.EmbeddingCapabilities {
	return speech.EmbeddingCapabilities{NativeDimensions: 3, Dimensions: []int{3, 2}, Profiles: []speech.EmbeddingProfile{speech.EmbeddingRawV1, speech.EmbeddingRetrievalQueryV1, speech.EmbeddingRetrievalDocumentV1}}
}
func (f *fakeModel) CountTokens(ctx context.Context, s string) (int, error) {
	f.counts = append(f.counts, s)
	if f.cancel != nil {
		f.cancel()
	}
	if f.countErr != nil {
		return 0, f.countErr
	}
	if f.tokens != 0 {
		return f.tokens, nil
	}
	return 2, ctx.Err()
}
func (f *fakeModel) Encode(ctx context.Context, s []string) ([][]float32, error) {
	f.encoded = append(f.encoded, append([]string(nil), s...))
	if f.failAt == len(f.encoded) {
		if f.encodeErr != nil {
			return nil, f.encodeErr
		}
		return nil, errors.New("encode")
	}
	if f.vectors != nil {
		return f.vectors, nil
	}
	v := make([][]float32, len(s))
	for i := range v {
		v[i] = []float32{3, 4, 0}
	}
	return v, ctx.Err()
}
func (*fakeModel) Close() error { return nil }
func identity() Identity {
	return Identity{Model: "example-embedding", Version: "v1", EngineBuild: "b13051-fd214da4e", Tokenizer: "gguf-tokenizer-v1", Templates: "qwen3-embedding-v1", Pooling: "last", Projection: "identity", Normalization: "l2-f32-v1", Artifacts: []Artifact{{Path: "tokenizer.json", SHA256: strings.Repeat("0", 63) + "2"}, {Path: "model.gguf", SHA256: strings.Repeat("0", 63) + "1"}}}
}
func TestGolden(t *testing.T) {
	id := identity()
	digest, err := ArtifactDigest(id.Artifacts)
	if err != nil || digest != "4d130652a67ca2e33e7d732a0c2552817fad89fbe5e2f4cf6d34ff099f212e07" {
		t.Fatalf("digest %s %v", digest, err)
	}
	q, err := SpaceID(id, 1024, speech.EmbeddingRetrievalQueryV1)
	if err != nil || q != "vxs1:a7fe85eb4ceeee327fb04bbad8aef8471be0e0da1ecb0f08e9576145b80ed810" {
		t.Fatalf("space %s %v", q, err)
	}
	d, _ := SpaceID(id, 1024, speech.EmbeddingRetrievalDocumentV1)
	raw, _ := SpaceID(id, 1024, speech.EmbeddingRawV1)
	if q != d || q == raw {
		t.Fatal("profile families")
	}
}
func TestEmbed(t *testing.T) {
	f := &fakeModel{}
	c, err := New(identity(), f, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	r, err := c.Embed(context.Background(), speech.EmbeddingRequest{Model: "example-embedding", Input: []string{" a ", "b"}, Dimensions: 2, Profile: speech.EmbeddingRetrievalQueryV1})
	if err != nil {
		t.Fatal(err)
	}
	if len(f.counts) != 2 || f.counts[0] != "Instruct: Given a search query, retrieve relevant passages that answer the query\nQuery: a " || len(f.encoded) != 2 || r.Usage.PromptTokens != 4 || r.Usage.TotalTokens != 4 {
		t.Fatalf("unexpected response %#v %#v", r, f)
	}
	if math.Abs(float64(r.Embeddings[0][0])-0.6) > 1e-6 {
		t.Fatal(r.Embeddings)
	}
	r.Embeddings[0][0] = 0
	if r.Embeddings[1][0] == 0 {
		t.Fatal("aliased")
	}
}
func TestFailures(t *testing.T) {
	tests := []struct {
		name    string
		input   []string
		dim     int
		vectors [][]float32
		fail    int
	}{{"blank", []string{" "}, 0, nil, 0}, {"nul", []string{"a\x00"}, 0, nil, 0}, {"utf8", []string{"\xff"}, 0, nil, 0}, {"dim", []string{"a"}, 1, nil, 0}, {"shape", []string{"a"}, 0, [][]float32{{1}}, 0}, {"nan", []string{"a"}, 0, [][]float32{{float32(math.NaN()), 1, 1}}, 0}, {"zero", []string{"a"}, 0, [][]float32{{0, 0, 0}}, 0}, {"atomic", []string{"a", "b"}, 0, nil, 2}}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeModel{vectors: tt.vectors, failAt: tt.fail}
			c, _ := New(identity(), f, Limits{})
			r, err := c.Embed(context.Background(), speech.EmbeddingRequest{Model: "example-embedding", Input: tt.input, Dimensions: tt.dim, Profile: speech.EmbeddingRawV1})
			if err == nil || len(r.Embeddings) != 0 {
				t.Fatalf("%#v %v", r, err)
			}
		})
	}
}
func TestLimitsAndCancellation(t *testing.T) {
	f := &fakeModel{}
	c, err := New(identity(), f, Limits{MaxTokensPerText: 1})
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Embed(context.Background(), speech.EmbeddingRequest{Model: "example-embedding", Input: []string{"a"}, Profile: speech.EmbeddingRawV1})
	if err == nil || len(f.encoded) != 0 {
		t.Fatal("token limit")
	}
	ctx, cancel := context.WithCancel(context.Background())
	f = &fakeModel{cancel: cancel}
	c, _ = New(identity(), f, Limits{})
	_, err = c.Embed(ctx, speech.EmbeddingRequest{Model: "example-embedding", Input: []string{"a"}, Profile: speech.EmbeddingRawV1})
	if !errors.Is(err, context.Canceled) || len(f.encoded) != 0 {
		t.Fatalf("cancel %v", err)
	}
}

func TestIdentityChangesAndInvalidConfiguration(t *testing.T) {
	id := identity()
	baseline, err := SpaceID(id, 3, speech.EmbeddingRawV1)
	if err != nil {
		t.Fatal(err)
	}
	variants := []Identity{id, id, id}
	variants[0].Version = "v2"
	variants[1].EngineBuild = "other"
	variants[2].Artifacts = append([]Artifact(nil), id.Artifacts...)
	variants[2].Artifacts[0].SHA256 = strings.Repeat("a", 64)
	for _, v := range variants {
		got, err := SpaceID(v, 3, speech.EmbeddingRawV1)
		if err != nil || got == baseline {
			t.Fatalf("identity collision %s %v", got, err)
		}
	}
	other, _ := SpaceID(id, 2, speech.EmbeddingRawV1)
	if other == baseline {
		t.Fatal("dimension collision")
	}
	id.Templates = "unknown"
	if _, err := New(id, &fakeModel{}, Limits{}); err == nil {
		t.Fatal("unknown template accepted")
	}
	if _, err := New(identity(), &fakeModel{}, Limits{MaxBatch: 9}); err == nil {
		t.Fatal("raised limit accepted")
	}
}

func TestValidationBeforeEncoding(t *testing.T) {
	cases := []struct {
		input  []string
		limits Limits
	}{{nil, Limits{}}, {[]string{"a", "b"}, Limits{MaxBatch: 1}}, {[]string{"ab"}, Limits{MaxBytesPerText: 1}}, {[]string{"a", "b"}, Limits{MaxBytes: 1}}, {[]string{"a", "b"}, Limits{MaxTokens: 3}}}
	for _, tc := range cases {
		f := &fakeModel{}
		c, err := New(identity(), f, tc.limits)
		if err != nil {
			t.Fatal(err)
		}
		_, err = c.Embed(context.Background(), speech.EmbeddingRequest{Model: "example-embedding", Input: tc.input, Profile: speech.EmbeddingRawV1})
		if err == nil || len(f.encoded) != 0 {
			t.Fatalf("input %q encoded: %v", tc.input, err)
		}
	}
	f := &fakeModel{}
	c, _ := New(identity(), f, Limits{})
	_, err := c.Embed(context.Background(), speech.EmbeddingRequest{Model: "wrong", Input: []string{"a"}, Profile: speech.EmbeddingRawV1})
	if err == nil || len(f.counts) != 0 {
		t.Fatal("wrong model accepted")
	}
}

func TestRawDocumentAndOwnership(t *testing.T) {
	for _, p := range []speech.EmbeddingProfile{speech.EmbeddingRawV1, speech.EmbeddingRetrievalDocumentV1} {
		v := [][]float32{{3, 4, 0}}
		f := &fakeModel{vectors: v}
		c, _ := New(identity(), f, Limits{})
		input := []string{" 文本 \n"}
		r, err := c.Embed(context.Background(), speech.EmbeddingRequest{Model: "example-embedding", Input: input, Profile: p})
		if err != nil {
			t.Fatal(err)
		}
		if f.counts[0] != input[0] {
			t.Fatal("text changed")
		}
		v[0][0] = 0
		if r.Embeddings[0][0] == 0 {
			t.Fatal("result aliases model memory")
		}
	}
}

func TestMicrobatchAndAtomicFailure(t *testing.T) {
	sentinel := errors.New("backend failure")
	for _, fail := range []bool{false, true} {
		f := &fakeModel{}
		if fail {
			f.failAt = 2
			f.encodeErr = sentinel
		}
		c, err := New(identity(), f, Limits{MaxBatch: 3, Microbatch: 2})
		if err != nil {
			t.Fatal(err)
		}
		r, err := c.Embed(context.Background(), speech.EmbeddingRequest{Model: "example-embedding", Input: []string{"a", "b", "c"}, Profile: speech.EmbeddingRawV1})
		if len(f.encoded) != 2 || strings.Join(f.encoded[0], ",") != "a,b" || strings.Join(f.encoded[1], ",") != "c" {
			t.Fatalf("batches: %v", f.encoded)
		}
		if fail {
			if !errors.Is(err, sentinel) || len(r.Embeddings) != 0 || r.Usage != nil {
				t.Fatalf("partial response: %#v %v", r, err)
			}
		} else if err != nil || len(r.Embeddings) != 3 {
			t.Fatalf("response: %#v %v", r, err)
		}
	}
	if _, err := New(identity(), &fakeModel{}, Limits{MaxBatch: 2, Microbatch: 3}); err == nil {
		t.Fatal("microbatch exceeds max batch")
	}
}

func TestErrorCodes(t *testing.T) {
	req := speech.EmbeddingRequest{Model: "example-embedding", Input: []string{"a"}, Profile: speech.EmbeddingRawV1}
	cases := []struct {
		name   string
		req    speech.EmbeddingRequest
		limits Limits
		model  *fakeModel
		code   speech.Code
	}{
		{"invalid input", speech.EmbeddingRequest{Model: "example-embedding", Input: []string{" "}, Profile: speech.EmbeddingRawV1}, Limits{}, &fakeModel{}, speech.CodeInvalidArgument},
		{"batch quota", speech.EmbeddingRequest{Model: "example-embedding", Input: []string{"a", "b"}, Profile: speech.EmbeddingRawV1}, Limits{MaxBatch: 1}, &fakeModel{}, speech.CodeResourceExhausted},
		{"byte quota", speech.EmbeddingRequest{Model: "example-embedding", Input: []string{"ab"}, Profile: speech.EmbeddingRawV1}, Limits{MaxBytes: 1}, &fakeModel{}, speech.CodeResourceExhausted},
		{"token quota", req, Limits{MaxTokensPerText: 1}, &fakeModel{}, speech.CodeResourceExhausted},
		{"dimension", speech.EmbeddingRequest{Model: "example-embedding", Input: []string{"a"}, Profile: speech.EmbeddingRawV1, Dimensions: 1}, Limits{}, &fakeModel{}, speech.CodeUnsupported},
		{"backend vector", req, Limits{}, &fakeModel{vectors: [][]float32{{0, 0, 0}}}, speech.CodeInternal},
		{"backend tokens", req, Limits{}, &fakeModel{tokens: -1}, speech.CodeInternal},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, err := New(identity(), tc.model, tc.limits)
			if err != nil {
				t.Fatal(err)
			}
			_, err = c.Embed(context.Background(), tc.req)
			if got := speech.CodeOf(err); got != tc.code {
				t.Fatalf("got %s, want %s: %v", got, tc.code, err)
			}
		})
	}
	sentinel := errors.New("tokenizer failure")
	c, _ := New(identity(), &fakeModel{countErr: sentinel}, Limits{})
	_, err := c.Embed(context.Background(), req)
	if !errors.Is(err, sentinel) {
		t.Fatalf("lost cause: %v", err)
	}
}

func TestEmbeddingGemmaProfileFormatting(t *testing.T) {
	for profile, want := range map[speech.EmbeddingProfile]string{
		speech.EmbeddingRawV1:               "weather",
		speech.EmbeddingRetrievalQueryV1:    "task: search result | query: weather",
		speech.EmbeddingRetrievalDocumentV1: "title: none | text: weather",
	} {
		if got := formatInput("embeddinggemma-v1", profile, "weather"); got != want {
			t.Errorf("%s: got %q, want %q", profile, got, want)
		}
	}
}
