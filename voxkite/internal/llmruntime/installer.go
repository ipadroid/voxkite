package llmruntime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Default limits of a runtime download.
const (
	// DefaultMaxDownloadBytes is the default maximum size of a runtime
	// archive.
	DefaultMaxDownloadBytes int64 = 512 << 20
	// DefaultMaxRedirects is the default number of redirects a download may
	// follow.
	DefaultMaxRedirects = 5
	// DefaultDownloadTimeout is the default timeout of a whole download.
	DefaultDownloadTimeout = 30 * time.Minute
	// DefaultRuntimeDirName is the directory the runtime is installed into
	// below the user cache directory.
	DefaultRuntimeDirName = "voxkite/runtime/llama.cpp"
)

// downloadTempPrefix is the prefix of the staging directories that hold a
// download or an extraction.
const downloadTempPrefix = ".partial-"

// InstallerOptions configures an Installer.
type InstallerOptions struct {
	// Root is the directory the runtimes are installed into. It defaults
	// to the llama.cpp directory below the user cache directory.
	Root string
	// Manifest is the pinned asset manifest. It defaults to
	// DefaultAssetManifest.
	Manifest AssetManifest
	// GOOS is the operating system the asset is selected for. It defaults
	// to the operating system of the running binary.
	GOOS string
	// GOARCH is the architecture the asset is selected for. It defaults to
	// the architecture of the running binary.
	GOARCH string
	// Client is the HTTP client used for the download. A nil client
	// selects a client with the default timeout and the default redirect
	// budget.
	Client *http.Client
	// MaxBytes is the maximum size of the downloaded archive. Zero means
	// DefaultMaxDownloadBytes.
	MaxBytes int64
	// MaxRedirects is the maximum number of redirects a download may
	// follow. Zero means DefaultMaxRedirects.
	MaxRedirects int
	// Timeout is the timeout of a whole download. Zero means
	// DefaultDownloadTimeout.
	Timeout time.Duration
}

// Installer downloads, verifies and installs a llama.cpp runtime.
//
// The installer refuses an asset whose size or digest is unknown. It never
// downgrades the verification to a best effort download.
type Installer struct {
	root         string
	manifest     AssetManifest
	goos         string
	goarch       string
	client       *http.Client
	maxBytes     int64
	maxRedirects int
	timeout      time.Duration
}

// NewInstaller creates an Installer.
func NewInstaller(opts InstallerOptions) (*Installer, error) {
	root := opts.Root
	if root == "" {
		base, err := os.UserCacheDir()
		if err != nil {
			return nil, fmt.Errorf("cannot locate the user cache directory: %w", err)
		}
		root = filepath.Join(base, filepath.FromSlash(DefaultRuntimeDirName))
	}
	manifest := opts.Manifest
	if len(manifest.Assets) == 0 {
		manifest = DefaultAssetManifest()
	}
	goos := opts.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	goarch := opts.GOARCH
	if goarch == "" {
		goarch = runtime.GOARCH
	}

	maxBytes := opts.MaxBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMaxDownloadBytes
	}
	maxRedirects := opts.MaxRedirects
	if maxRedirects <= 0 {
		maxRedirects = DefaultMaxRedirects
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultDownloadTimeout
	}

	i := &Installer{
		root:         root,
		manifest:     manifest,
		goos:         goos,
		goarch:       goarch,
		maxBytes:     maxBytes,
		maxRedirects: maxRedirects,
		timeout:      timeout,
	}
	client := &http.Client{}
	if opts.Client != nil {
		copied := *opts.Client
		client = &copied
	}
	if client.Timeout == 0 {
		client.Timeout = timeout
	}
	if client.CheckRedirect == nil {
		client.CheckRedirect = i.checkRedirect
	}
	i.client = client
	return i, nil
}

// Root returns the directory the runtimes are installed into.
func (i *Installer) Root() string {
	return i.root
}

// Manifest returns the pinned asset manifest of the installer.
func (i *Installer) Manifest() AssetManifest {
	return i.manifest
}

