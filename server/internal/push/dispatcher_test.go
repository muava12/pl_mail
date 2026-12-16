package push

import (
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/muava12/pl_mail/server/internal/enc"
	"github.com/muava12/pl_mail/server/internal/store"
)

// The delivery pass, against a fake store and a local httptest endpoint: one POST
// per change, the backoff sequence when the endpoint is down, and a 410 that
// retires the row instead of retrying it (#217, #120).
//
// The endpoint is httptest on 127.0.0.1, which the guard refuses; the permit list
// is what lets the pass reach it, and nothing in the server sets that list.

// TestMain gives the process the key internal/enc reads, so a delivery can carry a
// sealed bearer token the way the server's own rows do. The value is base64 of 32
// bytes and nothing else uses it.
func TestMain(m *testing.M) {
	key := base64.StdEncoding.EncodeToString(make([]byte, 32))
	if err := os.Setenv("APP_ENCRYPTION_KEY", key); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}

// fakeSource is the store one delivery pass reads and writes.
type fakeSource struct {
	subs     []store.PushSubscription
	accounts []store.Account
	states   map[string]string
	failures map[int32]int32

	mu         sync.Mutex
	deliveries []store.PushDelivery
	confirmed  int
	failed     int
	retired    map[int32]int32
}

func newFakeSource(subs ...store.PushSubscription) *fakeSource {
	return &fakeSource{
		subs:     subs,
		accounts: []store.Account{{ID: 12, Email: "owner@example.com"}},
		states:   map[string]string{"Email": "0", "Mailbox": "0"},
		failures: map[int32]int32{},
		retired:  map[int32]int32{},
	}
}

func (f *fakeSource) DeliverablePushSubscriptions(ctx context.Context, maxFailures int32) ([]store.PushSubscription, error) {
	var out []store.PushSubscription
	for _, sub := range f.subs {
		if f.failures[sub.ID] < maxFailures {
			out = append(out, sub)
		}
	}
	return out, nil
}

func (f *fakeSource) AccountsByUser(ctx context.Context, userID int32) ([]store.Account, error) {
	return f.accounts, nil
}

func (f *fakeSource) ObjectState(ctx context.Context, accountID int32, objectType string) (string, error) {
	if state, ok := f.states[objectType]; ok {
		return state, nil
	}
	return "0", nil
}

func (f *fakeSource) ConfirmPushDelivery(ctx context.Context, id int32) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.confirmed++
	f.failures[id] = 0
	return nil
}

func (f *fakeSource) FailPushDelivery(ctx context.Context, id int32) (int32, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failed++
	f.failures[id]++
	return f.failures[id], nil
}

func (f *fakeSource) RetirePushSubscription(ctx context.Context, id, maxFailures int32) (int32, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failures[id] < maxFailures {
		f.failures[id] = maxFailures
	}
	f.retired[id] = f.failures[id]
	return f.failures[id], nil
}

func (f *fakeSource) RecordPushDelivery(ctx context.Context, delivery store.PushDelivery) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deliveries = append(f.deliveries, delivery)
	return nil
}

func (f *fakeSource) outcomes() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.deliveries))
	for _, delivery := range f.deliveries {
		out = append(out, delivery.Outcome)
	}
	return out
}

// endpoint is one local distributor: what it answered, in order, and what it was
// sent.
type endpoint struct {
	server   *httptest.Server
	mu       sync.Mutex
	requests []*http.Request
	bodies   [][]byte
}

func newEndpoint(t *testing.T, answer ...int) *endpoint {
	t.Helper()

	e := &endpoint{}
	// TLS, because the policy refuses a plain http endpoint: the delivery path is
	// proven on the scheme it is allowed to use.
	e.server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)

		e.mu.Lock()
		e.requests = append(e.requests, r)
		e.bodies = append(e.bodies, body)
		index := len(e.requests) - 1
		e.mu.Unlock()

		// The last answer is the one the endpoint keeps giving.
		status := http.StatusNoContent
		if len(answer) > 0 {
			status = answer[len(answer)-1]
			if index < len(answer) {
				status = answer[index]
			}
		}
		w.WriteHeader(status)
	}))
	t.Cleanup(e.server.Close)
	return e
}

func (e *endpoint) count() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.requests)
}

