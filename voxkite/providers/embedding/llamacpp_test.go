package embedding

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestLlamaProtocolAndOrder(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" {
			t.Error("missing authorization")
		}
		var body map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		switch r.URL.Path {
		case "/tokenize":
			if string(body["add_special"]) != "true" || string(body["parse_special"]) != "true" {
				t.Error("expected explicit tokenize flags")
			}
			var content string
			_ = json.Unmarshal(body["content"], &content)
			if content != "formatted" {
				t.Errorf("content %q", content)
			}
			fmt.Fprint(w, `{"tokens":[1,2,3]}`)
		case "/v1/embeddings":
			var input []string
			_ = json.Unmarshal(body["input"], &input)
			if len(input) != 2 || input[0] != "first" || input[1] != "second" {
				t.Errorf("input %v", input)
			}
			a := make([]float32, 1024)
			b := make([]float32, 1024)
			a[0] = 1
			b[0] = 2
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"index": 1, "embedding": b}, map[string]any{"index": 0, "embedding": a}}})
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer s.Close()
	m, err := NewLlamaCPP(LlamaCPPOptions{Endpoint: s.URL, APIKey: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	n, err := m.CountTokens(context.Background(), "formatted")
	if err != nil || n != 3 {
		t.Fatalf("count %d: %v", n, err)
	}
	v, err := m.Encode(context.Background(), []string{"first", "second"})
	if err != nil || len(v) != 2 || v[0][0] != 1 || v[1][0] != 2 {
		t.Fatalf("vectors %v: %v", len(v), err)
	}
}

func TestLlamaRejectsInvalidResponses(t *testing.T) {
	for _, body := range []string{`{"data":[]}`, `{"data":[{"index":0,"embedding":[1]}]}`, `{"data":[{"index":-1,"embedding":[]}]}`, `{"data":null}`, `not json`, strings.Repeat("x", 5<<20)} {
		t.Run(fmt.Sprint(len(body), body[:min(len(body), 12)]), func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, body) }))
			defer s.Close()
			m, err := NewLlamaCPP(LlamaCPPOptions{Endpoint: s.URL})
			if err != nil {
				t.Fatal(err)
			}
			v, err := m.Encode(context.Background(), []string{"sensitive text"})
			if v != nil || !errors.Is(err, speech.ErrInternal) || strings.Contains(err.Error(), "sensitive") {
				t.Fatalf("%v %v", v, err)
			}
		})
	}
}

func TestLlamaCancellationAndRelease(t *testing.T) {
	calls := 0
	m, err := NewLlamaCPP(LlamaCPPOptions{Endpoint: "http://127.0.0.1:1", Release: func() error { calls++; return nil }})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = m.CountTokens(ctx, "secret text")
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err = m.Close(); err != nil {
		t.Fatal(err)
	}
	if err = m.Close(); err != nil || calls != 1 {
		t.Fatalf("%d %v", calls, err)
	}
}

func TestLlamaDuplicateIndexAndRedirect(t *testing.T) {
	vector := make([]float32, 1024)
	t.Run("duplicate", func(t *testing.T) {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"index": 0, "embedding": vector}, map[string]any{"index": 0, "embedding": vector}}})
		}))
		defer s.Close()
		m, err := NewLlamaCPP(LlamaCPPOptions{Endpoint: s.URL})
		if err != nil {
			t.Fatal(err)
		}
		v, err := m.Encode(context.Background(), []string{"a", "b"})
		if v != nil || !errors.Is(err, speech.ErrInternal) {
			t.Fatalf("%v %v", v, err)
		}
	})
	t.Run("redirect", func(t *testing.T) {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "http://example.com/secret", http.StatusFound)
		}))
		defer s.Close()
		m, err := NewLlamaCPP(LlamaCPPOptions{Endpoint: s.URL, APIKey: "secret"})
		if err != nil {
			t.Fatal(err)
		}
		_, err = m.CountTokens(context.Background(), "private text")
		if !errors.Is(err, speech.ErrUnavailable) || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "private") {
			t.Fatal(err)
		}
	})
	if _, err := NewLlamaCPP(LlamaCPPOptions{Endpoint: "http://example.com"}); !errors.Is(err, speech.ErrInvalidArgument) {
		t.Fatal(err)
	}
}

func TestLlamaAcceptsFormattedBatchAtCoreByteLimit(t *testing.T) {
	vector := make([]float32, 1024)
	vector[0] = 1
	output := make([]map[string]any, 4)
	for i := range output {
		output[i] = map[string]any{"index": i, "embedding": vector}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewEncoder(w).Encode(map[string]any{"data": output}); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	model, err := NewLlamaCPP(LlamaCPPOptions{Endpoint: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	formatted := "Query:" + strings.Repeat("a", 16*1024)
	vectors, err := model.Encode(context.Background(), []string{formatted, formatted, formatted, formatted})
	if err != nil || len(vectors) != len(output) {
		t.Fatalf("got %d vectors, error: %v", len(vectors), err)
	}
}

func TestLlamaRejectsInvalidTokenIDs(t *testing.T) {
	for _, body := range []string{`{"tokens":[null]}`, `{"tokens":[-1]}`} {
		t.Run(body, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprint(w, body)
			}))
			defer server.Close()
			model, err := NewLlamaCPP(LlamaCPPOptions{Endpoint: server.URL})
			if err != nil {
				t.Fatal(err)
			}
			count, err := model.CountTokens(context.Background(), "formatted")
			if count != 0 || !errors.Is(err, speech.ErrInternal) {
				t.Fatalf("got %d tokens, error: %v", count, err)
			}
		})
	}
}
