package model

import (
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// Verification is the verification state of a catalog entry.
//
// The values are part of the catalog file format and must not be renamed.
type Verification string

const (
	// VerificationUnverified marks an entry whose checksums or metadata are
	// not confirmed. Such an entry is refused for automatic download unless
	// the policy explicitly allows unverified models.
	VerificationUnverified Verification = "unverified"
	// VerificationVerified marks an entry whose checksums and metadata were
	// confirmed against an evidence document.
	VerificationVerified Verification = "verified"
	// VerificationBlocked marks an entry that is known to be unavailable or
	// withdrawn. It is refused like an unverified entry but keeps its own
	// rejection reason.
	VerificationBlocked Verification = "blocked"
)

// Permission records whether a license allows a particular use.
//
// The values are part of the catalog file format and must not be renamed.
type Permission string

const (
	// PermissionAllowed means the upstream license permits the use.
	PermissionAllowed Permission = "allowed"
	// PermissionRestricted means the upstream license permits the use only
	// under extra conditions that must be shipped with the distribution.
	PermissionRestricted Permission = "restricted"
	// PermissionUnknown means the upstream license does not answer the
	// question. It is never treated as permission.
	PermissionUnknown Permission = "unknown"
)

// FileEntry describes one file of a model version.
//
// RelativePath is relative to the model directory, always uses forward
// slashes and never escapes it.
type FileEntry struct {
	// RelativePath is the path of the file inside the model directory.
	RelativePath string `json:"relative_path"`
	// Size is the size of the file in bytes.
	Size int64 `json:"size"`
	// SHA256 is the lower-case hex SHA-256 digest of the file.
	SHA256 string `json:"sha256"`
}

// Companion identifies an additional file downloaded for a single-file artifact.
type Companion struct {
	RelativePath string `json:"relative_path"`
	URL          string `json:"url"`
}

// Archive describes the downloadable artifact of a model version.
//
// For a single file model the artifact is the model file itself.
type Archive struct {
	// Companions supplies the remaining manifest files for a single-file artifact.
	Companions []Companion `json:"companions,omitempty"`
	// StripPrefix is the exact archive directory removed during extraction.
	StripPrefix string `json:"strip_prefix,omitempty"`
	// ExcludePaths lists auxiliary regular files omitted after prefix stripping.
	ExcludePaths []string `json:"exclude_paths,omitempty"`
	// URL is the HTTPS URL the artifact is downloaded from.
	URL string `json:"url"`
	// Size is the size of the artifact in bytes.
	Size int64 `json:"size"`
	// SHA256 is the lower-case hex SHA-256 digest of the artifact.
	SHA256 string `json:"sha256"`
}

// Entry is one model manifest of the catalog.
//
// The fields correspond one to one to the "Manifest 字段" table of
// Voxkite-design/docs/MODEL-MANAGER.md, which is the normative source of
// this structure.
type Entry struct {
	// ID is the unique model identifier and the name of its cache
	// directory.
	ID string `json:"id"`
	// Version is the immutable version of the model.
	Version string `json:"version"`
	// Provider is the upstream provider of the model.
	Provider string `json:"provider"`
	// Task is the task of the model: asr, tts, llm, vad or embedding.
	Task string `json:"task"`
	// ASRFamily is an opt-in binding to an adapter already compiled into Voxkite.
	// It is not an executable, provider override or policy grant.
	ASRFamily string `json:"asr_family,omitempty"`
	// Format is the weight or archive format of the model.
	Format string `json:"format"`
	// Quantization is the quantization of the model weights.
	Quantization string `json:"quantization"`
	// Files is the file manifest of the model directory.
	Files []FileEntry `json:"files"`
	// PreviousManifestSHA256 pins a complete earlier installation for read-only
	// compatibility after an upstream asset was replaced under the same URL.
	PreviousManifestSHA256 string `json:"previous_manifest_sha256,omitempty"`
	// Archive describes the downloadable artifact. It is nil when the
	// entry cannot be pulled.
	Archive *Archive `json:"archive,omitempty"`
	// License is the license identifier of the model.
	License string `json:"license"`
	// LicenseURL is the HTTPS URL of the license text.
	LicenseURL string `json:"license_url"`
	// Redistribution records whether the model may be redistributed.
	Redistribution Permission `json:"redistribution"`
	// CommercialUse records whether the model may be used commercially.
	CommercialUse Permission `json:"commercial_use"`
	// SourceURL is the HTTPS URL of the upstream source.
	SourceURL string `json:"source_url"`
	// SourceCommit is the immutable upstream revision of the model.
	SourceCommit string `json:"source_commit"`
	// Capabilities is the explicit capability declaration of the model.
	Capabilities []string `json:"capabilities"`
	// NativeCompat is the compatibility declaration towards the native
	// runtime.
	NativeCompat []string `json:"native_compat"`
	// Verification is the verification state of the entry.
	Verification Verification `json:"verification"`
	// VerifiedAt is the RFC3339 time the verification was completed.
	VerifiedAt string `json:"verified_at"`
	// VerifiedBy is the person or process that performed the verification.
	VerifiedBy string `json:"verified_by"`
	// Evidence is the repository relative path of the verification
	// evidence.
	Evidence string `json:"evidence"`
	// BlockedReason explains why a blocked entry is blocked.
	BlockedReason string `json:"blocked_reason,omitempty"`
}

// Catalog is the parsed model catalog.
type Catalog struct {
	// SchemaVersion is the version of the catalog file format.
	SchemaVersion int `json:"schema_version"`
	// Entries is the list of model manifests.
	Entries []Entry `json:"entries"`
}

// Policy is the download and distribution policy applied to catalog entries.
type Policy struct {
	// AllowUnverified permits entries whose verification state is not
	// verified. It mirrors the models.allow_unverified configuration key.
	AllowUnverified bool
}

// catalogIDPattern is the accepted shape of a model identifier.
var catalogIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// catalogSHA256Pattern is the accepted shape of a SHA-256 digest.
var catalogSHA256Pattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// catalogZeroSHA256 is the placeholder digest that the manifest rules
// forbid.
const catalogZeroSHA256 = "0000000000000000000000000000000000000000000000000000000000000000"

// catalogFloatingVersions are the version identifiers that do not pin an
// immutable model revision.
var catalogFloatingVersions = map[string]bool{
	"latest":   true,
	"main":     true,
	"master":   true,
	"head":     true,
	"dev":      true,
	"devel":    true,
	"develop":  true,
	"trunk":    true,
	"nightly":  true,
	"snapshot": true,
	"edge":     true,
	"current":  true,
	"tip":      true,
}

// catalogTasks are the accepted task identifiers.
var catalogTasks = map[string]bool{
	"asr":         true,
	"tts":         true,
	"llm":         true,
	"vad":         true,
	"embedding":   true,
	"punctuation": true,
}

// Parse parses and validates a model catalog.
//
// Unknown fields and malformed JSON are rejected. Structural problems return
// a *speech.Error with code INVALID_ARGUMENT. Fields that may be absent are
// not structural errors: they are completed by the normalization rules of the
// manifest contract.
func Parse(r io.Reader) (*Catalog, error) {
	if r == nil {
		return nil, speech.NewError(speech.CodeInvalidArgument, "catalog reader must not be nil")
	}
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	var c Catalog
	if err := dec.Decode(&c); err != nil {
		return nil, speech.WrapError(speech.CodeInvalidArgument, err, "catalog is not valid JSON")
	}
	if dec.More() {
		return nil, speech.NewError(speech.CodeInvalidArgument, "catalog contains more than one JSON document")
	}
	if err := c.catalogValidate(); err != nil {
		return nil, err
	}
	c.catalogNormalize()
	return &c, nil
}

// Load reads and parses the catalog stored at path.
//
// A missing or unreadable file returns a *speech.Error with code
// INVALID_ARGUMENT.
func Load(path string) (*Catalog, error) {
	if strings.TrimSpace(path) == "" {
		return nil, speech.NewError(speech.CodeInvalidArgument, "catalog path must not be empty")
	}
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, speech.NewError(speech.CodeInvalidArgument, "catalog file does not exist")
		}
		return nil, speech.WrapError(speech.CodeInvalidArgument, err, "catalog file cannot be opened")
	}
	defer f.Close()
	return Parse(f)
}

