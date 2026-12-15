package graph

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// fakeGraph is a server that answers the two calls the write-back makes from a
// script, and remembers what it was asked.
type fakeGraph struct {
	status int
	body   string

	bodies   [][]byte
	address  []string
	bearer   []string
	method   []string
	requests int
}

func (f *fakeGraph) server(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.requests++
		f.method = append(f.method, r.Method)
		f.address = append(f.address, r.URL.Path)
		f.bearer = append(f.bearer, r.Header.Get("Authorization"))

		raw, _ := io.ReadAll(io.LimitReader(r.Body, 64<<10))
		f.bodies = append(f.bodies, raw)

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(f.status)
		_, _ = io.WriteString(w, f.body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestSetStateAssertsBothBooleans: the PATCH is the whole of Exchange's answer for
// read and starred state, so a request that carried one of them would leave the
// other where it was and the marker would clear on a half-done change.
func TestSetStateAssertsBothBooleans(t *testing.T) {
	fake := &fakeGraph{status: http.StatusOK, body: `{"id":"g-1"}`}
	client := &Client{Base: fake.server(t).URL, Token: "token-abc"}

	if err := client.SetState(context.Background(), "g-1", true, true); err != nil {
		t.Fatalf("set state: %v", err)
	}

	if fake.requests != 1 || fake.method[0] != http.MethodPatch {
		t.Fatalf("asked %d times with %v, want one PATCH", fake.requests, fake.method)
	}
	if want := "/v1.0/me/messages/g-1"; fake.address[0] != want {
		t.Fatalf("address = %q, want %q", fake.address[0], want)
	}
	if want := "Bearer token-abc"; fake.bearer[0] != want {
		t.Fatalf("authorization = %q, want %q", fake.bearer[0], want)
	}
	var body struct {
		IsRead bool `json:"isRead"`
		Flag   struct {
			FlagStatus string `json:"flagStatus"`
		} `json:"flag"`
	}
	if err := json.Unmarshal(fake.bodies[0], &body); err != nil {
		t.Fatalf("the body is not a message request: %q", string(fake.bodies[0]))
	}
	if !body.IsRead || body.Flag.FlagStatus != "flagged" {
		t.Fatalf("body = %q, want isRead true and flagStatus flagged", string(fake.bodies[0]))
	}

	// And the other way round: unread and unflagged are asserted, not omitted.
	if err := client.SetState(context.Background(), "g-1", false, false); err != nil {
		t.Fatalf("set state again: %v", err)
	}
	if err := json.Unmarshal(fake.bodies[1], &body); err != nil {
		t.Fatalf("the second body is not a message request: %q", string(fake.bodies[1]))
	}
	if body.IsRead || body.Flag.FlagStatus != "notFlagged" {
		t.Fatalf("second body = %q, want isRead false and flagStatus notFlagged", string(fake.bodies[1]))
	}
}

// TestMoveNamesTheDestinationAndKeepsTheNewID: a mailbox without immutable-id
// support answers a move with a new id, and the pass has to keep it or the next
// patch in the same account 404s.
func TestMoveNamesTheDestinationAndKeepsTheNewID(t *testing.T) {
	fake := &fakeGraph{status: http.StatusCreated, body: `{"id":"g-1-after"}`}
	client := &Client{Base: fake.server(t).URL, Token: "token-abc"}

	moved, err := client.Move(context.Background(), "g-1", "deleteditems")
	if err != nil {
		t.Fatalf("move: %v", err)
	}
	if moved != "g-1-after" {
		t.Fatalf("id after the move = %q, want the one Graph answered", moved)
	}
	if want := "/v1.0/me/messages/g-1/move"; fake.address[0] != want {
		t.Fatalf("address = %q, want %q", fake.address[0], want)
	}
	var body struct {
		DestinationID string `json:"destinationId"`
	}
	if err := json.Unmarshal(fake.bodies[0], &body); err != nil {
		t.Fatalf("the body is not a move request: %q", string(fake.bodies[0]))
	}
	if body.DestinationID != "deleteditems" {
		t.Fatalf("destination = %q, want deleteditems", body.DestinationID)
	}
}

// TestMoveWithoutAnIDKeepsTheOldOne: an answer that names no id says nothing about
// the message's address, so the old one stands rather than becoming "".
func TestMoveWithoutAnIDKeepsTheOldOne(t *testing.T) {
	fake := &fakeGraph{status: http.StatusOK, body: `{}`}
	client := &Client{Base: fake.server(t).URL, Token: "token-abc"}

	moved, err := client.Move(context.Background(), "g-2", "archive")
	if err != nil {
		t.Fatalf("move: %v", err)
	}
	if moved != "g-2" {
		t.Fatalf("id after a move with no answer = %q, want the old one", moved)
	}
}

// TestUnauthorizedIsNotARefusal: a 401 is this server's token, not a decision about
// the message. It must end the pass so every marker stays, because a refusal would
// record one sentence per message and clear nothing.
func TestUnauthorizedIsNotARefusal(t *testing.T) {
	fake := &fakeGraph{status: http.StatusUnauthorized,
		body: `{"error":{"code":"InvalidAuthenticationToken","message":"Access token has expired or is not yet valid."}}`}
	client := &Client{Base: fake.server(t).URL, Token: "token-abc"}

	err := client.SetState(context.Background(), "g-1", true, false)
	if err == nil {
		t.Fatal("a 401 was accepted")
	}
	if _, refused := asRefused(err); refused {
		t.Fatalf("a 401 was recorded as a refusal about one message: %v", err)
	}
	if want := "Microsoft Graph: InvalidAuthenticationToken: Access token has expired or is not yet valid."; err.Error() != want {
		t.Fatalf("error = %q, want %q", err, want)
	}
}

// TestRefusalIsTheProvidersOwnSentence: a 404 is a decision about this message, and
// the sentence the person reads has to be Graph's, not one this port wrote.
func TestRefusalIsTheProvidersOwnSentence(t *testing.T) {
	fake := &fakeGraph{status: http.StatusNotFound,
		body: `{"error":{"code":"ErrorItemNotFound","message":"The specified object was not found in the store."}}`}
	client := &Client{Base: fake.server(t).URL, Token: "token-abc"}

	err := client.SetState(context.Background(), "g-1", true, false)
	refused, ok := asRefused(err)
	if !ok {
		t.Fatalf("a 404 was not recorded as a refusal: %v", err)
	}
	if want := "ErrorItemNotFound: The specified object was not found in the store."; refused.Error() != want {
		t.Fatalf("refusal = %q, want %q", refused.Error(), want)
	}
}

// TestAnAnswerWithNoBodyStillSaysWhatHappened: Exchange answers some faults with a
// status and nothing else, and a sentence with no reason in it is better than an
// empty one.
func TestAnAnswerWithNoBodyStillSaysWhatHappened(t *testing.T) {
	fake := &fakeGraph{status: http.StatusForbidden}
	client := &Client{Base: fake.server(t).URL, Token: "token-abc"}

	_, err := client.Move(context.Background(), "g-1", "archive")
	refused, ok := asRefused(err)
	if !ok {
		t.Fatalf("a 403 with no body was not recorded as a refusal: %v", err)
	}
	if want := "Microsoft Graph answered 403 and gave no reason"; refused.Error() != want {
		t.Fatalf("refusal = %q, want %q", refused.Error(), want)
	}
}
