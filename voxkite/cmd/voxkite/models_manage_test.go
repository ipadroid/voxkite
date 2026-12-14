package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/server/httpapi"
)

func manageCredentials(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "credentials.json")
	a := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32))
	b := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{2}, 32))
	if err := os.WriteFile(p, []byte(fmt.Sprintf(`{"inference":%q,"admin":%q}`, a, b)), 0600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestManageAccepted(t *testing.T) {
	token := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{2}, 32))
	for _, action := range []string{"load", "unload"} {
		t.Run(action, func(t *testing.T) {
			calls := 0
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.Method != "POST" || r.URL.Path != "/v1/models/test-model/"+action || r.URL.RawQuery != "" || r.ContentLength != 0 || r.Header.Get("Authorization") != "Bearer "+token {
					t.Errorf("bad request: %#v", r)
				}
				w.WriteHeader(202)
				fmt.Fprint(w, `{"operation_id":"0123456789abcdef0123456789abcdef"}`)
			}))
			defer s.Close()
			var out, errs bytes.Buffer
			code := runModelsWith(context.Background(), nil, []string{action, "test-model", "--endpoint", s.URL, "--token-file", manageCredentials(t), "--format", "json"}, &out, &errs)
			if code != 0 || calls != 1 || !strings.Contains(out.String(), "0123456789abcdef0123456789abcdef") || !strings.Contains(out.String(), "accepted") {
				t.Fatalf("code=%d calls=%d out=%q err=%q", code, calls, out.String(), errs.String())
			}
		})
	}
}

func TestManageFailures(t *testing.T) {
	creds := manageCredentials(t)
	cases := []struct {
		name, endpoint, id, body string
		status, want             int
	}{
		{"conflict", "", "a", `{"error":{"code":"MODEL_NOT_READY","message":"secret"}}`, 409, exitFailure},
		{"unsupported", "", "a", `{"error":{"code":"UNSUPPORTED","message":"secret"}}`, 422, exitUnsupported},
		{"redirect", "", "a", "", 302, exitFailure},
		{"bad operation", "", "a", `{"operation_id":"invalid"}`, 202, exitFailure},
		{"invalid id", "", "../a", "", 202, exitUsage},
		{"hostname", "http://localhost:1234", "a", "", 202, exitUsage},
		{"userinfo", "https://user:secret@example.com", "a", "", 202, exitUsage},
		{"query", "https://example.com/?secret=1", "a", "", 202, exitUsage},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if tc.status == 302 {
					w.Header().Set("Location", "/redirected")
				}
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer s.Close()
			endpoint := tc.endpoint
			if endpoint == "" {
				endpoint = s.URL
			}
			var out, errs bytes.Buffer
			code := runModelsWith(context.Background(), nil, []string{"load", tc.id, "--endpoint", endpoint, "--token-file", creds}, &out, &errs)
			if code != tc.want || calls > 1 || strings.Contains(errs.String(), "secret") {
				t.Fatalf("code=%d calls=%d stderr=%q", code, calls, errs.String())
			}
		})
	}
}

func TestManageCredentialsAndCancellation(t *testing.T) {
	creds := manageCredentials(t)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(creds, link); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(t.TempDir(), "missing")
	for _, path := range []string{link, missing} {
		var out, errout bytes.Buffer
		if code := runModelsWith(context.Background(), nil, []string{"load", "a", "--token-file", path}, &out, &errout); code == 0 {
			t.Fatal("unsafe credentials accepted")
		}
	}
	if _, err := os.Lstat(missing); !os.IsNotExist(err) {
		t.Fatalf("missing credentials changed: %v", err)
	}
	if err := os.Chmod(creds, 0644); err != nil {
		t.Fatal(err)
	}
	var out, errout bytes.Buffer
	if runModelsWith(context.Background(), nil, []string{"load", "a", "--token-file", creds}, &out, &errout) == 0 {
		t.Fatal("unsafe mode accepted")
	}
	if err := os.Chmod(creds, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	out.Reset()
	errout.Reset()
	if runModelsWith(ctx, nil, []string{"load", "a", "--token-file", creds}, &out, &errout) == 0 || !strings.Contains(errout.String(), "CANCELED") {
		t.Fatalf("cancellation: %q", errout.String())
	}
}

func TestManageTLSEndpointPrefix(t *testing.T) {
	var calls atomic.Int32
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/voxkite/v1/models/a/load" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		w.WriteHeader(http.StatusAccepted)
		fmt.Fprint(w, `{"operation_id":"0123456789abcdef0123456789abcdef"}`)
	}))
	defer s.Close()
	args := []string{"load", "a", "--endpoint", s.URL + "/voxkite/", "--token-file", manageCredentials(t)}
	var out, errs bytes.Buffer
	if code := runModelsWith(context.Background(), s.Client(), args, &out, &errs); code != exitOK || calls.Load() != 1 {
		t.Fatalf("trusted TLS: code=%d calls=%d stderr=%q", code, calls.Load(), errs.String())
	}
	out.Reset()
	errs.Reset()
	if code := runModelsWith(context.Background(), nil, args, &out, &errs); code == exitOK || calls.Load() != 1 {
		t.Fatalf("untrusted TLS: code=%d calls=%d stderr=%q", code, calls.Load(), errs.String())
	}
}

func TestManageRealHandler(t *testing.T) {
	creds := manageCredentials(t)
	auth, err := loadServeAuth(creds)
	if err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"load", "unload"} {
		h := httpapi.ModelAdminHandler(httpapi.ModelAdminOptions{Auth: auth, Catalog: &model.Catalog{Entries: []model.Entry{{ID: "a"}}}, Load: func(context.Context, model.Entry) error { return nil }, Unload: func(context.Context, string) error { return nil }})
		s := httptest.NewServer(h)
		defer s.Close()
		var out, errs bytes.Buffer
		code := runModelsWith(context.Background(), nil, []string{action, "a", "--endpoint", s.URL, "--token-file", creds}, &out, &errs)
		if code != 0 || !strings.Contains(out.String(), "accepted operation_id=") {
			t.Fatalf("%s code=%d output=%q error=%q", action, code, out.String(), errs.String())
		}
	}
}

func TestManageTimeoutReadingBody(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(202)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer s.Close()
	var out, errs bytes.Buffer
	start := time.Now()
	code := runModelsWith(context.Background(), nil, []string{"load", "a", "--endpoint", s.URL, "--token-file", manageCredentials(t), "--timeout", "50ms"}, &out, &errs)
	if code == 0 || !strings.Contains(errs.String(), "DEADLINE_EXCEEDED") || time.Since(start) > time.Second {
		t.Fatalf("code=%d error=%q", code, errs.String())
	}
}
