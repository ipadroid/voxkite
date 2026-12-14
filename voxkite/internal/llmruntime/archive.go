package llmruntime

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Archive extraction limits. They bound the resources a hostile or broken
// archive may consume during the install.
const (
	// MaxArchiveFiles is the maximum number of entries an archive may hold.
	MaxArchiveFiles = 20000
	// MaxArchiveTotalBytes is the maximum total uncompressed size.
	MaxArchiveTotalBytes int64 = 4 << 30
	// MaxArchiveFileBytes is the maximum size of a single extracted file.
	MaxArchiveFileBytes int64 = 2 << 30
)

// extractTarGz extracts a gzip compressed tar archive into dest.
//
// The extraction keeps the directory structure of the archive, the
// permission bits of the files and the symbolic links. The symbolic links
// matter: the official macOS archive holds the shared libraries as relative
// links and llama-server resolves them through "@loader_path".
//
// Every entry that escapes the destination directory is refused and the
// partially extracted content is removed again.
func extractTarGz(archivePath, dest string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return fmt.Errorf("cannot open the runtime archive: %w", err)
	}
	defer f.Close()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("cannot read the runtime archive: %w", err)
	}
	defer gz.Close()

	if err := os.MkdirAll(dest, 0o755); err != nil {
		return fmt.Errorf("cannot create the extraction directory: %w", err)
	}

	tr := tar.NewReader(gz)
	var (
		count       int
		totalBytes  int64
		extracted   []string
		createdDirs []string
	)
	fail := func(err error) error {
		removeExtracted(extracted, createdDirs)
		return err
	}

	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fail(fmt.Errorf("cannot read the runtime archive: %w", err))
		}
		count++
		if count > MaxArchiveFiles {
			return fail(fmt.Errorf("the runtime archive holds more than %d entries", MaxArchiveFiles))
		}

		name := hdr.Name
		if name == "" {
			return fail(errors.New("the runtime archive holds an entry without a name"))
		}
		if strings.Contains(name, "\x00") {
			return fail(fmt.Errorf("the runtime archive entry %q holds a null byte", name))
		}
		clean := filepath.ToSlash(filepath.Clean(name))
		if clean == "." {
			continue
		}
		if filepath.IsAbs(clean) || strings.HasPrefix(clean, "/") {
			return fail(fmt.Errorf("the runtime archive entry %q is an absolute path", name))
		}
		if len(clean) >= 2 && clean[1] == ':' {
			return fail(fmt.Errorf("the runtime archive entry %q has a drive letter", name))
		}
		if clean == ".." || strings.HasPrefix(clean, "../") {
			return fail(fmt.Errorf("the runtime archive entry %q escapes the extraction directory", name))
		}
		target := filepath.Join(dest, filepath.FromSlash(clean))
		if !pathInside(dest, target) {
			return fail(fmt.Errorf("the runtime archive entry %q escapes the extraction directory", name))
		}

		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := makeDir(target, &createdDirs); err != nil {
				return fail(err)
			}
			continue
		case tar.TypeSymlink:
			link := filepath.ToSlash(hdr.Linkname)
			if link == "" {
				return fail(fmt.Errorf("the runtime archive entry %q is a symbolic link without a target", name))
			}
			if filepath.IsAbs(link) || strings.HasPrefix(link, "/") {
				return fail(fmt.Errorf("the runtime archive entry %q links to the absolute path %q", name, link))
			}
			resolved := filepath.Join(filepath.Dir(target), filepath.FromSlash(link))
			if !pathInside(dest, resolved) {
				return fail(fmt.Errorf("the runtime archive entry %q links outside of the extraction directory", name))
			}
			if err := makeDir(filepath.Dir(target), &createdDirs); err != nil {
				return fail(err)
			}
			if err := os.Symlink(link, target); err != nil {
				return fail(fmt.Errorf("cannot create the symbolic link %q: %w", name, err))
			}
			extracted = append(extracted, target)
			continue
		case tar.TypeReg:
		default:
			return fail(fmt.Errorf("the runtime archive entry %q has the unsupported type %q", name, string(hdr.Typeflag)))
		}

		if hdr.Size > MaxArchiveFileBytes {
			return fail(fmt.Errorf("the runtime archive entry %q is larger than %d bytes", name, MaxArchiveFileBytes))
		}
		totalBytes += hdr.Size
		if totalBytes > MaxArchiveTotalBytes {
			return fail(fmt.Errorf("the runtime archive expands to more than %d bytes", MaxArchiveTotalBytes))
		}
		if err := makeDir(filepath.Dir(target), &createdDirs); err != nil {
			return fail(err)
		}
		mode := os.FileMode(hdr.Mode).Perm()
		if mode == 0 {
			mode = 0o644
		}
		out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
		if err != nil {
			return fail(fmt.Errorf("cannot create the runtime archive entry %q: %w", name, err))
		}
		written, copyErr := io.Copy(out, io.LimitReader(tr, hdr.Size))
		closeErr := out.Close()
		if copyErr != nil {
			return fail(fmt.Errorf("cannot extract the runtime archive entry %q: %w", name, copyErr))
		}
		if closeErr != nil {
			return fail(fmt.Errorf("cannot close the runtime archive entry %q: %w", name, closeErr))
		}
		if written != hdr.Size {
			return fail(fmt.Errorf("the runtime archive entry %q holds %d bytes, want %d", name, written, hdr.Size))
		}
		if err := os.Chmod(target, mode); err != nil {
			return fail(fmt.Errorf("cannot set the mode of the runtime archive entry %q: %w", name, err))
		}
		extracted = append(extracted, target)
	}
	return nil
}