// testGuard is the policy a test delivers under: its own endpoint is on 127.0.0.1
// and a free port, and its certificate is the one httptest issued it.
func testGuard(t *testing.T, servers ...*endpoint) *Guard {
	t.Helper()

	pool := x509.NewCertPool()
	for _, server := range servers {
		pool.AddCert(server.server.Certificate())
	}
	return &Guard{PermitHosts: []string{"127.0.0.1"}, RootCAs: pool, Timeout: 2 * time.Second}
}

// sleeps is the wait sequence a pass asked for, recorded instead of taken.
type sleeps struct {
	mu     sync.Mutex
	waited []time.Duration
}

func (s *sleeps) sleep(ctx context.Context, wait time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.waited = append(s.waited, wait)
	return nil
}

func (s *sleeps) sequence() []time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.waited
}

func dispatcherFor(source Source, guard *Guard, sleeper *sleeps) *Dispatcher {
	return &Dispatcher{Store: source, Guard: guard, Sleep: sleeper.sleep}
}

// oneSubscription is the row a device registers, sealed the way store does it.
func oneSubscription(t *testing.T, url, token string, types ...string) store.PushSubscription {
	t.Helper()

	sealed := ""
	if token != "" {
		key, err := enc.KeyFromEnv()
		if err != nil {
			t.Fatalf("read the process key: %v", err)
		}
		sealed, err = enc.Seal(token, key)
		if err != nil {
			t.Fatalf("seal the token: %v", err)
		}
	}

	return store.PushSubscription{
		ID: 1, UserID: 7, DeviceClientID: "pixel",
		Transport: store.PushTransportUnifiedPush, URL: url,
		SealedToken: sealed, Types: types, Verified: true,
	}
}

func TestDispatchSendsOneStateChangePerSubscription(t *testing.T) {
	server := newEndpoint(t, http.StatusNoContent)
	source := newFakeSource(oneSubscription(t, server.server.URL+"/topic", "tk_phone"))

	dispatcherFor(source, testGuard(t, server), &sleeps{}).Dispatch(context.Background())

	if got := server.count(); got != 1 {
		t.Fatalf("the endpoint got %d requests, want 1 per state change", got)
	}

	request := server.requests[0]
	if got := request.Header.Get("Authorization"); got != "Bearer tk_phone" {
		t.Fatalf("Authorization = %q, want the bearer token the row holds", got)
	}
	if got := request.Header.Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", got)
	}

	body := server.bodies[0]
	if len(body) > 4096 {
		t.Fatalf("the StateChange body is %d bytes, want it bounded under 4096", len(body))
	}

	var change struct {
		Type    string                                `json:"@type"`
		Changed map[string]map[string]json.RawMessage `json:"changed"`
	}
	if err := json.Unmarshal(body, &change); err != nil {
		t.Fatalf("the body is not JSON: %v", err)
	}
	if change.Type != "StateChange" {
		t.Fatalf("@type = %q, want StateChange", change.Type)
	}
	if got, ok := change.Changed["12"]["Email"]; !ok || string(got) != `"0"` {
		t.Fatalf("changed[12][Email] = %s, want the account's Email state token", got)
	}

	if outcomes := source.outcomes(); len(outcomes) != 1 || outcomes[0] != store.PushDeliveryAccepted {
		t.Fatalf("outcomes %v, want one accepted delivery", outcomes)
	}
	if source.confirmed != 1 {
		t.Fatalf("confirmed %d deliveries, want 1", source.confirmed)
	}
}

// The type filter is the subscription's, not the account's: a device that asked
// for Emails only is not told that a mailbox moved.
func TestDispatchFiltersToTheTypesTheDeviceAskedFor(t *testing.T) {
	server := newEndpoint(t, http.StatusNoContent)
	source := newFakeSource(oneSubscription(t, server.server.URL+"/topic", "", "Email"))

	dispatcherFor(source, testGuard(t, server), &sleeps{}).Dispatch(context.Background())

	var change struct {
		Changed map[string]map[string]json.RawMessage `json:"changed"`
	}
	if err := json.Unmarshal(server.bodies[0], &change); err != nil {
		t.Fatalf("the body is not JSON: %v", err)
	}
	if _, ok := change.Changed["12"]["Email"]; !ok {
		t.Fatalf("the body carries no Email state: %s", server.bodies[0])
	}
	if _, ok := change.Changed["12"]["Mailbox"]; ok {
		t.Fatalf("the body carries Mailbox, which the device did not ask for: %s", server.bodies[0])
	}
}

