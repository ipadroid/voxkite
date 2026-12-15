package services

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type announcementFixture struct {
	mu       sync.Mutex
	config   appUpdateConfig
	signer   ed25519.PrivateKey
	raw, sig []byte
	now      time.Time
	hits     int
	opened   string
	idle     bool
	response int
}

func newAnnouncementFixture(t *testing.T) *announcementFixture {
	t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	f := &announcementFixture{now: time.Date(2026, 12, 15, 8, 0, 0, 0, time.UTC), idle: true, signer: private}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.hits++
		if r.Method != "GET" || r.Host != "example.com" || r.URL.RawQuery != "" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("unexpected request")
		}
		if f.response != 0 {
			w.Header().Set("Location", "https://example.com/redirect")
			w.WriteHeader(f.response)
			return
		}
		switch r.URL.Path {
		case "/preview/amd64.json":
			_, _ = w.Write(f.raw)
		case "/preview/amd64.json.sig":
			_, _ = w.Write(f.sig)
		default:
			t.Errorf("unexpected path: %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	tr := srv.Client().Transport.(*http.Transport).Clone()
	tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", srv.Listener.Addr().String())
	}
	t.Cleanup(tr.CloseIdleConnections)
	f.config = appUpdateConfig{
		version: "2.0.0", build: "2001", channel: "preview", commit: "db2292cd3f4e", arch: "amd64", osVersion: "14.6.1",
		dir: t.TempDir(), url: "https://example.com/preview/amd64.json", key: hex.EncodeToString(public), page: "https://example.com/releases",
		transport: tr, now: func() time.Time { return f.now }, idle: func() bool { return f.idle },
		open: func(url string) error { f.opened = url; return nil },
	}
	f.publish(t, f.notice())
	return f
}

func (f *announcementFixture) notice() appAnnouncement {
	return appAnnouncement{Schema: 1, Product: "voxkite", Bundle: "com.voxkite.desktop", OS: "darwin", Arch: "amd64", Channel: "preview",
		Version: "2.1.0", Build: 2002, Sequence: 1, MinOS: "12.0", Bytes: 31872123, Notes: "改进听写。",
		Issued: f.now.Add(-time.Hour), Expires: f.now.Add(5 * 24 * time.Hour)}
}
func (f *announcementFixture) publish(t *testing.T, a appAnnouncement) {
	t.Helper()
	b, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.raw = b
	f.sig = []byte(hex.EncodeToString(ed25519.Sign(f.signer, b)) + "\n")
	f.response = 0
}
func (f *announcementFixture) requests() int { f.mu.Lock(); defer f.mu.Unlock(); return f.hits }

func TestAppUpdateUnconfiguredIsNotCurrent(t *testing.T) {
	f := newAnnouncementFixture(t)
	for _, change := range []func(*appUpdateConfig){
		func(c *appUpdateConfig) { c.url = ""; c.key = ""; c.page = "" },
		func(c *appUpdateConfig) { c.key = catalogPublisherKey },
		func(c *appUpdateConfig) { c.url = defaultCatalogURL },
		func(c *appUpdateConfig) { c.page = "http://example.com/releases" },
		func(c *appUpdateConfig) { c.page = "https://example.com/download.dmg" },
		func(c *appUpdateConfig) { c.url = "https://example.com/feed.json?token=x" },
		func(c *appUpdateConfig) { c.build = "0" },
		func(c *appUpdateConfig) { c.build = "10000" },
		func(c *appUpdateConfig) { c.version = "2.01.0" },
		func(c *appUpdateConfig) { c.channel = "test" },
	} {
		c := f.config
		change(&c)
		s := newAppUpdateService(c)
		if got := s.CheckForUpdates(t.Context()); got.State != "unconfigured" || got.Configured || got.Automatic || got.CanOpen {
			t.Fatalf("unconfigured: %+v", got)
		}
		if _, err := s.SetAutomaticChecks(true); err == nil {
			t.Fatal("allowed unavailable service")
		}
		if err := s.OpenReleasePage(); err == nil {
			t.Fatal("opened an unconfigured source")
		}
	}
	if f.requests() != 0 || f.opened != "" {
		t.Fatal("unconfigured made network call")
	}
}

