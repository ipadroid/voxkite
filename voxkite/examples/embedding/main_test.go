package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/ipadroid/voxkite/pkg/client"
	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestSearch(t *testing.T) {
	for _, variant := range []string{"ok", "space", "dimension", "count"} {
		t.Run(variant, func(t *testing.T) {
			var sizes []int
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/embedding/encode" || r.Header.Get("Authorization") != "Bearer secret" {
					t.Errorf("unexpected request: %s %q", r.URL.Path, r.Header.Get("Authorization"))
				}
				var req speech.EmbeddingRequest
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
					return
				}
				sizes = append(sizes, len(req.Input))
				want := speech.EmbeddingRetrievalDocumentV1
				if len(sizes) == 4 {
					want = speech.EmbeddingRetrievalQueryV1
				}
				if req.Profile != want || req.Model != "model" {
					t.Errorf("request profile/model: %+v", req)
				}
				dim, space := 2, "space"
				if len(sizes) == 4 && variant == "space" {
					space = "other"
				}
				if len(sizes) == 4 && variant == "dimension" {
					dim = 3
				}
				n := len(req.Input)
				if len(sizes) == 2 && variant == "count" {
					n--
				}
				vectors := make([][]float32, n)
				for i := range vectors {
					vectors[i] = make([]float32, dim)
					vectors[i][0] = 1
					if len(sizes) == 1 && i == 0 {
						vectors[i][0] = 0
						vectors[i][1] = 1
					}
				}
				if err := json.NewEncoder(w).Encode(speech.EmbeddingResponse{Model: req.Model, Version: "v", VectorSpaceID: space, Profile: req.Profile, Dimensions: dim, Embeddings: vectors}); err != nil {
					t.Error(err)
				}
			}))
			defer s.Close()
			c, err := client.New(client.Options{Endpoint: s.URL, Token: func(context.Context) (string, error) { return "secret", nil }})
			if err != nil {
				t.Fatal(err)
			}
			got, err := search(context.Background(), c, "model", "query")
			if variant != "ok" {
				if err == nil || len(got) != 0 {
					t.Fatalf("expected rejection, got %v %v", got, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(sizes, []int{8, 8, 4, 1}) {
				t.Fatalf("batches %v", sizes)
			}
			if len(got) != 3 || got[0].tool.ID != tools[1].ID || got[1].tool.ID != tools[2].ID || got[2].tool.ID != tools[3].ID {
				t.Fatalf("unstable ranking: %+v", got)
			}
		})
	}
}

func TestCancellation(t *testing.T) {
	c, err := client.New(client.Options{Endpoint: "http://localhost", Token: func(context.Context) (string, error) { return "secret", nil }})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	got, err := search(ctx, c, "model", "query")
	if err == nil || len(got) != 0 {
		t.Fatalf("expected cancellation: %v %v", got, err)
	}
}

func TestAnonymousTransport(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("unexpected authorization header")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer s.Close()
	c := &http.Client{Transport: anonymousTransport{http.DefaultTransport}}
	req, err := http.NewRequest(http.MethodGet, s.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer anonymous")
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if err := resp.Body.Close(); err != nil {
		t.Fatal(err)
	}
	if req.Header.Get("Authorization") != "Bearer anonymous" {
		t.Fatal("original request modified")
	}
}
