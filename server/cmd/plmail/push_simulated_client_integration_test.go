//go:build integration

package main

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	jmapserver "github.com/yno9/go-jmapserver"

	"github.com/muava12/pl_mail/server/internal/auth"
	"github.com/muava12/pl_mail/server/internal/blob"
	"github.com/muava12/pl_mail/server/internal/calendar"
	"github.com/muava12/pl_mail/server/internal/enc"
	"github.com/muava12/pl_mail/server/internal/push"
	"github.com/muava12/pl_mail/server/internal/store"
	"github.com/muava12/pl_mail/server/internal/testdb"
)

// A simulated Android client, end to end: it registers an endpoint it owns through
// the real /jmap/api/ route, with an app password, and one delivery pass then POSTs
// a StateChange to that endpoint. No phone, no distributor, no network beyond this
// box.
//
// What only a device can prove is on paper: getting an endpoint from a UnifiedPush
// distributor, the wake-up itself, and surviving a reboot. What is proved here is
// everything on the server's side of that line, which is what docs/port/android-client.md
// tells a client developer to send.
//
// The endpoint sits on 127.0.0.1 and a free port, which the production guard refuses
// on purpose. The delivery surface is therefore built here rather than by buildMux,
// with the guard's own test seam (PermitHosts) for the address and a pool holding the
// sink's certificate. Every refusal below runs against the production wiring, so the
// seam is not what makes a loopback registration look refused.

// pushSinkRequest is one POST as the simulated distributor received it.
type pushSinkRequest struct {
	body          string
	authorization string
	contentType   string
}

// simulatedClientServer is the JMAP surface with a dispatcher whose guard can reach
// one local TLS sink.
func simulatedClientServer(t *testing.T, st *store.Store, guard *push.Guard) (*httptest.Server, *push.Dispatcher) {
	t.Helper()

	blobs := &blob.Store{Dir: t.TempDir()}
	st.Blobs = blobs
	hub := jmapserver.NewHub()

	// No retry: one pass, one POST, so the assertion is about the delivery and not
	// about waiting.
	dispatcher := &push.Dispatcher{Store: st, Guard: guard, Backoff: []time.Duration{}}

	surface := &jmapSurface{
		st:        st,
		svc:       auth.NewService(st),
		mail:      &mailSurface{Store: st, Blobs: blobs, Notify: pushNotifier(hub, dispatcher)},
		calendars: calendar.NewReader(st),
		hub:       hub,
		pushes:    dispatcher,
		addr:      "127.0.0.1:0",
	}

	srv := httptest.NewServer(surface)
	t.Cleanup(srv.Close)
	return srv, dispatcher
}