// Find looks an entry up by id and version.
//
// An empty version matches the unique version of the model. When the model
// has several versions the lookup fails.
func (c *Catalog) Find(id, version string) (Entry, bool) {
	if c == nil {
		return Entry{}, false
	}
	if version != "" {
		for _, e := range c.Entries {
			if e.ID == id && e.Version == version {
				return e, true
			}
		}
		return Entry{}, false
	}
	var found Entry
	count := 0
	for _, e := range c.Entries {
		if e.ID != id {
			continue
		}
		found = e
		count++
	}
	if count != 1 {
		return Entry{}, false
	}
	return found, true
}

// IsOnlineASR reports whether the entry selects the incremental ASR provider.
func (e Entry) IsOnlineASR() bool {
	return e.Task == "asr" && slices.Contains(e.Capabilities, string(speech.StreamingTrue))
}

// CheckDownload reports whether the entry may be downloaded automatically.
//
// The entry must be verified unless the policy allows unverified models, it
// must pin a version, it must declare files with valid digests and it must
// declare a downloadable artifact. A blocked entry is always refused.
// A refusal returns a *speech.Error with code FORBIDDEN.
func (e Entry) CheckDownload(p Policy) error {
	if e.Verification == VerificationBlocked {
		return speech.NewError(speech.CodeForbidden, "model %q version %q is blocked: %s", e.ID, e.Version, e.BlockedReason)
	}
	var missing []string
	if e.Verification != VerificationVerified && !p.AllowUnverified {
		missing = append(missing, "verification is not verified")
	}
	if strings.TrimSpace(e.Version) == "" {
		missing = append(missing, "version is missing")
	}
	if len(e.Files) == 0 {
		missing = append(missing, "files manifest is empty")
	}
	for _, f := range e.Files {
		if !catalogValidSHA256(f.SHA256) {
			missing = append(missing, "file "+f.RelativePath+" has no valid sha256")
		}
	}
	switch {
	case e.Archive == nil:
		missing = append(missing, "archive is missing")
	case !catalogValidHTTPSURL(e.Archive.URL):
		missing = append(missing, "archive url is not a valid https url")
	case !catalogValidSHA256(e.Archive.SHA256):
		missing = append(missing, "archive has no valid sha256")
	}
	if len(missing) > 0 {
		return speech.NewError(speech.CodeForbidden, "model %q version %q cannot be downloaded: %s",
			e.ID, e.Version, strings.Join(missing, "; "))
	}
	return nil
}

