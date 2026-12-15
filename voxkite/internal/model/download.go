package model

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// Default limits of a model download.
const (
	// DefaultMaxDownloadBytes is the default maximum size of a downloaded
	// model artifact.
	DefaultMaxDownloadBytes int64 = 4 << 30
	// DefaultMaxRedirects is the default number of redirects a download may
	// follow.
	DefaultMaxRedirects = 3
	// DefaultDownloadTimeout is the default timeout of a whole download.
	DefaultDownloadTimeout = 30 * time.Minute
)

// downloadTempPrefix is the prefix of the temporary directory that holds the
// downloaded artifact.
const downloadTempPrefix = ".download-"

// downloadLockSuffix is the suffix of the lock file that serializes the
// downloads of one model version across processes.
const downloadLockSuffix = ".download.lock"

// DownloadLimits bounds the resources a download may consume.
//
// A zero value selects the default of every field.
type DownloadLimits struct {
	// MaxBytes is the maximum size of the downloaded artifact. Zero means
	// DefaultMaxDownloadBytes.
	MaxBytes int64
	// MaxRedirects is the maximum number of redirects a download may
	// follow. Zero means DefaultMaxRedirects.
	MaxRedirects int
	// Timeout is the timeout of a whole download. Zero means
	// DefaultDownloadTimeout.
	Timeout time.Duration
}

// downloadLimits returns the limits with the defaults applied.
func (l DownloadLimits) downloadLimits() DownloadLimits {
	if l.MaxBytes <= 0 {
		l.MaxBytes = DefaultMaxDownloadBytes
	}
	if l.MaxRedirects <= 0 {
		l.MaxRedirects = DefaultMaxRedirects
	}
	if l.Timeout <= 0 {
		l.Timeout = DefaultDownloadTimeout
	}
	return l
}

// DownloadOptions configures a Downloader.
type DownloadOptions struct {
	// Store is the store the artifacts are installed into. It must not be
	// nil.
	Store *Store
	// Policy is the download policy applied to the catalog entries. It
	// mirrors the models.allow_unverified configuration key.
	Policy Policy
	// Client is the HTTP client used for the download. A nil client selects
	// a client with the default timeout and the default redirect budget.
	Client *http.Client
	// Limits bounds the size, the redirect budget and the timeout of a
	// download.
	Limits DownloadLimits
	// LockTimeout is the longest wait for the cross process download lock.
	// Zero means DefaultLockTimeout.
	LockTimeout time.Duration
}

// downloadCall is one running download that concurrent callers share.
type downloadCall struct {
	// done is closed when the download finished.
	done chan struct{}
	// err is the result of the download. It is written before done is
	// closed.
	err error
}

// Downloader pulls model artifacts into a Store.
//
// The downloader accepts http and https urls only. A plain http url is
// accepted for a loopback host only, so a catalog entry can never pull a
// model over an unencrypted connection to a remote host.
//
// The artifact is downloaded into a temporary file, checked against the size
// and the SHA-256 digest of the catalog entry and only then installed into
// the store. The install runs under a cross process lock and leaves the store
// in the state of the manifest or in the state before the download.
//
// Concurrent pulls of the same model and version share a single download: the
// first caller performs the work and every other caller receives the result
// of that download.
type Downloader struct {
	store       *Store
	policy      Policy
	client      *http.Client
	limits      DownloadLimits
	lockTimeout time.Duration

	// mu guards inflight.
	mu sync.Mutex
	// inflight holds the running downloads by model key.
	inflight map[string]*downloadCall
}