// Install downloads, verifies and installs the runtime of the pinned build.
//
// The install is atomic. The archive is downloaded into a staging directory
// below the root, verified against the size and the SHA-256 digest of the
// pinned asset, extracted into a second staging directory and only then
// renamed into place. Every failure removes the staging data and leaves the
// root untouched.
//
// An install that already exists and still matches the pinned asset is
// idempotent: the existing manifest is returned and no request is sent.
func (i *Installer) Install(ctx context.Context) (RuntimeManifest, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return RuntimeManifest{}, fmt.Errorf("the runtime install was cancelled: %w", err)
	}

	asset, err := i.manifest.Asset(i.goos, i.goarch)
	if err != nil {
		return RuntimeManifest{}, err
	}
	if !asset.Verified() {
		return RuntimeManifest{}, fmt.Errorf(
			"the llama.cpp asset %s of %s/%s has no official size and digest, so it is not installed",
			asset.Name, i.goos, i.goarch)
	}
	if !asset.Observed {
		return RuntimeManifest{}, fmt.Errorf(
			"the llama.cpp runtime of %s/%s was never installed on a real machine, so its health check was never observed and it is not installed",
			i.goos, i.goarch)
	}

	finalDir := filepath.Join(i.root, i.manifest.Build)
	if existing, err := ReadManifest(finalDir); err == nil {
		if existing.SHA256 == asset.SHA256 && existing.Verified.SHA256 && existing.Verified.Size {
			return existing, nil
		}
		return RuntimeManifest{}, fmt.Errorf(
			"the runtime directory %s already holds a different runtime, so it is not overwritten",
			filepath.Base(finalDir))
	} else if _, statErr := os.Stat(finalDir); statErr == nil {
		return RuntimeManifest{}, fmt.Errorf(
			"the runtime directory %s already exists without a manifest, so it is not overwritten",
			filepath.Base(finalDir))
	}

	if err := os.MkdirAll(i.root, 0o755); err != nil {
		return RuntimeManifest{}, fmt.Errorf("cannot create the runtime directory: %w", err)
	}

	downloadDir, err := os.MkdirTemp(i.root, downloadTempPrefix+asset.SHA256[:8]+"-")
	if err != nil {
		return RuntimeManifest{}, fmt.Errorf("cannot create the download directory: %w", err)
	}
	defer func() {
		_ = os.RemoveAll(downloadDir)
	}()

	archive := filepath.Join(downloadDir, asset.Name)
	if err := i.download(ctx, asset, archive); err != nil {
		return RuntimeManifest{}, err
	}

	extractDir, err := os.MkdirTemp(i.root, downloadTempPrefix+"extract-")
	if err != nil {
		return RuntimeManifest{}, fmt.Errorf("cannot create the extraction directory: %w", err)
	}
	defer func() {
		_ = os.RemoveAll(extractDir)
	}()

	if err := extractAsset(archive, asset.Name, extractDir); err != nil {
		return RuntimeManifest{}, err
	}

	payloadDir := filepath.Join(extractDir, asset.ArchiveDir)
	if _, err := os.Stat(payloadDir); err != nil {
		return RuntimeManifest{}, fmt.Errorf(
			"the runtime archive does not hold the expected directory %s: %w", asset.ArchiveDir, err)
	}

	entrypoints, err := checkEntrypoints(payloadDir)
	if err != nil {
		return RuntimeManifest{}, err
	}

	manifest := RuntimeManifest{
		Name:        "llama.cpp",
		Version:     asset.Version,
		Build:       i.manifest.Build,
		Commit:      asset.Commit,
		OS:          i.goos,
		Arch:        i.goarch,
		Asset:       asset.Name,
		URL:         asset.URL,
		Size:        asset.Size,
		SHA256:      asset.SHA256,
		InstallDir:  filepath.Join(finalDir, asset.ArchiveDir),
		Entrypoints: entrypoints,
		RPath:       asset.RPath,
		CodeSign:    asset.CodeSign,
		Verified: Verification{
			Size:        true,
			SHA256:      true,
			Entrypoints: true,
			Notes:       "the archive matched the official size and SHA-256 digest of the pinned release asset",
		},
	}
	if err := WriteManifest(extractDir, manifest); err != nil {
		return RuntimeManifest{}, err
	}

	if err := os.Rename(extractDir, finalDir); err != nil {
		return RuntimeManifest{}, fmt.Errorf("cannot install the runtime directory: %w", err)
	}
	if err := WriteCurrent(i.root, i.manifest.Build); err != nil {
		return RuntimeManifest{}, err
	}
	return manifest, nil
}

