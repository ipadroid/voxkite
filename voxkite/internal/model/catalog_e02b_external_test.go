package model_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/runtime/embedded"
)

func TestE02CatalogResolverRequiresLocalInstallation(t *testing.T) {
	c, err := model.Load(filepath.Join("..", "..", "models", "catalog.json"))
	if err != nil {
		t.Fatal(err)
	}
	store, err := model.NewStore(model.StoreOptions{Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"qwen3.5-0.8b-q4-k-m", "qwen3-embedding-0.6b-q8_0"} {
		for _, policy := range []model.Policy{{}, {AllowUnverified: true}} {
			resolver := embedded.CatalogResolver{Catalog: c, Store: store, Policy: policy}
			want := speech.CodeForbidden
			if policy.AllowUnverified {
				want = speech.CodeModelNotFound
			}
			if _, err := resolver.Resolve(context.Background(), id); speech.CodeOf(err) != want {
				t.Errorf("Resolve(%s, %+v): %v", id, policy, err)
			}
		}
	}
}