// NewDownloader creates a Downloader.
//
// A missing store returns a *speech.Error with code INVALID_ARGUMENT.
func NewDownloader(opts DownloadOptions) (*Downloader, error) {
	if opts.Store == nil {
		return nil, speech.NewError(speech.CodeInvalidArgument, "the downloader needs a store")
	}
	limits := opts.Limits.downloadLimits()
	lockTimeout := opts.LockTimeout
	if lockTimeout <= 0 {
		lockTimeout = DefaultLockTimeout
	}

	d := &Downloader{
		store:       opts.Store,
		policy:      opts.Policy,
		limits:      limits,
		lockTimeout: lockTimeout,
		inflight:    make(map[string]*downloadCall),
	}

	client := &http.Client{}
	if opts.Client != nil {
		copied := *opts.Client
		client = &copied
	}
	if client.Timeout == 0 {
		client.Timeout = limits.Timeout
	}
	previousRedirect := client.CheckRedirect
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if err := d.checkRedirect(req, via); err != nil {
			return err
		}
		if previousRedirect != nil {
			return previousRedirect(req, via)
		}
		return nil
	}
	d.client = client
	return d, nil
}

// Store returns the store the artifacts are installed into.
func (d *Downloader) Store() *Store {
	return d.store
}

// Pull downloads the artifact of entry and installs it into the store.
//
// The url scheme is checked before the catalog gate, so an entry that points
// to a url that is not http or https is refused with INVALID_ARGUMENT. The
// entry must pass the catalog download gate, so an entry that is not
// verified is refused unless the policy allows unverified models and a
// blocked entry is always refused.
//
// The pull is idempotent: an installed version that still verifies is left
// untouched and no request is sent. A checksum or size mismatch refuses the
// install and removes the temporary files.
func (d *Downloader) Pull(ctx context.Context, entry Entry) error {
	if d == nil {
		return speech.NewError(speech.CodeInternal, "the downloader is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return storeContextError(err)
	}
	if entry.Archive != nil {
		if !archiveValidOptions(entry.Archive.StripPrefix, entry.Archive.ExcludePaths, entry.Files) {
			return speech.NewError(speech.CodeInvalidArgument, "invalid archive extraction options")
		}
		if err := downloadValidateURL(entry.Archive.URL); err != nil {
			return err
		}
	}
	if err := entry.CheckDownload(d.policy); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, d.limits.Timeout)
	defer cancel()
	return d.pullUnchecked(ctx, entry)
}

// pullUnchecked downloads the artifact of entry without the catalog gate.
//
// Pull calls it after the gate passed. It shares one download between the
// concurrent callers of the same model and version.
func (d *Downloader) pullUnchecked(ctx context.Context, entry Entry) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return storeContextError(err)
	}
	key := entry.ID + "@" + entry.Version
	if entry.Archive != nil {
		key += ":" + entry.Archive.SHA256
	}

	d.mu.Lock()
	if call, ok := d.inflight[key]; ok {
		d.mu.Unlock()
		select {
		case <-call.done:
			return call.err
		case <-ctx.Done():
			return storeContextError(ctx.Err())
		}
	}
	call := &downloadCall{done: make(chan struct{})}
	d.inflight[key] = call
	d.mu.Unlock()

	err := d.install(ctx, entry)

	d.mu.Lock()
	delete(d.inflight, key)
	d.mu.Unlock()
	call.err = err
	close(call.done)
	return err
}