func TestSimulatedAndroidClientRegistersAndReceivesOneStateChange(t *testing.T) {
	t.Setenv("DATABASE_URL", testdb.DSN(t))

	st := openScopeStore(t)
	defer st.Close()

	client := newScopeUser(t, st, "t242-android", true)
	t.Cleanup(func() {
		// The rows this test wrote go with it: push_delivery first, because it
		// describes the subscription.
		_, _ = st.DB().Exec(context.Background(),
			`DELETE FROM push_delivery WHERE usr_id = $1`, client.userID)
		_, _ = st.DB().Exec(context.Background(),
			`DELETE FROM jmap_push_subscription WHERE usr_id = $1`, client.userID)
	})

	// ---------------------------------------------------------------- the sink
	received := make(chan pushSinkRequest, 4)
	sink := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		select {
		case received <- pushSinkRequest{
			body:          string(body),
			authorization: r.Header.Get("Authorization"),
			contentType:   r.Header.Get("Content-Type"),
		}:
		default:
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer sink.Close()

	pool := x509.NewCertPool()
	pool.AddCert(sink.Certificate())
	guard := &push.Guard{PermitHosts: []string{"127.0.0.1"}, RootCAs: pool}

	srv, dispatcher := simulatedClientServer(t, st, guard)

	// ------------------------------------------------- what the client sends
	const (
		deviceClientID = "pixel-sim-1"
		token          = "tk_simulated_distributor"
	)
	status, answer := callJMAPWithArgs(t, srv, client, "PushSubscription/set",
		`{"create":{"c1":{"deviceClientId":"`+deviceClientID+`","url":"`+sink.URL+`","token":"`+token+`"}}}`)
	if status != http.StatusOK {
		t.Fatalf("PushSubscription/set -> %d, want 200", status)
	}

	created, _ := answer.value["created"].(map[string]any)
	object, _ := created["c1"].(map[string]any)
	if object == nil {
		t.Fatalf("created = %v, want the id of the new subscription (notCreated = %v)",
			answer.value["created"], answer.value["notCreated"])
	}
	encoded, _ := json.MarshalIndent(answer.value, "", "  ")
	t.Logf("PushSubscription/set answered:\n%s", encoded)

	id, _ := object["id"].(string)
	if id == "" {
		t.Fatalf("created object has no id: %v", object)
	}

	// The three values reached the frozen row where this port keeps them: the
	// device, its endpoint, and the token sealed in the one free-text secret column.
	var (
		storedDevice string
		storedURL    string
		storedToken  string
		transport    string
		verified     bool
	)
	if err := st.DB().QueryRow(context.Background(), `
		SELECT device_client_id, COALESCE(url, ''), COALESCE(fcm_token, ''), transport, verified
		FROM jmap_push_subscription WHERE id = $1`, id).Scan(
		&storedDevice, &storedURL, &storedToken, &transport, &verified); err != nil {
		t.Fatalf("read the row: %v", err)
	}
	if storedDevice != deviceClientID || storedURL != sink.URL {
		t.Fatalf("row = (%q, %q), want (%q, %q)", storedDevice, storedURL, deviceClientID, sink.URL)
	}
	if transport != "unifiedpush" || !verified {
		t.Fatalf("row = transport %q verified %v, want unifiedpush and verified", transport, verified)
	}
	if storedToken == token || !strings.HasPrefix(storedToken, "enc:") {
		t.Fatalf("the token is stored as %q, want a sealed value", storedToken)
	}
	if opened, err := enc.Open(storedToken); err != nil || opened != token {
		t.Fatalf("the stored token opens to %q, %v; want the token the client sent", opened, err)
	}

	// ------------------------------------------------------- one StateChange
	dispatcher.Dispatch(context.Background())

	var got pushSinkRequest
	select {
	case got = <-received:
	case <-time.After(5 * time.Second):
		t.Fatalf("the endpoint received nothing")
	}
	t.Logf("the endpoint received\n  Content-Type: %s\n  Authorization: Bearer <%d chars>\n  body: %s",
		got.contentType, len(strings.TrimPrefix(got.authorization, "Bearer ")), got.body)

	if got.contentType != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", got.contentType)
	}
	if got.authorization != "Bearer "+token {
		t.Fatalf("Authorization = %q, want the token the client registered", got.authorization)
	}
	if len(got.body) >= 4096 {
		t.Fatalf("body is %d bytes, want under 4 KiB", len(got.body))
	}

	var stateChange struct {
		Type    string                       `json:"@type"`
		Changed map[string]map[string]string `json:"changed"`
	}
	if err := json.Unmarshal([]byte(got.body), &stateChange); err != nil {
		t.Fatalf("the body is not JSON: %v", err)
	}
	if stateChange.Type != "StateChange" {
		t.Fatalf("@type = %q, want StateChange", stateChange.Type)
	}
	states, ok := stateChange.Changed[strconv.Itoa(int(client.accountID))]
	if !ok {
		t.Fatalf("changed = %v, want the client's account", stateChange.Changed)
	}
	if _, ok := states["Email"]; !ok {
		t.Fatalf("changed[%d] = %v, want an Email state token", client.accountID, states)
	}
	if strings.Contains(got.body, client.email) {
		// No mail, no address: a state change names accounts and types only.
		t.Fatalf("the body carries the account's address: %s", got.body)
	}

	// One POST, not three and not a batch of fifty: the delivery pass coalesced the
	// state to one body.
	select {
	case extra := <-received:
		t.Fatalf("a second delivery arrived: %s", extra.body)
	case <-time.After(200 * time.Millisecond):
	}

	// The attempt is in the log the admin screen reads, as accepted.
	var outcome string
	if err := st.DB().QueryRow(context.Background(), `
		SELECT outcome FROM push_delivery
		WHERE usr_id = $1 ORDER BY id DESC LIMIT 1`, client.userID).Scan(&outcome); err != nil {
		t.Fatalf("read the delivery log: %v", err)
	}
	if outcome != "accepted" {
		t.Fatalf("delivery outcome = %q, want accepted", outcome)
	}

	// The client can read its own registration back, without the token.
	_, answer = callJMAPWithArgs(t, srv, client, "PushSubscription/get", `{"ids":null}`)
	list, _ := answer.value["list"].([]any)
	if len(list) != 1 {
		t.Fatalf("list = %v, want the one subscription", answer.value["list"])
	}
	listed, _ := list[0].(map[string]any)
	if listed["deviceClientId"] != deviceClientID || listed["transport"] != "unifiedpush" {
		t.Fatalf("the row came back as %v", listed)
	}
	if listed["failureCount"] != float64(0) || listed["disabled"] != false {
		t.Fatalf("the row came back as %v, want failureCount 0 and disabled false", listed)
	}
	if _, leaked := listed["token"]; leaked {
		t.Fatalf("the answer carries the token: %v", listed)
	}
}

