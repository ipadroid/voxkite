package model

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// DefaultLockTimeout is the maximum wait for a cross process lock when
// StoreOptions.LockTimeout is zero.
const DefaultLockTimeout = 30 * time.Second

// storeMarkerName is the name of the marker file that records an installed
// model version.
const storeMarkerName = ".installed"

// StoreOptions configures a Store.
type StoreOptions struct {
	// Root is the cache root directory. The layout is
	// <Root>/<id>/<version>/. It must not be empty.
	Root string
	// LockTimeout is the longest wait for a cross process lock. Zero means
	// DefaultLockTimeout.
	LockTimeout time.Duration
}

// Store keeps model versions on the local file system.
//
// A version is installed at <Root>/<id>/<version>/. An import first writes
// into <Root>/<id>/<version>.partial/ and renames it into place, so a
// directory that exists is always complete. Concurrent imports of the same
// id and version are serialized by a cross process file lock.
type Store struct {
	root        string
	lockTimeout time.Duration
}

// installedMarker is the content of the .installed marker file.
type installedMarker struct {
	// ID is the model identifier of the installed version.
	ID string `json:"id"`
	// Version is the installed version.
	Version string `json:"version"`
	// Files lists the installed files with their digests.
	Files []FileEntry `json:"files"`
}

// NewStore creates a Store rooted at opts.Root.
//
// The root directory is created when it does not exist. An empty root
// returns a *speech.Error with code INVALID_ARGUMENT.
func NewStore(opts StoreOptions) (*Store, error) {
	if strings.TrimSpace(opts.Root) == "" {
		return nil, speech.NewError(speech.CodeInvalidArgument, "store root must not be empty")
	}
	timeout := opts.LockTimeout
	if timeout <= 0 {
		timeout = DefaultLockTimeout
	}
	if err := os.MkdirAll(opts.Root, 0o700); err != nil {
		return nil, speech.WrapError(speech.CodeInternal, err, "cannot create the model cache root")
	}
	return &Store{root: opts.Root, lockTimeout: timeout}, nil
}

// Root returns the cache root of the store.
func (s *Store) Root() string {
	return s.root
}

// Dir returns the directory of an installed version.
//
// The id and the version must be single path segments; a caller that passes
// an unsafe segment gets a path outside the cache root, which is why
// Import, Verify and Remove refuse such segments.
func (s *Store) Dir(id, version string) string {
	return filepath.Join(s.root, id, version)
}

// StagingDir returns the staging directory of a version.
//
// The staging directory is a sibling of the install directory, so the final
// rename is atomic and stays on the same file system.
func (s *Store) StagingDir(id, version string) string {
	return filepath.Join(s.root, id, version+".partial")
}