// extractZip extracts a zip archive into dest.
//
// The extraction keeps the directory structure of the archive and the
// permission bits of the files. The limits and the guards are the same as
// the ones of extractTarGz: an entry that escapes the destination
// directory is refused and the partially extracted content is removed
// again.
func extractZip(archivePath, dest string) error {
	r, err := zip.OpenReader(archivePath)
	if err != nil {
		return fmt.Errorf("cannot open the runtime archive: %w", err)
	}
	defer r.Close()

	if err := os.MkdirAll(dest, 0o755); err != nil {
		return fmt.Errorf("cannot create the extraction directory: %w", err)
	}

	var (
		count       int
		extracted   []string
		createdDirs []string
	)
	fail := func(err error) error {
		removeExtracted(extracted, createdDirs)
		return err
	}

	// The total size of the archive is checked before the first entry is
	// written, so an archive that is too large is refused without writing
	// a single file of it.
	var totalBytes int64
	for _, entry := range r.File {
		if entry.FileInfo().IsDir() {
			continue
		}
		totalBytes += int64(entry.UncompressedSize64)
		if totalBytes > MaxArchiveTotalBytes {
			return fail(fmt.Errorf("the runtime archive expands to more than %d bytes", MaxArchiveTotalBytes))
		}
	}

	for _, entry := range r.File {
		count++
		if count > MaxArchiveFiles {
			return fail(fmt.Errorf("the runtime archive holds more than %d entries", MaxArchiveFiles))
		}

		name := entry.Name
		if name == "" {
			return fail(errors.New("the runtime archive holds an entry without a name"))
		}
		if strings.Contains(name, "\x00") {
			return fail(fmt.Errorf("the runtime archive entry %q holds a null byte", name))
		}
		clean := filepath.ToSlash(filepath.Clean(name))
		if clean == "." {
			continue
		}
		if filepath.IsAbs(clean) || strings.HasPrefix(clean, "/") {
			return fail(fmt.Errorf("the runtime archive entry %q is an absolute path", name))
		}
		if len(clean) >= 2 && clean[1] == ':' {
			return fail(fmt.Errorf("the runtime archive entry %q has a drive letter", name))
		}
		if clean == ".." || strings.HasPrefix(clean, "../") {
			return fail(fmt.Errorf("the runtime archive entry %q escapes the extraction directory", name))
		}
		target := filepath.Join(dest, filepath.FromSlash(clean))
		if !pathInside(dest, target) {
			return fail(fmt.Errorf("the runtime archive entry %q escapes the extraction directory", name))
		}

		if entry.FileInfo().IsDir() {
			if err := makeDir(target, &createdDirs); err != nil {
				return fail(err)
			}
			continue
		}

		declared := int64(entry.UncompressedSize64)
		if declared > MaxArchiveFileBytes {
			return fail(fmt.Errorf("the runtime archive entry %q is larger than %d bytes", name, MaxArchiveFileBytes))
		}

		if mode := entry.Mode(); mode&os.ModeSymlink == 0 && mode&(os.ModeDevice|os.ModeNamedPipe|os.ModeSocket|os.ModeCharDevice|os.ModeIrregular) != 0 {
			return fail(fmt.Errorf("the runtime archive entry %q has the unsupported type %q", name, mode.String()))
		}

		if entry.Mode()&os.ModeSymlink != 0 {
			link, err := readZipLink(entry)
			if err != nil {
				return fail(err)
			}
			if link == "" {
				return fail(fmt.Errorf("the runtime archive entry %q is a symbolic link without a target", name))
			}
			if filepath.IsAbs(link) || strings.HasPrefix(link, "/") {
				return fail(fmt.Errorf("the runtime archive entry %q links to the absolute path %q", name, link))
			}
			resolved := filepath.Join(filepath.Dir(target), filepath.FromSlash(link))
			if !pathInside(dest, resolved) {
				return fail(fmt.Errorf("the runtime archive entry %q links outside of the extraction directory", name))
			}
			if err := makeDir(filepath.Dir(target), &createdDirs); err != nil {
				return fail(err)
			}
			if err := os.Symlink(link, target); err != nil {
				return fail(fmt.Errorf("cannot create the symbolic link %q: %w", name, err))
			}
			extracted = append(extracted, target)
			continue
		}

		if err := makeDir(filepath.Dir(target), &createdDirs); err != nil {
			return fail(err)
		}
		mode := entry.Mode().Perm()
		if mode == 0 {
			mode = 0o644
		}
		written, err := writeZipEntry(entry, target, mode)
		if err != nil {
			return fail(err)
		}
		if written != declared {
			return fail(fmt.Errorf("the runtime archive entry %q holds %d bytes, want %d", name, written, declared))
		}
		extracted = append(extracted, target)
	}
	return nil
}

