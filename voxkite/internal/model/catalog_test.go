package model

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// catalogTestJSON is a minimal but complete catalog document used as the
// base of the structural error tests.
const catalogTestJSON = `{
  "schema_version": 1,
  "entries": [
    {
      "id": "demo-model",
      "version": "2024-07-17",
      "provider": "sherpa-onnx",
      "task": "asr",
      "format": "onnx",
      "quantization": "int8",
      "files": [
        {"relative_path": "model.onnx", "size": 12, "sha256": "1111111111111111111111111111111111111111111111111111111111111111"}
      ],
      "archive": {
        "url": "https://example.invalid/model.tar.bz2",
        "size": 34,
        "sha256": "2222222222222222222222222222222222222222222222222222222222222222"
      },
      "license": "Apache-2.0",
      "license_url": "https://example.invalid/LICENSE",
      "redistribution": "allowed",
      "commercial_use": "allowed",
      "source_url": "https://example.invalid/source",
      "source_commit": "0000000000000000000000000000000000000000",
      "capabilities": ["streaming:offline"],
      "native_compat": ["sherpa-onnx-go/v2@v2.0.3"],
      "verification": "verified",
      "verified_at": "2026-12-05T00:00:00Z",
      "verified_by": "G00A",
      "evidence": "evidence/G00A-2.md"
    }
  ]
}`

// validDigest returns a syntactically valid, non-zero digest.
func validDigest(n byte) string {
	return strings.Repeat(string('0'+n), 64)
}

// parseCatalogJSON parses raw and returns the error code.
func parseCatalogJSON(t *testing.T, raw string) speech.Code {
	t.Helper()
	c, err := Parse(strings.NewReader(raw))
	if err == nil {
		t.Fatalf("Parse(%q) succeeded unexpectedly", raw)
	}
	if c != nil {
		t.Fatalf("Parse(%q) returned a catalog together with an error", raw)
	}
	var se *speech.Error
	if !errors.As(err, &se) {
		t.Fatalf("Parse error %v is not a *speech.Error", err)
	}
	return se.Code
}

// withEntryField replaces the value of a top level field of the first entry
// in the base document.
func withEntryField(t *testing.T, field string, value any) string {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal([]byte(catalogTestJSON), &doc); err != nil {
		t.Fatalf("base catalog is not valid JSON: %v", err)
	}
	entries, ok := doc["entries"].([]any)
	if !ok || len(entries) != 1 {
		t.Fatalf("base catalog has no single entry")
	}
	entry, ok := entries[0].(map[string]any)
	if !ok {
		t.Fatalf("base catalog entry is not an object")
	}
	entry[field] = value
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("cannot re-encode catalog: %v", err)
	}
	return string(raw)
}

func TestParseValidCatalog(t *testing.T) {
	c, err := Parse(strings.NewReader(catalogTestJSON))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if c.SchemaVersion != 1 {
		t.Fatalf("SchemaVersion = %d, want 1", c.SchemaVersion)
	}
	if len(c.Entries) != 1 {
		t.Fatalf("len(Entries) = %d, want 1", len(c.Entries))
	}
	e := c.Entries[0]
	if e.ID != "demo-model" || e.Version != "2024-07-17" {
		t.Fatalf("unexpected entry %q@%q", e.ID, e.Version)
	}
	if e.Verification != VerificationVerified {
		t.Fatalf("Verification = %q, want verified", e.Verification)
	}
	if e.Redistribution != PermissionAllowed || e.CommercialUse != PermissionAllowed {
		t.Fatalf("permissions = %q/%q, want allowed/allowed", e.Redistribution, e.CommercialUse)
	}
	if e.Archive == nil || e.Archive.URL != "https://example.invalid/model.tar.bz2" {
		t.Fatalf("archive not preserved: %+v", e.Archive)
	}
	if len(e.Files) != 1 || e.Files[0].RelativePath != "model.onnx" || e.Files[0].Size != 12 {
		t.Fatalf("files not preserved: %+v", e.Files)
	}
}

