package services

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Build-time inputs only, never renderer arguments or runtime environment
// variables. The release page is fixed by the build, not by the announcement.
var (
	appVersion, appBuild, appChannel, appCommit            string
	appAnnouncementURL, appAnnouncementKey, appReleasePage string
)

type appUpdateConfig struct {
	version, build, channel, commit, arch, osVersion string
	dir, url, key, page                              string
	transport                                        http.RoundTripper
	open                                             func(string) error
	now                                              func() time.Time
	idle                                             func() bool
	changed                                          func(AppUpdateStatus)
}

type appAnnouncement struct {
	Schema   int       `json:"schema_version"`
	Product  string    `json:"product"`
	Bundle   string    `json:"bundle_id"`
	OS       string    `json:"os"`
	Arch     string    `json:"arch"`
	Channel  string    `json:"channel"`
	Sequence uint64    `json:"sequence"`
	Version  string    `json:"version"`
	Build    int       `json:"build"`
	MinOS    string    `json:"min_os"`
	Issued   time.Time `json:"issued_at"`
	Expires  time.Time `json:"expires_at"`
	Bytes    int64     `json:"download_bytes"`
	Notes    string    `json:"notes"`
}

// Each product/channel/architecture has its own small signed document.
// It grants no download or install authority and contains no URLs.
type appSignedNotice struct {
	Raw       []byte `json:"raw"`
	Signature []byte `json:"signature"`
}

const appNoticeLimit = 64 << 10

// Marketing versions are numeric X.Y.Z; macOS product versions may omit Z.
func desktopVersion(s string, mac bool) ([]int, bool) {
	parts := strings.Split(s, ".")
	if len(parts) != 3 && !(mac && len(parts) == 2) {
		return nil, false
	}
	numbers := make([]int, 3)
	for i, v := range parts {
		n, err := strconv.ParseUint(v, 10, 31)
		if err != nil || strconv.FormatUint(n, 10) != v {
			return nil, false
		}
		numbers[i] = int(n)
	}
	return numbers, true
}

func compareDesktopVersion(a, b string) int {
	left, _ := desktopVersion(a, true)
	right, _ := desktopVersion(b, true)
	return slices.Compare(left, right)
}

