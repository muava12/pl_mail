// Package push delivers a JMAP StateChange to an endpoint the client owns:
// UnifiedPush on Android, or any distributor that answers a plain HTTPS POST
// (#217, on the contract #120 settled).
//
// The shape is deliberately the smallest one that works, and it is what makes
// "no Google credential anywhere" true:
//
//   - the endpoint is an https URL. A POST to a private address from inside this
//     box is the SSRF the guard in this package exists to stop, so loopback,
//     link-local, the private ranges and a non-standard port are refused when the
//     subscription is registered, and again when the request is built;
//   - the body is the StateChange object for the account, and nothing else. JMAP
//     never pushes mail, only the news that a state token moved, so the app
//     fetches with Email/changes and this server is not a mail-content path;
//   - the credential is the distributor's own bearer token, supplied by the client
//     and sealed at rest. The URL is its own secret as well where the distributor
//     works that way (an ntfy topic name), which is why neither is echoed back by
//     PushSubscription/get.
//
// What this package does not do is the RFC 8620 §7.2.2 verification handshake.
// The reference sends a PushVerification and waits for the code, because a
// registered URL is otherwise a way to aim this server's POSTs at a third party;
// here the bearer token is required for the same reason, and it is the token that
// the distributor verifies on every delivery. The handshake stays with the client
// work in #27, which is what would let a token-less topic be registered safely.
package push

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

// ErrRefused is what every endpoint refusal wraps: a caller that only needs to
// know whether the URL is usable tests this.
var ErrRefused = errors.New("push endpoint refused")

// Refusal is one endpoint this server will not POST to, with the sentence a
// client is shown. The sentence names the rule, never the resolved address: the
// app knows the host it asked for, and printing what DNS answered turns a refusal
// into a reconnaissance tool.
type Refusal struct{ Reason string }

func (r *Refusal) Error() string { return r.Reason }

// Unwrap is what makes errors.Is(err, ErrRefused) answer for every refusal.
func (r *Refusal) Unwrap() error { return ErrRefused }

func refuse(format string, args ...any) error {
	return &Refusal{Reason: fmt.Sprintf(format, args...)}
}

// DefaultTimeout bounds one delivery attempt. A distributor wakes a phone, so the
// answer comes from the distributor and not from the device: five seconds is
// several times what the slowest public one needs, and a POST that hangs past it
// is a dead endpoint for this pass.
const DefaultTimeout = 5 * time.Second

// The port a subscription may name. It is the https default and nothing else: a
// public endpoint on 8443 is a service this server has no reason to reach, and
// every port is another place to aim a request.
const allowedPort = "443"

// Guard is the endpoint policy: which URLs are allowed, and the client that
// delivers to them without following a redirect.
//
// One value, two jobs, because they must not disagree. Registration asks
// CheckURL for a readable refusal, and delivery asks the same question again
// before every request — a name that resolved publicly today may not tomorrow,
// which is exactly the DNS-rebinding case a registration-time check cannot see.
type Guard struct {
	// PermitHosts names hosts whose address and port are not checked. It exists
	// because an httptest server is on 127.0.0.1 and a free port, and the delivery
	// path has to be provable; the server leaves it empty, so every private
	// address and every port but the https one are refused in production. Matched
	// exactly, against the URL's host.
	PermitHosts []string

	// RootCAs replaces the system pool the TLS handshake verifies against. nil is
	// the system pool, which is what the server uses; a test names the CA its own
	// httptest server was issued under.
	RootCAs *x509.CertPool

	// Lookup resolves one host. nil is the default resolver; a test names its own
	// so a name can answer with a private address without owning DNS.
	Lookup func(ctx context.Context, host string) ([]netip.Addr, error)

	// Timeout bounds one attempt. Zero is DefaultTimeout.
	Timeout time.Duration
}