func TestParseStructuralErrors(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{"malformed JSON", `{"schema_version": 1,`},
		{"unknown top level field", `{"schema_version": 1, "entries": [], "extra": true}`},
		{"unknown entry field", withEntryField(t, "extra", true)},
		{"invalid id", withEntryField(t, "id", "Demo Model")},
		{"empty id", withEntryField(t, "id", "")},
		{"id too long", withEntryField(t, "id", strings.Repeat("a", 65))},
		{"empty version", withEntryField(t, "version", "")},
		{"floating version latest", withEntryField(t, "version", "latest")},
		{"floating version main", withEntryField(t, "version", "main")},
		{"floating version master", withEntryField(t, "version", "master")},
		{"floating version head", withEntryField(t, "version", "head")},
		{"invalid task", withEntryField(t, "task", "tts-x")},
		{"missing task", withEntryField(t, "task", "")},
		{"invalid verification", withEntryField(t, "verification", "trusted")},
		{"blocked without reason", withEntryField(t, "verification", "blocked")},
		{"invalid license_url", withEntryField(t, "license_url", "http://example.invalid/LICENSE")},
		{"invalid source_url", withEntryField(t, "source_url", "ftp://example.invalid/source")},
		{"zero digest in files", withEntryField(t, "files", []map[string]any{
			{"relative_path": "model.onnx", "size": 12, "sha256": strings.Repeat("0", 64)},
		})},
		{"upper case digest in files", withEntryField(t, "files", []map[string]any{
			{"relative_path": "model.onnx", "size": 12, "sha256": strings.ToUpper(validDigest('1'))},
		})},
		{"short digest in files", withEntryField(t, "files", []map[string]any{
			{"relative_path": "model.onnx", "size": 12, "sha256": "abc"},
		})},
		{"invalid archive digest", withEntryField(t, "archive", map[string]any{
			"url": "https://example.invalid/model.tar.bz2", "size": 34, "sha256": "nothex",
		})},
		{"non https archive url", withEntryField(t, "archive", map[string]any{
			"url": "http://example.invalid/model.tar.bz2", "size": 34, "sha256": validDigest('2'),
		})},
		{"parent traversal in relative_path", withEntryField(t, "files", []map[string]any{
			{"relative_path": "../evil", "size": 12, "sha256": validDigest('1')},
		})},
		{"nested parent traversal in relative_path", withEntryField(t, "files", []map[string]any{
			{"relative_path": "sub/../../evil", "size": 12, "sha256": validDigest('1')},
		})},
		{"absolute relative_path", withEntryField(t, "files", []map[string]any{
			{"relative_path": "/etc/passwd", "size": 12, "sha256": validDigest('1')},
		})},
		{"backslash relative_path", withEntryField(t, "files", []map[string]any{
			{"relative_path": `sub\evil`, "size": 12, "sha256": validDigest('1')},
		})},
		{"drive letter relative_path", withEntryField(t, "files", []map[string]any{
			{"relative_path": "C:/evil", "size": 12, "sha256": validDigest('1')},
		})},
		{"duplicate file", withEntryField(t, "files", []map[string]any{
			{"relative_path": "model.onnx", "size": 12, "sha256": validDigest('1')},
			{"relative_path": "model.onnx", "size": 12, "sha256": validDigest('1')},
		})},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if code := parseCatalogJSON(t, tc.raw); code != speech.CodeInvalidArgument {
				t.Fatalf("error code = %q, want %q", code, speech.CodeInvalidArgument)
			}
		})
	}
}

func TestParseDuplicateEntry(t *testing.T) {
	raw := `{"schema_version":1,"entries":[
		{"id":"demo","version":"v1","task":"asr"},
		{"id":"demo","version":"v1","task":"asr"}]}`
	if code := parseCatalogJSON(t, raw); code != speech.CodeInvalidArgument {
		t.Fatalf("error code = %q, want %q", code, speech.CodeInvalidArgument)
	}
}

func TestParseDuplicateIDDifferentVersionIsAllowed(t *testing.T) {
	raw := `{"schema_version":1,"entries":[
		{"id":"demo","version":"v1","task":"asr"},
		{"id":"demo","version":"v2","task":"asr"}]}`
	c, err := Parse(strings.NewReader(raw))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(c.Entries) != 2 {
		t.Fatalf("len(Entries) = %d, want 2", len(c.Entries))
	}
}