func TestAppUpdateManualAndOfficialPage(t *testing.T) {
	f := newAnnouncementFixture(t)
	s := newAppUpdateService(f.config)
	got := s.GetUpdateStatus()
	if got.Version != "2.0.0" || got.Build != "2001" || got.Commit != "db2292cd3f4e" || got.State != "idle" || got.Automatic || !got.Configured {
		t.Fatalf("initial: %+v", got)
	}
	if err := s.OpenReleasePage(); err == nil {
		t.Fatal("opened outside a verified release")
	}
	s.check(t.Context(), true)
	if f.requests() != 0 {
		t.Fatal("background network before opt-in")
	}
	got = s.CheckForUpdates(t.Context())
	if got.State != "available" || !got.Notify || !got.CanOpen || got.Release == nil || got.Release.Version != "2.1.0" || got.Release.Bytes != 31872123 || got.CheckedAt == "" {
		t.Fatalf("available: %+v", got)
	}
	if f.requests() != 2 || f.opened != "" {
		t.Fatal("checking opened browser or fetched installer")
	}
	if err := s.OpenReleasePage(); err != nil || f.opened != f.config.page || f.requests() != 2 {
		t.Fatalf("official page: %v", err)
	}
	if state, err := s.RemindLater(); err != nil || state.Notify || !state.CanOpen {
		t.Fatalf("snooze %+v %v", state, err)
	}
	reopened := newAppUpdateService(f.config)
	if state := reopened.GetUpdateStatus(); state.State != "available" || state.Notify || f.requests() != 2 {
		t.Fatalf("offline cache: %+v", state)
	}
	f.now = f.now.Add(25 * time.Hour)
	if !reopened.GetUpdateStatus().Notify {
		t.Fatal("snooze did not expire")
	}
	f.now = f.now.Add(6 * 24 * time.Hour)
	if state := reopened.GetUpdateStatus(); state.State != "expired" || state.Notify || state.CanOpen || reopened.OpenReleasePage() == nil {
		t.Fatalf("expired: %+v", state)
	}
}

func TestAppUpdateOptInDailyEvenAfterFailure(t *testing.T) {
	f := newAnnouncementFixture(t)
	s := newAppUpdateService(f.config)
	s2 := newAppUpdateService(f.config)
	if state, err := s.SetAutomaticChecks(true); err != nil || !state.Automatic || f.requests() != 0 {
		t.Fatalf("opt in %+v %v", state, err)
	}
	f.idle = false
	s.check(t.Context(), true)
	if f.requests() != 0 {
		t.Fatal("checked while busy")
	}
	f.idle = true
	f.mu.Lock()
	f.response = http.StatusFound
	f.mu.Unlock()
	if got := s.check(t.Context(), true); got.State != "offline" || f.requests() != 1 {
		t.Fatalf("redirect followed: %+v", got)
	}
	f.now = f.now.Add(24*time.Hour - time.Second)
	newAppUpdateService(f.config).check(t.Context(), true)
	if f.requests() != 1 {
		t.Fatal("repeated during cooldown")
	}
	f.now = f.now.Add(time.Second)
	f.publish(t, f.notice())
	s = newAppUpdateService(f.config)
	s.check(t.Context(), true)
	s2.check(t.Context(), true)
	if f.requests() != 3 {
		t.Fatal("daily check was repeated or missing")
	}
	if got := s.CheckForUpdates(t.Context()); got.State != "available" || f.requests() != 5 {
		t.Fatalf("manual cooldown: %+v", got)
	}
	if _, err := s.SetAutomaticChecks(false); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(48 * time.Hour)
	s.check(t.Context(), true)
	newAppUpdateService(f.config).check(t.Context(), true)
	if f.requests() != 5 {
		t.Fatal("checked after opt out")
	}
}