// CheckURL answers whether this server may POST to rawURL, with a refusal that
// names the rule it broke.
func (g *Guard) CheckURL(ctx context.Context, rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return refuse("The endpoint is not a URL.")
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return refuse("The endpoint must be https.")
	}
	if u.User != nil {
		return refuse("The endpoint must not carry a username or password.")
	}
	if u.Fragment != "" {
		return refuse("The endpoint must not carry a fragment.")
	}
	if u.Hostname() == "" {
		return refuse("The endpoint names no host.")
	}
	// The address first: "this is a private address" is the sentence a person can
	// act on, and a wrong port on a private host must not hide it.
	if _, err := g.checkHost(ctx, u.Hostname()); err != nil {
		return err
	}

	if port := u.Port(); port != "" && port != allowedPort && !g.permits(u.Hostname()) {
		return refuse("The endpoint must use the https port %s, not %s.", allowedPort, port)
	}
	return nil
}

// checkHost is the address half of CheckURL: the literal check, then the resolved
// one. It answers the addresses that may be dialled, which the transport uses so
// the connection goes to exactly the address that was checked.
func (g *Guard) checkHost(ctx context.Context, host string) ([]netip.Addr, error) {
	// The permit list is asked first, and it is asked about a literal as well: the
	// transport dials "<ip>:<port>", so a permitted httptest server arrives here as
	// its own address. Nothing in the server sets it, so this is the test seam and
	// not a way to reach a private endpoint in production.
	permitted := g.permits(host)

	if addr, err := netip.ParseAddr(host); err == nil {
		if !permitted {
			if err := g.checkAddr(addr); err != nil {
				return nil, err
			}
		}
		return []netip.Addr{addr}, nil
	}

	// A name that resolves to loopback by specification does not need a lookup to
	// be refused, and this is the one name a client tries first.
	if !permitted && (strings.EqualFold(host, "localhost") || strings.HasSuffix(strings.ToLower(host), ".localhost")) {
		return nil, refuse("The endpoint host %q is this server's own loopback.", host)
	}

	addrs, err := g.lookup(ctx, host)
	if err != nil {
		return nil, err
	}
	for _, addr := range addrs {
		if !permitted {
			if err := g.checkAddr(addr); err != nil {
				return nil, err
			}
		}
	}
	return addrs, nil
}

// lookup resolves one host, through the value a test may have set. Every failure
// becomes the same short refusal: a resolver's own text names the DNS server this
// box asked, which is not the client's business and is not a sentence a person can
// act on.
func (g *Guard) lookup(ctx context.Context, host string) ([]netip.Addr, error) {
	var addrs []netip.Addr
	var err error

	if g.Lookup != nil {
		addrs, err = g.Lookup(ctx, host)
	} else {
		addrs, err = net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	}
	if err != nil {
		return nil, refuse("The endpoint host %q does not resolve: %s.", host, dnsReason(err))
	}
	if len(addrs) == 0 {
		return nil, refuse("The endpoint host %q does not resolve.", host)
	}
	return addrs, nil
}

func (g *Guard) permits(host string) bool {
	for _, permitted := range g.PermitHosts {
		if strings.EqualFold(permitted, host) {
			return true
		}
	}
	return false
}

// The blocked networks that the standard library's predicates do not cover, as
// CIDR text so the table reads like the list it is. A prefix here is an address
// family no public endpoint lives in.
var blockedPrefixes = []string{
	"100.64.0.0/10", // carrier-grade NAT (RFC 6598): a box's own tunnel range
	"192.0.0.0/24",  // IETF protocol assignments
	"198.18.0.0/15", // benchmarking, and what a VPN sometimes hands out
	"240.0.0.0/4",   // reserved, including 255.255.255.255
	"2001:db8::/32", // documentation
	"2002::/16",     // 6to4, which reaches IPv4 through a relay
}

var blockedNets = func() []netip.Prefix {
	out := make([]netip.Prefix, 0, len(blockedPrefixes))
	for _, cidr := range blockedPrefixes {
		out = append(out, netip.MustParsePrefix(cidr))
	}
	return out
}()