func TestNormalizeDefaults(t *testing.T) {
	raw := `{"schema_version":1,"entries":[
		{"id":"demo","version":"v1","task":"asr"}]}`
	c, err := Parse(strings.NewReader(raw))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	e := c.Entries[0]
	if e.Redistribution != PermissionUnknown {
		t.Fatalf("Redistribution = %q, want unknown", e.Redistribution)
	}
	if e.CommercialUse != PermissionUnknown {
		t.Fatalf("CommercialUse = %q, want unknown", e.CommercialUse)
	}
	if e.Verification != VerificationUnverified {
		t.Fatalf("Verification = %q, want unverified", e.Verification)
	}
	if e.Capabilities == nil {
		t.Fatal("Capabilities is nil, want an empty slice")
	}
	if len(e.Capabilities) != 0 {
		t.Fatalf("len(Capabilities) = %d, want 0", len(e.Capabilities))
	}
}

func TestNormalizeForcesUnverified(t *testing.T) {
	base := map[string]any{
		"id": "demo", "version": "v1", "task": "asr", "provider": "p",
		"quantization": "int8", "license_url": "https://example.invalid/L",
		"source_url": "https://example.invalid/s", "source_commit": "abc",
		"capabilities": []string{"c"}, "native_compat": []string{"n"},
		"verification": "verified", "verified_at": "2026-12-05T00:00:00Z",
		"verified_by": "G00A", "evidence": "evidence/G00A-2.md",
	}
	drop := []string{
		"provider", "quantization", "license_url", "source_url", "source_commit",
		"native_compat", "capabilities", "verified_at", "verified_by", "evidence",
	}
	for _, field := range drop {
		t.Run("missing "+field, func(t *testing.T) {
			entry := map[string]any{}
			for k, v := range base {
				entry[k] = v
			}
			delete(entry, field)
			raw, err := json.Marshal(map[string]any{"schema_version": 1, "entries": []any{entry}})
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			c, err := Parse(strings.NewReader(string(raw)))
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if c.Entries[0].Verification != VerificationUnverified {
				t.Fatalf("Verification = %q, want unverified", c.Entries[0].Verification)
			}
		})
	}

	t.Run("verified_at is not RFC3339", func(t *testing.T) {
		entry := map[string]any{}
		for k, v := range base {
			entry[k] = v
		}
		entry["verified_at"] = "2026-12-05 00:00:00"
		raw, err := json.Marshal(map[string]any{"schema_version": 1, "entries": []any{entry}})
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		c, err := Parse(strings.NewReader(string(raw)))
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		if c.Entries[0].Verification != VerificationUnverified {
			t.Fatalf("Verification = %q, want unverified", c.Entries[0].Verification)
		}
	})
}

func TestNormalizeKeepsBlocked(t *testing.T) {
	raw := `{"schema_version":1,"entries":[
		{"id":"demo","version":"v1","task":"asr","verification":"blocked","blocked_reason":"withdrawn"}]}`
	c, err := Parse(strings.NewReader(raw))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	e := c.Entries[0]
	if e.Verification != VerificationBlocked {
		t.Fatalf("Verification = %q, want blocked", e.Verification)
	}
	if e.BlockedReason != "withdrawn" {
		t.Fatalf("BlockedReason = %q, want withdrawn", e.BlockedReason)
	}
}

// verifiedEntry returns a fully populated, verified entry.
func verifiedEntry() Entry {
	return Entry{
		ID: "demo", Version: "v1", Provider: "sherpa-onnx", Task: "asr",
		Format: "onnx", Quantization: "int8",
		Files: []FileEntry{{RelativePath: "model.onnx", Size: 12, SHA256: validDigest('1')}},
		Archive: &Archive{
			URL: "https://example.invalid/model.tar.bz2", Size: 34, SHA256: validDigest('2'),
		},
		License: "Apache-2.0", LicenseURL: "https://example.invalid/LICENSE",
		Redistribution: PermissionAllowed, CommercialUse: PermissionAllowed,
		SourceURL: "https://example.invalid/source", SourceCommit: "abc123",
		Capabilities: []string{"streaming:offline"}, NativeCompat: []string{"sherpa-onnx-go/v2@v2.0.3"},
		Verification: VerificationVerified, VerifiedAt: "2026-12-05T00:00:00Z",
		VerifiedBy: "G00A", Evidence: "evidence/G00A-2.md",
	}
}

