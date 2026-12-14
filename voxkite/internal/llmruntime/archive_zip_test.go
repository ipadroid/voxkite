package llmruntime

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// zipEntry is one entry of a test zip archive.
type zipEntry struct {
	name     string
	body     string
	mode     os.FileMode
	linkname string
}

// writeZipArchive writes a zip archive that holds the given entries.
func writeZipArchive(t *testing.T, entries []zipEntry) string {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		hdr := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		mode := e.mode
		if mode == 0 {
			mode = 0o644
		}
		hdr.SetMode(mode)
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatalf("cannot write the zip header: %v", err)
		}
		body := e.body
		if e.linkname != "" {
			body = e.linkname
		}
		if body != "" {
			if _, err := w.Write([]byte(body)); err != nil {
				t.Fatalf("cannot write the zip body: %v", err)
			}
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("cannot close the zip writer: %v", err)
	}
	path := filepath.Join(t.TempDir(), "archive.zip")
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatalf("cannot write the zip archive: %v", err)
	}
	return path
}

// writeZipArchiveWithDeclaredSize writes a zip archive whose central
// directory declares a larger uncompressed size than the archive really
// holds.
//
// The declared size is the size the extractor checks against its limits,
// so the limit cases can be exercised without writing gigabytes.
func writeZipArchiveWithDeclaredSize(t *testing.T, entries []zipEntry, declaredSizes []uint32) string {
	t.Helper()
	path := writeZipArchive(t, entries)
	payload, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("cannot read the zip archive: %v", err)
	}
	patched := patchZipDeclaredSizes(payload, declaredSizes)
	if err := os.WriteFile(path, patched, 0o600); err != nil {
		t.Fatalf("cannot write the patched zip archive: %v", err)
	}
	return path
}

// patchZipDeclaredSizes overwrites the uncompressed size of the central
// directory entries of a zip archive.
//
// The offset of the uncompressed size field of a central directory record
// is fixed by the zip format: the signature, the version fields, the
// flags, the method, the time and the date, the CRC-32 and the compressed
// size come first.
func patchZipDeclaredSizes(payload []byte, sizes []uint32) []byte {
	const centralSignature = 0x02014b50
	const uncompressedSizeOffset = 24

	out := make([]byte, len(payload))
	copy(out, payload)
	index := 0
	for pos := 0; pos+46 <= len(out); pos++ {
		if binary.LittleEndian.Uint32(out[pos:pos+4]) != centralSignature {
			continue
		}
		if index >= len(sizes) {
			break
		}
		binary.LittleEndian.PutUint32(out[pos+uncompressedSizeOffset:pos+uncompressedSizeOffset+4], sizes[index])
		index++
	}
	if index != len(sizes) {
		return payload
	}
	return out
}

func TestTheZipExtractionKeepsTheDirectoryStructure(t *testing.T) {
	archive := writeZipArchive(t, []zipEntry{
		{name: "llama-b13051/", mode: os.ModeDir | 0o755},
		{name: "llama-b13051/llama-server", body: "server", mode: 0o755},
		{name: "llama-b13051/llama-cli", body: "cli", mode: 0o755},
		{name: "llama-b13051/libllama.dll", body: "library", mode: 0o644},
	})

	dest := filepath.Join(t.TempDir(), "payload")
	if err := extractZip(archive, dest); err != nil {
		t.Fatalf("cannot extract the zip archive: %v", err)
	}
	body, err := os.ReadFile(filepath.Join(dest, "llama-b13051", "llama-server"))
	if err != nil {
		t.Fatalf("the extracted archive does not hold the entrypoint: %v", err)
	}
	if string(body) != "server" {
		t.Fatalf("the extracted entrypoint holds %q", string(body))
	}
	info, err := os.Stat(filepath.Join(dest, "llama-b13051", "llama-server"))
	if err != nil {
		t.Fatalf("cannot stat the extracted entrypoint: %v", err)
	}
	if info.Mode().Perm()&0o111 == 0 {
		t.Fatalf("the extracted entrypoint is not executable: %v", info.Mode())
	}
}

func TestTheZipExtractionRefusesAnEscapingEntry(t *testing.T) {
	for _, name := range []string{
		"../escape.txt",
		"/etc/passwd",
		"C:/Windows/system32/evil.dll",
		"llama-b13051/../../escape.txt",
	} {
		archive := writeZipArchive(t, []zipEntry{{name: name, body: "x"}})
		dest := filepath.Join(t.TempDir(), "payload")
		if err := extractZip(archive, dest); err == nil {
			t.Fatalf("the zip entry %q was extracted", name)
		}
	}
}

func TestTheZipExtractionRefusesAnEntryWithoutAName(t *testing.T) {
	archive := writeZipArchive(t, []zipEntry{{name: "", body: "x"}})
	dest := filepath.Join(t.TempDir(), "payload")
	if err := extractZip(archive, dest); err == nil {
		t.Fatal("a zip entry without a name was extracted")
	}
}

func TestTheZipExtractionRefusesAnEntryWithANullByte(t *testing.T) {
	archive := writeZipArchive(t, []zipEntry{{name: "llama-b13051/ev\x00il.dll", body: "x"}})
	dest := filepath.Join(t.TempDir(), "payload")
	if err := extractZip(archive, dest); err == nil {
		t.Fatal("a zip entry with a null byte was extracted")
	}
}

