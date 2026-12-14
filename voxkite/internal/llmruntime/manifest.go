package llmruntime

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// ManifestFile is the name of the runtime manifest inside an install
// directory.
const ManifestFile = "RUNTIME.json"

// CurrentFile is the name of the file that points at the build the runtime
// manager uses by default. It holds the build id and is replaced atomically.
const CurrentFile = "current"

// ServerEntrypoint is the name of the HTTP server binary of the runtime.
const ServerEntrypoint = "llama-server"

// CLIEntrypoint is the name of the local debug binary of the runtime.
const CLIEntrypoint = "llama-cli"

// Verification records what the installer actually checked.
//
// Every field is the result of a real check. A field is never set because a
// value was expected.
type Verification struct {
	// Size reports that the downloaded payload matched the official size.
	Size bool `json:"size"`
	// SHA256 reports that the downloaded payload matched the official
	// SHA-256 digest.
	SHA256 bool `json:"sha256"`
	// Entrypoints reports that every declared entrypoint exists in the
	// installed payload.
	Entrypoints bool `json:"entrypoints"`
	// Notes records the observations of the install.
	Notes string `json:"notes,omitempty"`
}

// RuntimeManifest is the content of the RUNTIME.json file of an install.
//
// It is written by the installer and read by the supervisor. The verified
// field only holds real verification results.
type RuntimeManifest struct {
	// Name is the name of the runtime.
	Name string `json:"name"`
	// Version is the version string of the build.
	Version string `json:"version"`
	// Build is the pinned release build.
	Build string `json:"build"`
	// Commit is the upstream commit of the build.
	Commit string `json:"commit"`
	// OS is the operating system of the build.
	OS string `json:"os"`
	// Arch is the architecture of the build.
	Arch string `json:"arch"`
	// Asset is the file name of the release asset.
	Asset string `json:"asset"`
	// URL is the download location of the release asset.
	URL string `json:"url"`
	// Size is the official size of the release asset.
	Size int64 `json:"size"`
	// SHA256 is the official SHA-256 digest of the release asset.
	SHA256 string `json:"sha256"`
	// InstallDir is the directory the runtime was installed into.
	InstallDir string `json:"install_dir"`
	// Entrypoints holds the entrypoints of the runtime, relative to the
	// install directory.
	Entrypoints []string `json:"entrypoints"`
	// RPath is the runtime search path of the prebuilt binaries.
	RPath string `json:"rpath"`
	// CodeSign is the code signature state of the prebuilt binaries.
	CodeSign string `json:"codesign"`
	// Verified holds the real verification results of the install.
	Verified Verification `json:"verified"`
}

// manifestAlias is the alias of RuntimeManifest that carries no custom
// unmarshalling. It is used to decode a manifest without recursing into
// the custom unmarshaller of the type.
type manifestAlias RuntimeManifest

// UnmarshalJSON decodes a runtime manifest.
//
// The build of an old or a hand written manifest can be a number instead of
// a string. Such a number is read as the equivalent string, so a manifest
// of an older shape is read without a change of the type of the field. The
// number is read as it is written, so 13051 becomes "13051".
//
// Every other field keeps the strict decoding of encoding/json: a field of
// a wrong type is an error and an unknown field is ignored.
func (m *RuntimeManifest) UnmarshalJSON(payload []byte) error {
	aux := struct {
		manifestAlias
		Build json.RawMessage `json:"build"`
	}{}
	if err := json.Unmarshal(payload, &aux); err != nil {
		return err
	}
	build, err := decodeManifestBuild(aux.Build)
	if err != nil {
		return err
	}
	*m = RuntimeManifest(aux.manifestAlias)
	m.Build = build
	return nil
}

// decodeManifestBuild decodes the build of a manifest.
//
// A missing or null build is an empty build. A string is kept as it is. A
// number is read as its decimal literal. Every other type is an error.
func decodeManifestBuild(raw json.RawMessage) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return "", nil
	}
	switch trimmed[0] {
	case '"':
		var build string
		if err := json.Unmarshal(trimmed, &build); err != nil {
			return "", fmt.Errorf("the build of the runtime manifest is not a string: %w", err)
		}
		return build, nil
	case '{', '[':
		return "", fmt.Errorf("the build of the runtime manifest is neither a string nor a number")
	default:
		var number json.Number
		if err := json.Unmarshal(trimmed, &number); err != nil {
			return "", fmt.Errorf("the build of the runtime manifest is neither a string nor a number: %w", err)
		}
		return number.String(), nil
	}
}

