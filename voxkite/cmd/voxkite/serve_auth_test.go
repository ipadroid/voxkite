package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"testing/iotest"

	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/middleware"
)

func TestServeAuthRandomFailureDoesNotPublishCredentials(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "creds")
	if err := createServeCredentials(path, iotest.ErrReader(io.ErrUnexpectedEOF)); !errors.Is(err, errServeAuth) {
		t.Fatalf("want credential error, got %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("unexpected directory contents: %v %v", entries, err)
	}
}

func TestServeAuthCreateReuse(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	path := filepath.Join(dir, "credentials.json")
	auth, err := loadServeAuth(path)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("file mode: %v %v", info, err)
	}
	info, err = os.Stat(dir)
	if err != nil || info.Mode().Perm() != 0700 {
		t.Fatalf("dir mode: %v %v", info, err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var tokens map[string]string
	if err = json.Unmarshal(data, &tokens); err != nil || len(tokens) != 2 {
		t.Fatal("invalid credentials")
	}
	for key, scope := range map[string]middleware.Scope{"inference": middleware.ScopeInference, "admin": middleware.ScopeAdmin} {
		scopes, err := auth(context.Background(), tokens[key])
		if err != nil || len(scopes) != 1 || !scopes.Has(scope) {
			t.Fatalf("scope %s: %v %v", key, scopes, err)
		}
	}
	if _, err := auth(context.Background(), "unknown"); speech.CodeOf(err) != speech.CodeUnauthenticated {
		t.Fatalf("unknown: %v", err)
	}
	if err := os.Chmod(path, 0400); err != nil {
		t.Fatal(err)
	}
	again, err := loadServeAuth(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = again(context.Background(), tokens["admin"]); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != string(data) {
		t.Fatal("credentials changed")
	}
}

func TestServeAuthRejectsUnsafe(t *testing.T) {
	for _, tc := range []struct {
		name, content string
		mode          os.FileMode
	}{
		{"permissions", `{}`, 0644}, {"json", `{`, 0600}, {"duplicate", `{"inference":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA","admin":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"}`, 0600}, {"extra", `{"inference":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA","admin":"AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE","extra":1}`, 0600}, {"duplicate key", `{"inference":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA","inference":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA","admin":"AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE"}`, 0600}, {"trailing", `{} {}`, 0600},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "creds")
			if err := os.WriteFile(path, []byte(tc.content), tc.mode); err != nil {
				t.Fatal(err)
			}
			if _, err := loadServeAuth(path); err == nil {
				t.Fatal("accepted unsafe credentials")
			}
			b, err := os.ReadFile(path)
			if err != nil || string(b) != tc.content {
				t.Fatal("file changed")
			}
		})
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, err := loadServeAuth(link); err == nil {
		t.Fatal("accepted symlink")
	}
}

func TestServeAuthConcurrent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "creds")
	const n = 24
	var wg sync.WaitGroup
	errs := make(chan error, n)
	auths := make(chan middleware.Authenticator, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			a, e := loadServeAuth(path)
			if e != nil {
				errs <- e
			} else {
				auths <- a
			}
		}()
	}
	wg.Wait()
	close(errs)
	close(auths)
	for err := range errs {
		t.Error(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var tokens map[string]string
	if err := json.Unmarshal(data, &tokens); err != nil {
		t.Fatal(err)
	}
	for a := range auths {
		if _, err := a(context.Background(), tokens["inference"]); err != nil {
			t.Error(err)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("temporary files remain: %v %v", entries, err)
	}
}