func TestCheckDownloadAllowed(t *testing.T) {
	if err := verifiedEntry().CheckDownload(Policy{}); err != nil {
		t.Fatalf("CheckDownload: %v", err)
	}
}

func TestCheckDownloadRefusals(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(*Entry)
		wantMsg string
	}{
		{"unverified", func(e *Entry) { e.Verification = VerificationUnverified }, "verification is not verified"},
		{"blocked", func(e *Entry) {
			e.Verification = VerificationBlocked
			e.BlockedReason = "withdrawn"
		}, "withdrawn"},
		{"missing version", func(e *Entry) { e.Version = "" }, "version is missing"},
		{"empty files", func(e *Entry) { e.Files = nil }, "files manifest is empty"},
		{"invalid file digest", func(e *Entry) { e.Files[0].SHA256 = "abc" }, "model.onnx has no valid sha256"},
		{"missing archive", func(e *Entry) { e.Archive = nil }, "archive is missing"},
		{"non https archive", func(e *Entry) { e.Archive.URL = "http://example.invalid/m.tar" }, "archive url is not a valid https url"},
		{"invalid archive digest", func(e *Entry) { e.Archive.SHA256 = "" }, "archive has no valid sha256"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := verifiedEntry()
			tc.mutate(&e)
			err := e.CheckDownload(Policy{})
			if err == nil {
				t.Fatal("CheckDownload succeeded unexpectedly")
			}
			if !errors.Is(err, speech.ErrForbidden) {
				t.Fatalf("error %v is not FORBIDDEN", err)
			}
			if !strings.Contains(err.Error(), tc.wantMsg) {
				t.Fatalf("error %q does not mention %q", err.Error(), tc.wantMsg)
			}
		})
	}
}

func TestCheckDownloadAllowUnverifiedPolicy(t *testing.T) {
	e := verifiedEntry()
	e.Verification = VerificationUnverified
	if err := e.CheckDownload(Policy{}); err == nil {
		t.Fatal("CheckDownload succeeded for an unverified entry")
	}
	if err := e.CheckDownload(Policy{AllowUnverified: true}); err != nil {
		t.Fatalf("CheckDownload with AllowUnverified: %v", err)
	}
}

func TestCheckDownloadBlockedIsAlwaysRefused(t *testing.T) {
	e := verifiedEntry()
	e.Verification = VerificationBlocked
	e.BlockedReason = "withdrawn upstream"
	if err := e.CheckDownload(Policy{AllowUnverified: true}); err == nil {
		t.Fatal("CheckDownload accepted a blocked entry")
	}
}

func TestCheckDistributeAllowed(t *testing.T) {
	if err := verifiedEntry().CheckDistribute(Policy{}); err != nil {
		t.Fatalf("CheckDistribute: %v", err)
	}
}

func TestCheckDistributeRefusals(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(*Entry)
		wantMsg string
	}{
		{"missing license", func(e *Entry) { e.License = "" }, "license is missing"},
		{"missing license_url", func(e *Entry) { e.LicenseURL = "" }, "license_url is missing"},
		{"missing provider", func(e *Entry) { e.Provider = "" }, "provider is missing"},
		{"missing quantization", func(e *Entry) { e.Quantization = "" }, "quantization is missing"},
		{"missing source_url", func(e *Entry) { e.SourceURL = "" }, "source_url is missing"},
		{"missing source_commit", func(e *Entry) { e.SourceCommit = "" }, "source_commit is missing"},
		{"empty native_compat", func(e *Entry) { e.NativeCompat = nil }, "native_compat is empty"},
		{"unknown redistribution", func(e *Entry) { e.Redistribution = PermissionUnknown }, "redistribution is unknown"},
		{"unknown commercial_use", func(e *Entry) { e.CommercialUse = PermissionUnknown }, "commercial_use is unknown"},
		{"unverified", func(e *Entry) { e.Verification = VerificationUnverified }, "verification is not verified"},
		{"blocked", func(e *Entry) {
			e.Verification = VerificationBlocked
			e.BlockedReason = "withdrawn"
		}, "withdrawn"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := verifiedEntry()
			tc.mutate(&e)
			err := e.CheckDistribute(Policy{})
			if err == nil {
				t.Fatal("CheckDistribute succeeded unexpectedly")
			}
			if !errors.Is(err, speech.ErrForbidden) {
				t.Fatalf("error %v is not FORBIDDEN", err)
			}
			if !strings.Contains(err.Error(), tc.wantMsg) {
				t.Fatalf("error %q does not mention %q", err.Error(), tc.wantMsg)
			}
		})
	}
}