func TestAppUpdateReleaseRules(t *testing.T) {
	cases := []struct {
		name, status string
		change       func(*appAnnouncement)
	}{
		{"current", "current", func(a *appAnnouncement) { a.Version = "2.0.0"; a.Build = 2001 }},
		{"newer build", "available", func(a *appAnnouncement) { a.Version = "2.0.0" }},
		{"old build", "rollback", func(a *appAnnouncement) { a.Build = 1999 }},
		{"old version", "rollback", func(a *appAnnouncement) { a.Version = "1.9.9" }},
		{"architecture", "incompatible", func(a *appAnnouncement) { a.Arch = "arm64" }},
		{"version gate", "incompatible", func(a *appAnnouncement) { a.MinOS = "15.0" }},
		{"wrong channel", "incompatible", func(a *appAnnouncement) { a.Channel = "stable" }},
		{"wrong bundle", "incompatible", func(a *appAnnouncement) { a.Bundle = "com.example.other" }},
		{"wrong product", "incompatible", func(a *appAnnouncement) { a.Product = "other" }},
		{"wrong os", "incompatible", func(a *appAnnouncement) { a.OS = "linux" }},
		{"expired", "expired", func(a *appAnnouncement) { a.Expires = a.Issued.Add(time.Minute) }},
		{"future", "expired", func(a *appAnnouncement) { a.Issued = a.Issued.Add(3 * time.Hour) }},
		{"invalid release", "invalid", func(a *appAnnouncement) { a.Version = "2.1.0-beta" }},
		{"invalid size", "invalid", func(a *appAnnouncement) { a.Bytes = -1 }},
		{"sequence missing", "invalid", func(a *appAnnouncement) { a.Sequence = 0 }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newAnnouncementFixture(t)
			a := f.notice()
			tc.change(&a)
			f.publish(t, a)
			s := newAppUpdateService(f.config)
			state := s.CheckForUpdates(t.Context())
			if state.State != tc.status || state.CanOpen != (tc.status == "available") {
				t.Fatalf("%s: %+v", tc.name, state)
			}
			if !state.CanOpen && s.OpenReleasePage() == nil {
				t.Fatal("browser opened when unavailable")
			}
		})
	}
}

func TestAppUpdateSignedStateAndRollback(t *testing.T) {
	f := newAnnouncementFixture(t)
	check := func(want string) {
		t.Helper()
		s := newAppUpdateService(f.config)
		state := s.CheckForUpdates(t.Context())
		if state.State != want {
			t.Fatalf("want %s, got %+v", want, state)
		}
	}
	original := f.notice()
	original.Sequence = 9
	original.Version = "2.3.0"
	original.Build = 3000
	f.publish(t, original)
	check("available")
	f.mu.Lock()
	f.sig = []byte("invalid")
	f.mu.Unlock()
	check("invalid")
	f.publish(t, original)
	f.mu.Lock()
	f.raw = append(f.raw, ' ')
	f.mu.Unlock()
	check("invalid")
	f.mu.Lock()
	f.raw = []byte(strings.Repeat("x", 65537))
	f.mu.Unlock()
	check("invalid")
	lesser := original
	lesser.Sequence = 8
	f.publish(t, lesser)
	check("rollback")
	changed := original
	changed.Notes = "other"
	f.publish(t, changed)
	check("rollback")
	lesser.Sequence = 10
	lesser.Build = 2999
	f.publish(t, lesser)
	check("rollback")
	f.publish(t, original)
	check("available")
	f.now = f.now.Add(7 * 24 * time.Hour)
	refreshed := f.notice()
	refreshed.Sequence = 11
	f.publish(t, refreshed)
	check("rollback")
	refreshed.Build = 3001
	refreshed.Version = "2.3.1"
	f.publish(t, refreshed)
	check("available")
	if err := os.WriteFile(filepath.Join(f.config.dir, "state.json"), []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	previous := f.requests()
	check("storage")
	if f.requests() != previous {
		t.Fatal("corrupt state reset rollback floor")
	}
}
