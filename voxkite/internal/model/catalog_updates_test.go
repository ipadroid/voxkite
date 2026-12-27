package model

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/internal/wake"
)

func catalogUpdateEntry(id, version string) Entry {
	return Entry{
		ID: id, Version: version, Provider: "sherpa-onnx", Task: "asr", Format: "onnx", Quantization: "int8",
		Files:   []FileEntry{{RelativePath: "encoder.onnx", Size: 1, SHA256: strings.Repeat("a", 64)}},
		Archive: &Archive{URL: "https://example.org/fixture.tar.bz2", Size: 1, SHA256: strings.Repeat("b", 64)},
		License: "Apache-2.0", LicenseURL: "https://example.org/license", Redistribution: PermissionAllowed, CommercialUse: PermissionAllowed,
		SourceURL: "https://example.org/source", SourceCommit: "fixture-pin", NativeCompat: []string{"darwin-amd64"},
		Capabilities: []string{"offline"}, Verification: VerificationVerified, VerifiedAt: "2026-12-15T00:00:00Z", VerifiedBy: "test", Evidence: "evidence/test.md",
	}
}

func TestSignedCatalogOverlay(t *testing.T) {
	key, signer, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	entry := catalogUpdateEntry("fixture-zipformer", "v1")
	d := t.TempDir()
	base := filepath.Join(d, "base.json")
	write := func(path string, catalog Catalog) []byte {
		t.Helper()
		data, err := json.Marshal(catalog)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		return data
	}
	bundled := entry
	bundled.ID = "bundled-zipformer"
	write(base, Catalog{SchemaVersion: 1, Entries: []Entry{bundled}})
	overlay := filepath.Join(d, "overlay.json")
	sign := func(c Catalog) {
		t.Helper()
		data := write(overlay, c)
		if err := os.WriteFile(overlay+".sig", []byte(hex.EncodeToString(ed25519.Sign(signer, data))), 0600); err != nil {
			t.Fatal(err)
		}
	}
	work := filepath.Join(d, "effective")
	sign(Catalog{SchemaVersion: 1, Entries: []Entry{entry}})
	effective, err := PrepareCatalogOverlay(base, overlay, hex.EncodeToString(key), work)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(effective)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{entry.ID, bundled.ID} {
		if _, found := loaded.Find(id, "v1"); !found {
			t.Fatalf("effective catalog lacks %q", id)
		}
	}
	t.Run("signed empty delta leaves the base untouched", func(t *testing.T) {
		sign(Catalog{SchemaVersion: 1, Entries: []Entry{}})
		got, err := PrepareCatalogOverlay(base, overlay, hex.EncodeToString(key), work)
		if err != nil || got != base {
			t.Fatalf("no-op changed base: %q, %v", got, err)
		}
		sign(Catalog{SchemaVersion: 1, Entries: []Entry{entry}})
	})
	t.Run("data must match signature", func(t *testing.T) {
		e := entry
		e.ID = "different-model"
		write(overlay, Catalog{SchemaVersion: 1, Entries: []Entry{e}})
		if _, err := PrepareCatalogOverlay(base, overlay, hex.EncodeToString(key), work); err == nil {
			t.Fatal("accepted mismatched signature")
		}
	})
	t.Run("cannot replace a bundled ID or weaken licensing", func(t *testing.T) {
		unlicensed := entry
		unlicensed.CommercialUse = PermissionUnknown
		for _, e := range []Entry{bundled, unlicensed} {
			sign(Catalog{SchemaVersion: 1, Entries: []Entry{e}})
			if _, err := PrepareCatalogOverlay(base, overlay, hex.EncodeToString(key), work); err == nil {
				t.Fatalf("accepted invalid entry %s", e.ID)
			}
		}
	})
	t.Run("cannot inject mainline previous_manifest_sha256", func(t *testing.T) {
		injected := entry
		injected.ID = "injected-previous-manifest"
		injected.PreviousManifestSHA256 = strings.Repeat("c", 64)
		sign(Catalog{SchemaVersion: 1, Entries: []Entry{injected}})
		if _, err := PrepareCatalogOverlay(base, overlay, hex.EncodeToString(key), work); err == nil {
			t.Fatal("accepted previous_manifest_sha256 injection")
		}
	})
	t.Run("cannot impersonate the wake model", func(t *testing.T) {
		spoof := entry
		spoof.ID = wake.ModelID
		sign(Catalog{SchemaVersion: 1, Entries: []Entry{spoof}})
		if _, err := PrepareCatalogOverlay(base, overlay, hex.EncodeToString(key), work); err == nil {
			t.Fatal("accepted wake model ID impersonation")
		}
	})
	t.Run("failure does not replace an active snapshot", func(t *testing.T) {
		e, err := Load(effective)
		if err != nil || len(e.Entries) != 2 {
			t.Fatalf("previous effective artifact was overwritten: %v, %#v", err, e)
		}
	})
}

func TestCatalogOverlayAntiRollback(t *testing.T) {
	key, signer, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	d := t.TempDir()
	base := filepath.Join(d, "base.json")
	bundled := catalogUpdateEntry("bundled-zipformer", "v1")
	data, err := json.Marshal(Catalog{SchemaVersion: 1, Entries: []Entry{bundled}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(base, data, 0600); err != nil {
		t.Fatal(err)
	}
	verify := func(entries ...Entry) *CatalogOverlay {
		t.Helper()
		raw, err := json.Marshal(Catalog{SchemaVersion: 1, Entries: entries})
		if err != nil {
			t.Fatal(err)
		}
		sig := []byte(hex.EncodeToString(ed25519.Sign(signer, raw)))
		o, err := VerifyCatalogOverlay(base, raw, sig, hex.EncodeToString(key))
		if err != nil {
			t.Fatal(err)
		}
		return o
	}
	a := catalogUpdateEntry("signed-a", "v1")
	b := catalogUpdateEntry("signed-b", "v1")
	prior := verify(a)
	if !prior.Extends(nil) {
		t.Fatal("first signed delta must extend nothing")
	}
	extended := verify(b, a)
	if !extended.Extends(prior) {
		t.Fatal("cumulative additive delta must extend prior")
	}
	rollback := verify(b)
	if rollback.Extends(extended) {
		t.Fatal("delta dropping a prior addition was accepted")
	}
	rewritten := a
	rewritten.Files = []FileEntry{{RelativePath: "encoder.onnx", Size: 2, SHA256: strings.Repeat("d", 64)}}
	rewrite := verify(rewritten)
	if rewrite.Extends(prior) {
		t.Fatal("delta rewriting a prior addition was accepted")
	}
}
