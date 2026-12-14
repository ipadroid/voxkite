package remote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestEmbeddingLifecycle(t *testing.T) {
	var calls atomic.Int32
	req := speech.EmbeddingRequest{Model: "m", Input: []string{"hello"}, Profile: speech.EmbeddingRawV1, Dimensions: 2}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			fmt.Fprint(w, catalog)
		case "/v1/embedding/encode":
			calls.Add(1)
			var got speech.EmbeddingRequest
			if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer token" {
				t.Errorf("request: %s %s", r.Method, r.Header.Get("Authorization"))
			}
			if err := json.NewDecoder(r.Body).Decode(&got); err != nil || !reflect.DeepEqual(got, req) {
				t.Errorf("request body: %+v, %v", got, err)
			}
			fmt.Fprint(w, `{"model":"m","version":"v","vector_space_id":"s","profile":"raw-v1","dimensions":2,"embeddings":[[1,2]]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	rt, err := New(options(srv.URL))
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	if _, err = rt.Embed(context.Background(), req); !errors.Is(err, speech.ErrUnavailable) {
		t.Fatalf("before start: %v", err)
	}
	if calls.Load() != 0 {
		t.Fatal("request before start")
	}
	if err = rt.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, err := rt.Embed(context.Background(), req)
	if err != nil || !reflect.DeepEqual(got.Embeddings, [][]float32{{1, 2}}) || got.VectorSpaceID != "s" {
		t.Fatalf("result: %+v, %v", got, err)
	}
	if err = rt.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err = rt.Embed(context.Background(), req); !errors.Is(err, speech.ErrUnavailable) {
		t.Fatalf("after close: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("calls: %d", calls.Load())
	}
}

func TestEmbeddingMissingEndpointPreservesErrorAndLegacyPaths(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			fmt.Fprint(w, catalog)
			return
		}
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"error":{"code":"MODEL_NOT_FOUND","request_id":"missing-model"}}`)
	}))
	defer srv.Close()
	rt, err := New(options(srv.URL))
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	if err = rt.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if caps, err := rt.Capabilities(context.Background()); err != nil || caps.Mode != "remote" || len(caps.Models) != 0 {
		t.Fatalf("capabilities: %+v %v", caps, err)
	}
	_, err = rt.Embed(context.Background(), speech.EmbeddingRequest{Model: "missing", Input: []string{"x"}, Profile: speech.EmbeddingRawV1})
	var typed *speech.Error
	if !errors.As(err, &typed) || typed.Code != speech.CodeModelNotFound || typed.RequestID != "missing-model" {
		t.Fatalf("404: %#v", err)
	}
	if _, err = rt.Capabilities(context.Background()); err != nil {
		t.Fatalf("legacy path after 404: %v", err)
	}
}

func TestEmbeddingCancellation(t *testing.T) {
	for _, closeRuntime := range []bool{false, true} {
		t.Run(fmt.Sprintf("close=%t", closeRuntime), func(t *testing.T) {
			entered := make(chan struct{})
			exited := make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/models" {
					fmt.Fprint(w, catalog)
					return
				}
				if _, err := io.Copy(io.Discard, r.Body); err != nil {
					t.Error(err)
					return
				}
				close(entered)
				<-r.Context().Done()
				close(exited)
			}))
			defer srv.Close()
			rt, err := New(options(srv.URL))
			if err != nil {
				t.Fatal(err)
			}
			defer rt.Close()
			if err = rt.Start(context.Background()); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			result := make(chan error, 1)
			go func() {
				_, err := rt.Embed(ctx, speech.EmbeddingRequest{Model: "m", Input: []string{"x"}, Profile: speech.EmbeddingRawV1})
				result <- err
			}()
			select {
			case <-entered:
			case <-time.After(time.Second):
				t.Fatal("request did not start")
			}
			if closeRuntime {
				if err := rt.Close(); err != nil {
					t.Fatal(err)
				}
			} else {
				cancel()
			}
			select {
			case err := <-result:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("cancellation: %v", err)
				}
			case <-time.After(time.Second):
				t.Fatal("request did not cancel")
			}
			select {
			case <-exited:
			case <-time.After(time.Second):
				t.Fatal("server did not observe cancellation")
			}
		})
	}
}