// WriteManifest writes the manifest into dir.
//
// The manifest is written into a temporary file in the same directory and
// renamed into place, so a reader never sees a half written manifest.
func WriteManifest(dir string, manifest RuntimeManifest) error {
	payload, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return fmt.Errorf("cannot encode the runtime manifest: %w", err)
	}
	payload = append(payload, '\n')

	tmp, err := os.CreateTemp(dir, ".runtime-manifest-*")
	if err != nil {
		return fmt.Errorf("cannot create the runtime manifest: %w", err)
	}
	name := tmp.Name()
	if _, err := tmp.Write(payload); err != nil {
		tmp.Close()
		os.Remove(name)
		return fmt.Errorf("cannot write the runtime manifest: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return fmt.Errorf("cannot close the runtime manifest: %w", err)
	}
	if err := os.Rename(name, filepath.Join(dir, ManifestFile)); err != nil {
		os.Remove(name)
		return fmt.Errorf("cannot install the runtime manifest: %w", err)
	}
	return nil
}

// ReadManifest reads the manifest of an install directory.
//
// A missing manifest returns an error that matches fs.ErrNotExist.
func ReadManifest(dir string) (RuntimeManifest, error) {
	payload, err := os.ReadFile(filepath.Join(dir, ManifestFile))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return RuntimeManifest{}, fmt.Errorf("the runtime manifest of %s does not exist: %w", dir, err)
		}
		return RuntimeManifest{}, fmt.Errorf("cannot read the runtime manifest of %s: %w", dir, err)
	}
	var manifest RuntimeManifest
	if err := json.Unmarshal(payload, &manifest); err != nil {
		return RuntimeManifest{}, fmt.Errorf("cannot decode the runtime manifest of %s: %w", dir, err)
	}
	installDir, err := resolveInstallDir(dir, manifest.InstallDir)
	if err != nil {
		return RuntimeManifest{}, fmt.Errorf("cannot resolve the install dir of the runtime manifest of %s: %w", dir, err)
	}
	manifest.InstallDir = installDir
	return manifest, nil
}

// resolveInstallDir returns the install directory of a manifest.
//
// The install dir of a manifest written by the installer is absolute and is
// kept as it is. An old or a hand written manifest can hold a relative
// path; it is resolved against the directory that holds the manifest. The
// result is cleaned, so a relative path that leaves the manifest directory
// keeps its cleaned absolute form: the reader reports the path it found
// instead of refusing the manifest.
func resolveInstallDir(dir, installDir string) (string, error) {
	if installDir == "" {
		return "", nil
	}
	if filepath.IsAbs(installDir) {
		return installDir, nil
	}
	base := dir
	if !filepath.IsAbs(base) {
		absolute, err := filepath.Abs(base)
		if err != nil {
			return "", err
		}
		base = absolute
	}
	return filepath.Clean(filepath.Join(base, installDir)), nil
}

// WriteCurrent points the runtime root at a build.
//
// The file is written into a temporary file in the same directory and
// renamed into place, so the switch is atomic.
func WriteCurrent(root, build string) error {
	tmp, err := os.CreateTemp(root, ".current-*")
	if err != nil {
		return fmt.Errorf("cannot create the current pointer: %w", err)
	}
	name := tmp.Name()
	if _, err := tmp.WriteString(build + "\n"); err != nil {
		tmp.Close()
		os.Remove(name)
		return fmt.Errorf("cannot write the current pointer: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return fmt.Errorf("cannot close the current pointer: %w", err)
	}
	if err := os.Rename(name, filepath.Join(root, CurrentFile)); err != nil {
		os.Remove(name)
		return fmt.Errorf("cannot install the current pointer: %w", err)
	}
	return nil
}

// ReadCurrent returns the build the runtime root points at.
//
// A missing pointer returns an empty build and a nil error.
func ReadCurrent(root string) (string, error) {
	payload, err := os.ReadFile(filepath.Join(root, CurrentFile))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}
		return "", fmt.Errorf("cannot read the current pointer: %w", err)
	}
	return string(trimSpace(payload)), nil
}

// trimSpace removes the surrounding white space of a payload.
func trimSpace(payload []byte) []byte {
	start := 0
	for start < len(payload) && isSpace(payload[start]) {
		start++
	}
	end := len(payload)
	for end > start && isSpace(payload[end-1]) {
		end--
	}
	return payload[start:end]
}

// isSpace reports whether b is an ASCII white space.
func isSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\v' || b == '\f'
}