// CheckDistribute reports whether the entry may be distributed by default.
//
// The license, its URL, the provider, the quantization, the upstream URL, the
// upstream revision and the native compatibility must be known, and both the
// redistribution and the commercial use must be decided. A refusal returns a
// *speech.Error with code FORBIDDEN.
func (e Entry) CheckDistribute(p Policy) error {
	if e.Verification == VerificationBlocked {
		return speech.NewError(speech.CodeForbidden, "model %q version %q is blocked: %s", e.ID, e.Version, e.BlockedReason)
	}
	var missing []string
	if strings.TrimSpace(e.License) == "" {
		missing = append(missing, "license is missing")
	}
	if strings.TrimSpace(e.LicenseURL) == "" {
		missing = append(missing, "license_url is missing")
	}
	if strings.TrimSpace(e.Provider) == "" {
		missing = append(missing, "provider is missing")
	}
	if strings.TrimSpace(e.Quantization) == "" {
		missing = append(missing, "quantization is missing")
	}
	if strings.TrimSpace(e.SourceURL) == "" {
		missing = append(missing, "source_url is missing")
	}
	if strings.TrimSpace(e.SourceCommit) == "" {
		missing = append(missing, "source_commit is missing")
	}
	if len(e.NativeCompat) == 0 {
		missing = append(missing, "native_compat is empty")
	}
	if e.Redistribution == PermissionUnknown || e.Redistribution == "" {
		missing = append(missing, "redistribution is unknown")
	}
	if e.CommercialUse == PermissionUnknown || e.CommercialUse == "" {
		missing = append(missing, "commercial_use is unknown")
	}
	if e.Verification != VerificationVerified && !p.AllowUnverified {
		missing = append(missing, "verification is not verified")
	}
	if len(missing) > 0 {
		return speech.NewError(speech.CodeForbidden, "model %q version %q cannot be distributed: %s",
			e.ID, e.Version, strings.Join(missing, "; "))
	}
	return nil
}

