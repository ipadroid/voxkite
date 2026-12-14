//go:build aix || darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris

package model

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestStoreRejectsFIFOWithoutOpening(t *testing.T) {
	for _, kind := range []string{"file", "marker", "import"} {
		t.Run(kind, func(t *testing.T) {
			s := storeTestNew(t)
			entry, src := storeTestEntry(t, "demo", "v1", []storeTestFile{{"model.onnx", "model"}})
			if err := s.Import(context.Background(), entry, src); err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(s.Dir(entry.ID, entry.Version), "model.onnx")
			if kind == "marker" {
				target = filepath.Join(s.Dir(entry.ID, entry.Version), storeMarkerName)
			}
			if kind == "import" {
				target = filepath.Join(t.TempDir(), "source")
				entry.Version = "v2"
			} else if err := os.Remove(target); err != nil {
				t.Fatal(err)
			}
			if err := syscall.Mkfifo(target, 0600); err != nil {
				t.Fatal(err)
			}
			result := make(chan error, 1)
			go func() {
				if kind == "import" {
					result <- s.Import(context.Background(), entry, target)
				} else {
					result <- s.Verify(context.Background(), entry)
				}
			}()
			select {
			case err := <-result:
				want := speech.ErrModelNotReady
				if kind == "import" {
					want = speech.ErrInvalidArgument
				}
				if !errors.Is(err, want) {
					t.Fatalf("error = %v, want %v", err, want)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("FIFO blocked operation")
			}
			if kind == "file" {
				if _, err := s.Path(entry, "model.onnx"); err == nil {
					t.Fatal("Path accepted FIFO")
				}
			}
		})
	}
}

func TestExtractArchiveRejectsFIFO(t *testing.T) {
	p := filepath.Join(t.TempDir(), "source.tar")
	if err := syscall.Mkfifo(p, 0600); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	dest := filepath.Join(t.TempDir(), "out")
	go func() {
		result <- ExtractArchive(context.Background(), p, dest, ArchiveLimits{}, nil)
	}()
	select {
	case err := <-result:
		if !errors.Is(err, speech.ErrInvalidArgument) {
			t.Fatalf("ExtractArchive = %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("FIFO blocked extraction")
	}
}
