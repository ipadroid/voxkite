package openai

import (
	"context"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// Scope names the kind of destination an endpoint points to.
//
// The scope decides which authorization a destination needs: the local
// networks need the private networks, the destinations outside the device
// need the cloud access.
type Scope int

const (
	// ScopeLocal is a destination of the device itself or of the local
	// network: a loopback, a private, a link-local, a multicast or an
	// unspecified address.
	ScopeLocal Scope = iota
	// ScopePublic is a routable destination: the transcript leaves the
	// device when the request reaches it.
	ScopePublic
	// ScopeUnknown is a destination whose kind is not known: the host of
	// the endpoint is a name that does not resolve.
	ScopeUnknown
)

// scopeOf classifies an address.
//
// The classification is the one of the address policy of the provider: the
// addresses of the local networks are local, every other address points
// outside the device.
func scopeOf(address net.IP) Scope {
	if address == nil {
		return ScopeUnknown
	}
	ip := address
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	if ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsLoopback() || ip.IsPrivate() {
		return ScopeLocal
	}
	return ScopePublic
}

// EndpointScope reports where the endpoint of the options points to.
//
// The host of the endpoint is resolved when it is a name: every address
// the name resolves to decides the scope, so a name that resolves to an
// address outside the device is a public destination. A name that does
// not resolve is reported as ScopeUnknown with an error.
//
// The function sends no request.
func EndpointScope(ctx context.Context, endpoint string, resolver IPResolver) (Scope, error) {
	raw := strings.TrimSpace(endpoint)
	if raw == "" {
		return ScopeUnknown, speech.NewError(speech.CodeInvalidArgument,
			"the endpoint of the cleanup service must not be empty")
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return ScopeUnknown, speech.WrapError(speech.CodeInvalidArgument, err,
			"the endpoint of the cleanup service is not a valid url")
	}
	host := parsed.Hostname()
	if host == "" {
		return ScopeUnknown, speech.NewError(speech.CodeInvalidArgument,
			"the endpoint of the cleanup service must name a host")
	}
	if ip := net.ParseIP(host); ip != nil {
		return scopeOf(ip), nil
	}
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	records, err := resolver.LookupIPAddr(ctx, host)
	if err != nil {
		return ScopeUnknown, speech.WrapError(speech.CodeUnavailable, err,
			"the host of the cleanup service cannot be resolved")
	}
	if len(records) == 0 {
		return ScopeUnknown, speech.NewError(speech.CodeUnavailable,
			"the host of the cleanup service resolves to no address")
	}
	scope := ScopeLocal
	for _, record := range records {
		if scopeOf(record.IP) == ScopePublic {
			// One address outside the device is enough: the
			// transcript could reach it.
			scope = ScopePublic
		}
	}
	return scope, nil
}

// The defaults of the destination policy.
const (
	// DefaultPort is the port an endpoint without a port uses.
	DefaultPort = 443
	// DialTimeout bounds the connection to the endpoint.
	DialTimeout = 10 * time.Second
)

// destination is the checked destination of a request.
type destination struct {
	// url is the url of the chat completion request.
	url string
	// scheme is the scheme of the endpoint.
	scheme string
	// host is the host of the endpoint.
	host string
	// port is the port of the endpoint.
	port int
}

// target returns the checked destination of a request.
//
// The function checks the destination before any name is resolved: the
// scheme, the host and the port must pass the policy of the provider.
// The path of the endpoint is the prefix of the api, so the url of the
// request is the endpoint plus "/chat/completions".
func (r *Rewriter) target() (destination, error) {
	raw := strings.TrimSpace(r.opts.Endpoint)
	if raw == "" {
		return destination{}, speech.NewError(speech.CodeInvalidArgument,
			"the endpoint of the cleanup service must not be empty")
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return destination{}, speech.WrapError(speech.CodeInvalidArgument, err,
			"the endpoint of the cleanup service is not a valid url")
	}
	if parsed.User != nil {
		return destination{}, speech.NewError(speech.CodeInvalidArgument,
			"the endpoint of the cleanup service must not carry credentials")
	}
	switch parsed.Scheme {
	case "https":
	case "http":
		if !r.opts.AllowInsecureHTTP {
			return destination{}, speech.NewError(speech.CodeForbidden,
				"the endpoint of the cleanup service uses http, only https is allowed")
		}
	default:
		return destination{}, speech.NewError(speech.CodeInvalidArgument,
			"the scheme %q of the endpoint of the cleanup service is not supported", parsed.Scheme)
	}
	host := parsed.Hostname()
	if host == "" {
		return destination{}, speech.NewError(speech.CodeInvalidArgument,
			"the endpoint of the cleanup service must name a host")
	}
	if err := r.checkHost(host); err != nil {
		return destination{}, err
	}
	port, err := r.checkPort(parsed)
	if err != nil {
		return destination{}, err
	}
	base := strings.TrimRight(parsed.String(), "/")
	if !strings.HasSuffix(base, "/chat/completions") {
		base += "/chat/completions"
	}
	return destination{url: base, scheme: parsed.Scheme, host: host, port: port}, nil
}

// checkHost refuses a host that the allowlist does not name.
//
// An empty allowlist allows every host: the address policy of the
// provider decides then.
func (r *Rewriter) checkHost(host string) error {
	if len(r.opts.AllowedHosts) == 0 {
		return nil
	}
	name := strings.ToLower(strings.TrimSpace(host))
	for _, allowed := range r.opts.AllowedHosts {
		if strings.ToLower(hostNameOf(strings.TrimSpace(allowed))) == name {
			return nil
		}
	}
	return speech.NewError(speech.CodeForbidden,
		"the host %q of the cleanup service is not in the list of the allowed hosts", host)
}

// hostNameOf returns the host of an entry of the allowlist.
//
// An entry may name a host alone, a host with a port, an IPv6 address in
// brackets or an IPv6 address in brackets with a port. The port is not
// part of the comparison: the port of the endpoint is checked on its own.
//
// The brackets of an IPv6 address are not part of the host either: the
// endpoint carries them in its url, but the comparison is between the two
// bare addresses.
func hostNameOf(entry string) string {
	name := strings.TrimSpace(entry)
	if name == "" {
		return ""
	}
	if strings.HasPrefix(name, "[") {
		if end := strings.Index(name, "]"); end > 0 {
			return name[1:end]
		}
		return name
	}
	if strings.Count(name, ":") > 1 {
		// A bare IPv6 address holds several colons and no port.
		return name
	}
	if index := strings.LastIndex(name, ":"); index >= 0 {
		return name[:index]
	}
	return name
}

// checkPort refuses a port that the configuration does not allow.
//
// The port 443 is the only port that needs no explicit configuration.
// Every other port must be named in AllowedPorts.
func (r *Rewriter) checkPort(parsed *url.URL) (int, error) {
	port := DefaultPort
	if raw := parsed.Port(); raw != "" {
		parsedPort, err := strconv.Atoi(raw)
		if err != nil {
			return 0, speech.WrapError(speech.CodeInvalidArgument, err,
				"the port of the endpoint of the cleanup service is not a number")
		}
		port = parsedPort
	}
	if len(r.opts.AllowedPorts) == 0 {
		if port == DefaultPort {
			return port, nil
		}
		return 0, speech.NewError(speech.CodeForbidden,
			"the port %d of the endpoint of the cleanup service is not allowed", port)
	}
	for _, allowed := range r.opts.AllowedPorts {
		if allowed == port {
			return port, nil
		}
	}
	return 0, speech.NewError(speech.CodeForbidden,
		"the port %d of the endpoint of the cleanup service is not allowed", port)
}

// checkDestination resolves the host of the endpoint and refuses every
// address that the policy of the provider does not allow.
//
// The check happens before the request is built: a name that resolves to
// a private address never carries a transcript. The same check runs again
// inside the dialer, so a name that changes its answer between the check
// and the connection cannot reach the local network either.
func (r *Rewriter) checkDestination(ctx context.Context, dest destination) error {
	addresses, err := r.resolve(ctx, dest.host)
	if err != nil {
		return err
	}
	if dest.scheme == "http" {
		for _, address := range addresses {
			if !address.IsLoopback() {
				return speech.NewError(speech.CodeForbidden,
					"the endpoint of the cleanup service uses http, only a loopback address is allowed")
			}
		}
	}
	return nil
}

// resolve returns the addresses of a host and refuses the addresses that
// the policy of the provider does not allow.
//
// The check happens before the connection: a name that resolves to a
// private address is refused, so a request never reaches an address of
// the local network.
func (r *Rewriter) resolve(ctx context.Context, host string) ([]net.IP, error) {
	addresses, err := r.lookup(ctx, host)
	if err != nil {
		return nil, speech.WrapError(speech.CodeUnavailable, err,
			"the host of the cleanup service cannot be resolved")
	}
	if len(addresses) == 0 {
		return nil, speech.NewError(speech.CodeUnavailable,
			"the host of the cleanup service resolves to no address")
	}
	for _, address := range addresses {
		if !r.addressAllowed(address) {
			return nil, speech.NewError(speech.CodeForbidden,
				"the host of the cleanup service resolves to an address that is not allowed")
		}
	}
	return addresses, nil
}

// lookup returns the addresses of a host.
func (r *Rewriter) lookup(ctx context.Context, host string) ([]net.IP, error) {
	if ip := net.ParseIP(host); ip != nil {
		return []net.IP{ip}, nil
	}
	records, err := r.resolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	addresses := make([]net.IP, 0, len(records))
	for _, record := range records {
		addresses = append(addresses, record.IP)
	}
	return addresses, nil
}

// addressAllowed reports whether an address of the endpoint is allowed.
//
// The local network is refused: a loopback, a private, a link-local, a
// multicast and an unspecified address never carry a transcript. Only
// AllowPrivateNetworks lifts the rule, and it exists for a local service
// and for the tests.
//
// A routable address points outside the device: only the explicit cloud
// access (AllowCloud) lets it carry a transcript. The authorization of
// the local networks never covers it, so a local service can never reach
// the internet.
func (r *Rewriter) addressAllowed(address net.IP) bool {
	switch scopeOf(address) {
	case ScopeLocal:
		return r.opts.AllowPrivateNetworks
	case ScopePublic:
		// A destination outside the device needs the explicit
		// cloud access: the authorization of the local networks
		// never covers it.
		return r.opts.AllowCloud
	default:
		return false
	}
}

// dialContext opens the connection to the endpoint.
//
// The name is resolved inside the dialer and every address is checked
// before the connection is opened, so a name that changes its answer
// between the check and the connection cannot reach the local network.
// The connection goes to an address that was checked.
func (r *Rewriter) dialContext(ctx context.Context, network string, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, speech.WrapError(speech.CodeInvalidArgument, err,
			"the address of the cleanup service is not valid")
	}
	addresses, err := r.resolve(ctx, host)
	if err != nil {
		return nil, err
	}
	dialer := &net.Dialer{Timeout: DialTimeout}
	var lastErr error
	for _, ip := range addresses {
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = speech.NewError(speech.CodeUnavailable,
			"the cleanup service cannot be reached")
	}
	return nil, speech.WrapError(speech.CodeUnavailable, lastErr,
		"the cleanup service cannot be reached")
}
