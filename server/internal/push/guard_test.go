package push

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// The endpoint policy, one case per range a subscription must never reach (#217,
// #120). A push subscription is a standing request this server makes, so an
// endpoint that passes this test and fails the next one is an SSRF with a
// delivery schedule.
//
// Every case names its own resolver. A test that asked the real one would prove
// what DNS answers today, not what the rule is.

// publicAddr is the v4 address the resolver answers with when a case wants a
// public host. It is documentation's TEST-NET-3, which no endpoint uses and this
// test never dials.
var publicAddr = netip.MustParseAddr("203.0.113.7")

// resolver answers every host with addrs, and counts its calls.
type resolver struct {
	addrs []netip.Addr
	err   error
	calls atomic.Int32
}

func (r *resolver) lookup(ctx context.Context, host string) ([]netip.Addr, error) {
	r.calls.Add(1)
	if r.err != nil {
		return nil, r.err
	}
	return r.addrs, nil
}

// guardWith is a guard whose resolver answers publicAddr for anything public.
func guardWith(addrs ...netip.Addr) (*Guard, *resolver) {
	r := &resolver{addrs: addrs}
	return &Guard{Lookup: r.lookup, Timeout: time.Second}, r
}

func TestCheckURLRefusesEveryInternalRange(t *testing.T) {
	refused := []struct {
		name string
		url  string
		want string
	}{
		{"loopback v4", "https://127.0.0.1/topic", "loopback"},
		{"loopback v4 high", "https://127.255.0.9/topic", "loopback"},
		{"loopback v6", "https://[::1]/topic", "loopback"},
		{"v4 mapped loopback", "https://[::ffff:127.0.0.1]/topic", "loopback"},
		{"private 10/8", "https://10.0.0.5/topic", "private"},
		{"private 172.16/12 low", "https://172.16.0.9/topic", "private"},
		{"private 172.16/12 high", "https://172.31.255.254/topic", "private"},
		{"private 192.168/16", "https://192.168.1.10/topic", "private"},
		{"private v6 unique local", "https://[fd00::1]/topic", "private"},
		{"link-local v4, the metadata address", "https://169.254.169.254/latest/meta-data", "link-local"},
		{"link-local v6", "https://[fe80::1]/topic", "link-local"},
		{"unspecified v4", "https://0.0.0.0/topic", "unspecified"},
		{"carrier-grade NAT", "https://100.64.0.7/topic", "100.64.0.0/10"},
		{"benchmarking", "https://198.18.0.1/topic", "198.18.0.0/15"},
		{"reserved", "https://240.0.0.1/topic", "240.0.0.0/4"},
		{"localhost by name", "https://localhost/topic", "loopback"},
		{"localhost subdomain", "https://ntfy.localhost/topic", "loopback"},
		{"plain http", "http://ntfy.sh/topic", "https"},
		{"a scheme that is not http", "ftp://ntfy.sh/topic", "https"},
		{"no scheme", "ntfy.sh/topic", "https"},
		{"a non-standard port", "https://ntfy.sh:8443/topic", "8443"},
		{"userinfo", "https://user:pass@ntfy.sh/topic", "username or password"},
		{"a fragment", "https://ntfy.sh/topic#secret", "fragment"},
		{"no host", "https:///topic", "no host"},
		{"not a URL at all", "://", "not a URL"},
	}

	for _, c := range refused {
		t.Run(c.name, func(t *testing.T) {
			guard, _ := guardWith(publicAddr)
			err := guard.CheckURL(context.Background(), c.url)

			if err == nil {
				t.Fatalf("CheckURL(%q) accepted, want a refusal naming %q", c.url, c.want)
			}
			if !errors.Is(err, ErrRefused) {
				t.Fatalf("CheckURL(%q) = %v, want an ErrRefused", c.url, err)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Fatalf("CheckURL(%q) = %q, want the sentence to name %q", c.url, err.Error(), c.want)
			}
		})
	}
}

// A name is only as public as what it resolves to: the four ranges above are
// reachable through a hostname, and a name is what a client registers.
func TestCheckURLRefusesANameThatResolvesInternally(t *testing.T) {
	for _, addrs := range [][]netip.Addr{
		{netip.MustParseAddr("10.0.0.5")},
		{publicAddr, netip.MustParseAddr("192.168.1.10")}, // one private answer is enough
		{netip.MustParseAddr("169.254.169.254")},
	} {
		guard, _ := guardWith(addrs...)
		if err := guard.CheckURL(context.Background(), "https://ntfy.example.com/topic"); err == nil {
			t.Fatalf("CheckURL accepted a name resolving to %v", addrs)
		}
	}
}