// readZipLink reads the target of a symbolic link of a zip archive.
//
// A zip archive holds the target of a symbolic link as the content of the
// entry. The target is bounded, so a hostile archive cannot make the
// reader allocate an unbounded buffer.
func readZipLink(entry *zip.File) (string, error) {
	rc, err := entry.Open()
	if err != nil {
		return "", fmt.Errorf("cannot read the runtime archive entry %q: %w", entry.Name, err)
	}
	defer rc.Close()

	const maxLinkBytes = 4096
	payload, err := io.ReadAll(io.LimitReader(rc, maxLinkBytes+1))
	if err != nil {
		return "", fmt.Errorf("cannot read the runtime archive entry %q: %w", entry.Name, err)
	}
	if len(payload) > maxLinkBytes {
		return "", fmt.Errorf("the runtime archive entry %q holds a symbolic link target that is too long", entry.Name)
	}
	return strings.TrimSpace(string(payload)), nil
}

// writeZipEntry writes the content of a zip entry into target.
//
// The number of written bytes is returned, so the caller can check the
// entry against its declared size.
func writeZipEntry(entry *zip.File, target string, mode os.FileMode) (int64, error) {
	rc, err := entry.Open()
	if err != nil {
		return 0, fmt.Errorf("cannot read the runtime archive entry %q: %w", entry.Name, err)
	}
	defer rc.Close()

	out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return 0, fmt.Errorf("cannot create the runtime archive entry %q: %w", entry.Name, err)
	}
	written, copyErr := io.Copy(out, io.LimitReader(rc, MaxArchiveFileBytes+1))
	closeErr := out.Close()
	if copyErr != nil {
		return written, fmt.Errorf("cannot extract the runtime archive entry %q: %w", entry.Name, copyErr)
	}
	if closeErr != nil {
		return written, fmt.Errorf("cannot close the runtime archive entry %q: %w", entry.Name, closeErr)
	}
	if written > MaxArchiveFileBytes {
		return written, fmt.Errorf("the runtime archive entry %q is larger than %d bytes", entry.Name, MaxArchiveFileBytes)
	}
	if err := os.Chmod(target, mode); err != nil {
		return written, fmt.Errorf("cannot set the mode of the runtime archive entry %q: %w", entry.Name, err)
	}
	return written, nil
}

// extractAsset extracts an asset archive into dest.
//
// The archive type is taken from the file name of the asset. A .tar.gz
// asset is extracted as a gzip compressed tar archive and a .zip asset as a
// zip archive. An unknown archive type is refused, so a broken asset name
// never falls back to a default extraction.
func extractAsset(archivePath, assetName, dest string) error {
	switch {
	case strings.HasSuffix(assetName, ".tar.gz"):
		return extractTarGz(archivePath, dest)
	case strings.HasSuffix(assetName, ".zip"):
		return extractZip(archivePath, dest)
	default:
		return fmt.Errorf("the runtime asset %q has an unsupported archive type", assetName)
	}
}

// makeDir creates a directory and records it, so a failed extraction can
// remove it again.
func makeDir(dir string, created *[]string) error {
	if _, err := os.Stat(dir); err == nil {
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("cannot create the extraction directory: %w", err)
	}
	*created = append(*created, dir)
	return nil
}

// removeExtracted removes the content a failed extraction created.
//
// The errors of the removal are secondary: the extraction error is the one
// the caller has to report.
func removeExtracted(files, dirs []string) {
	for _, f := range files {
		_ = os.Remove(f)
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		_ = os.Remove(dirs[i])
	}
}

// pathInside reports whether target is inside base.
func pathInside(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