// CheckImport reports whether the entry may be imported from a local source.
//
// The entry must pin a version, it must declare files with valid digests and
// it must record where the model came from. A refusal returns a
// *speech.Error with code INVALID_ARGUMENT.
func (e Entry) CheckImport() error {
	var missing []string
	if e.Archive != nil && !archiveValidOptions(e.Archive.StripPrefix, e.Archive.ExcludePaths, e.Files) {
		return speech.NewError(speech.CodeInvalidArgument, "model %q has an invalid archive extraction options", e.ID)
	}
	if strings.TrimSpace(e.Version) == "" {
		missing = append(missing, "version is missing")
	}
	if len(e.Files) == 0 {
		missing = append(missing, "files manifest is empty")
	}
	for _, f := range e.Files {
		if !catalogValidSHA256(f.SHA256) {
			missing = append(missing, "file "+f.RelativePath+" has no valid sha256")
		}
	}
	if strings.TrimSpace(e.SourceURL) == "" && strings.TrimSpace(e.Evidence) == "" {
		missing = append(missing, "neither source_url nor evidence records the origin")
	}
	if len(missing) > 0 {
		return speech.NewError(speech.CodeInvalidArgument, "model %q cannot be imported: %s",
			e.ID, strings.Join(missing, "; "))
	}
	return nil
}

// catalogValidate checks the structural rules of the manifest contract.
func (c *Catalog) catalogValidate() error {
	seen := make(map[string]bool, len(c.Entries))
	for i := range c.Entries {
		e := &c.Entries[i]
		if !catalogIDPattern.MatchString(e.ID) {
			return speech.NewError(speech.CodeInvalidArgument, "catalog entry %d has an invalid id %q", i, e.ID)
		}
		if err := e.catalogValidateEntry(); err != nil {
			return err
		}
		key := e.ID + "@" + e.Version
		if seen[key] {
			return speech.NewError(speech.CodeInvalidArgument, "catalog contains duplicate model %q version %q", e.ID, e.Version)
		}
		seen[key] = true
	}
	return nil
}

// catalogValidateEntry checks the structural rules of a single entry.
func (e *Entry) catalogValidateEntry() error {
	if e.PreviousManifestSHA256 != "" && !catalogValidSHA256(e.PreviousManifestSHA256) {
		return speech.NewError(speech.CodeInvalidArgument, "catalog entry %q has an invalid previous manifest digest", e.ID)
	}
	if strings.TrimSpace(e.Version) == "" {
		return speech.NewError(speech.CodeInvalidArgument, "catalog entry %q has no version", e.ID)
	}
	if catalogFloatingVersions[strings.ToLower(e.Version)] {
		return speech.NewError(speech.CodeInvalidArgument, "catalog entry %q uses the floating version %q", e.ID, e.Version)
	}
	if !catalogTasks[e.Task] {
		return speech.NewError(speech.CodeInvalidArgument, "catalog entry %q has an invalid task %q", e.ID, e.Task)
	}
	switch e.Verification {
	case "", VerificationUnverified, VerificationVerified, VerificationBlocked:
	default:
		return speech.NewError(speech.CodeInvalidArgument, "catalog entry %q has an invalid verification %q", e.ID, e.Verification)
	}
	if e.Verification == VerificationBlocked && strings.TrimSpace(e.BlockedReason) == "" {
		return speech.NewError(speech.CodeInvalidArgument, "catalog entry %q is blocked without a blocked_reason", e.ID)
	}
	seen := make(map[string]bool, len(e.Files))
	for _, f := range e.Files {
		if !catalogValidRelativePath(f.RelativePath) {
			return speech.NewError(speech.CodeInvalidArgument, "catalog entry %q has an invalid relative_path %q", e.ID, f.RelativePath)
		}
		if f.SHA256 != "" && !catalogValidSHA256(f.SHA256) {
			return speech.NewError(speech.CodeInvalidArgument, "catalog entry %q file %q has an invalid sha256", e.ID, f.RelativePath)
		}
		if seen[f.RelativePath] {
			return speech.NewError(speech.CodeInvalidArgument, "catalog entry %q lists file %q twice", e.ID, f.RelativePath)
		}
		seen[f.RelativePath] = true
	}
	if e.ASRFamily != "" {
		if _, err := e.ZipformerOptions(); err != nil {
			return err
		}
	}
	if e.Archive != nil {
		companions := make(map[string]bool)
		for _, c := range e.Archive.Companions {
			if !catalogValidRelativePath(c.RelativePath) || companions[c.RelativePath] || !seen[c.RelativePath] || !catalogValidHTTPSURL(c.URL) {
				return speech.NewError(speech.CodeInvalidArgument, "catalog entry %q has invalid companion", e.ID)
			}
			companions[c.RelativePath] = true
		}
		if !archiveValidOptions(e.Archive.StripPrefix, e.Archive.ExcludePaths, e.Files) {
			return speech.NewError(speech.CodeInvalidArgument, "catalog entry %q has an invalid archive extraction options", e.ID)
		}
		if e.Archive.URL != "" && !catalogValidHTTPSURL(e.Archive.URL) {
			return speech.NewError(speech.CodeInvalidArgument, "catalog entry %q has an invalid archive url", e.ID)
		}
		if e.Archive.SHA256 != "" && !catalogValidSHA256(e.Archive.SHA256) {
			return speech.NewError(speech.CodeInvalidArgument, "catalog entry %q has an invalid archive sha256", e.ID)
		}
	}
	if e.LicenseURL != "" && !catalogValidHTTPSURL(e.LicenseURL) {
		return speech.NewError(speech.CodeInvalidArgument, "catalog entry %q has an invalid license_url", e.ID)
	}
	if e.SourceURL != "" && !catalogValidHTTPSURL(e.SourceURL) {
		return speech.NewError(speech.CodeInvalidArgument, "catalog entry %q has an invalid source_url", e.ID)
	}
	return nil
}