// A registration the production guard answers must be refused, and the refusal has
// to name the rule: a client that cannot tell "your URL" from "the server broke"
// retries the wrong thing.
func TestTheSimulatedClientIsRefusedEveryEndpointItMayNotUse(t *testing.T) {
	t.Setenv("DATABASE_URL", testdb.DSN(t))

	st := openScopeStore(t)
	defer st.Close()

	client := newScopeUser(t, st, "t242-refusals", true)
	t.Cleanup(func() {
		_, _ = st.DB().Exec(context.Background(),
			`DELETE FROM jmap_push_subscription WHERE usr_id = $1`, client.userID)
	})

	// buildMux's own wiring: the production guard, no test seam, no permit list.
	srv := newScopeServer(t)

	for _, tc := range []struct {
		name string
		args string
		want string
	}{
		{
			// The case #242 asks for: a client that sends no token. It is what stops
			// this server from being an unauthenticated relay, until the RFC 8620
			// §7.2.2 handshake (#243) can tell a readable endpoint from a dead one.
			name: "no token",
			args: `{"create":{"c1":{"deviceClientId":"phone","url":"https://ntfy.sh/some-topic"}}}`,
			want: `"token" is required`,
		},
		{
			name: "empty token",
			args: `{"create":{"c1":{"deviceClientId":"phone","url":"https://ntfy.sh/some-topic","token":""}}}`,
			want: `"token" is required`,
		},
		{
			name: "loopback",
			args: `{"create":{"c1":{"deviceClientId":"phone","url":"https://127.0.0.1/topic","token":"tk"}}}`,
			want: "loopback",
		},
		{
			name: "localhost by name",
			args: `{"create":{"c1":{"deviceClientId":"phone","url":"https://localhost/topic","token":"tk"}}}`,
			want: "loopback",
		},
		{
			name: "private range",
			args: `{"create":{"c1":{"deviceClientId":"phone","url":"https://192.168.1.10/topic","token":"tk"}}}`,
			want: "private address",
		},
		{
			name: "not https",
			args: `{"create":{"c1":{"deviceClientId":"phone","url":"http://ntfy.sh/topic","token":"tk"}}}`,
			want: "must be https",
		},
		{
			name: "another port",
			args: `{"create":{"c1":{"deviceClientId":"phone","url":"https://ntfy.sh:8443/topic","token":"tk"}}}`,
			want: "port 443",
		},
		{
			name: "no device id",
			args: `{"create":{"c1":{"url":"https://ntfy.sh/topic","token":"tk"}}}`,
			want: `"deviceClientId" is required`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, answer := callJMAPWithArgs(t, srv, client, "PushSubscription/set", tc.args)

			notCreated, _ := answer.value["notCreated"].(map[string]any)
			refusal, _ := notCreated["c1"].(map[string]any)
			if refusal == nil {
				t.Fatalf("notCreated = %v, want the refusal", answer.value["notCreated"])
			}
			if refusal["type"] != "invalidProperties" {
				t.Fatalf("type = %v, want invalidProperties", refusal["type"])
			}
			description, _ := refusal["description"].(string)
			if !strings.Contains(description, tc.want) {
				t.Fatalf("description = %q, want it to name %q", description, tc.want)
			}
			t.Logf("%s -> %s: %s", tc.name, refusal["type"], description)
		})
	}

	// Eight refusals, no row: a refused create writes nothing.
	var devices int
	if err := st.DB().QueryRow(context.Background(),
		`SELECT count(*) FROM jmap_push_subscription WHERE usr_id = $1`, client.userID).Scan(&devices); err != nil {
		t.Fatalf("count the rows: %v", err)
	}
	if devices != 0 {
		t.Fatalf("%d rows after eight refused creates, want none", devices)
	}
}