// install downloads the artifact and installs it into the store.
//
// The download runs under a cross process lock that belongs to the model
// version, so two processes do not download the same artifact twice.
func (d *Downloader) install(ctx context.Context, entry Entry) error {
	if err := storeCheckSegments(entry); err != nil {
		return err
	}
	if entry.Archive == nil {
		return speech.NewError(speech.CodeInvalidArgument,
			"model %q version %q has no archive", entry.ID, entry.Version)
	}
	if entry.Archive.Size <= 0 {
		return speech.NewError(speech.CodeInvalidArgument,
			"model %q version %q has an invalid archive size", entry.ID, entry.Version)
	}
	if !catalogValidSHA256(entry.Archive.SHA256) {
		return speech.NewError(speech.CodeInvalidArgument,
			"model %q version %q has an invalid archive sha256", entry.ID, entry.Version)
	}
	if entry.Archive.Size > d.limits.MaxBytes {
		return speech.NewError(speech.CodeResourceExhausted,
			"the archive of model %q version %q is %d bytes, the limit is %d bytes",
			entry.ID, entry.Version, entry.Archive.Size, d.limits.MaxBytes)
	}

	if err := d.validateCompanions(entry); err != nil {
		return err
	}

	idDir := filepath.Join(d.store.Root(), entry.ID)
	if err := storeEnsureIDDir(d.store.Root(), entry.ID); err != nil {
		return speech.WrapError(speech.CodeInvalidArgument, err, "invalid model directory")
	}
	release, err := lockFile(ctx, filepath.Join(idDir, entry.Version+downloadLockSuffix), d.lockTimeout)
	if err != nil {
		return err
	}
	defer release()

	if d.store.Exists(entry) {
		err := d.store.Verify(ctx, entry)
		switch {
		case err == nil:
			return nil
		case errors.Is(err, speech.ErrModelNotFound):
		default:
			return err
		}
	}

	tmpDir, err := os.MkdirTemp(idDir, downloadTempPrefix)
	if err != nil {
		return speech.WrapError(speech.CodeInternal, err, "cannot create the download directory")
	}
	defer func() {
		_ = os.RemoveAll(tmpDir)
	}()

	artifact := filepath.Join(tmpDir, "artifact")
	if err := d.fetch(ctx, *entry.Archive, artifact); err != nil {
		return err
	}

	if downloadIsArchive(artifact) {
		if len(entry.Archive.Companions) != 0 {
			return speech.NewError(speech.CodeInvalidArgument, "archive cannot have companions")
		}
		return d.store.Import(ctx, entry, artifact)
	}
	return d.installSingleFile(ctx, entry, artifact, tmpDir)
}

// validateCompanions validates a single-file mapping before any network request.
// A tar artifact has no matching manifest file and no companions.
func (d *Downloader) validateCompanions(entry Entry) error {
	a := entry.Archive
	files := make(map[string]FileEntry, len(entry.Files))
	primary := ""
	matches := 0
	for _, f := range entry.Files {
		if !catalogValidRelativePath(f.RelativePath) || f.Size < 0 || !catalogValidSHA256(f.SHA256) {
			return speech.NewError(speech.CodeInvalidArgument, "invalid manifest file")
		}
		if _, ok := files[f.RelativePath]; ok {
			return speech.NewError(speech.CodeInvalidArgument, "duplicate manifest file")
		}
		files[f.RelativePath] = f
		if f.Size == a.Size && f.SHA256 == a.SHA256 {
			matches++
			primary = f.RelativePath
		}
	}
	if matches == 0 && len(a.Companions) == 0 {
		return nil
	}
	if matches != 1 {
		return speech.NewError(speech.CodeInvalidArgument, "primary artifact must match exactly one file")
	}
	seen := map[string]bool{primary: true}
	total := a.Size
	for _, c := range a.Companions {
		if !catalogValidRelativePath(c.RelativePath) || seen[c.RelativePath] {
			return speech.NewError(speech.CodeInvalidArgument, "invalid or duplicate companion path")
		}
		f, ok := files[c.RelativePath]
		if !ok {
			return speech.NewError(speech.CodeInvalidArgument, "companion is not in manifest")
		}
		if !catalogValidHTTPSURL(c.URL) {
			return speech.NewError(speech.CodeInvalidArgument, "invalid companion url")
		}
		if err := downloadValidateURL(c.URL); err != nil {
			return err
		}
		if f.Size > d.limits.MaxBytes-total {
			return speech.NewError(speech.CodeResourceExhausted, "download exceeds total byte limit")
		}
		total += f.Size
		seen[c.RelativePath] = true
	}
	if len(seen) != len(files) {
		return speech.NewError(speech.CodeInvalidArgument, "companions do not cover manifest")
	}
	return nil
}

