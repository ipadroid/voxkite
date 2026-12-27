package services

import (
	"context"
	"github.com/ipadroid/voxkite/internal/wake"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWakeModelRefuseDamaged(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "model")
	if err := installWakeArchive(context.Background(), strings.NewReader("invalid"), dir); err == nil {
		t.Fatal("accepted invalid model")
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("installed invalid model", err)
	}
}

// Only install to a temporary root in tests, never touch the user library.
func TestWakeModelLocalArchive(t *testing.T) {
	path := os.Getenv("VOXKITE_WAKE_ARCHIVE")
	if path == "" {
		t.Skip("local model archive not provided")
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	dir := filepath.Join(t.TempDir(), "model")
	if err := installWakeArchive(context.Background(), f, dir); err != nil {
		t.Fatal(err)
	}
	if !wake.Valid(dir) {
		t.Fatal("verification failed")
	}
	if err := os.WriteFile(filepath.Join(dir, "tokens.txt"), []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if wake.Valid(dir) {
		t.Fatal("accepted corruption")
	}
}
