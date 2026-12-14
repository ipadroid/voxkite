// Command embedding demonstrates in-memory retrieval against an explicitly configured service.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"math"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"strings"
	"time"

	"github.com/ipadroid/voxkite/pkg/client"
	"github.com/ipadroid/voxkite/pkg/speech"
)

type tool struct{ ID, Description string }
type match struct {
	tool  tool
	score float64
}

var tools = []tool{
	{"calendar", "Find events on a calendar"}, {"weather", "Check the weather forecast"},
	{"calculator", "Calculate arithmetic expressions"}, {"dictionary", "Look up word definitions"},
	{"translate", "Translate text between languages"}, {"clock", "Find the current time in a city"},
	{"timer", "Set a countdown timer"}, {"notes", "Search personal notes"},
	{"contacts", "Find a contact by name"}, {"maps", "Find a location on a map"},
	{"directions", "Get directions between places"}, {"recipes", "Search recipes by ingredient"},
	{"books", "Find books by title or author"}, {"music", "Search a music catalog"},
	{"photos", "Find photos by date"}, {"files", "Search files by name"},
	{"tasks", "List outstanding tasks"}, {"currency", "Convert between currencies"},
	{"units", "Convert units of measurement"}, {"news", "Find recent news articles"},
}

func search(ctx context.Context, c *client.Client, model, query string) ([]match, error) {
	var space string
	var dim int
	var documents [][]float32
	encode := func(input []string, profile speech.EmbeddingProfile) ([][]float32, error) {
		response, err := c.Embed(ctx, speech.EmbeddingRequest{Model: model, Input: input, Profile: profile})
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(response.VectorSpaceID) == "" || response.Dimensions <= 0 || len(response.Embeddings) != len(input) {
			return nil, errors.New("invalid embedding response")
		}
		if space == "" {
			space, dim = response.VectorSpaceID, response.Dimensions
		}
		if response.VectorSpaceID != space || response.Dimensions != dim {
			return nil, errors.New("embedding space or dimension mismatch")
		}
		for _, vector := range response.Embeddings {
			if len(vector) != dim {
				return nil, errors.New("embedding dimension mismatch")
			}
		}
		return response.Embeddings, nil
	}
	for start := 0; start < len(tools); start += 8 {
		end := start + 8
		if end > len(tools) {
			end = len(tools)
		}
		input := make([]string, 0, end-start)
		for _, item := range tools[start:end] {
			input = append(input, item.Description)
		}
		vectors, err := encode(input, speech.EmbeddingRetrievalDocumentV1)
		if err != nil {
			return nil, err
		}
		documents = append(documents, vectors...)
	}
	vectors, err := encode([]string{query}, speech.EmbeddingRetrievalQueryV1)
	if err != nil {
		return nil, err
	}
	results := make([]match, 0, len(tools))
	for i, vector := range documents {
		var dot, a, b float64
		for j, x := range vector {
			y := float64(vectors[0][j])
			v := float64(x)
			dot += v * y
			a += v * v
			b += y * y
		}
		if a == 0 || b == 0 {
			return nil, errors.New("cannot rank a zero vector")
		}
		results = append(results, match{tools[i], dot / (math.Sqrt(a) * math.Sqrt(b))})
	}
	sort.SliceStable(results, func(i, j int) bool { return results[i].score > results[j].score })
	if len(results) > 3 {
		results = results[:3]
	}
	return results, nil
}

type anonymousTransport struct{ base http.RoundTripper }

func (t anonymousTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	clone := r.Clone(r.Context())
	clone.Header = r.Header.Clone()
	clone.Header.Del("Authorization")
	return t.base.RoundTrip(clone)
}

func run() error {
	endpoint := flag.String("endpoint", "", "explicit service base URL")
	model := flag.String("model", "", "embedding model ID")
	query := flag.String("query", "", "search query")
	flag.Parse()
	if strings.TrimSpace(*endpoint) == "" || strings.TrimSpace(*model) == "" || strings.TrimSpace(*query) == "" {
		return errors.New("endpoint, model and query are required")
	}
	token := os.Getenv("VOXKITE_TOKEN")
	opts := client.Options{Endpoint: *endpoint, Token: func(context.Context) (string, error) { return token, nil }}
	if token == "" {
		opts.Token = func(context.Context) (string, error) { return "anonymous", nil }
		opts.HTTPClient = &http.Client{Transport: anonymousTransport{http.DefaultTransport}}
	}
	c, err := client.New(opts)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	matches, err := search(ctx, c, *model, *query)
	if err != nil {
		return err
	}
	for _, m := range matches {
		fmt.Printf("%s\t%s\t%.4f\n", m.tool.ID, m.tool.Description, m.score)
	}
	return nil
}
func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "embedding search failed:", err)
		os.Exit(1)
	}
}