func TestCheckDistributeRestrictedIsAllowed(t *testing.T) {
	e := verifiedEntry()
	e.Redistribution = PermissionRestricted
	e.CommercialUse = PermissionRestricted
	if err := e.CheckDistribute(Policy{}); err != nil {
		t.Fatalf("CheckDistribute: %v", err)
	}
}

func TestCheckImportAllowed(t *testing.T) {
	if err := verifiedEntry().CheckImport(); err != nil {
		t.Fatalf("CheckImport: %v", err)
	}
}

func TestCheckImportRefusals(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(*Entry)
		wantMsg string
	}{
		{"missing version", func(e *Entry) { e.Version = "" }, "version is missing"},
		{"empty files", func(e *Entry) { e.Files = nil }, "files manifest is empty"},
		{"invalid digest", func(e *Entry) { e.Files[0].SHA256 = "" }, "model.onnx has no valid sha256"},
		{"no origin", func(e *Entry) {
			e.SourceURL = ""
			e.Evidence = ""
		}, "neither source_url nor evidence records the origin"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := verifiedEntry()
			tc.mutate(&e)
			err := e.CheckImport()
			if err == nil {
				t.Fatal("CheckImport succeeded unexpectedly")
			}
			if !errors.Is(err, speech.ErrInvalidArgument) {
				t.Fatalf("error %v is not INVALID_ARGUMENT", err)
			}
			if !strings.Contains(err.Error(), tc.wantMsg) {
				t.Fatalf("error %q does not mention %q", err.Error(), tc.wantMsg)
			}
		})
	}
}

func TestCheckImportAcceptsEvidenceAsOrigin(t *testing.T) {
	e := verifiedEntry()
	e.SourceURL = ""
	if err := e.CheckImport(); err != nil {
		t.Fatalf("CheckImport: %v", err)
	}
}

func TestFind(t *testing.T) {
	c, err := Parse(strings.NewReader(catalogTestJSON))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if _, ok := c.Find("demo-model", "2024-07-17"); !ok {
		t.Fatal("Find by id and version failed")
	}
	if _, ok := c.Find("demo-model", "other"); ok {
		t.Fatal("Find returned an entry for a wrong version")
	}
	if _, ok := c.Find("missing", "2024-07-17"); ok {
		t.Fatal("Find returned an entry for a wrong id")
	}
	e, ok := c.Find("demo-model", "")
	if !ok || e.Version != "2024-07-17" {
		t.Fatalf("Find with empty version = %+v, %v", e, ok)
	}
}

func TestFindWithSeveralVersions(t *testing.T) {
	raw := `{"schema_version":1,"entries":[
		{"id":"demo","version":"v1","task":"asr"},
		{"id":"demo","version":"v2","task":"asr"}]}`
	c, err := Parse(strings.NewReader(raw))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if _, ok := c.Find("demo", ""); ok {
		t.Fatal("Find with an empty version matched an ambiguous id")
	}
	if _, ok := c.Find("demo", "v2"); !ok {
		t.Fatal("Find by id and version failed")
	}
}

func TestLoadMissingFile(t *testing.T) {
	if _, err := Load(t.TempDir() + "/absent.json"); !errors.Is(err, speech.ErrInvalidArgument) {
		t.Fatalf("Load error = %v, want INVALID_ARGUMENT", err)
	}
	if _, err := Load(""); !errors.Is(err, speech.ErrInvalidArgument) {
		t.Fatalf("Load error = %v, want INVALID_ARGUMENT", err)
	}
}

