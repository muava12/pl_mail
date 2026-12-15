package provider

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// fakeJmap is a JMAP server that answers a session document and one method call
// from a script, and remembers what it was asked.
type fakeJmap struct {
	// answer is the methodResponses array, as JSON. Empty is notUpdated for the id
	// the test patched.
	answer string
	status int

	bodies   [][]byte
	address  []string
	auth     []string
	method   []string
	requests int
}

func (f *fakeJmap) server(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.requests++
		f.method = append(f.method, r.Method)
		f.address = append(f.address, r.URL.Path)
		f.auth = append(f.auth, r.Header.Get("Authorization"))

		raw, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		f.bodies = append(f.bodies, raw)

		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/.well-known/jmap" {
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, `{"apiUrl":"/api","primaryAccounts":{"urn:ietf:params:jmap:mail":"acc-1"}}`)
			return
		}
		if f.status != 0 && f.status != http.StatusOK {
			w.WriteHeader(f.status)
			_, _ = io.WriteString(w, `{"type":"about:blank"}`)
			return
		}
		answer := f.answer
		if answer == "" {
			answer = `["Email/set",{"accountId":"acc-1","updated":{}}, "s"]`
		}
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"methodResponses":[`+answer+`],"sessionState":"state-1"}`)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestSetPatchSendsTheKeywordAndMailboxPatch: the patch is the whole of JMAP's
// answer for one message, so a request that carried half of it would clear the
// marker on a change the server only half heard.
func TestSetPatchSendsTheKeywordAndMailboxPatch(t *testing.T) {
	fake := &fakeJmap{}
	srv := fake.server(t)

	client := &Client{SessionURL: srv.URL + "/.well-known/jmap", Username: "me@example.test", Password: "secret"}
	if err := client.SetPatch(context.Background(), "e-1", map[string]any{
		"keywords/$seen":  true,
		"mailboxIds/m-1":  nil,
		"mailboxIds/m-tr": true,
	}); err != nil {
		t.Fatalf("set patch: %v", err)
	}

	if fake.requests != 2 {
		t.Fatalf("asked %d times, want a session read and one call", fake.requests)
	}
	if want := "Basic " + base64.StdEncoding.EncodeToString([]byte("me@example.test:secret")); fake.auth[0] != want {
		t.Fatalf("authorization = %q, want %q", fake.auth[0], want)
	}
	if want := "/api"; fake.address[1] != want {
		t.Fatalf("call address = %q, want the session's apiUrl %q", fake.address[1], want)
	}

	var call struct {
		Using       []string `json:"using"`
		MethodCalls [][]any  `json:"methodCalls"`
	}
	if err := json.Unmarshal(fake.bodies[1], &call); err != nil {
		t.Fatalf("the body is not a JMAP request: %q", string(fake.bodies[1]))
	}
	if len(call.Using) != 2 || call.Using[1] != capabilityMail {
		t.Fatalf("using = %v, want core and mail", call.Using)
	}
	if len(call.MethodCalls) != 1 || call.MethodCalls[0][0] != "Email/set" {
		t.Fatalf("method calls = %v, want one Email/set", call.MethodCalls)
	}
	args, ok := call.MethodCalls[0][1].(map[string]any)
	if !ok {
		t.Fatalf("the arguments are not an object: %v", call.MethodCalls[0][1])
	}
	if args["accountId"] != "acc-1" {
		t.Fatalf("accountId = %v, want the session's mail account", args["accountId"])
	}
	update, ok := args["update"].(map[string]any)
	if !ok {
		t.Fatalf("update is not an object: %v", args["update"])
	}
	patch, ok := update["e-1"].(map[string]any)
	if !ok {
		t.Fatalf("update names no patch for e-1: %v", update)
	}
	if patch["keywords/$seen"] != true {
		t.Fatalf("keywords/$seen = %v, want true", patch["keywords/$seen"])
	}
	if value, named := patch["mailboxIds/m-1"]; !named || value != nil {
		t.Fatalf("mailboxIds/m-1 = %v (named %v), want an explicit null", value, named)
	}
	if patch["mailboxIds/m-tr"] != true {
		t.Fatalf("mailboxIds/m-tr = %v, want true", patch["mailboxIds/m-tr"])
	}
}

// TestRefusalIsTheServersOwnSentence: JMAP reports a per-message refusal in
// notUpdated, and the sentence the person reads has to be the server's.
func TestRefusalIsTheServersOwnSentence(t *testing.T) {
	fake := &fakeJmap{answer: `["Email/set",{"accountId":"acc-1","notUpdated":{"e-1":{"type":"invalidProperties","description":"Keywords are not supported for this account."}}}, "s"]`}
	srv := fake.server(t)

	client := &Client{SessionURL: srv.URL + "/.well-known/jmap", Username: "me", Password: "secret"}
	err := client.SetPatch(context.Background(), "e-1", map[string]any{"keywords/$seen": true})
	refused, ok := asRefused(err)
	if !ok {
		t.Fatalf("a notUpdated entry was not recorded as a refusal: %v", err)
	}
	if want := "invalidProperties: Keywords are not supported for this account."; refused.Error() != want {
		t.Fatalf("refusal = %q, want %q", refused.Error(), want)
	}
}

// TestARefusalWithoutADescriptionStillNamesIt: the type alone is what some servers
// answer, and it is better than an empty sentence.
func TestARefusalWithoutADescriptionStillNamesIt(t *testing.T) {
	fake := &fakeJmap{answer: `["Email/set",{"accountId":"acc-1","notUpdated":{"e-1":{"type":"notFound"}}}, "s"]`}
	srv := fake.server(t)

	client := &Client{SessionURL: srv.URL + "/.well-known/jmap", Username: "me", Password: "secret"}
	err := client.SetPatch(context.Background(), "e-1", map[string]any{"keywords/$seen": true})
	refused, ok := asRefused(err)
	if !ok {
		t.Fatalf("a notUpdated entry was not recorded as a refusal: %v", err)
	}
	if refused.Error() != "notFound" {
		t.Fatalf("refusal = %q, want the type alone", refused.Error())
	}
}

// TestAMethodErrorEndsThePass: an error invocation is about the call, not about one
// message, so it must not be recorded as a refusal: nothing is settled and the next
// tick asks again.
func TestAMethodErrorEndsThePass(t *testing.T) {
	fake := &fakeJmap{answer: `["error",{"type":"forbidden","description":"You may not change this account."}, "s"]`}
	srv := fake.server(t)

	client := &Client{SessionURL: srv.URL + "/.well-known/jmap", Username: "me", Password: "secret"}
	err := client.SetPatch(context.Background(), "e-1", map[string]any{"keywords/$seen": true})
	if err == nil {
		t.Fatal("a method error was accepted")
	}
	if _, refused := asRefused(err); refused {
		t.Fatalf("a method error was recorded as a refusal about one message: %v", err)
	}
	if want := "JMAP: forbidden: You may not change this account."; err.Error() != want {
		t.Fatalf("error = %q, want %q", err, want)
	}
}

// TestUnauthorizedIsNotARefusal: a 401 is this account's credentials, not a decision
// about the message, so it ends the pass and every marker stays.
func TestUnauthorizedIsNotARefusal(t *testing.T) {
	fake := &fakeJmap{status: http.StatusUnauthorized}
	srv := fake.server(t)

	client := &Client{SessionURL: srv.URL + "/.well-known/jmap", Username: "me", Password: "secret"}
	err := client.SetPatch(context.Background(), "e-1", map[string]any{"keywords/$seen": true})
	if err == nil {
		t.Fatal("a 401 was accepted")
	}
	if _, refused := asRefused(err); refused {
		t.Fatalf("a 401 was recorded as a refusal about one message: %v", err)
	}
}

// TestTokenAuthSendsThePasswordAsABearer: Fastmail's shape is an API token that is
// the whole credential, so there is no username to send.
func TestTokenAuthSendsThePasswordAsABearer(t *testing.T) {
	fake := &fakeJmap{}
	srv := fake.server(t)

	client := &Client{SessionURL: srv.URL + "/.well-known/jmap", Username: "ignored", Password: "api-token", TokenAuth: true}
	if err := client.SetPatch(context.Background(), "e-1", map[string]any{"keywords/$seen": true}); err != nil {
		t.Fatalf("set patch: %v", err)
	}
	if want := "Bearer api-token"; fake.auth[0] != want {
		t.Fatalf("authorization = %q, want %q", fake.auth[0], want)
	}
}
