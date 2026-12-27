package model

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/ipadroid/voxkite/internal/wake"
)

// File and network ingestion share these limits before decoding.
const (
	MaxCatalogUpdateBytes    = 4 << 20
	MaxCatalogSignatureBytes = 512
)

// PrepareCatalogOverlay verifies exact catalog bytes with a separately pinned
// Ed25519 public key, validates the delta, then writes an immutable effective
// catalog for this launch. The signature is hex in updatePath+".sig". An
// overlay can add model IDs, but cannot replace, remove or reuse bundled IDs.
func PrepareCatalogOverlay(basePath, updatePath, keyHex, outputDir string) (string, error) {
	raw, err := readCatalogUpdate(updatePath, MaxCatalogUpdateBytes)
	if err != nil {
		return "", errors.New("catalog update unavailable or too large")
	}
	sigHex, err := readCatalogUpdate(updatePath+".sig", MaxCatalogSignatureBytes)
	if err != nil {
		return "", errors.New("catalog update signature unavailable")
	}
	overlay, err := VerifyCatalogOverlay(basePath, raw, sigHex, keyHex)
	if err != nil {
		return "", err
	}
	return overlay.WriteSnapshot(outputDir)
}

// CatalogOverlay is an independently verified, additive update. Its data
// stays private so callers cannot modify entries after verifying the signature.
type CatalogOverlay struct {
	basePath  string
	merged    *Catalog
	additions []Entry
}

// VerifyCatalogOverlay does not write to disk or modify the base catalog.
func VerifyCatalogOverlay(basePath string, raw, sigHex []byte, keyHex string) (*CatalogOverlay, error) {
	if len(raw) > MaxCatalogUpdateBytes || len(sigHex) > MaxCatalogSignatureBytes {
		return nil, errors.New("catalog update too large")
	}
	key, err := hex.DecodeString(strings.TrimSpace(keyHex))
	if err != nil || len(key) != ed25519.PublicKeySize {
		return nil, errors.New("invalid catalog publisher public key")
	}
	sig, err := hex.DecodeString(strings.TrimSpace(string(sigHex)))
	if err != nil || len(sig) != ed25519.SignatureSize || !ed25519.Verify(ed25519.PublicKey(key), raw, sig) {
		return nil, errors.New("catalog update signature does not match the trusted publisher")
	}
	if !json.Valid(raw) {
		return nil, errors.New("invalid catalog document")
	}
	update, err := Parse(bytes.NewReader(raw))
	if err != nil {
		return nil, errors.New("invalid signed catalog update")
	}
	base, err := Load(basePath)
	if err != nil {
		return nil, errors.New("cannot read bundled catalog")
	}
	if base.SchemaVersion != 1 || update.SchemaVersion != base.SchemaVersion || update.Entries == nil || len(update.Entries) > 128 {
		return nil, errors.New("unsupported catalog update format")
	}
	ids := make(map[string]bool, len(base.Entries)+len(update.Entries))
	for _, entry := range base.Entries {
		ids[entry.ID] = true
	}
	for _, entry := range update.Entries {
		if ids[entry.ID] {
			return nil, errors.New("catalog update would replace a model ID")
		}
		if err := validateOverlayEntry(entry); err != nil {
			return nil, err
		}
		ids[entry.ID] = true
		base.Entries = append(base.Entries, entry)
	}
	return &CatalogOverlay{basePath: basePath, merged: base, additions: update.Entries}, nil
}

// Count is the number of additional IDs, excluding bundled models.
func (o *CatalogOverlay) Count() int {
	if o == nil {
		return 0
	}
	return len(o.additions)
}

// Extends rejects an older or rewritten signed delta. Ordering and formatting
// do not matter; a published model remains immutable across refreshes.
func (o *CatalogOverlay) Extends(previous *CatalogOverlay) bool {
	if previous == nil {
		return true
	}
	for _, prior := range previous.additions {
		next, ok := o.merged.Find(prior.ID, prior.Version)
		if !ok || !reflect.DeepEqual(next, prior) {
			return false
		}
	}
	return true
}

// WriteSnapshot materializes the verified catalog for a single app launch.
// A signed empty list is a no-op and must not require a restart.
func (o *CatalogOverlay) WriteSnapshot(outputDir string) (string, error) {
	if len(o.additions) == 0 {
		return o.basePath, nil
	}
	effective, err := json.Marshal(o.merged)
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256(effective)
	dst := filepath.Join(outputDir, "catalog-"+hex.EncodeToString(hash[:])+".json")
	if err := os.MkdirAll(outputDir, 0700); err != nil {
		return "", err
	}
	file, err := os.CreateTemp(outputDir, ".catalog-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(effective)
	err = errors.Join(writeErr, file.Sync(), file.Close())
	if err != nil {
		return "", err
	}
	if err := os.Rename(file.Name(), dst); err != nil {
		return "", err
	}
	return dst, nil
}

func validateOverlayEntry(e Entry) error {
	// Mainline compatibility fields must not be injected by a signed delta;
	// only entries shipped with the application may pin an older manifest.
	if e.PreviousManifestSHA256 != "" {
		return errors.New("catalog update cannot set previous_manifest_sha256")
	}
	// The private wake model is managed outside the model catalog.
	if strings.EqualFold(strings.TrimSpace(e.ID), wake.ModelID) {
		return errors.New("catalog update cannot provide the wake model")
	}
	if !catalogIDPattern.MatchString(e.Version) || e.Verification != VerificationVerified || strings.EqualFold(strings.TrimSpace(e.License), "unknown") ||
		e.Redistribution != PermissionAllowed || e.CommercialUse != PermissionAllowed ||
		e.CheckImport() != nil || e.CheckDownload(Policy{}) != nil || e.CheckDistribute(Policy{}) != nil {
		return errors.New("catalog update contains an entry without verified files and release permissions")
	}
	if e.Archive == nil || e.Archive.Size <= 0 {
		return errors.New("catalog update archive must have a declared byte size")
	}
	for _, f := range e.Files {
		if f.Size <= 0 {
			return errors.New("catalog update files must have declared byte sizes")
		}
	}
	return nil
}

func readCatalogUpdate(path string, limit int64) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil, errors.New("invalid catalog update file")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(b)) > limit {
		return nil, errors.New("oversized catalog update")
	}
	return b, nil
}
