package model

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// archiveEntry describes one entry of a test archive.
type archiveEntry struct {
	name     string
	body     string
	typeflag byte
	linkname string
	mode     int64
	size     int64
}

// bzip2FixtureBase64 is a bzip2 compressed tar archive that holds the files
// model.onnx and tokens.txt, both with the content "model-bytes" and
// "token-bytes".
//
// The Go standard library can only decompress bzip2, so the fixture is
// embedded instead of being produced by the test.
const bzip2FixtureBase64 = "QlpoOTFBWSZTWXsM79gAAGfbkMqAQAN5hAEAdg+eYAQAEQggAJKEqhpoBoAA9TTNQKqaJpAaAeoNMgNDPKa5+ZwReDczVXoKNaioQShjlGm5ggKuSZKVlFkJKObihbCa16cJZmp6diE4wQgszJdvigR40bAf0RLlriVWqaEn8XckU4UJB7DO/YA="

// writeTar writes the entries into a tar stream.
func writeTar(t *testing.T, entries []archiveEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, e := range entries {
		typeflag := e.typeflag
		if typeflag == 0 {
			typeflag = tar.TypeReg
		}
		mode := e.mode
		if mode == 0 {
			mode = 0o600
		}
		size := e.size
		if size == 0 && typeflag == tar.TypeReg {
			size = int64(len(e.body))
		}
		hdr := &tar.Header{
			Name:     e.name,
			Typeflag: typeflag,
			Mode:     mode,
			Size:     size,
			Linkname: e.linkname,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("write header: %v", err)
		}
		if typeflag == tar.TypeReg && size > 0 {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatalf("write body: %v", err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}
	return buf.Bytes()
}

// writeGzip compresses the payload with gzip.
func writeGzip(t *testing.T, payload []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if _, err := gz.Write(payload); err != nil {
		t.Fatalf("gzip write: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	return buf.Bytes()
}

// writeArchive writes the entries into an archive file and returns its path.
//
// The compression is "none", "gzip" or "bzip2". The bzip2 mode uses the
// embedded fixture and ignores the entries.
func writeArchive(t *testing.T, compression string, entries []archiveEntry) string {
	t.Helper()
	var data []byte
	switch compression {
	case "gzip":
		data = writeGzip(t, writeTar(t, entries))
	case "bzip2":
		raw, err := base64.StdEncoding.DecodeString(bzip2FixtureBase64)
		if err != nil {
			t.Fatalf("decode the bzip2 fixture: %v", err)
		}
		data = raw
	default:
		data = writeTar(t, entries)
	}
	path := filepath.Join(t.TempDir(), "archive"+archiveSuffix(compression))
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write archive: %v", err)
	}
	return path
}

// archiveSuffix returns the file name suffix of a compression.
func archiveSuffix(compression string) string {
	switch compression {
	case "gzip":
		return ".tar.gz"
	case "bzip2":
		return ".tar.bz2"
	default:
		return ".tar"
	}
}

func TestExtractArchivePlainTar(t *testing.T) {
	path := writeArchive(t, "none", []archiveEntry{
		{name: "model.onnx", body: "model"},
		{name: "tokens.txt", body: "tokens"},
	})
	dest := filepath.Join(t.TempDir(), "out")
	if err := ExtractArchive(context.Background(), path, dest, ArchiveLimits{}, nil); err != nil {
		t.Fatalf("ExtractArchive: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dest, "model.onnx"))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(data) != "model" {
		t.Fatalf("content = %q", data)
	}
}

func TestExtractArchiveGzip(t *testing.T) {
	path := writeArchive(t, "gzip", []archiveEntry{{name: "model.onnx", body: "model"}})
	dest := filepath.Join(t.TempDir(), "out")
	if err := ExtractArchive(context.Background(), path, dest, ArchiveLimits{}, nil); err != nil {
		t.Fatalf("ExtractArchive: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, "model.onnx")); err != nil {
		t.Fatalf("stat: %v", err)
	}
}

func TestExtractArchiveBzip2(t *testing.T) {
	path := writeArchive(t, "bzip2", nil)
	dest := filepath.Join(t.TempDir(), "out")
	if err := ExtractArchive(context.Background(), path, dest, ArchiveLimits{}, nil); err != nil {
		t.Fatalf("ExtractArchive: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dest, "model.onnx"))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(data) != "model-bytes" {
		t.Fatalf("content = %q", data)
	}
	if _, err := os.Stat(filepath.Join(dest, "tokens.txt")); err != nil {
		t.Fatalf("stat: %v", err)
	}
}

func TestExtractArchiveRefusals(t *testing.T) {
	cases := []struct {
		name    string
		entries []archiveEntry
		limits  ArchiveLimits
		allowed []string
	}{
		{
			name:    "path traversal",
			entries: []archiveEntry{{name: "../evil", body: "x"}},
		},
		{
			name:    "nested path traversal",
			entries: []archiveEntry{{name: "sub/../../evil", body: "x"}},
		},
		{
			name:    "absolute path",
			entries: []archiveEntry{{name: "/etc/passwd", body: "x"}},
		},
		{
			name:    "backslash in the name",
			entries: []archiveEntry{{name: `sub\evil`, body: "x"}},
		},
		{
			name:    "symbolic link",
			entries: []archiveEntry{{name: "link", typeflag: tar.TypeSymlink, linkname: "model.onnx"}},
		},
		{
			name:    "hard link",
			entries: []archiveEntry{{name: "link", typeflag: tar.TypeLink, linkname: "model.onnx"}},
		},
		{
			name:    "device file",
			entries: []archiveEntry{{name: "dev", typeflag: tar.TypeChar}},
		},
		{
			name:    "fifo",
			entries: []archiveEntry{{name: "fifo", typeflag: tar.TypeFifo}},
		},
		{
			name:    "too many entries",
			entries: []archiveEntry{{name: "a", body: "x"}, {name: "b", body: "y"}},
			limits:  ArchiveLimits{MaxFiles: 1},
		},
		{
			name:    "file too large",
			entries: []archiveEntry{{name: "a", body: "0123456789"}},
			limits:  ArchiveLimits{MaxFileBytes: 5},
		},
		{
			name:    "total size exceeded",
			entries: []archiveEntry{{name: "a", body: "0123456789"}, {name: "b", body: "0123456789"}},
			limits:  ArchiveLimits{MaxTotalBytes: 15},
		},
		{
			name:    "expansion ratio exceeded",
			entries: []archiveEntry{{name: "a", body: string(bytes.Repeat([]byte("A"), 4096))}},
			limits:  ArchiveLimits{MaxRatio: 0.0001},
		},
		{
			name:    "forbidden extension",
			entries: []archiveEntry{{name: "evil.sh", body: "#!/bin/sh"}},
			allowed: []string{".onnx"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := writeArchive(t, "gzip", tc.entries)
			dest := filepath.Join(t.TempDir(), "out")
			err := ExtractArchive(context.Background(), path, dest, tc.limits, tc.allowed)
			if err == nil {
				t.Fatal("ExtractArchive succeeded unexpectedly")
			}
			if !errors.Is(err, speech.ErrInvalidArgument) {
				t.Fatalf("error %v is not INVALID_ARGUMENT", err)
			}
			entries, readErr := os.ReadDir(dest)
			if readErr != nil {
				if !os.IsNotExist(readErr) {
					t.Fatalf("read dest: %v", readErr)
				}
				return
			}
			if len(entries) != 0 {
				names := make([]string, 0, len(entries))
				for _, e := range entries {
					names = append(names, e.Name())
				}
				t.Fatalf("the extraction left %v behind", names)
			}
		})
	}
}

func TestExtractArchiveAllowedExtension(t *testing.T) {
	path := writeArchive(t, "gzip", []archiveEntry{
		{name: "model.onnx", body: "model"},
		{name: "tokens.txt", body: "tokens"},
	})
	dest := filepath.Join(t.TempDir(), "out")
	if err := ExtractArchive(context.Background(), path, dest, ArchiveLimits{}, []string{".onnx"}); err == nil {
		t.Fatal("ExtractArchive accepted a forbidden extension")
	}
	path = writeArchive(t, "gzip", []archiveEntry{{name: "model.onnx", body: "model"}})
	dest = filepath.Join(t.TempDir(), "out")
	if err := ExtractArchive(context.Background(), path, dest, ArchiveLimits{}, []string{".onnx"}); err != nil {
		t.Fatalf("ExtractArchive: %v", err)
	}
}

func TestExtractArchiveRejectsExpansionBombWithDefaultLimits(t *testing.T) {
	// One megabyte of zeroes compresses to about a kilobyte, so the ratio
	// between the expanded file and the archive is far above the default
	// limit of 200.
	body := string(bytes.Repeat([]byte{0}, 1<<20))
	path := writeArchive(t, "gzip", []archiveEntry{{name: "bomb.bin", body: body}})
	dest := filepath.Join(t.TempDir(), "out")
	err := ExtractArchive(context.Background(), path, dest, ArchiveLimits{}, nil)
	if err == nil {
		t.Fatal("ExtractArchive accepted an expansion bomb")
	}
	if !errors.Is(err, speech.ErrInvalidArgument) {
		t.Fatalf("error %v is not INVALID_ARGUMENT", err)
	}
	if !strings.Contains(err.Error(), "expands") {
		t.Fatalf("error %q does not mention the expansion ratio", err.Error())
	}
	entries, readErr := os.ReadDir(dest)
	if readErr == nil && len(entries) != 0 {
		t.Fatalf("the extraction left %d entries behind", len(entries))
	}
}

func TestExtractArchiveRejectsUnknownFormat(t *testing.T) {
	path := filepath.Join(t.TempDir(), "not-an-archive.bin")
	if err := os.WriteFile(path, []byte("this is not a tar archive at all"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	err := ExtractArchive(context.Background(), path, filepath.Join(t.TempDir(), "out"), ArchiveLimits{}, nil)
	if err == nil {
		t.Fatal("ExtractArchive accepted an unknown format")
	}
	if !errors.Is(err, speech.ErrInvalidArgument) {
		t.Fatalf("error %v is not INVALID_ARGUMENT", err)
	}
}

func TestExtractArchiveHonoursContextCancellation(t *testing.T) {
	path := writeArchive(t, "gzip", []archiveEntry{{name: "model.onnx", body: "model"}})
	dest := filepath.Join(t.TempDir(), "out")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := ExtractArchive(ctx, path, dest, ArchiveLimits{}, nil)
	if err == nil {
		t.Fatal("ExtractArchive succeeded with a cancelled context")
	}
	if !errors.Is(err, speech.ErrCanceled) {
		t.Fatalf("error %v is not CANCELED", err)
	}
}

func TestExtractArchiveEmptyLimitsUseDefaults(t *testing.T) {
	limits := ArchiveLimits{}.archiveLimits()
	if limits.MaxFiles != DefaultArchiveMaxFiles {
		t.Fatalf("MaxFiles = %d, want %d", limits.MaxFiles, DefaultArchiveMaxFiles)
	}
	if limits.MaxTotalBytes != DefaultArchiveMaxTotalBytes {
		t.Fatalf("MaxTotalBytes = %d, want %d", limits.MaxTotalBytes, DefaultArchiveMaxTotalBytes)
	}
	if limits.MaxFileBytes != DefaultArchiveMaxFileBytes {
		t.Fatalf("MaxFileBytes = %d, want %d", limits.MaxFileBytes, DefaultArchiveMaxFileBytes)
	}
	if limits.MaxRatio != DefaultArchiveMaxRatio {
		t.Fatalf("MaxRatio = %v, want %v", limits.MaxRatio, DefaultArchiveMaxRatio)
	}
}

func TestExtractArchiveCreatesNestedDirectories(t *testing.T) {
	path := writeArchive(t, "gzip", []archiveEntry{{name: "sub/dir/model.onnx", body: "model"}})
	dest := filepath.Join(t.TempDir(), "out")
	if err := ExtractArchive(context.Background(), path, dest, ArchiveLimits{}, nil); err != nil {
		t.Fatalf("ExtractArchive: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, "sub", "dir", "model.onnx")); err != nil {
		t.Fatalf("stat: %v", err)
	}
}

func TestExtractArchiveDirectoryEntry(t *testing.T) {
	path := writeArchive(t, "gzip", []archiveEntry{
		{name: "sub", typeflag: tar.TypeDir, mode: 0o700},
		{name: "sub/model.onnx", body: "model"},
	})
	dest := filepath.Join(t.TempDir(), "out")
	if err := ExtractArchive(context.Background(), path, dest, ArchiveLimits{}, nil); err != nil {
		t.Fatalf("ExtractArchive: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, "sub", "model.onnx")); err != nil {
		t.Fatalf("stat: %v", err)
	}
}

func TestExtractArchiveRejectsDirectoryOutsideDestination(t *testing.T) {
	path := writeArchive(t, "gzip", []archiveEntry{
		{name: "../evil", typeflag: tar.TypeDir, mode: 0o700},
	})
	dest := filepath.Join(t.TempDir(), "out")
	err := ExtractArchive(context.Background(), path, dest, ArchiveLimits{}, nil)
	if err == nil {
		t.Fatal("ExtractArchive accepted a directory outside the destination")
	}
	if !errors.Is(err, speech.ErrInvalidArgument) {
		t.Fatalf("error %v is not INVALID_ARGUMENT", err)
	}
}

func TestExtractArchiveRejectsTruncatedEntry(t *testing.T) {
	// A header that claims more bytes than the archive holds must not be
	// written silently.
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if err := tw.WriteHeader(&tar.Header{
		Name: "model.onnx", Typeflag: tar.TypeReg, Mode: 0o600, Size: 4096,
	}); err != nil {
		t.Fatalf("write header: %v", err)
	}
	// The writer refuses to close an entry with a missing body; the short
	// stream is exactly the archive under test.
	_ = tw.Close()
	path := filepath.Join(t.TempDir(), "archive.tar")
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatalf("write archive: %v", err)
	}
	dest := filepath.Join(t.TempDir(), "out")
	err := ExtractArchive(context.Background(), path, dest, ArchiveLimits{}, nil)
	if err == nil {
		t.Fatal("ExtractArchive accepted a truncated entry")
	}
	if !errors.Is(err, speech.ErrInvalidArgument) {
		t.Fatalf("error %v is not INVALID_ARGUMENT", err)
	}
}

func TestArchiveStripPrefixSafety(t *testing.T) {
	cases := []struct {
		name    string
		entries []archiveEntry
		prefix  string
		max     int
		ok      bool
	}{
		{"ordinary", []archiveEntry{{name: "pkg/", typeflag: tar.TypeDir}, {name: "pkg/sub/", typeflag: tar.TypeDir}, {name: "pkg/sub/model.onnx", body: "model"}}, "pkg", 0, true},
		{"implicit root", []archiveEntry{{name: "pkg/model.onnx", body: "model"}}, "pkg", 0, true},
		{"legacy dot", []archiveEntry{{name: "./model.onnx", body: "model"}}, "", 0, true},
		{"no prefix means no stripping", []archiveEntry{{name: "pkg/model.onnx", body: "model"}}, "", 0, true},
		{"wrong prefix", []archiveEntry{{name: "pkg2/model.onnx", body: "model"}}, "pkg", 0, false},
		{"prefix file", []archiveEntry{{name: "pkg", body: "model"}}, "pkg", 0, false},
		{"prefix symlink", []archiveEntry{{name: "pkg", typeflag: tar.TypeSymlink, linkname: "elsewhere"}}, "pkg", 0, false},
		{"traversal", []archiveEntry{{name: "pkg/a/../model.onnx", body: "model"}}, "pkg", 0, false},
		{"legacy traversal", []archiveEntry{{name: "a/../model.onnx", body: "model"}}, "", 0, false},
		{"ads", []archiveEntry{{name: "pkg/a:stream", body: "model"}}, "pkg", 0, false},
		{"duplicate", []archiveEntry{{name: "pkg/a.onnx", body: "one"}, {name: "pkg/a.onnx", body: "two"}}, "pkg", 0, false},
		{"case collision", []archiveEntry{{name: "pkg/A/a.onnx", body: "one"}, {name: "pkg/a/b.onnx", body: "two"}}, "pkg", 0, false},
		{"skipped dirs count", []archiveEntry{{name: "pkg/", typeflag: tar.TypeDir}, {name: "pkg/model.onnx", body: "model"}}, "pkg", 1, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dest := filepath.Join(t.TempDir(), "out")
			err := ExtractArchive(context.Background(), writeArchive(t, "gzip", tc.entries), dest, ArchiveLimits{StripPrefix: tc.prefix, MaxFiles: tc.max}, nil)
			if (err == nil) != tc.ok {
				t.Fatalf("ExtractArchive error = %v, want success %v", err, tc.ok)
			}
			if tc.ok && tc.name == "ordinary" {
				if b, err := os.ReadFile(filepath.Join(dest, "sub/model.onnx")); err != nil || string(b) != "model" {
					t.Fatalf("read: %q, %v", b, err)
				}
			}
			if tc.ok && tc.name == "no prefix means no stripping" {
				if _, err := os.Stat(filepath.Join(dest, "pkg/model.onnx")); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestArchiveDoesNotOverwriteExistingFile(t *testing.T) {
	dest := t.TempDir()
	target := filepath.Join(dest, "model.onnx")
	if err := os.WriteFile(target, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	err := ExtractArchive(context.Background(), writeArchive(t, "gzip", []archiveEntry{{name: "model.onnx", body: "replacement"}}), dest, ArchiveLimits{}, nil)
	if err == nil {
		t.Fatal("accepted preexisting file")
	}
	if b, err := os.ReadFile(target); err != nil || string(b) != "original" {
		t.Fatalf("existing content %q, %v", b, err)
	}
}

func TestArchiveExcludedPathsStillValidated(t *testing.T) {
	cases := []struct {
		name    string
		entries []archiveEntry
		limits  ArchiveLimits
		ok      bool
	}{
		{"regular", []archiveEntry{{name: "pkg/export.py", body: "helper"}, {name: "pkg/model.onnx", body: "model"}}, ArchiveLimits{StripPrefix: "pkg", ExcludePaths: []string{"export.py"}}, true},
		{"duplicate", []archiveEntry{{name: "pkg/export.py", body: "one"}, {name: "pkg/export.py", body: "two"}}, ArchiveLimits{StripPrefix: "pkg", ExcludePaths: []string{"export.py"}}, false},
		{"directory", []archiveEntry{{name: "pkg/export.py/", typeflag: tar.TypeDir}}, ArchiveLimits{StripPrefix: "pkg", ExcludePaths: []string{"export.py"}}, false},
		{"link", []archiveEntry{{name: "pkg/export.py", typeflag: tar.TypeSymlink, linkname: "x"}}, ArchiveLimits{StripPrefix: "pkg", ExcludePaths: []string{"export.py"}}, false},
		{"size", []archiveEntry{{name: "pkg/export.py", body: "12345"}}, ArchiveLimits{StripPrefix: "pkg", ExcludePaths: []string{"export.py"}, MaxFileBytes: 4}, false},
		{"extension", []archiveEntry{{name: "pkg/export.py", body: "helper"}}, ArchiveLimits{StripPrefix: "pkg", ExcludePaths: []string{"export.py"}}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dest := t.TempDir()
			var ext []string
			if tc.name == "extension" {
				ext = []string{"onnx"}
			}
			err := ExtractArchive(context.Background(), writeArchive(t, "gzip", tc.entries), dest, tc.limits, ext)
			if (err == nil) != tc.ok {
				t.Fatalf("error = %v", err)
			}
			if tc.ok {
				if _, err := os.Stat(filepath.Join(dest, "export.py")); !os.IsNotExist(err) {
					t.Fatalf("excluded file exists: %v", err)
				}
			}
		})
	}
}

func TestExtractArchiveCancellationDuringLargeEntry(t *testing.T) {
	for _, excluded := range []bool{false, true} {
		t.Run(fmt.Sprintf("excluded=%v", excluded), func(t *testing.T) {
			body := strings.Repeat("x", 4<<20)
			archive := writeArchive(t, "none", []archiveEntry{{name: "pkg/large.bin", body: body}})
			limits := ArchiveLimits{StripPrefix: "pkg"}
			if excluded {
				limits.ExcludePaths = []string{"large.bin"}
			}
			dest := filepath.Join(t.TempDir(), "out")
			base, cancel := context.WithCancel(context.Background())
			defer cancel()
			ctx := &storeCancelAfterChecks{Context: base, cancel: cancel, limit: 15}
			err := ExtractArchive(ctx, archive, dest, limits, nil)
			if !errors.Is(err, speech.ErrCanceled) {
				t.Fatalf("ExtractArchive = %v after %d checks, want CANCELED", err, ctx.checks)
			}
			if _, err := os.Stat(filepath.Join(dest, "large.bin")); !os.IsNotExist(err) {
				t.Fatalf("partial output remains: %v", err)
			}
		})
	}
}

func TestExtractArchiveRejectsSymlinkSource(t *testing.T) {
	archive := writeArchive(t, "none", []archiveEntry{{name: "model.onnx", body: "model"}})
	link := filepath.Join(t.TempDir(), "archive.tar")
	if err := os.Symlink(archive, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if err := ExtractArchive(context.Background(), link, filepath.Join(t.TempDir(), "out"), ArchiveLimits{}, nil); !errors.Is(err, speech.ErrInvalidArgument) {
		t.Fatalf("ExtractArchive = %v, want INVALID_ARGUMENT", err)
	}
}

func TestArchiveProbeUsesOpenedFile(t *testing.T) {
	archive := writeArchive(t, "none", []archiveEntry{{name: "model.onnx", body: "original"}})
	f, err := os.Open(archive)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := os.Rename(archive, archive+".old"); err != nil {
		t.Skipf("platform cannot rename an open file: %v", err)
	}
	if err := os.WriteFile(archive, []byte("replacement"), 0600); err != nil {
		t.Fatal(err)
	}
	reader, closeFn, err := storeOpenArchive(context.Background(), f)
	if err != nil {
		t.Fatal(err)
	}
	defer closeFn()
	tr := tar.NewReader(reader)
	hdr, err := tr.Next()
	if err != nil || hdr.Name != "model.onnx" {
		t.Fatalf("header = %v, %v", hdr, err)
	}
	b, err := io.ReadAll(tr)
	if err != nil || string(b) != "original" {
		t.Fatalf("body = %q, %v", b, err)
	}
}
