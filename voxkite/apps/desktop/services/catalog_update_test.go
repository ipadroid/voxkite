package services

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/ipadroid/voxkite/internal/model"
)

func TestDesktopCatalogOverlayUsesOneVerifiedSnapshot(t *testing.T) {
	path, err := filepath.Abs(filepath.Join("..", "..", "..", "models", "catalog.json"))
	if err != nil {
		t.Fatal(err)
	}
	bundled, err := model.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	var fixture model.Entry
	for _, entry := range bundled.Entries {
		if entry.Verification == model.VerificationVerified && entry.Archive != nil && len(entry.Files) != 0 {
			fixture = entry
			break
		}
	}
	fixture.ID = "test-catalog-alias"
	fixture.License = "Apache-2.0"
	fixture.LicenseURL = "https://example.org/test-license"
	fixture.SourceCommit = "test-fixture"
	fixture.NativeCompat = []string{"darwin-amd64"}
	fixture.Redistribution = model.PermissionAllowed
	fixture.CommercialUse = model.PermissionAllowed
	fixture.PreviousManifestSHA256 = ""
	overlay, err := json.Marshal(model.Catalog{SchemaVersion: 1, Entries: []model.Entry{fixture}})
	if err != nil {
		t.Fatal(err)
	}
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	d := t.TempDir()
	bundle := filepath.Join(d, "update.json")
	write := func(path string, b []byte) {
		t.Helper()
		if err := os.WriteFile(path, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(bundle, overlay)
	write(bundle+".sig", []byte(hex.EncodeToString(ed25519.Sign(private, overlay))))
	t.Setenv("VOXKITE_CATALOG_UPDATE_FILE", bundle)
	t.Setenv("VOXKITE_CATALOG_UPDATE_PUBLIC_KEY", hex.EncodeToString(public))
	rt := NewRuntimeService(RuntimeConfig{CatalogPath: path, DataDir: d})
	if rt.cfg.CatalogPath == path {
		t.Fatal("managed runtime did not take the verified catalog")
	}
	if _, listed := NewModelInstaller(ModelInstallerOptions{Runtime: rt}).loadCatalogMeta()[fixture.ID]; !listed {
		t.Fatal("desktop installer did not use the same catalog")
	}
	write(bundle+".sig", []byte("invalid"))
	if got := NewRuntimeService(RuntimeConfig{CatalogPath: path, DataDir: d}).cfg.CatalogPath; got != path {
		t.Fatal("failed update did not preserve the bundled catalog")
	}
}