// An endpoint that answers a retryable failure is asked again after 1s, then after
// 4s, and the third answer is the one that counts.
func TestDispatchRetriesWithBackoff(t *testing.T) {
	server := newEndpoint(t, http.StatusInternalServerError, http.StatusBadGateway, http.StatusNoContent)
	source := newFakeSource(oneSubscription(t, server.server.URL+"/topic", "tk_phone"))
	sleeper := &sleeps{}

	dispatcherFor(source, testGuard(t, server), sleeper).Dispatch(context.Background())

	if got := server.count(); got != 3 {
		t.Fatalf("the endpoint got %d requests, want 3 (one attempt and two retries)", got)
	}
	want := []time.Duration{time.Second, 4 * time.Second}
	got := sleeper.sequence()
	if len(got) != len(want) {
		t.Fatalf("waits %v, want %v", got, want)
	}
	for index := range want {
		if got[index] != want[index] {
			t.Fatalf("waits %v, want %v", got, want)
		}
	}
	if outcomes := source.outcomes(); len(outcomes) != 1 || outcomes[0] != store.PushDeliveryAccepted {
		t.Fatalf("outcomes %v, want one accepted delivery once the endpoint answers", outcomes)
	}
	if source.confirmed != 1 || source.failed != 0 {
		t.Fatalf("confirmed %d, failed %d; want 1 and 0", source.confirmed, source.failed)
	}
}

// Three failures in a row leave the endpoint one failure worse off, and one row in
// the delivery log rather than three: the row is the pass, not the attempt.
func TestDispatchRecordsOneFailureAfterTheRetriesRunOut(t *testing.T) {
	server := newEndpoint(t, http.StatusInternalServerError)
	source := newFakeSource(oneSubscription(t, server.server.URL+"/topic", "tk_phone"))

	dispatcherFor(source, testGuard(t, server), &sleeps{}).Dispatch(context.Background())

	if got := server.count(); got != 3 {
		t.Fatalf("the endpoint got %d requests, want 3", got)
	}
	if outcomes := source.outcomes(); len(outcomes) != 1 || outcomes[0] != store.PushDeliveryFailed {
		t.Fatalf("outcomes %v, want one failed delivery", outcomes)
	}
	if source.failed != 1 {
		t.Fatalf("failure count moved %d times, want 1", source.failed)
	}
	if source.failures[1] != 1 {
		t.Fatalf("the row holds %d failures, want 1", source.failures[1])
	}
}

// A 410 is the distributor saying the address is gone, so the pass stops there:
// one request, no backoff, and the row is retired at the ceiling.
func TestDispatchRetiresAnEndpointThatAnswersGone(t *testing.T) {
	for _, status := range []int{http.StatusGone, http.StatusNotFound} {
		server := newEndpoint(t, status)
		source := newFakeSource(oneSubscription(t, server.server.URL+"/topic", "tk_phone"))
		sleeper := &sleeps{}

		dispatcherFor(source, testGuard(t, server), sleeper).Dispatch(context.Background())

		if got := server.count(); got != 1 {
			t.Fatalf("HTTP %d: the endpoint got %d requests, want 1 and no retry", status, got)
		}
		if got := sleeper.sequence(); len(got) != 0 {
			t.Fatalf("HTTP %d: waited %v, want no backoff for a gone endpoint", status, got)
		}
		if got := source.retired[1]; got != MaxFailures {
			t.Fatalf("HTTP %d: the row is at %d failures, want it retired at %d", status, got, MaxFailures)
		}
		if outcomes := source.outcomes(); len(outcomes) != 1 || outcomes[0] != store.PushDeliveryDestroyed {
			t.Fatalf("HTTP %d: outcomes %v, want one subscription-destroyed row", status, outcomes)
		}

		// And the retired row is not delivered to again.
		if deliverable, _ := source.DeliverablePushSubscriptions(context.Background(), MaxFailures); len(deliverable) != 0 {
			t.Fatalf("HTTP %d: the retired row is still deliverable", status)
		}
	}
}