func TestLoadRepositoryCatalog(t *testing.T) {
	c, err := Load("../../models/catalog.json")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(c.Entries) != 17 {
		t.Fatalf("len(Entries) = %d, want 17", len(c.Entries))
	}
	byID := map[string]Entry{}
	for _, e := range c.Entries {
		byID[e.ID] = e
	}
	sv, ok := byID["sensevoice-int8"]
	if !ok {
		t.Fatal("catalog does not contain sensevoice-int8")
	}
	if sv.Version != "2024-07-17" {
		t.Fatalf("sensevoice-int8 version = %q, want 2024-07-17", sv.Version)
	}
	vad, ok := byID["silero-vad"]
	if !ok {
		t.Fatal("catalog does not contain silero-vad")
	}
	if vad.Version != "v4" {
		t.Fatalf("silero-vad version = %q, want v4", vad.Version)
	}
	for _, e := range c.Entries {
		if e.Verification != VerificationVerified {
			continue // Opt-in and blocked entries are checked separately.
		}
		if err := e.CheckDownload(Policy{}); err != nil {
			t.Fatalf("CheckDownload(%q): %v", e.ID, err)
		}
	}
	// The SenseVoice license does not answer the commercial use question
	// yet, so it must not be distributed by default.
	err = sv.CheckDistribute(Policy{})
	if err == nil {
		t.Fatal("CheckDistribute accepted sensevoice-int8")
	}
	if !errors.Is(err, speech.ErrForbidden) {
		t.Fatalf("CheckDistribute error = %v, want FORBIDDEN", err)
	}
	if !strings.Contains(err.Error(), "commercial_use is unknown") {
		t.Fatalf("CheckDistribute error %q does not mention commercial_use", err.Error())
	}
	if err := vad.CheckDistribute(Policy{}); err != nil {
		t.Fatalf("CheckDistribute(silero-vad): %v", err)
	}

	punct, ok := byID["ct-transformer-zh-en-int8"]
	if !ok {
		t.Fatal("catalog does not contain ct-transformer-zh-en-int8")
	}
	if punct.Version != "2024-04-12" || punct.Task != "punctuation" || punct.Provider != "sherpa-onnx" {
		t.Fatalf("unexpected punctuation entry metadata: %+v", punct)
	}
	if punct.Verification != VerificationUnverified || punct.License != "unknown" ||
		punct.Redistribution != PermissionUnknown || punct.CommercialUse != PermissionUnknown {
		t.Fatalf("punctuation license/verification policy mismatch: %+v", punct)
	}
	if err := punct.CheckDownload(Policy{}); !errors.Is(err, speech.ErrForbidden) {
		t.Fatalf("CheckDownload(unverified punct) = %v, want FORBIDDEN", err)
	}
	if err := punct.CheckDownload(Policy{AllowUnverified: true}); err != nil {
		t.Fatalf("CheckDownload(AllowUnverified punct): %v", err)
	}
	if punct.Archive == nil || punct.Archive.SHA256 != "c0d5aa5f8eeb686032345e180bedf39319dc2e0556781c6264bcadba8328a6e1" {
		t.Fatalf("unexpected punctuation archive: %+v", punct.Archive)
	}
	if len(punct.Archive.ExcludePaths) != 3 {
		t.Fatalf("len(ExcludePaths) = %d, want 3", len(punct.Archive.ExcludePaths))
	}
	fileSet := map[string]bool{}
	for _, f := range punct.Files {
		fileSet[f.RelativePath] = true
	}
	for _, req := range []string{"model.int8.onnx", "tokens.json", "config.yaml", "README.md"} {
		if !fileSet[req] {
			t.Fatalf("missing required file %q in punctuation manifest", req)
		}
	}
	for _, excluded := range []string{"add-model-metadata.py", "show-model-input-output.py", "test.py"} {
		if fileSet[excluded] {
			t.Fatalf("excluded script %q must not appear in manifest files", excluded)
		}
	}
}

// shippedPermission is the frozen permission verdict of one shipped entry.
//
// The values follow the rule of G20-5: "allowed" means the license text
// attaches no condition that must be shipped with the distribution,
// "restricted" means it permits the use but attaches such a condition, and
// "unknown" means the text does not answer the question.
type shippedPermission struct {
	id             string
	redistribution Permission
	commercialUse  Permission
}

