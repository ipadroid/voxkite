package openai

import (
	"context"
	"net"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/pkg/rewrite"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// TestTheAllowlistAcceptsAHostWithAPort asserts that an entry of the
// allowlist may name a host with a port: the port of the endpoint is
// checked on its own.
//
// The error of the transport proves that the host and the port passed the
// policy: the transport is only reached when the destination is allowed.
func TestTheAllowlistAcceptsAHostWithAPort(t *testing.T) {
	resolver := &fakeResolver{addresses: []net.IP{net.ParseIP("93.184.216.34")}}
	transport := &countingTransport{}
	r := newTestRewriter(t, Options{
		Endpoint:     "https://cleanup.example.com/v1",
		AllowNetwork: true,
		AllowCloud:   true,
		AllowedHosts: []string{"cleanup.example.com:443"},
		Resolver:     resolver,
		Transport:    transport,
	})
	_, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{
		Text: "今天 天气 很 好",
		Mode: speech.ModeSmart,
	})
	if err == nil {
		t.Fatal("Rewrite succeeded, want an error")
	}
	if !strings.Contains(err.Error(), "the transport must not be used") {
		t.Errorf("err = %v, want the error of the transport", err)
	}
	if calls := transport.calls.Load(); calls != 1 {
		t.Errorf("the transport saw %d requests, want 1", calls)
	}
}

// TestTheAllowlistMatchesTheFormsOfAnEntry asserts that an entry of the
// allowlist may name a host, a host with a port, an IPv6 address in
// brackets or an IPv6 address in brackets with a port.
//
// The two sides of the comparison are the bare hosts: the brackets of an
// IPv6 address and the port of an entry are not part of the host.
func TestTheAllowlistMatchesTheFormsOfAnEntry(t *testing.T) {
	cases := []struct {
		name     string
		entry    string
		endpoint string
		ports    []int
	}{
		{"host", "cleanup.example.com", "https://cleanup.example.com/v1", nil},
		{"host with a port", "cleanup.example.com:18080", "https://cleanup.example.com/v1", nil},
		{"ipv6 in brackets", "[::1]", "https://[::1]/v1", nil},
		{"ipv6 in brackets with a port", "[::1]:18080", "https://[::1]:18080/v1", []int{18080}},
		{"ipv4 with a port", "127.0.0.1:18080", "http://127.0.0.1:18080/v1", []int{18080}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			transport := &countingTransport{}
			resolver := &fakeResolver{addresses: []net.IP{net.ParseIP("93.184.216.34")}}
			r := newTestRewriter(t, Options{
				Endpoint:             tc.endpoint,
				AllowNetwork:         true,
				AllowCloud:           true,
				AllowPrivateNetworks: true,
				AllowInsecureHTTP:    true,
				AllowedHosts:         []string{tc.entry},
				AllowedPorts:         tc.ports,
				Resolver:             resolver,
				Transport:            transport,
			})
			_, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{
				Text: "今天 天气 很 好",
				Mode: speech.ModeSmart,
			})
			if err == nil {
				t.Fatal("Rewrite succeeded, want an error")
			}
			// The error of the transport proves that the host and the
			// port passed the policy: the transport is only reached
			// when the destination is allowed.
			if !strings.Contains(err.Error(), "the transport must not be used") {
				t.Errorf("err = %v, want the error of the transport", err)
			}
			if calls := transport.calls.Load(); calls != 1 {
				t.Errorf("the transport saw %d requests, want 1", calls)
			}
		})
	}
}

// TestTheAllowlistRefusesAnotherHost asserts that the allowlist matches a
// host and not another one: the names are compared in full.
func TestTheAllowlistRefusesAnotherHost(t *testing.T) {
	cases := []struct {
		name     string
		entry    string
		endpoint string
	}{
		{"another name", "example.com", "https://evil.com/v1"},
		{"another ipv6 address", "[::1]", "https://[::2]/v1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			transport := &countingTransport{}
			resolver := &fakeResolver{addresses: []net.IP{net.ParseIP("93.184.216.34")}}
			r := newTestRewriter(t, Options{
				Endpoint:             tc.endpoint,
				AllowNetwork:         true,
				AllowCloud:           true,
				AllowPrivateNetworks: true,
				AllowInsecureHTTP:    true,
				AllowedHosts:         []string{tc.entry},
				Resolver:             resolver,
				Transport:            transport,
			})
			_, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{
				Text: "今天 天气 很 好",
				Mode: speech.ModeSmart,
			})
			if err == nil {
				t.Fatal("Rewrite succeeded, want an error")
			}
			if code := speech.CodeOf(err); code != speech.CodeForbidden {
				t.Errorf("code = %v, want FORBIDDEN", code)
			}
			if calls := transport.calls.Load(); calls != 0 {
				t.Errorf("the transport saw %d requests, want 0", calls)
			}
		})
	}
}