// storeSafeSegment reports whether s is a single, safe path segment.
func storeSafeSegment(s string) bool {
	if s == "" || s == "." || s == ".." {
		return false
	}
	if strings.ContainsAny(s, `/\`) {
		return false
	}
	if strings.ContainsRune(s, 0) {
		return false
	}
	return true
}

// storeCheckSegments refuses an entry whose id or version would leave the
// cache root.
func storeCheckSegments(entry Entry) error {
	if !storeSafeSegment(entry.ID) || !storeSafeSegment(entry.Version) {
		return speech.NewError(speech.CodeInvalidArgument,
			"model %q has an unsafe id or version", entry.ID)
	}
	for _, f := range entry.Files {
		if !catalogValidRelativePath(f.RelativePath) {
			return speech.NewError(speech.CodeInvalidArgument,
				"model %q has an unsafe file path %q", entry.ID, f.RelativePath)
		}
	}
	return nil
}

// Import installs a local model directory or archive as entry.
//
// The import runs under the cross process lock of the version. It clears and
// recreates the staging directory, copies or extracts the source into it,
// verifies that the staging directory holds exactly the files of the
// manifest with the expected size and digest, writes the .installed marker
// and finally renames the staging directory into place.
//
// A checksum mismatch returns a *speech.Error with code INVALID_ARGUMENT.
// An already installed version that still verifies is left untouched and
// returns nil; an already installed version that does not verify returns an
// error and is not overwritten.
func (s *Store) Import(ctx context.Context, entry Entry, src string) error {
	return s.importStaged(ctx, entry, func(ctx context.Context, staging string) error {
		info, err := os.Lstat(src)
		if err != nil {
			return speech.WrapError(speech.CodeInvalidArgument, err, "cannot read the import source")
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			return speech.NewError(speech.CodeInvalidArgument, "import source is not a regular file or directory")
		}
		if info.IsDir() {
			if err := s.storeCopyTree(ctx, src, staging); err != nil {
				return err
			}
		} else {
			limits := ArchiveLimits{}
			if entry.Archive != nil {
				limits.StripPrefix = entry.Archive.StripPrefix
				limits.ExcludePaths = entry.Archive.ExcludePaths
			}
			if err := ExtractArchive(ctx, src, staging, limits, nil); err != nil {
				return err
			}
		}

		return nil
	})
}

// importStaged is the single verification, lock, marker and atomic publication
// path for downloads, CLI imports and local desktop imports.
func (s *Store) importStaged(ctx context.Context, entry Entry, prepare func(context.Context, string) error) error {
	if ctx != nil {
		if f := downloadObserver(ctx).Verifying; f != nil {
			f()
		}
	}
	if err := entry.CheckImport(); err != nil {
		return err
	}
	if err := storeCheckSegments(entry); err != nil {
		return err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return storeContextError(ctx.Err())
	}
	release, err := s.Lock(ctx, entry.ID, entry.Version)
	if err != nil {
		return err
	}
	defer release()

	dir := s.Dir(entry.ID, entry.Version)
	if _, err := os.Lstat(dir); err == nil {
		if err := s.Verify(ctx, entry); err != nil {
			return err
		}
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return speech.WrapError(speech.CodeInternal, err, "cannot inspect the model directory")
	}

	staging := s.StagingDir(entry.ID, entry.Version)
	installed := false
	defer func() {
		if !installed {
			_ = os.RemoveAll(staging)
		}
	}()
	if err := os.RemoveAll(staging); err != nil {
		return speech.WrapError(speech.CodeInternal, err, "cannot clear the staging directory")
	}
	if err := os.MkdirAll(staging, 0o700); err != nil {
		return speech.WrapError(speech.CodeInternal, err, "cannot create the staging directory")
	}

	if err := prepare(ctx, staging); err != nil {
		return err
	}

	if err := s.storeVerifyTree(ctx, staging, entry.Files, speech.CodeInvalidArgument); err != nil {
		return err
	}
	if err := storeCheckContext(ctx); err != nil {
		return err
	}
	if err := storeWriteMarker(staging, entry); err != nil {
		return err
	}
	if err := storeSyncTree(staging); err != nil {
		return err
	}
	if err := storeCheckContext(ctx); err != nil {
		return err
	}
	if _, err := os.Lstat(dir); err == nil {
		return speech.NewError(speech.CodeModelNotReady, "model install directory already exists")
	} else if !errors.Is(err, os.ErrNotExist) {
		return speech.WrapError(speech.CodeInternal, err, "cannot inspect the target directory")
	}
	// Once publication starts its real result wins over a late cancellation.
	if f := downloadObserver(ctx).Publishing; f != nil {
		f()
	}
	if err := storeCheckContext(ctx); err != nil {
		return err
	}
	if err := os.Rename(staging, dir); err != nil {
		return speech.WrapError(speech.CodeInternal, err, "cannot install the model directory")
	}
	installed = true
	if err := storeSyncDir(filepath.Dir(dir)); err != nil {
		return err
	}
	return nil
}

// Verify recomputes the size and digest of every installed file and checks
// the .installed marker.
//
// A version that is not installed returns a *speech.Error with code
// MODEL_NOT_FOUND. A version whose content does not match the manifest
// returns a *speech.Error with code MODEL_NOT_READY and names the offending
// file. Nothing is removed.
func (s *Store) Verify(ctx context.Context, entry Entry) error {
	return s.verifyInstallation(ctx, entry, false)
}

// Inspect checks the exact version, marker, paths and file lengths without
// hashing weights on every UI refresh. Loading still always calls Verify.
func (s *Store) Inspect(ctx context.Context, entry Entry) error {
	return s.verifyInstallation(ctx, entry, true)
}

func (s *Store) verifyInstallation(ctx context.Context, entry Entry, metadataOnly bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := storeCheckSegments(entry); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return storeContextError(ctx.Err())
	}
	root, err := storeOpenVersion(s.root, entry)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return speech.NewError(speech.CodeModelNotFound, "model %q version %q is not installed", entry.ID, entry.Version)
		}
		return speech.WrapError(speech.CodeModelNotReady, err, "invalid model directory")
	}
	defer root.Close()
	f, err := storeOpenRegular(root, storeMarkerName)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return speech.NewError(speech.CodeModelNotFound, "model %q version %q is not installed", entry.ID, entry.Version)
		}
		return speech.WrapError(speech.CodeModelNotReady, err, "invalid install marker")
	}
	var data bytes.Buffer
	_, err = storeCopyContext(ctx, &data, io.LimitReader(f, (16<<20)+1))
	closeErr := f.Close()
	if err != nil {
		if ctx.Err() != nil {
			return storeContextError(ctx.Err())
		}
		return speech.WrapError(speech.CodeModelNotReady, err, "cannot read the install marker")
	}
	if closeErr != nil {
		return speech.WrapError(speech.CodeModelNotReady, closeErr, "cannot close the install marker")
	}
	if data.Len() > 16<<20 {
		return speech.NewError(speech.CodeModelNotReady, "install marker is too large")
	}
	var marker installedMarker
	if err := json.Unmarshal(data.Bytes(), &marker); err != nil {
		return speech.WrapError(speech.CodeModelNotReady, err, "cannot decode the install marker")
	}

	if marker.ID != entry.ID || marker.Version != entry.Version {
		return speech.NewError(speech.CodeModelNotReady,
			"model %q version %q has an unexpected install marker", entry.ID, entry.Version)
	}
	if len(marker.Files) != len(entry.Files) {
		return speech.NewError(speech.CodeModelNotReady,
			"model %q version %q has an unexpected file manifest", entry.ID, entry.Version)
	}
	for i, want := range entry.Files {
		if marker.Files[i] != want {
			return speech.NewError(speech.CodeModelNotReady,
				"model %q version %q has an unexpected file manifest", entry.ID, entry.Version)
		}
	}
	return s.storeCheckTree(ctx, root, entry.Files, speech.CodeModelNotReady, true, metadataOnly)
}

// Exists reports whether the version is installed.
//
// It only checks that the .installed marker exists; it does not recompute
// any digest.
func (s *Store) Exists(entry Entry) bool {
	if storeCheckSegments(entry) != nil {
		return false
	}
	root, err := storeOpenVersion(s.root, entry)
	if err != nil {
		return false
	}
	defer root.Close()
	f, err := storeOpenRegular(root, storeMarkerName)
	if err != nil {
		return false
	}
	return f.Close() == nil
}

// Path returns the absolute path of an installed file.
//
// An unsafe relative path returns a *speech.Error with code
// INVALID_ARGUMENT. A missing file returns a *speech.Error with code
// MODEL_NOT_FOUND. The returned string is not a stable handle; callers must
// keep the model root private and prevent concurrent modification.
func (s *Store) Path(entry Entry, relativePath string) (string, error) {
	if err := storeCheckSegments(entry); err != nil {
		return "", err
	}
	if !catalogValidRelativePath(relativePath) {
		return "", speech.NewError(speech.CodeInvalidArgument, "relative path %q is not a safe model file path", relativePath)
	}
	root, err := storeOpenVersion(s.root, entry)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", speech.NewError(speech.CodeModelNotFound, "model file not found")
		}
		return "", speech.WrapError(speech.CodeModelNotReady, err, "invalid model directory")
	}
	defer root.Close()
	f, err := storeOpenRegular(root, relativePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", speech.NewError(speech.CodeModelNotFound, "model file not found")
		}
		return "", speech.WrapError(speech.CodeModelNotReady, err, "invalid model file")
	}
	if err := f.Close(); err != nil {
		return "", speech.WrapError(speech.CodeInternal, err, "cannot close model file")
	}
	return filepath.Join(s.Dir(entry.ID, entry.Version), filepath.FromSlash(relativePath)), nil
}

// Remove deletes an installed version.
//
// When inUse reports that the version is in use the call refuses with a
// *speech.Error with code MODEL_NOT_READY and removes nothing. A version
// that is not installed returns a *speech.Error with code MODEL_NOT_FOUND.
// The callback runs under the version lock and must not reacquire that lock.
func (s *Store) Remove(ctx context.Context, entry Entry, inUse func(id, version string) bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := storeCheckSegments(entry); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return storeContextError(ctx.Err())
	}
	release, err := s.Lock(ctx, entry.ID, entry.Version)
	if err != nil {
		return err
	}
	defer release()
	if err := ctx.Err(); err != nil {
		return storeContextError(err)
	}
	if inUse != nil && inUse(entry.ID, entry.Version) {
		return speech.NewError(speech.CodeModelNotReady, "model %q version %q is in use", entry.ID, entry.Version)
	}
	if err := ctx.Err(); err != nil {
		return storeContextError(err)
	}
	dir := s.Dir(entry.ID, entry.Version)
	markerPath := filepath.Join(dir, storeMarkerName)
	if _, err := os.Stat(markerPath); err != nil {
		return speech.NewError(speech.CodeModelNotFound, "model %q version %q is not installed", entry.ID, entry.Version)
	}
	if err := os.Remove(markerPath); err != nil {
		return speech.WrapError(speech.CodeInternal, err, "cannot remove the install marker")
	}
	if err := os.RemoveAll(dir); err != nil {
		return speech.WrapError(speech.CodeInternal, err, "cannot remove the model directory")
	}
	_ = os.Remove(filepath.Dir(dir))
	return nil
}

// Lock acquires the cross process lock of a model version.
//
// The lock is an exclusive flock on <Root>/<id>/<version>.lock. The
// returned function releases the lock and closes the file; it is idempotent.
// A timeout returns a *speech.Error with code RESOURCE_EXHAUSTED, a
// cancelled context returns a *speech.Error with code CANCELED and a
// platform without file locks returns speech.ErrUnsupported.
func (s *Store) Lock(ctx context.Context, id, version string) (func(), error) {
	return s.lockVersion(ctx, id, version, false)
}

// LockShared acquires a shared cross process lock for a model version.
// The lock protects the version only while held and does not verify that it
// is installed. Callers should verify after acquiring the lock, and release it
// only after closing all model resources. The release function is idempotent.
// Waiting, cancellation, and unsupported platforms follow Lock's behavior.
func (s *Store) LockShared(ctx context.Context, id, version string) (func(), error) {
	return s.lockVersion(ctx, id, version, true)
}

func (s *Store) lockVersion(ctx context.Context, id, version string, shared bool) (func(), error) {
	if strings.TrimSpace(id) == "" || strings.TrimSpace(version) == "" {
		return nil, speech.NewError(speech.CodeInvalidArgument, "model id and version must not be empty")
	}
	if !storeSafeSegment(id) || !storeSafeSegment(version) {
		return nil, speech.NewError(speech.CodeInvalidArgument, "model %q has an unsafe id or version", id)
	}
	if err := storeEnsureIDDir(s.root, id); err != nil {
		return nil, speech.WrapError(speech.CodeInvalidArgument, err, "invalid model directory")
	}
	dir := filepath.Join(s.root, id)
	path := filepath.Join(dir, version+".lock")
	return lockFileMode(ctx, path, s.lockTimeout, shared)
}

// storeCopyTree copies a directory tree into dest.
//
// Symbolic links and other irregular files are refused: following them could
// leave the model directory.
func (s *Store) storeCopyTree(ctx context.Context, src, dest string) error {
	root, err := storeOpenRoot(src)
	if err != nil {
		return speech.WrapError(speech.CodeInvalidArgument, err, "invalid import source")
	}
	defer root.Close()
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return speech.WrapError(speech.CodeInvalidArgument, err, "cannot read the import source")
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return storeContextError(ctxErr)
		}
		rel, relErr := filepath.Rel(src, path)
		if relErr != nil {
			return speech.WrapError(speech.CodeInvalidArgument, relErr, "cannot resolve the import source path")
		}
		if rel == "." {
			return nil
		}
		target := filepath.Join(dest, rel)
		switch {
		case d.IsDir():
			if mkErr := os.MkdirAll(target, 0o700); mkErr != nil {
				return speech.WrapError(speech.CodeInternal, mkErr, "cannot create the staging directory")
			}
			return nil
		case d.Type()&fs.ModeSymlink != 0:
			return speech.NewError(speech.CodeInvalidArgument, "import source %q is a symbolic link", rel)
		case !d.Type().IsRegular():
			return speech.NewError(speech.CodeInvalidArgument, "import source %q is not a regular file", rel)
		}
		if mkErr := os.MkdirAll(filepath.Dir(target), 0o700); mkErr != nil {
			return speech.WrapError(speech.CodeInternal, mkErr, "cannot create the staging directory")
		}
		in, openErr := storeOpenRegular(root, rel)
		if openErr != nil {
			return speech.WrapError(speech.CodeInvalidArgument, openErr, "invalid import source file")
		}
		cpErr := storeCopyFile(ctx, in, target)
		closeErr := in.Close()
		if cpErr != nil {
			return cpErr
		}
		if closeErr != nil {
			return speech.WrapError(speech.CodeInternal, closeErr, "cannot close import source")
		}
		return nil
	})
}

// storeCopyFile copies one regular file and fsyncs it.
//
// The copy stops when the context is cancelled.
func storeCopyFile(ctx context.Context, in *os.File, dest string) error {
	out, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return speech.WrapError(speech.CodeInternal, err, "cannot write the staging file")
	}
	if _, err := storeCopyContext(ctx, out, in); err != nil {
		out.Close()
		if ctxErr := ctx.Err(); ctxErr != nil {
			return storeContextError(ctxErr)
		}
		return speech.WrapError(speech.CodeInternal, err, "cannot write the staging file")
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return speech.WrapError(speech.CodeInternal, err, "cannot flush the staging file")
	}
	if err := out.Close(); err != nil {
		return speech.WrapError(speech.CodeInternal, err, "cannot close the staging file")
	}
	return nil
}

// storeContextReader wraps a reader so that a read stops when the context
// is cancelled.
func storeContextReader(ctx context.Context, r io.Reader) io.Reader {
	return &storeCtxReader{ctx: ctx, r: r}
}

// storeCtxReader is the context aware reader of storeContextReader.
type storeCtxReader struct {
	ctx context.Context
	r   io.Reader
}

// Read implements io.Reader.
func (c *storeCtxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, storeContextError(err)
	}
	return c.r.Read(p)
}

// storeVerifyTree checks that dir holds exactly the manifest files with the
// expected size and digest.
//
// A mismatch is reported with the given error code so that the import path
// and the verification path can use their own contract codes.
func (s *Store) storeVerifyTree(ctx context.Context, dir string, files []FileEntry, code speech.Code) error {
	root, err := storeOpenRoot(dir)
	if err != nil {
		return speech.WrapError(code, err, "invalid model directory")
	}
	defer root.Close()
	return s.storeVerifyRoot(ctx, root, files, code, false)
}

func (s *Store) storeVerifyRoot(ctx context.Context, root *os.Root, files []FileEntry, code speech.Code, allowMarker bool) error {
	return s.storeCheckTree(ctx, root, files, code, allowMarker, false)
}
func (s *Store) storeCheckTree(ctx context.Context, root *os.Root, files []FileEntry, code speech.Code, allowMarker, metadataOnly bool) error {
	expected := make(map[string]FileEntry, len(files))
	for _, f := range files {
		expected[f.RelativePath] = f
	}
	found := make(map[string]bool, len(files))
	err := storeScanTree(ctx, root, "", func(rel string, parent *os.Root, name string, info fs.FileInfo) error {
		if !info.Mode().IsRegular() {
			return speech.NewError(code, "model path %q is not a regular file", rel)
		}
		if rel == storeMarkerName && allowMarker {
			return nil
		}
		want, ok := expected[rel]
		if !ok {
			return speech.NewError(code, "the model directory contains the unexpected file %q", rel)
		}
		if metadataOnly {
			if info.Size() != want.Size {
				return speech.NewError(code, "the file %q does not match the installed size", rel)
			}
			found[rel] = true
			return nil
		}
		f, err := storeOpenRegular(parent, name)
		if err != nil {
			return speech.WrapError(code, err, "invalid model file %q", rel)
		}
		info, err = f.Stat()
		if err != nil {
			f.Close()
			return speech.WrapError(code, err, "cannot inspect model file %q", rel)
		}
		if info.Size() != want.Size {
			f.Close()
			return speech.NewError(code, "the file %q has the size %d, want %d", rel, info.Size(), want.Size)
		}
		h := sha256.New()
		_, err = storeCopyContext(ctx, h, f)
		closeErr := f.Close()
		if err != nil {
			if ctx.Err() != nil {
				return storeContextError(ctx.Err())
			}
			return speech.WrapError(code, err, "cannot read model file %q", rel)
		}
		if closeErr != nil {
			return speech.WrapError(code, closeErr, "cannot close model file %q", rel)
		}
		digest := hex.EncodeToString(h.Sum(nil))
		if digest != want.SHA256 {
			return speech.NewError(code, "the file %q has the sha256 %s, want %s", rel, digest, want.SHA256)
		}
		found[rel] = true
		return nil
	})
	if err != nil {
		if ctx.Err() != nil {
			return storeContextError(ctx.Err())
		}
		var se *speech.Error
		if errors.As(err, &se) {
			return err
		}
		return speech.WrapError(code, err, "cannot inspect model directory")
	}
	missing := make([]string, 0)
	for rel := range expected {
		if !found[rel] {
			missing = append(missing, rel)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return speech.NewError(code, "the model directory is missing the file %q", missing[0])
	}
	return storeCheckContext(ctx)
}

// storeWriteMarker writes the .installed marker of a staged version.
func storeWriteMarker(dir string, entry Entry) error {
	marker := installedMarker{
		ID:      entry.ID,
		Version: entry.Version,
		Files:   append([]FileEntry(nil), entry.Files...),
	}
	data, err := json.MarshalIndent(marker, "", "  ")
	if err != nil {
		return speech.WrapError(speech.CodeInternal, err, "cannot encode the install marker")
	}
	data = append(data, '\n')
	path := filepath.Join(dir, storeMarkerName)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return speech.WrapError(speech.CodeInternal, err, "cannot write the install marker")
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return speech.WrapError(speech.CodeInternal, err, "cannot write the install marker")
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return speech.WrapError(speech.CodeInternal, err, "cannot flush the install marker")
	}
	if err := f.Close(); err != nil {
		return speech.WrapError(speech.CodeInternal, err, "cannot close the install marker")
	}
	return nil
}

// storeSyncTree fsyncs every regular file of a directory tree and the
// directories themselves.
func storeSyncTree(dir string) error {
	var dirs []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return speech.WrapError(speech.CodeInternal, err, "cannot read the staging directory")
		}
		if d.IsDir() {
			dirs = append(dirs, path)
			return nil
		}
		f, openErr := os.Open(path)
		if openErr != nil {
			return speech.WrapError(speech.CodeInternal, openErr, "cannot flush the staging file")
		}
		syncErr := f.Sync()
		closeErr := f.Close()
		if syncErr != nil {
			return speech.WrapError(speech.CodeInternal, syncErr, "cannot flush the staging file")
		}
		if closeErr != nil {
			return speech.WrapError(speech.CodeInternal, closeErr, "cannot close the staging file")
		}
		return nil
	})
	if err != nil {
		return err
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		if err := storeSyncDir(dirs[i]); err != nil {
			return err
		}
	}
	return nil
}

// storeSyncDir fsyncs a directory.
func storeSyncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return speech.WrapError(speech.CodeInternal, err, "cannot flush the directory")
	}
	syncErr := f.Sync()
	closeErr := f.Close()
	if syncErr != nil {
		return speech.WrapError(speech.CodeInternal, syncErr, "cannot flush the directory")
	}
	if closeErr != nil {
		return speech.WrapError(speech.CodeInternal, closeErr, "cannot close the directory")
	}
	return nil
}

// storeContextError maps a context error to the typed error of the contract.
func storeContextError(err error) error {
	if errors.Is(err, context.Canceled) {
		return speech.NewError(speech.CodeCanceled, "the operation was canceled")
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return speech.NewError(speech.CodeDeadlineExceeded, "the operation timed out")
	}
	return speech.WrapError(speech.CodeInternal, err, "the operation failed")
}