// installSingleFile installs an artifact that is a single model file.
//
// The artifact is not an archive, so it is placed at the relative path of the
// file manifest before the store installs it.
func (d *Downloader) installSingleFile(ctx context.Context, entry Entry, artifact, tmpDir string) error {
	primary := -1
	for i, f := range entry.Files {
		if f.Size == entry.Archive.Size && f.SHA256 == entry.Archive.SHA256 {
			if primary >= 0 {
				return speech.NewError(speech.CodeInvalidArgument, "ambiguous primary artifact")
			}
			primary = i
		}
	}
	if primary < 0 {
		return speech.NewError(speech.CodeInvalidArgument, "primary artifact is absent from manifest")
	}
	stage := func(relative string) (string, error) {
		path := filepath.Join(tmpDir, "payload", filepath.FromSlash(relative))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return "", speech.WrapError(speech.CodeInternal, err, "cannot create the download directory")
		}
		return path, nil
	}
	payload, err := stage(entry.Files[primary].RelativePath)
	if err != nil {
		return err
	}
	if err := os.Rename(artifact, payload); err != nil {
		return speech.WrapError(speech.CodeInternal, err, "cannot stage the downloaded file")
	}
	for _, companion := range entry.Archive.Companions {
		var file FileEntry
		for _, f := range entry.Files {
			if f.RelativePath == companion.RelativePath {
				file = f
				break
			}
		}
		dest, err := stage(file.RelativePath)
		if err != nil {
			return err
		}
		if err := d.fetch(ctx, Archive{URL: companion.URL, Size: file.Size, SHA256: file.SHA256}, dest); err != nil {
			return err
		}
	}
	return d.store.Import(ctx, entry, filepath.Join(tmpDir, "payload"))
}

// fetch downloads the artifact into dest.
//
// The size and the SHA-256 digest of the artifact are verified while it is
// written. A mismatch leaves no file behind and returns a *speech.Error with
// code INVALID_ARGUMENT.
func (d *Downloader) fetch(ctx context.Context, archive Archive, dest string) error {
	if err := downloadValidateURL(archive.URL); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, archive.URL, nil)
	if err != nil {
		return speech.WrapError(speech.CodeInvalidArgument, err, "cannot build the download request")
	}
	// The digest covers the bytes of the artifact, so the transport must not
	// change the body.
	req.Header.Set("Accept-Encoding", "identity")

	resp, err := d.client.Do(req)
	if err != nil {
		return d.downloadError(ctx, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return downloadStatusError(resp.StatusCode)
	}
	if resp.ContentLength >= 0 && resp.ContentLength != archive.Size {
		return speech.NewError(speech.CodeInvalidArgument,
			"the artifact is %d bytes, want %d", resp.ContentLength, archive.Size)
	}

	f, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return speech.WrapError(speech.CodeInternal, err, "cannot create the download file")
	}
	digest := sha256.New()
	written, copyErr := storeCopyContext(ctx, io.MultiWriter(f, digest, downloadObserver(ctx)), io.LimitReader(resp.Body, archive.Size+1))
	closeErr := f.Close()
	if copyErr != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return storeContextError(ctxErr)
		}
		return speech.WrapError(speech.CodeUnavailable, copyErr, "cannot download the model artifact")
	}
	if closeErr != nil {
		return speech.WrapError(speech.CodeInternal, closeErr, "cannot close the download file")
	}
	if written != archive.Size {
		return speech.NewError(speech.CodeInvalidArgument,
			"the artifact is %d bytes, want %d", written, archive.Size)
	}
	if got := hex.EncodeToString(digest.Sum(nil)); !strings.EqualFold(got, archive.SHA256) {
		return speech.NewError(speech.CodeInvalidArgument,
			"the artifact has the sha256 %s, want %s", got, archive.SHA256)
	}
	return nil
}