// checkEntrypoints verifies that the extracted payload holds every declared
// entrypoint and returns their names.
func checkEntrypoints(payloadDir string) ([]string, error) {
	entrypoints := []string{ServerEntrypoint, CLIEntrypoint}
	for _, name := range entrypoints {
		path := filepath.Join(payloadDir, name)
		info, err := os.Stat(path)
		if err != nil {
			return nil, fmt.Errorf("the runtime payload does not hold the entrypoint %s: %w", name, err)
		}
		if info.IsDir() {
			return nil, fmt.Errorf("the runtime entrypoint %s is a directory", name)
		}
		if info.Mode().Perm()&0o111 == 0 {
			return nil, fmt.Errorf("the runtime entrypoint %s is not executable", name)
		}
	}
	return entrypoints, nil
}

// download fetches the asset into dest.
//
// The size and the SHA-256 digest of the payload are checked while it is
// written. A mismatch leaves no file behind.
func (i *Installer) download(ctx context.Context, asset Asset, dest string) error {
	if err := validateAssetURL(asset.URL); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, asset.URL, nil)
	if err != nil {
		return fmt.Errorf("cannot build the runtime download request: %w", err)
	}
	req.Header.Set("Accept-Encoding", "identity")

	resp, err := i.client.Do(req)
	if err != nil {
		return fmt.Errorf("cannot download the runtime archive: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("the runtime download answered with the status %d", resp.StatusCode)
	}
	if resp.ContentLength >= 0 && resp.ContentLength != asset.Size {
		return fmt.Errorf("the runtime archive is %d bytes, want %d", resp.ContentLength, asset.Size)
	}
	if asset.Size > i.maxBytes {
		return fmt.Errorf("the runtime archive is %d bytes, the limit is %d bytes", asset.Size, i.maxBytes)
	}

	f, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("cannot create the runtime archive file: %w", err)
	}
	digest := sha256.New()
	written, copyErr := io.Copy(io.MultiWriter(f, digest), io.LimitReader(resp.Body, asset.Size+1))
	closeErr := f.Close()
	if copyErr != nil {
		return fmt.Errorf("cannot download the runtime archive: %w", copyErr)
	}
	if closeErr != nil {
		return fmt.Errorf("cannot close the runtime archive file: %w", closeErr)
	}
	if written != asset.Size {
		return fmt.Errorf("the runtime archive is %d bytes, want %d", written, asset.Size)
	}
	got := hex.EncodeToString(digest.Sum(nil))
	if !strings.EqualFold(got, asset.SHA256) {
		return fmt.Errorf("the runtime archive has the sha256 %s, want %s", got, asset.SHA256)
	}
	return nil
}

// checkRedirect is the redirect policy of the download client.
//
// The redirect budget is bounded and a redirect from https to plain http is
// refused.
func (i *Installer) checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= i.maxRedirects {
		return fmt.Errorf("the runtime download exceeded %d redirects", i.maxRedirects)
	}
	if len(via) > 0 && via[0].URL.Scheme == "https" && req.URL.Scheme == "http" {
		return fmt.Errorf("the runtime download redirects from https to plain http")
	}
	return nil
}

// validateAssetURL checks that the asset url is an https url.
//
// A plain http url is accepted for a loopback host only, so a test server
// can serve the archive without weakening the transport of a real download.
func validateAssetURL(raw string) error {
	if strings.TrimSpace(raw) == "" {
		return errors.New("the runtime asset url is empty")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("the runtime asset url is not a valid url: %w", err)
	}
	switch u.Scheme {
	case "https":
		if u.Host == "" {
			return errors.New("the runtime asset url has no host")
		}
		return nil
	case "http":
		if u.Host == "" {
			return errors.New("the runtime asset url has no host")
		}
		host := u.Hostname()
		if host == "localhost" {
			return nil
		}
		ip := net.ParseIP(host)
		if ip == nil || !ip.IsLoopback() {
			return fmt.Errorf("the plain http runtime asset url %q is not a loopback address", raw)
		}
		return nil
	default:
		return fmt.Errorf("the runtime asset url scheme %q is not http or https", u.Scheme)
	}
}