// A row already at the ceiling is not retried: reaching it is what disables the
// endpoint, and the next pass skips it.
func TestDispatchDisablesAnEndpointAfterTheFailureCeiling(t *testing.T) {
	server := newEndpoint(t, http.StatusInternalServerError)
	source := newFakeSource(oneSubscription(t, server.server.URL+"/topic", "tk_phone"))
	source.failures[1] = MaxFailures - 1

	dispatcherFor(source, testGuard(t, server), &sleeps{}).Dispatch(context.Background())

	if got := source.failures[1]; got != MaxFailures {
		t.Fatalf("the row holds %d failures, want %d", got, MaxFailures)
	}

	before := server.count()
	dispatcherFor(source, testGuard(t, server), &sleeps{}).Dispatch(context.Background())
	if got := server.count(); got != before {
		t.Fatalf("the disabled endpoint got %d more requests, want none", got-before)
	}
}

// A redirect is refused rather than followed, and the refusal is what the log
// names.
func TestDispatchDoesNotFollowARedirect(t *testing.T) {
	target := newEndpoint(t, http.StatusNoContent)
	redirector := newEndpoint(t, http.StatusTemporaryRedirect)
	// The redirector's answer points at the target by hand, so the two servers do
	// not have to know about each other's handlers.
	redirector.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.server.URL+"/topic", http.StatusTemporaryRedirect)
	})

	source := newFakeSource(oneSubscription(t, redirector.server.URL+"/topic", "tk_phone"))
	dispatcherFor(source, testGuard(t, redirector, target), &sleeps{}).Dispatch(context.Background())

	if got := target.count(); got != 0 {
		t.Fatalf("the redirect target got %d requests, want 0", got)
	}
	if outcomes := source.outcomes(); len(outcomes) != 1 || outcomes[0] != store.PushDeliveryFailed {
		t.Fatalf("outcomes %v, want one failed delivery", outcomes)
	}
	if detail := source.deliveries[0].Detail; !strings.Contains(detail, "redirect") {
		t.Fatalf("detail %q, want it to name the redirect", detail)
	}
}

// The registration check is repeated at delivery: a name that answers with a
// private address now is refused, and nothing is sent.
func TestDispatchRefusesAnEndpointThatResolvesInternallyAtDelivery(t *testing.T) {
	// A name that answers with a private address now. Nothing listens on 10.0.0.5,
	// so a POST that got out would fail on the dial and record a transport error
	// instead of the refusal.
	source := newFakeSource(oneSubscription(t, "https://ntfy.example.com/topic", "tk_phone"))

	guard := &Guard{
		Lookup: func(ctx context.Context, host string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("10.0.0.5")}, nil
		},
		Timeout: time.Second,
	}
	dispatcherFor(source, guard, &sleeps{}).Dispatch(context.Background())

	outcomes := source.outcomes()
	if len(outcomes) != 1 || outcomes[0] != store.PushDeliveryFailed {
		t.Fatalf("outcomes %v, want one failed delivery", outcomes)
	}
	if detail := source.deliveries[0].Detail; !strings.Contains(detail, "private") {
		t.Fatalf("detail %q, want it to name the private address", detail)
	}
}

// A token that does not open is a row this server cannot authenticate, so it is
// skipped and recorded rather than POSTed to a distributor that would answer 401.
func TestDispatchSkipsARowWhoseTokenDoesNotOpen(t *testing.T) {
	server := newEndpoint(t, http.StatusNoContent)
	subscription := oneSubscription(t, server.server.URL+"/topic", "")
	subscription.SealedToken = enc.Prefix + "bm90LWEtc2VhbGVkLWJveA=="

	source := newFakeSource(subscription)
	dispatcherFor(source, testGuard(t, server), &sleeps{}).Dispatch(context.Background())

	if got := server.count(); got != 0 {
		t.Fatalf("the endpoint got %d requests, want none", got)
	}
	if outcomes := source.outcomes(); len(outcomes) != 1 || outcomes[0] != store.PushDeliverySkipped {
		t.Fatalf("outcomes %v, want one skipped delivery", outcomes)
	}
	// A skipped row is not a failure: the row is not counted against the endpoint.
	if source.failed != 0 {
		t.Fatalf("the failure count moved %d times, want 0", source.failed)
	}
}
