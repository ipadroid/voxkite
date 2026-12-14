package llmruntime

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeArchive writes a tar.gz that holds the given entries.
func writeArchive(t *testing.T, headers []*tar.Header, bodies map[string]string) string {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, hdr := range headers {
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("cannot write the archive header: %v", err)
		}
		if body, ok := bodies[hdr.Name]; ok {
			if _, err := tw.Write([]byte(body)); err != nil {
				t.Fatalf("cannot write the archive body: %v", err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("cannot close the archive writer: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("cannot close the gzip writer: %v", err)
	}
	path := filepath.Join(t.TempDir(), "archive.tar.gz")
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatalf("cannot write the archive: %v", err)
	}
	return path
}

func TestTheExtractionKeepsTheDirectoryStructureAndTheLinks(t *testing.T) {
	archive := writeArchive(t, []*tar.Header{
		{Name: "llama-b13051/", Mode: 0o755, Typeflag: tar.TypeDir},
		{Name: "llama-b13051/libllama.dylib", Mode: 0o777, Typeflag: tar.TypeSymlink, Linkname: "libllama.1.1.1.dylib"},
		{Name: "llama-b13051/libllama.1.1.1.dylib", Mode: 0o644, Typeflag: tar.TypeReg, Size: 7},
	}, map[string]string{"llama-b13051/libllama.1.1.1.dylib": "library"})

	dest := filepath.Join(t.TempDir(), "payload")
	if err := extractTarGz(archive, dest); err != nil {
		t.Fatalf("cannot extract the archive: %v", err)
	}
	link := filepath.Join(dest, "llama-b13051", "libllama.dylib")
	target, err := os.Readlink(link)
	if err != nil {
		t.Fatalf("the extracted archive does not hold the symbolic link: %v", err)
	}
	if target != "libllama.1.1.1.dylib" {
		t.Fatalf("the symbolic link points at %q", target)
	}
	body, err := os.ReadFile(filepath.Join(dest, "llama-b13051", "libllama.1.1.1.dylib"))
	if err != nil {
		t.Fatalf("cannot read the extracted library: %v", err)
	}
	if string(body) != "library" {
		t.Fatalf("the extracted library holds %q", string(body))
	}
}

func TestTheExtractionRefusesAnEscapingEntry(t *testing.T) {
	for _, name := range []string{"../escape.txt", "/etc/passwd", "llama-b13051/../../escape.txt"} {
		archive := writeArchive(t, []*tar.Header{
			{Name: name, Mode: 0o644, Typeflag: tar.TypeReg, Size: 1},
		}, map[string]string{name: "x"})

		dest := filepath.Join(t.TempDir(), "payload")
		if err := extractTarGz(archive, dest); err == nil {
			t.Fatalf("the archive entry %q was extracted", name)
		}
	}
}

func TestTheExtractionRefusesAnEscapingLink(t *testing.T) {
	archive := writeArchive(t, []*tar.Header{
		{Name: "llama-b13051/escape", Mode: 0o777, Typeflag: tar.TypeSymlink, Linkname: "../../escape"},
	}, nil)

	dest := filepath.Join(t.TempDir(), "payload")
	if err := extractTarGz(archive, dest); err == nil {
		t.Fatal("a symbolic link that escapes the extraction directory was created")
	}
}

func TestTheExtractionRefusesAnAbsoluteLink(t *testing.T) {
	archive := writeArchive(t, []*tar.Header{
		{Name: "llama-b13051/escape", Mode: 0o777, Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"},
	}, nil)

	dest := filepath.Join(t.TempDir(), "payload")
	if err := extractTarGz(archive, dest); err == nil {
		t.Fatal("a symbolic link to an absolute path was created")
	}
}

func TestTheExtractionRefusesAnUnsupportedEntry(t *testing.T) {
	archive := writeArchive(t, []*tar.Header{
		{Name: "llama-b13051/device", Mode: 0o644, Typeflag: tar.TypeChar},
	}, nil)

	dest := filepath.Join(t.TempDir(), "payload")
	if err := extractTarGz(archive, dest); err == nil {
		t.Fatal("an unsupported archive entry was extracted")
	}
}

func TestTheExtractionOfABrokenArchiveIsRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "broken.tar.gz")
	if err := os.WriteFile(path, []byte("not an archive"), 0o600); err != nil {
		t.Fatalf("cannot write the broken archive: %v", err)
	}
	dest := filepath.Join(t.TempDir(), "payload")
	if err := extractTarGz(path, dest); err == nil {
		t.Fatal("a broken archive was extracted")
	}
}

func TestTheExtractionRemovesThePartialContentOnFailure(t *testing.T) {
	archive := writeArchive(t, []*tar.Header{
		{Name: "llama-b13051/ok.txt", Mode: 0o644, Typeflag: tar.TypeReg, Size: 2},
		{Name: "llama-b13051/escape", Mode: 0o777, Typeflag: tar.TypeSymlink, Linkname: "../../escape"},
	}, map[string]string{"llama-b13051/ok.txt": "ok"})

	dest := filepath.Join(t.TempDir(), "payload")
	if err := extractTarGz(archive, dest); err == nil {
		t.Fatal("a failed extraction was reported as a success")
	}
	entries, err := os.ReadDir(filepath.Join(dest, "llama-b13051"))
	if err == nil {
		for _, entry := range entries {
			if entry.Name() == "ok.txt" {
				t.Fatal("the failed extraction left the file ok.txt behind")
			}
		}
	}
}

func TestTheExtractionRefusesAnArchiveThatIsNotGzip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plain.tar")
	if err := os.WriteFile(path, []byte(strings.Repeat("x", 100)), 0o600); err != nil {
		t.Fatalf("cannot write the plain archive: %v", err)
	}
	dest := filepath.Join(t.TempDir(), "payload")
	if err := extractTarGz(path, dest); err == nil {
		t.Fatal("a plain file was extracted")
	}
}