// checkAddr refuses one address. The order is the order the reasons are worth
// reading in: the most specific sentence a person can act on comes first.
func (g *Guard) checkAddr(addr netip.Addr) error {
	// An IPv4-mapped IPv6 address is the IPv4 one: 127.0.0.1 and ::ffff:127.0.0.1
	// are the same refusal, and an unmapped value is what the prefixes below match.
	addr = addr.Unmap()

	switch {
	case addr.IsLoopback():
		return refuse("The endpoint resolves to a loopback address.")
	case addr.IsPrivate():
		return refuse("The endpoint resolves to a private address.")
	case addr.IsLinkLocalUnicast(), addr.IsLinkLocalMulticast():
		return refuse("The endpoint resolves to a link-local address.")
	case addr.IsMulticast(), addr.IsInterfaceLocalMulticast():
		return refuse("The endpoint resolves to a multicast address.")
	case addr.IsUnspecified():
		return refuse("The endpoint resolves to the unspecified address.")
	}

	for _, prefix := range blockedNets {
		if prefix.Contains(addr) {
			return refuse("The endpoint resolves to an address in %s, which a public endpoint is not.", prefix)
		}
	}
	return nil
}

// dnsReason is the short cause of a failed lookup. The resolver's own text names
// the server it asked, which is this box's business and not the client's.
func dnsReason(err error) string {
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		switch {
		case dnsErr.IsNotFound:
			return "no such host"
		case dnsErr.IsTimeout:
			return "the lookup timed out"
		}
	}
	return "the lookup failed"
}

// Client is what one delivery goes out on: the guard's transport, no redirects,
// and a timeout per attempt.
//
// Following no redirect at all is stricter than checking where one lands, and it
// is the right side of the trade: no push service redirects a POST, so a 3xx is a
// misconfigured endpoint rather than a hop worth following, and the reference came
// to the same conclusion after Guzzle followed one into an internal address
// (PushEndpointPolicy.php:24-28).
func (g *Guard) Client() *http.Client {
	return &http.Client{
		Transport: g.Transport(),
		Timeout:   g.timeout(),
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return refuse("The endpoint answered with a redirect to %s, and a redirect is never followed.", req.URL.Redacted())
		},
	}
}

// Transport dials the address that was checked, and no other.
//
// The dialer is handed the IP the check approved instead of the host name, so a
// name that changed its answer between the check and the connect cannot be
// followed. TLS still verifies the certificate against the URL's host, because
// the transport sets ServerName from the request and not from the dialled
// address.
func (g *Guard) Transport() *http.Transport {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if g.RootCAs != nil {
		transport.TLSClientConfig = &tls.Config{RootCAs: g.RootCAs, MinVersion: tls.VersionTLS12}
	}
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, refuse("The endpoint address %q is not a host and port.", address)
		}
		addrs, err := g.checkHost(ctx, host)
		if err != nil {
			return nil, err
		}

		dialer := &net.Dialer{Timeout: g.timeout(), KeepAlive: 30 * time.Second}
		var lastErr error
		for _, addr := range addrs {
			conn, err := dialer.DialContext(ctx, network, netip.AddrPortFrom(addr, mustPort(port)).String())
			if err == nil {
				return conn, nil
			}
			lastErr = err
		}
		return nil, lastErr
	}
	return transport
}

func (g *Guard) timeout() time.Duration {
	if g.Timeout > 0 {
		return g.Timeout
	}
	return DefaultTimeout
}

// mustPort reads the port the dialer was handed. Every caller of this transport
// reaches it through a URL whose port https already defaulted, so a value that
// does not parse is a bug in the caller and not a client's error.
func mustPort(port string) uint16 {
	parsed, err := net.LookupPort("tcp", port)
	if err != nil || parsed <= 0 || parsed > 65535 {
		return 443
	}
	return uint16(parsed)
}