// downloadError maps a transport error to the typed error of the contract.
//
// A cancelled context yields CANCELED, an expired timeout yields
// DEADLINE_EXCEEDED and every other transport failure yields the retryable
// UNAVAILABLE.
func (d *Downloader) downloadError(ctx context.Context, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return storeContextError(ctxErr)
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		switch {
		case errors.Is(urlErr.Err, errDownloadTooManyRedirects):
			return speech.NewError(speech.CodeUnavailable,
				"the download exceeded %d redirects", d.limits.MaxRedirects)
		case errors.Is(urlErr.Err, errDownloadRedirectDowngrade):
			return speech.NewError(speech.CodeInvalidArgument,
				"the download redirects from https to plain http")
		}
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return speech.NewError(speech.CodeDeadlineExceeded, "the download timed out")
	}
	return speech.WrapError(speech.CodeUnavailable, err, "cannot download the model artifact")
}

// checkRedirect is the redirect policy of the download client.
//
// The redirect budget is bounded and a redirect from https to plain http is
// refused.
func (d *Downloader) checkRedirect(req *http.Request, via []*http.Request) error {
	if err := downloadValidateURL(req.URL.String()); err != nil {
		return err
	}
	if len(via) >= d.limits.MaxRedirects {
		return errDownloadTooManyRedirects
	}
	if len(via) > 0 && via[0].URL.Scheme == "https" && req.URL.Scheme == "http" {
		return errDownloadRedirectDowngrade
	}
	return nil
}

// downloadStatusError maps a status code of the download server to the typed
// error of the contract.
//
// A client error is INVALID_ARGUMENT, a server error and a throttling answer
// are the retryable UNAVAILABLE.
func downloadStatusError(status int) error {
	switch {
	case status == http.StatusTooManyRequests, status >= http.StatusInternalServerError:
		return speech.NewError(speech.CodeUnavailable,
			"the download server answered with the status %d", status)
	default:
		return speech.NewError(speech.CodeInvalidArgument,
			"the download server answered with the status %d", status)
	}
}

// downloadValidateURL checks that the archive url is an http or https url.
//
// A plain http url is accepted for a loopback host only.
func downloadValidateURL(raw string) error {
	if strings.TrimSpace(raw) == "" {
		return speech.NewError(speech.CodeInvalidArgument, "the archive url is empty")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return speech.WrapError(speech.CodeInvalidArgument, err, "the archive url is not a valid url")
	}
	switch u.Scheme {
	case "https":
		if u.Host == "" {
			return speech.NewError(speech.CodeInvalidArgument, "the archive url has no host")
		}
		return nil
	case "http":
		if u.Host == "" {
			return speech.NewError(speech.CodeInvalidArgument, "the archive url has no host")
		}
		if !downloadIsLoopbackHost(u.Hostname()) {
			return speech.NewError(speech.CodeInvalidArgument,
				"the plain http archive url %q is not a loopback address", raw)
		}
		return nil
	default:
		return speech.NewError(speech.CodeInvalidArgument,
			"the archive url scheme %q is not http or https", u.Scheme)
	}
}

// downloadIsLoopbackHost reports whether host names the loopback interface.
func downloadIsLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// downloadIsArchive reports whether the downloaded file is a tar, tar.gz or
// tar.bz2 archive.
//
// The format is detected from the file magic. A file that is not an archive
// is a single model file, as the silero-vad entry of the catalog.
func downloadIsArchive(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()

	header := make([]byte, 512)
	n, err := io.ReadFull(f, header)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return false
	}
	header = header[:n]
	switch {
	case len(header) >= 2 && header[0] == 0x1f && header[1] == 0x8b:
		return true
	case len(header) >= 3 && string(header[:3]) == "BZh":
		return true
	case len(header) >= 512 && string(header[257:262]) == "ustar":
		return true
	}
	return false
}

// Sentinel errors of the redirect policy.
var (
	// errDownloadTooManyRedirects marks a download that exceeded its
	// redirect budget.
	errDownloadTooManyRedirects = errors.New("the download exceeded its redirect budget")
	// errDownloadRedirectDowngrade marks a download that redirects from
	// https to plain http.
	errDownloadRedirectDowngrade = errors.New("the download redirects from https to plain http")
)
