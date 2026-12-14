package model

import (
	"archive/tar"
	"compress/bzip2"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// Default extraction limits of ArchiveLimits.
const (
	// DefaultArchiveMaxFiles is the default number of entries an archive
	// may contain.
	DefaultArchiveMaxFiles = 10000
	// DefaultArchiveMaxTotalBytes is the default total uncompressed size of
	// an archive.
	DefaultArchiveMaxTotalBytes int64 = 4 << 30
	// DefaultArchiveMaxFileBytes is the default size of a single extracted
	// file.
	DefaultArchiveMaxFileBytes int64 = 2 << 30
	// DefaultArchiveMaxRatio is the default ratio between the uncompressed
	// size of a file and the size of the archive.
	DefaultArchiveMaxRatio = 200.0
)

// ArchiveLimits bounds the resources an archive may consume during
// extraction.
//
// A zero value selects the default of every field.
type ArchiveLimits struct {
	// StripPrefix is the exact archive directory removed from every entry.
	StripPrefix string
	// ExcludePaths identifies regular files to validate but not extract.
	ExcludePaths []string

	// MaxFiles is the maximum number of entries in the archive. Zero means
	// DefaultArchiveMaxFiles.
	MaxFiles int
	// MaxTotalBytes is the maximum total uncompressed size. Zero means
	// DefaultArchiveMaxTotalBytes.
	MaxTotalBytes int64
	// MaxFileBytes is the maximum size of a single extracted file. Zero
	// means DefaultArchiveMaxFileBytes.
	MaxFileBytes int64
	// MaxRatio is the maximum ratio between the uncompressed size of a
	// file and the size of the archive. Zero means
	// DefaultArchiveMaxRatio.
	MaxRatio float64
}

// archiveLimits returns the limits with the defaults applied.
func (l ArchiveLimits) archiveLimits() ArchiveLimits {
	if l.MaxFiles <= 0 {
		l.MaxFiles = DefaultArchiveMaxFiles
	}
	if l.MaxTotalBytes <= 0 {
		l.MaxTotalBytes = DefaultArchiveMaxTotalBytes
	}
	if l.MaxFileBytes <= 0 {
		l.MaxFileBytes = DefaultArchiveMaxFileBytes
	}
	if l.MaxRatio <= 0 {
		l.MaxRatio = DefaultArchiveMaxRatio
	}
	return l
}

// ExtractArchive safely extracts a tar, tar.gz or tar.bz2 archive into dest.
//
// The format is detected from the file magic. The extraction refuses absolute paths, paths that contain
// "..", symbolic links, hard links, device files, FIFOs and sockets, files
// whose extension is not in allowedExts and entries that exceed the limits.
// An empty allowedExts list does not restrict the extensions.
//
// Every refusal returns a *speech.Error with code INVALID_ARGUMENT and
// removes the content that was already extracted. The dest directory itself
// is created and removed by the caller.
func ExtractArchive(ctx context.Context, archivePath, dest string, limits ArchiveLimits, allowedExts []string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return storeContextError(err)
	}
	limits = limits.archiveLimits()
	if !archiveValidOptions(limits.StripPrefix, limits.ExcludePaths, nil) {
		return speech.NewError(speech.CodeInvalidArgument, "invalid archive strip_prefix")
	}

	parent, err := os.OpenRoot(filepath.Dir(archivePath))
	if err != nil {
		return speech.WrapError(speech.CodeInvalidArgument, err, "cannot open archive directory")
	}
	defer parent.Close()
	f, err := storeOpenRegular(parent, filepath.Base(archivePath))
	if err != nil {
		return speech.WrapError(speech.CodeInvalidArgument, err, "cannot open regular archive")
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return speech.WrapError(speech.CodeInvalidArgument, err, "cannot inspect the archive")
	}
	archiveSize := info.Size()
	reader, closeFn, err := storeOpenArchive(ctx, f)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return storeContextError(ctxErr)
		}
		return err
	}
	defer closeFn()

	if err := os.MkdirAll(dest, 0o700); err != nil {
		return speech.WrapError(speech.CodeInternal, err, "cannot create the extraction directory")
	}

	excluded := make(map[string]bool, len(limits.ExcludePaths))
	for _, name := range limits.ExcludePaths {
		excluded[name] = true
	}
	tr := tar.NewReader(storeContextReader(ctx, reader))
	var (
		count       int
		totalBytes  int64
		extracted   []string
		createdDirs []string
		paths       = make(map[string]string)
		files       = make(map[string]bool)
	)
	fail := func(err error) error {
		storeRemoveExtracted(extracted, createdDirs)
		return err
	}

	for {
		if err := ctx.Err(); err != nil {
			return fail(storeContextError(err))
		}
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return fail(storeContextError(ctxErr))
			}
			return fail(speech.WrapError(speech.CodeInvalidArgument, err, "cannot read the archive"))
		}
		count++
		if count > limits.MaxFiles {
			return fail(speech.NewError(speech.CodeInvalidArgument,
				"the archive holds more than %d entries", limits.MaxFiles))
		}
		name := hdr.Name
		isDir := hdr.Typeflag == tar.TypeDir
		if !isDir && hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA {
			return fail(speech.NewError(speech.CodeInvalidArgument, "the archive entry %q has unsupported type %q", name, string(hdr.Typeflag)))
		}
		clean, skip, err := archiveEntryPath(name, limits.StripPrefix, isDir)
		if err != nil {
			return fail(err)
		}
		if skip {
			continue
		}
		parts := strings.Split(clean, "/")
		for i := range parts {
			component := strings.Join(parts[:i+1], "/")
			folded := strings.ToLower(component)
			if previous, ok := paths[folded]; ok && previous != component {
				return fail(speech.NewError(speech.CodeInvalidArgument, "archive path %q conflicts with %q", component, previous))
			}
			if files[folded] {
				return fail(speech.NewError(speech.CodeInvalidArgument, "duplicate or conflicting archive path %q", component))
			}
			paths[folded] = component
			if i == len(parts)-1 && !isDir {
				if _, exists := paths[folded+"/"]; exists {
					return fail(speech.NewError(speech.CodeInvalidArgument, "conflicting archive path %q", component))
				}
				files[folded] = true
			} else {
				paths[folded+"/"] = component
			}
		}
		if isDir && excluded[clean] {
			return fail(speech.NewError(speech.CodeInvalidArgument, "excluded archive path %q is not a regular file", clean))
		}
		if isDir {
			target := filepath.Join(dest, filepath.FromSlash(clean))
			if err := storeMkdirAll(target, &createdDirs); err != nil {
				return fail(err)
			}
			continue
		}
		if len(allowedExts) > 0 && !storeAllowedExt(clean, allowedExts) {
			return fail(speech.NewError(speech.CodeInvalidArgument,
				"the archive entry %q has a forbidden file extension", name))
		}
		if hdr.Size > limits.MaxFileBytes {
			return fail(speech.NewError(speech.CodeInvalidArgument,
				"the archive entry %q is larger than %d bytes", name, limits.MaxFileBytes))
		}
		totalBytes += hdr.Size
		if totalBytes > limits.MaxTotalBytes {
			return fail(speech.NewError(speech.CodeInvalidArgument,
				"the archive expands to more than %d bytes", limits.MaxTotalBytes))
		}
		if archiveSize > 0 {
			ratio := float64(hdr.Size) / float64(archiveSize)
			if ratio > limits.MaxRatio {
				return fail(speech.NewError(speech.CodeInvalidArgument,
					"the archive entry %q expands %0.1f times the archive size", name, ratio))
			}
		}
		if excluded[clean] {
			continue
		}
		target := filepath.Join(dest, filepath.FromSlash(clean))
		if !storePathInside(dest, target) {
			return fail(speech.NewError(speech.CodeInvalidArgument,
				"the archive entry %q escapes the extraction directory", name))
		}
		if err := storeMkdirAll(filepath.Dir(target), &createdDirs); err != nil {
			return fail(err)
		}
		if err := storeWriteExtracted(target, tr, hdr.Size); err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return fail(storeContextError(ctxErr))
			}
			return fail(err)
		}
		extracted = append(extracted, target)
	}
	if err := ctx.Err(); err != nil {
		return fail(storeContextError(err))
	}
	return nil
}

