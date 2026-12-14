package embedded

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestLocalParakeetPolicyAndIntegrity(t *testing.T) {
	resolver, _, entry := guardFixture(t)
	entry.ID = "parakeet-tdt-0.6b-v3-int8"
	entry.Provider = "sherpa-onnx"
	entry.Verification = model.VerificationUnverified
	resolver.Catalog.Entries[0] = entry
	ctx := context.Background()
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "model.bin"), []byte("synthetic model"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := resolver.Store.Import(ctx, entry, source); err != nil {
		t.Fatal(err)
	}

	_, err := resolver.Resolve(ctx, entry.ID)
	guardCode(t, err, speech.CodeForbidden)
	resolver.LocalParakeet = true
	guardCode(t, entry.CheckDownload(resolver.Policy), speech.CodeForbidden)
	spec, err := resolver.Resolve(ctx, entry.ID)
	if err != nil {
		t.Fatal(err)
	}

	blocked := entry
	blocked.Verification = model.VerificationBlocked
	blocked.BlockedReason = "fixture"
	resolver.Catalog.Entries[0] = blocked
	_, err = resolver.Resolve(ctx, entry.ID)
	guardCode(t, err, speech.CodeForbidden)
	resolver.Catalog.Entries[0] = entry

	// Even a change of identical length must fail the request and load guard.
	if err := os.WriteFile(filepath.Join(spec.Path, "model.bin"), []byte("Synthetic model"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := resolver.Resolve(ctx, entry.ID); err == nil {
		t.Fatal("tampering passed resolution")
	}
	if release, err := resolver.guardLoad(ctx, spec); err == nil {
		release()
		t.Fatal("tampering passed the load guard")
	}
}

func TestLocalCaptionPolicy(t *testing.T) {
	c, err := model.Load("../../models/catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	e, ok := c.Find("zipformer-streaming-zh-en", "")
	r := CatalogResolver{ParakeetDisableITN: true}
	if !ok || r.permitsLocalUse(e) {
		t.Fatal("default permission")
	}
	r.AllowLocalUnverified = true
	if !r.permitsLocalUse(e) || r.ParakeetITNDisabled(e) {
		t.Fatal("local streaming permission")
	}
	e.Verification = model.VerificationBlocked
	if r.permitsLocalUse(e) {
		t.Fatal("blocked")
	}
	e.Verification = model.VerificationUnverified
	e.Files = nil
	if r.permitsLocalUse(e) {
		t.Fatal("empty manifest")
	}
}

func TestDesktopLocalStartupPolicy(t *testing.T) {
	r, _, e := guardFixture(t)
	ctx := context.Background()
	e.Verification = model.VerificationUnverified
	r.Catalog.Entries[0] = e
	r.AllowLocalUnverified = true
	guardCode(t, e.CheckDownload(r.Policy), speech.CodeForbidden)
	spec, err := r.Resolve(ctx, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := spec.Options["itn"]; ok {
		t.Fatal("ITN changed for unrelated model")
	}
	if err := os.WriteFile(filepath.Join(spec.Path, "model.bin"), []byte("Synthetic model"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Resolve(ctx, e.ID); err == nil {
		t.Fatal("modified weights accepted")
	}
	if release, err := r.guardLoad(ctx, spec); err == nil {
		release()
		t.Fatal("modified weights passed load guard")
	}
}