func TestCheckURLAcceptsAPublicHTTPSendpoint(t *testing.T) {
	accepted := []string{
		"https://ntfy.sh/my-topic",
		"https://ntfy.sh:443/my-topic",
		"https://push.example.com/u/abc123",
		"https://ntfy.example.com/topic?auth=1",
	}

	for _, url := range accepted {
		t.Run(url, func(t *testing.T) {
			guard, resolver := guardWith(publicAddr)
			if err := guard.CheckURL(context.Background(), url); err != nil {
				t.Fatalf("CheckURL(%q) = %v, want it accepted", url, err)
			}
			if resolver.calls.Load() == 0 {
				t.Fatalf("CheckURL(%q) accepted without resolving the host", url)
			}
		})
	}
}

// A name that answered publicly at registration and privately at delivery is the
// DNS-rebinding case, and the check runs again before every request for it.
func TestCheckURLRunsAgainAtDeliveryTime(t *testing.T) {
	var calls atomic.Int32
	guard := &Guard{
		Lookup: func(ctx context.Context, host string) ([]netip.Addr, error) {
			if calls.Add(1) == 1 {
				return []netip.Addr{publicAddr}, nil
			}
			return []netip.Addr{netip.MustParseAddr("10.0.0.5")}, nil
		},
	}

	if err := guard.CheckURL(context.Background(), "https://ntfy.example.com/topic"); err != nil {
		t.Fatalf("the first check = %v, want the public answer accepted", err)
	}
	if err := guard.CheckURL(context.Background(), "https://ntfy.example.com/topic"); err == nil {
		t.Fatal("the second check accepted a name that now answers with a private address")
	}
}

// A redirect is the one hop a registration check never sees, so a redirect is
// never followed: the POST stops at the 3xx and the delivery is a failure the log
// names, rather than a request into whatever the endpoint points at.
func TestClientRefusesARedirect(t *testing.T) {
	var internalHits atomic.Int32
	internal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		internalHits.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer internal.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The address a poisoned endpoint would aim this server at.
		http.Redirect(w, r, internal.URL+"/topic", http.StatusTemporaryRedirect)
	}))
	defer redirector.Close()

	// The two httptest servers are on 127.0.0.1, which the policy refuses; the
	// permit list is what lets this test reach them at all.
	guard := &Guard{PermitHosts: []string{"127.0.0.1"}, Timeout: time.Second}

	request, err := http.NewRequest(http.MethodPost, redirector.URL+"/topic", strings.NewReader("{}"))
	if err != nil {
		t.Fatalf("build the request: %v", err)
	}
	if _, err := guard.Client().Do(request); err == nil {
		t.Fatal("the client followed a redirect, want a refusal")
	} else if !strings.Contains(err.Error(), "redirect") {
		t.Fatalf("the client failed with %q, want a sentence naming the redirect", err.Error())
	}

	if got := internalHits.Load(); got != 0 {
		t.Fatalf("the redirect target got %d requests, want 0", got)
	}

	// And the address it pointed at is one no subscription may name, so the
	// registration check refuses it on its own.
	if err := (&Guard{}).CheckURL(context.Background(), "http://127.0.0.1/topic"); err == nil {
		t.Fatal("CheckURL accepted the redirect target")
	}
}

// The dial goes to the address the check approved, not to whatever the name
// answers with by the time the connection is made.
func TestTransportDialsTheCheckedAddress(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	// The permit list makes the host resolvable by this guard while the transport
	// still takes the port from the URL it was handed, which is the half of the
	// dial this test is about.
	guard := &Guard{
		PermitHosts: []string{"127.0.0.1"},
		Lookup: func(ctx context.Context, host string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		},
		Timeout: time.Second,
	}

	request, err := http.NewRequest(http.MethodPost, server.URL+"/topic", strings.NewReader("{}"))
	if err != nil {
		t.Fatalf("build the request: %v", err)
	}
	response, err := guard.Client().Do(request)
	if err != nil {
		t.Fatalf("POST %s: %v", server.URL, err)
	}
	defer func() { _ = response.Body.Close() }()

	if response.StatusCode != http.StatusNoContent {
		t.Fatalf("status %d, want 204", response.StatusCode)
	}
}

// A name that does not resolve is refused with a sentence about the lookup, and
// not with the resolver's own text, which names this box's DNS.
func TestCheckURLRefusesAnUnknownHostWithoutNamingTheResolver(t *testing.T) {
	guard, resolver := guardWith()
	resolver.err = errors.New("lookup ntfy.invalid on 10.0.0.53:53: no such host")

	err := guard.CheckURL(context.Background(), "https://ntfy.invalid/topic")
	if err == nil {
		t.Fatal("CheckURL accepted a host that does not resolve")
	}
	if strings.Contains(err.Error(), "10.0.0.53") {
		t.Fatalf("the refusal names the resolver: %q", err.Error())
	}
}