// shippedPermissions are the frozen permission verdicts of the six entries
// of the shipped catalog.
//
// Every entry whose license text attaches conditions that must be shipped
// with the distribution carries "restricted" for the redistribution, and
// every entry whose license text does not answer the commercial use
// question carries "unknown" for it.
var shippedPermissions = []shippedPermission{
	{id: "sensevoice-int8", redistribution: PermissionRestricted, commercialUse: PermissionUnknown},
	{id: "silero-vad", redistribution: PermissionRestricted, commercialUse: PermissionAllowed},
	{id: "kokoro-int8-multi-lang-v1_1", redistribution: PermissionRestricted, commercialUse: PermissionAllowed},
	{id: "qwen3-0.6b-q4-k-m", redistribution: PermissionRestricted, commercialUse: PermissionAllowed},
	{id: "qwen2.5-0.5b-instruct-q4-k-m", redistribution: PermissionRestricted, commercialUse: PermissionAllowed},
	{id: "qwen3-0.6b-q8_0", redistribution: PermissionRestricted, commercialUse: PermissionAllowed},
}

// TestShippedCatalogUsesTheUnifiedPermissionRule checks that every entry of
// the shipped catalog records the permission verdict of the unified rule.
//
// The test is deterministic: it reads the catalog of the repository and does
// not need the network, a model or a runtime.
func TestShippedCatalogUsesTheUnifiedPermissionRule(t *testing.T) {
	c, err := Load("../../models/catalog.json")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	byID := map[string]Entry{}
	for _, e := range c.Entries {
		byID[e.ID] = e
	}
	for _, want := range shippedPermissions {
		entry, ok := byID[want.id]
		if !ok {
			t.Errorf("the catalog holds no model %q", want.id)
			continue
		}
		if entry.Redistribution != want.redistribution {
			t.Errorf("the redistribution of %q is %q, want %q", want.id, entry.Redistribution, want.redistribution)
		}
		if entry.CommercialUse != want.commercialUse {
			t.Errorf("the commercial_use of %q is %q, want %q", want.id, entry.CommercialUse, want.commercialUse)
		}
	}
}

func TestCatalogArchiveStripPrefix(t *testing.T) {
	raw := strings.Replace(catalogTestJSON, `"url": "https://example.invalid/model.tar.bz2",`, `"strip_prefix": "package/v1", "url": "https://example.invalid/model.tar.bz2",`, 1)
	if _, err := Parse(strings.NewReader(raw)); err != nil {
		t.Fatalf("Parse strip_prefix: %v", err)
	}
}

func TestStripPrefixValidation(t *testing.T) {
	for _, prefix := range []string{"../pkg", "pkg/../x", "./pkg", "pkg/", "/pkg", `pkg\x`, "pkg/x:y", "pkg//x"} {
		t.Run(prefix, func(t *testing.T) {
			e := verifiedEntry()
			e.Archive.StripPrefix = prefix
			if err := e.catalogValidateEntry(); err == nil {
				t.Fatal("catalog accepted invalid prefix")
			}
			if err := e.CheckImport(); err == nil {
				t.Fatal("import accepted invalid prefix")
			}
		})
	}
}

func TestCatalogArchiveExcludePaths(t *testing.T) {
	raw := strings.Replace(catalogTestJSON, `"url": "https://example.invalid/model.tar.bz2",`, `"exclude_paths": ["export-onnx.py"], "url": "https://example.invalid/model.tar.bz2",`, 1)
	if _, err := Parse(strings.NewReader(raw)); err != nil {
		t.Fatalf("Parse exclude_paths: %v", err)
	}
}

func TestExcludePathsValidation(t *testing.T) {
	for _, name := range []string{"../x", "./x", "a//x", "a:x", "*.py", "", "model.onnx"} {
		t.Run(name, func(t *testing.T) {
			e := verifiedEntry()
			e.Archive.ExcludePaths = []string{name}
			if err := e.catalogValidateEntry(); err == nil {
				t.Fatal("catalog accepted exclusion")
			}
			if err := e.CheckImport(); err == nil {
				t.Fatal("import accepted exclusion")
			}
		})
	}
}
