package openai

import (
	"context"
	"net"
	"strings"
	"sync"
	"testing"

	"github.com/ipadroid/voxkite/pkg/rewrite"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// publicAddress is an address of the documentation range of the internet:
// it points outside the device and it is never the address of a local
// service.
var publicAddress = net.ParseIP("192.0.2.1")

// changingResolver resolves a name to another address on every call.
//
// It models a name whose answer changes between the check of the
// destination and the connection to it.
type changingResolver struct {
	mutex   sync.Mutex
	answers [][]net.IP
	count   int
}

func (r *changingResolver) LookupIPAddr(_ context.Context, _ string) ([]net.IPAddr, error) {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	if len(r.answers) == 0 {
		return nil, nil
	}
	index := r.count
	r.count++
	if index >= len(r.answers) {
		index = len(r.answers) - 1
	}
	records := make([]net.IPAddr, 0, len(r.answers[index]))
	for _, address := range r.answers[index] {
		records = append(records, net.IPAddr{IP: address})
	}
	return records, nil
}

// calls returns the number of resolutions of the name.
func (r *changingResolver) calls() int {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	return r.count
}

// TestThePublicAddressNeedsTheCloudAccess asserts that a destination
// outside the device needs the explicit cloud access: the authorizations
// of the local networks never cover it and no request leaves the process.
func TestThePublicAddressNeedsTheCloudAccess(t *testing.T) {
	resolver := &fakeResolver{addresses: []net.IP{publicAddress}}
	transport := &countingTransport{}
	r := newTestRewriter(t, Options{
		Endpoint:             "https://cleanup.example.com/v1",
		AllowNetwork:         true,
		AllowCloud:           false,
		AllowPrivateNetworks: true,
		AllowInsecureHTTP:    true,
		AllowedHosts:         []string{"cleanup.example.com"},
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
	if speech.Retryable(err) {
		t.Error("the refusal is retryable")
	}
	if calls := transport.calls.Load(); calls != 0 {
		t.Errorf("the transport saw %d requests, want 0", calls)
	}
}

// TestThePublicAddressPassesWithTheCloudAccess asserts that the explicit
// cloud access lets a destination outside the device carry a transcript.
//
// The error of the transport proves that the address passed the policy:
// the transport is only reached when the destination is allowed.
func TestThePublicAddressPassesWithTheCloudAccess(t *testing.T) {
	resolver := &fakeResolver{addresses: []net.IP{publicAddress}}
	transport := &countingTransport{}
	r := newTestRewriter(t, Options{
		Endpoint:             "https://cleanup.example.com/v1",
		AllowNetwork:         true,
		AllowCloud:           true,
		AllowPrivateNetworks: true,
		AllowInsecureHTTP:    true,
		AllowedHosts:         []string{"cleanup.example.com"},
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
	if !strings.Contains(err.Error(), "the transport must not be used") {
		t.Errorf("err = %v, want the error of the transport", err)
	}
	if calls := transport.calls.Load(); calls != 1 {
		t.Errorf("the transport saw %d requests, want 1", calls)
	}
}

// TestThePublicAddressWinsOverALocalAddress asserts that a name that
// resolves to a local and to a public address is a public destination:
// one address outside the device is enough.
func TestThePublicAddressWinsOverALocalAddress(t *testing.T) {
	resolver := &fakeResolver{addresses: []net.IP{net.ParseIP("127.0.0.1"), publicAddress}}
	transport := &countingTransport{}
	r := newTestRewriter(t, Options{
		Endpoint:             "https://cleanup.example.com/v1",
		AllowNetwork:         true,
		AllowCloud:           false,
		AllowPrivateNetworks: true,
		AllowInsecureHTTP:    true,
		AllowedHosts:         []string{"cleanup.example.com"},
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
}

// TestTheLocalAddressNeedsThePrivateNetworks asserts that a local
// destination is still governed by the private networks: the cloud access
// never opens it.
func TestTheLocalAddressNeedsThePrivateNetworks(t *testing.T) {
	cases := []struct {
		name      string
		endpoint  string
		addresses []net.IP
		hosts     []string
	}{
		{
			name:     "a loopback address",
			endpoint: "https://127.0.0.1/v1",
			hosts:    []string{"127.0.0.1"},
		},
		{
			name:      "a private address",
			endpoint:  "https://cleanup.example.com/v1",
			addresses: []net.IP{net.ParseIP("10.1.2.3")},
			hosts:     []string{"cleanup.example.com"},
		},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			resolver := &fakeResolver{addresses: tc.addresses}
			transport := &countingTransport{}
			r := newTestRewriter(t, Options{
				Endpoint:             tc.endpoint,
				AllowNetwork:         true,
				AllowCloud:           true,
				AllowPrivateNetworks: false,
				AllowInsecureHTTP:    true,
				AllowedHosts:         tc.hosts,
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

// TestTheDialerRefusesAPublicAddress asserts that the dialer checks the
// address of the endpoint again: a name that changes its answer between
// the check of the destination and the connection to it cannot reach a
// destination outside the device.
//
// The transport of the provider is the guarded one, so the dialer of the
// provider really runs.
func TestTheDialerRefusesAPublicAddress(t *testing.T) {
	resolver := &changingResolver{answers: [][]net.IP{
		{net.ParseIP("127.0.0.1")},
		{publicAddress},
	}}
	r := newTestRewriter(t, Options{
		Endpoint:             "https://cleanup.example.com/v1",
		AllowNetwork:         true,
		AllowCloud:           false,
		AllowPrivateNetworks: true,
		AllowedHosts:         []string{"cleanup.example.com"},
		Resolver:             resolver,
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
	if resolver.calls() < 2 {
		t.Errorf("the name was resolved %d times, want at least 2", resolver.calls())
	}
}