// archiveValidPrefix accepts only canonical, portable relative paths.
func archiveValidPrefix(prefix string) bool {
	if prefix == "" {
		return true
	}
	if strings.ContainsAny(prefix, "\\:\x00") || strings.HasPrefix(prefix, "/") {
		return false
	}
	for _, part := range strings.Split(prefix, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

// archiveValidOptions checks exclusions and their disjointness from the manifest.
func archiveValidOptions(prefix string, excludes []string, files []FileEntry) bool {
	if !archiveValidPrefix(prefix) {
		return false
	}
	seen := make(map[string]bool, len(excludes))
	for _, name := range excludes {
		if name == "" || !archiveValidPrefix(name) || strings.ContainsAny(name, "*?[]") || seen[name] {
			return false
		}
		seen[name] = true
	}
	for _, file := range files {
		if seen[file.RelativePath] {
			return false
		}
	}
	return true
}

// archiveEntryPath validates the original name before any normalization.
func archiveEntryPath(name, prefix string, isDir bool) (string, bool, error) {
	invalid := func() (string, bool, error) {
		return "", false, speech.NewError(speech.CodeInvalidArgument, "invalid archive entry %q", name)
	}
	if name == "" || strings.ContainsAny(name, "\\:\x00") || strings.HasPrefix(name, "/") {
		return invalid()
	}
	for _, part := range strings.Split(name, "/") {
		if part == ".." {
			return invalid()
		}
	}
	if prefix == "" {
		clean := path.Clean(name)
		if clean == "." {
			return invalid()
		}
		return clean, false, nil
	}
	if isDir {
		name = strings.TrimSuffix(name, "/")
	}
	if !archiveValidPrefix(name) {
		return invalid()
	}
	if name == prefix {
		if !isDir {
			return invalid()
		}
		return "", true, nil
	}
	if !strings.HasPrefix(name, prefix+"/") {
		return invalid()
	}
	rel := strings.TrimPrefix(name, prefix+"/")
	if !archiveValidPrefix(rel) || rel == "" {
		return invalid()
	}
	return rel, false, nil
}

// storeMkdirAll creates a directory tree and records every directory it
// creates, so a failed extraction can remove them again.
func storeMkdirAll(dir string, created *[]string) error {
	if info, err := os.Lstat(dir); err == nil {
		if !info.IsDir() {
			return speech.NewError(speech.CodeInvalidArgument, "extraction path is not a directory")
		}
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return speech.WrapError(speech.CodeInternal, err, "cannot inspect the extraction directory")
	}
	parent := filepath.Dir(dir)
	if parent != dir {
		if err := storeMkdirAll(parent, created); err != nil {
			return err
		}
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		if info, statErr := os.Lstat(dir); statErr == nil && info.IsDir() {
			return nil
		}
		return speech.WrapError(speech.CodeInternal, err, "cannot create the extraction directory")
	}
	*created = append(*created, dir)
	return nil
}

// storeWriteExtracted writes one extracted file and fsyncs it.
func storeWriteExtracted(target string, src io.Reader, size int64) error {
	f, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return speech.WrapError(speech.CodeInternal, err, "cannot write the extracted file")
	}
	success := false
	defer func() {
		if !success {
			_ = os.Remove(target)
		}
	}()
	written, copyErr := io.Copy(f, io.LimitReader(src, size))
	syncErr := f.Sync()
	closeErr := f.Close()
	if copyErr != nil {
		return speech.WrapError(speech.CodeInvalidArgument, copyErr, "cannot extract the file")
	}
	if written != size {
		return speech.NewError(speech.CodeInvalidArgument,
			"the extracted file is %d bytes, want %d", written, size)
	}
	if syncErr != nil {
		return speech.WrapError(speech.CodeInternal, syncErr, "cannot flush the extracted file")
	}
	if closeErr != nil {
		return speech.WrapError(speech.CodeInternal, closeErr, "cannot close the extracted file")
	}
	success = true
	return nil
}

// storeRemoveExtracted removes the content that a failed extraction created.
//
// The destination directory itself belongs to the caller and is kept.
func storeRemoveExtracted(files, dirs []string) {
	for _, f := range files {
		_ = os.Remove(f)
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		_ = os.Remove(dirs[i])
	}
}

// storePathInside reports whether target is inside base.
func storePathInside(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// storeAllowedExt reports whether the path has one of the allowed
// extensions.
func storeAllowedExt(path string, allowed []string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	for _, a := range allowed {
		candidate := strings.ToLower(a)
		if !strings.HasPrefix(candidate, ".") {
			candidate = "." + candidate
		}
		if ext == candidate {
			return true
		}
	}
	return false
}

// storeOpenArchive detects and reads an already opened regular file. The
// caller owns f; format probing never reopens the source pathname.
func storeOpenArchive(ctx context.Context, f *os.File) (io.Reader, func(), error) {
	header := make([]byte, 512)
	n, err := io.ReadFull(storeContextReader(ctx, f), header)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return nil, func() {}, speech.WrapError(speech.CodeInvalidArgument, err, "cannot read the archive")
	}
	header = header[:n]
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, func() {}, speech.WrapError(speech.CodeInvalidArgument, err, "cannot rewind the archive")
	}
	switch {
	case len(header) >= 2 && header[0] == 0x1f && header[1] == 0x8b:
		gz, err := gzip.NewReader(storeContextReader(ctx, f))
		if err != nil {
			return nil, func() {}, speech.WrapError(speech.CodeInvalidArgument, err, "cannot read the gzip archive")
		}
		return gz, func() { _ = gz.Close() }, nil
	case len(header) >= 3 && string(header[:3]) == "BZh":
		return bzip2.NewReader(storeContextReader(ctx, f)), func() {}, nil
	case len(header) >= 512 && string(header[257:262]) == "ustar":
		return f, func() {}, nil
	default:
		return nil, func() {}, speech.NewError(speech.CodeInvalidArgument, "the file is not a tar, tar.gz or tar.bz2 archive")
	}
}