// catalogNormalize applies the normalization rules of the manifest contract.
//
// A missing redistribution or commercial use becomes unknown, a missing
// verification becomes unverified and an entry whose verification evidence
// or descriptive metadata is incomplete loses its verified state.
func (c *Catalog) catalogNormalize() {
	for i := range c.Entries {
		c.Entries[i].catalogNormalizeEntry()
	}
}

// catalogNormalizeEntry applies the normalization rules to a single entry.
func (e *Entry) catalogNormalizeEntry() {
	if e.Redistribution == "" {
		e.Redistribution = PermissionUnknown
	}
	if e.CommercialUse == "" {
		e.CommercialUse = PermissionUnknown
	}
	if e.Verification == "" {
		e.Verification = VerificationUnverified
	}
	if e.Capabilities == nil {
		e.Capabilities = []string{}
	}
	if e.Verification != VerificationVerified {
		return
	}
	if !e.catalogHasVerificationEvidence() || !e.catalogHasDescriptiveMetadata() {
		e.Verification = VerificationUnverified
	}
}

// catalogHasVerificationEvidence reports whether the entry records who
// verified it, when and on which evidence.
func (e *Entry) catalogHasVerificationEvidence() bool {
	if strings.TrimSpace(e.VerifiedAt) == "" || strings.TrimSpace(e.VerifiedBy) == "" || strings.TrimSpace(e.Evidence) == "" {
		return false
	}
	if _, err := time.Parse(time.RFC3339, e.VerifiedAt); err != nil {
		return false
	}
	return true
}

// catalogHasDescriptiveMetadata reports whether the entry carries the
// metadata the distribution gate requires.
func (e *Entry) catalogHasDescriptiveMetadata() bool {
	if strings.TrimSpace(e.Provider) == "" || strings.TrimSpace(e.Quantization) == "" {
		return false
	}
	if strings.TrimSpace(e.LicenseURL) == "" || strings.TrimSpace(e.SourceURL) == "" {
		return false
	}
	if strings.TrimSpace(e.SourceCommit) == "" {
		return false
	}
	if len(e.NativeCompat) == 0 || len(e.Capabilities) == 0 {
		return false
	}
	return true
}

// catalogValidSHA256 reports whether s is a usable SHA-256 digest.
//
// Placeholder digests are refused: the manifest rules forbid invented
// checksums.
func catalogValidSHA256(s string) bool {
	if !catalogSHA256Pattern.MatchString(s) {
		return false
	}
	return s != catalogZeroSHA256
}

// catalogValidRelativePath reports whether p is a safe relative path inside
// a model directory.
func catalogValidRelativePath(p string) bool {
	if p == "" || strings.Contains(p, `\`) {
		return false
	}
	if strings.HasPrefix(p, "/") {
		return false
	}
	if len(p) >= 2 && p[1] == ':' {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

// catalogValidHTTPSURL reports whether raw is an absolute https URL.
func catalogValidHTTPSURL(raw string) bool {
	if raw == "" {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return u.Scheme == "https" && u.Host != ""
}