func appFeedAddress(raw string) bool {
	if !validCatalogURL(raw) {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && net.ParseIP(strings.TrimSuffix(u.Hostname(), ".")) == nil &&
		(u.Port() == "" || u.Port() == "443") && u.RawPath == "" && !strings.Contains(u.Path, "..")
}

func (c appUpdateConfig) valid() bool {
	key, err := hex.DecodeString(c.key)
	if err != nil || len(key) != ed25519.PublicKeySize || strings.EqualFold(c.key, catalogPublisherKey) ||
		bytes.Equal(key, make([]byte, ed25519.PublicKeySize)) || !appFeedAddress(c.url) ||
		!strings.HasSuffix(c.url, ".json") || !appFeedAddress(c.page) || c.page == c.url {
		return false
	}
	for _, suffix := range []string{".zip", ".tar", ".gz", ".xz", ".dmg", ".pkg", ".app", ".json", ".bin"} {
		if strings.HasSuffix(strings.ToLower(c.page), suffix) {
			return false
		}
	}
	_, versionOK := desktopVersion(c.version, false)
	_, osOK := desktopVersion(c.osVersion, true)
	build, err := strconv.Atoi(c.build)
	return versionOK && osOK && err == nil && build >= 1 && build <= 9999 && strconv.Itoa(build) == c.build &&
		(c.channel == "stable" || c.channel == "preview") && (c.arch == "amd64" || c.arch == "arm64")
}

func (c appUpdateConfig) fetch(ctx context.Context) (appSignedNotice, string) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	client := &http.Client{Transport: c.transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	// Share the bounded public-HTTPS transport helpers, not catalog URLs, keys,
	// refresh preferences, storage or parsing.
	raw, err := fetchCatalogFile(ctx, client, c.url, appNoticeLimit)
	var sig []byte
	if err == nil {
		sig, err = fetchCatalogFile(ctx, client, c.url+".sig", 512)
	}
	if errors.Is(err, errCatalogInvalid) {
		return appSignedNotice{}, "invalid"
	}
	if err != nil {
		return appSignedNotice{}, "offline"
	}
	return appSignedNotice{Raw: raw, Signature: sig}, ""
}

// Signed input must be a single flat object with unambiguous lowercase keys.
// Do not accept the decoder's default case-folding or duplicate-key overwrite.
func unambiguousNotice(data []byte) bool {
	if !utf8.Valid(data) || !json.Valid(data) {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(data))
	if token, err := d.Token(); err != nil || token != json.Delim('{') {
		return false
	}
	seen := map[string]bool{}
	for d.More() {
		token, err := d.Token()
		field, ok := token.(string)
		if err != nil || !ok || strings.ToLower(field) != field || seen[field] {
			return false
		}
		seen[field] = true
		value, err := d.Token()
		if err != nil || value == nil {
			return false
		}
		if _, nested := value.(json.Delim); nested {
			return false
		}
	}
	return true
}

func (c appUpdateConfig) decode(pair appSignedNotice) (appAnnouncement, string) {
	var a appAnnouncement
	key, err := hex.DecodeString(c.key)
	if err != nil || len(key) != ed25519.PublicKeySize || len(pair.Raw) > appNoticeLimit || len(pair.Signature) > 512 {
		return a, "invalid"
	}
	sig, err := hex.DecodeString(strings.TrimSpace(string(pair.Signature)))
	if err != nil || !ed25519.Verify(ed25519.PublicKey(key), pair.Raw, sig) || !unambiguousNotice(pair.Raw) {
		return a, "invalid"
	}
	decoder := json.NewDecoder(bytes.NewReader(pair.Raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&a) != nil || a.Schema != 1 || a.Sequence == 0 || a.Build < 1 || a.Build > 9999 ||
		a.Bytes <= 0 || a.Bytes > 10<<30 || len(a.Notes) > 4096 || a.Issued.IsZero() || !a.Expires.After(a.Issued) ||
		a.Expires.Sub(a.Issued) > 30*24*time.Hour {
		return a, "invalid"
	}
	if _, ok := desktopVersion(a.Version, false); !ok {
		return a, "invalid"
	}
	if _, ok := desktopVersion(a.MinOS, true); !ok {
		return a, "invalid"
	}
	if a.Product != "voxkite" || a.Bundle != "com.voxkite.desktop" || a.OS != "darwin" || a.Arch != c.arch || a.Channel != c.channel {
		return a, "incompatible"
	}
	return a, ""
}

func (c appUpdateConfig) classify(a appAnnouncement) string {
	now := c.now()
	if now.Before(a.Issued) || !now.Before(a.Expires) {
		return "expired"
	}
	build, _ := strconv.Atoi(c.build)
	version := compareDesktopVersion(a.Version, c.version)
	switch {
	case version < 0 || a.Build < build || version > 0 && a.Build == build:
		return "rollback"
	case compareDesktopVersion(c.osVersion, a.MinOS) < 0:
		return "incompatible"
	case version == 0 && a.Build == build:
		return "current"
	default:
		return "available"
	}
}

func appNoticeAdvances(old, next appAnnouncement, previous, incoming appSignedNotice) bool {
	if next.Sequence == old.Sequence {
		return bytes.Equal(previous.Raw, incoming.Raw)
	}
	if next.Sequence < old.Sequence || next.Build < old.Build || compareDesktopVersion(next.Version, old.Version) < 0 {
		return false
	}
	if next.Build == old.Build {
		return next.Version == old.Version && next.Bytes == old.Bytes && next.MinOS == old.MinOS
	}
	return true
}