func TestTheZipExtractionRefusesAnEscapingLink(t *testing.T) {
	for _, link := range []string{"../../escape", "/etc/passwd"} {
		archive := writeZipArchive(t, []zipEntry{
			{name: "llama-b13051/escape", mode: os.ModeSymlink | 0o777, linkname: link},
		})
		dest := filepath.Join(t.TempDir(), "payload")
		if err := extractZip(archive, dest); err == nil {
			t.Fatalf("the zip symbolic link %q was created", link)
		}
		if _, err := os.Lstat(filepath.Join(dest, "llama-b13051", "escape")); err == nil {
			t.Fatalf("the zip symbolic link %q was left behind", link)
		}
	}
}

func TestTheZipExtractionKeepsASafeLink(t *testing.T) {
	archive := writeZipArchive(t, []zipEntry{
		{name: "llama-b13051/libllama.dll", body: "library", mode: 0o644},
		{name: "llama-b13051/libllama.1.dll", mode: os.ModeSymlink | 0o777, linkname: "libllama.dll"},
	})
	dest := filepath.Join(t.TempDir(), "payload")
	if err := extractZip(archive, dest); err != nil {
		t.Fatalf("cannot extract the zip archive: %v", err)
	}
	target, err := os.Readlink(filepath.Join(dest, "llama-b13051", "libllama.1.dll"))
	if err != nil {
		t.Fatalf("the extracted archive does not hold the symbolic link: %v", err)
	}
	if target != "libllama.dll" {
		t.Fatalf("the symbolic link points at %q", target)
	}
}

func TestTheZipExtractionRefusesTooManyEntries(t *testing.T) {
	entries := make([]zipEntry, 0, MaxArchiveFiles+1)
	for i := 0; i <= MaxArchiveFiles; i++ {
		entries = append(entries, zipEntry{name: filepath.Join("llama-b13051", "file"+strings.Repeat("0", 1)+string(rune('a'+i%26))+itoa(i))})
	}
	archive := writeZipArchive(t, entries)
	dest := filepath.Join(t.TempDir(), "payload")
	if err := extractZip(archive, dest); err == nil {
		t.Fatal("a zip archive with too many entries was extracted")
	}
}

func TestTheZipExtractionRefusesAnOversizedFile(t *testing.T) {
	archive := writeZipArchiveWithDeclaredSize(t,
		[]zipEntry{{name: "llama-b13051/big.dll", body: "x"}},
		[]uint32{uint32(MaxArchiveFileBytes) + 1})
	dest := filepath.Join(t.TempDir(), "payload")
	err := extractZip(archive, dest)
	if err == nil {
		t.Fatal("a zip archive with an oversized file was extracted")
	}
	if !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("the error of the oversized file is %v", err)
	}
}

func TestTheZipExtractionRefusesAnOversizedArchive(t *testing.T) {
	// Every declared size stays below the limit of a single file, so only
	// the limit of the whole archive can be reached.
	third := uint32(MaxArchiveTotalBytes/3) + 1
	archive := writeZipArchiveWithDeclaredSize(t,
		[]zipEntry{
			{name: "llama-b13051/first.dll", body: "x"},
			{name: "llama-b13051/second.dll", body: "x"},
			{name: "llama-b13051/third.dll", body: "x"},
		},
		[]uint32{third, third, third})
	dest := filepath.Join(t.TempDir(), "payload")
	err := extractZip(archive, dest)
	if err == nil {
		t.Fatal("a zip archive that expands to too many bytes was extracted")
	}
	if !strings.Contains(err.Error(), "expands to more than") {
		t.Fatalf("the error of the oversized archive is %v", err)
	}
}

func TestTheZipExtractionRemovesThePartialContentOnFailure(t *testing.T) {
	archive := writeZipArchive(t, []zipEntry{
		{name: "llama-b13051/ok.txt", body: "ok"},
		{name: "llama-b13051/escape", mode: os.ModeSymlink | 0o777, linkname: "../../escape"},
	})

	dest := filepath.Join(t.TempDir(), "payload")
	if err := extractZip(archive, dest); err == nil {
		t.Fatal("a failed zip extraction was reported as a success")
	}
	entries, err := os.ReadDir(filepath.Join(dest, "llama-b13051"))
	if err == nil {
		for _, entry := range entries {
			if entry.Name() == "ok.txt" {
				t.Fatal("the failed zip extraction left the file ok.txt behind")
			}
		}
	}
}

func TestTheExtractionOfABrokenZipArchiveIsRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "broken.zip")
	if err := os.WriteFile(path, []byte("not an archive"), 0o600); err != nil {
		t.Fatalf("cannot write the broken archive: %v", err)
	}
	dest := filepath.Join(t.TempDir(), "payload")
	if err := extractZip(path, dest); err == nil {
		t.Fatal("a broken zip archive was extracted")
	}
}

// itoa returns the decimal representation of an int.
func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	var digits []byte
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	return string(digits)
}

func TestTheZipExtractionRefusesAnUnsupportedEntryType(t *testing.T) {
	archive := writeZipArchive(t, []zipEntry{
		{name: "llama-b13051/device", mode: os.ModeDevice | 0o644},
	})
	dest := filepath.Join(t.TempDir(), "payload")
	if err := extractZip(archive, dest); err == nil {
		t.Fatal("an unsupported zip entry was extracted")
	}
}
