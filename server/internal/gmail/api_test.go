package gmail

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The Gmail write-back's wire (#225).
//
// These tests need no database: what they prove is the request Gmail receives, the
// sentence it answers, and which of its answers stop the pass. The pass itself —
// which message gets a call, and whether the marker clears — is proved against a
// real database in pusher_integration_test.go.

// fakeGmail is a server that answers the one call the write-back makes from a
// script, and remembers what it was asked.
type fakeGmail struct {
	status int
	body   string
	fail   bool

	bodies   []modifyRequest
	address  []string
	bearer   []string
	method   []string
	requests int
}

func (f *fakeGmail) server(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.requests++
		f.method = append(f.method, r.Method)
		f.address = append(f.address, r.URL.Path)
		f.bearer = append(f.bearer, r.Header.Get("Authorization"))

		raw, _ := io.ReadAll(io.LimitReader(r.Body, 64<<10))
		var body modifyRequest
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Errorf("the request body is not a modify request: %q", string(raw))
		}
		f.bodies = append(f.bodies, body)

		if f.fail {
			// A dead connection, not an answer: the pass must stop rather than
			// record a refusal per pending message.
			hijackAndClose(t, w)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(f.status)
		_, _ = io.WriteString(w, f.body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// hijackAndClose drops the connection without a response.
func hijackAndClose(t *testing.T, w http.ResponseWriter) {
	t.Helper()
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		t.Fatal("the test server cannot drop a connection")
	}
	conn, _, err := hijacker.Hijack()
	if err != nil {
		t.Fatalf("hijack: %v", err)
	}
	_ = conn.Close()
}

// TestModifyAssertsTheLabels: one call, the message's own id in the path, the token
// on the request, and both halves of the label set asserted.
func TestModifyAssertsTheLabels(t *testing.T) {
	fake := &fakeGmail{status: http.StatusOK, body: `{"id":"g-1"}`}
	srv := fake.server(t)

	client := &Client{Base: srv.URL, Token: "token-abc"}
	if err := client.Modify(context.Background(), "g-1", []string{LabelTrash}, []string{LabelInbox}); err != nil {
		t.Fatalf("modify: %v", err)
	}

	if fake.requests != 1 {
		t.Fatalf("requests = %d, want 1", fake.requests)
	}
	if got, want := fake.address[0], "/gmail/v1/users/me/messages/g-1/modify"; got != want {
		t.Fatalf("address = %q, want %q", got, want)
	}
	if fake.method[0] != http.MethodPost {
		t.Fatalf("method = %q, want POST", fake.method[0])
	}
	if got, want := fake.bearer[0], "Bearer token-abc"; got != want {
		t.Fatalf("authorization = %q, want %q", got, want)
	}
	if add := fake.bodies[0].AddLabelIDs; len(add) != 1 || add[0] != LabelTrash {
		t.Fatalf("addLabelIds = %v, want [TRASH]", add)
	}
	if remove := fake.bodies[0].RemoveLabelIDs; len(remove) != 1 || remove[0] != LabelInbox {
		t.Fatalf("removeLabelIds = %v, want [INBOX]", remove)
	}
}

// TestModifyWithNoLabelsAsksNothing: a message that is already the way local truth
// says it is costs no call, so a repeated pass cannot become a request per message.
func TestModifyWithNoLabelsAsksNothing(t *testing.T) {
	fake := &fakeGmail{status: http.StatusOK}
	srv := fake.server(t)

	client := &Client{Base: srv.URL, Token: "token-abc"}
	if err := client.Modify(context.Background(), "g-1", nil, nil); err != nil {
		t.Fatalf("modify: %v", err)
	}
	if fake.requests != 0 {
		t.Fatalf("requests = %d, want 0", fake.requests)
	}
}

// TestRefusalCarriesGmailsOwnSentence: a 403 is Gmail's decision about this
// message, and its sentence is what the person reads — not the status code.
func TestRefusalCarriesGmailsOwnSentence(t *testing.T) {
	fake := &fakeGmail{status: http.StatusForbidden,
		body: `{"error":{"code":403,"message":"Message not found.","status":"PERMISSION_DENIED"}}`}
	srv := fake.server(t)

	client := &Client{Base: srv.URL, Token: "token-abc"}
	err := client.Modify(context.Background(), "g-1", []string{LabelStarred}, nil)

	refused, ok := asRefused(err)
	if !ok {
		t.Fatalf("a 403 answered %v, want a refusal", err)
	}
	if refused.Sentence != "Message not found." {
		t.Fatalf("sentence = %q, want Gmail's own words", refused.Sentence)
	}
}

// TestARefusedTokenEndsThePass: a 401 is this server's token and not a decision
// about the message, so it must not be recorded as a refusal: the marker would
// stay set and every tick would report one more sentence nobody can act on.
func TestARefusedTokenEndsThePass(t *testing.T) {
	fake := &fakeGmail{status: http.StatusUnauthorized,
		body: `{"error":{"code":401,"message":"Invalid Credentials","status":"UNAUTHENTICATED"}}`}
	srv := fake.server(t)

	client := &Client{Base: srv.URL, Token: "stale"}
	err := client.Modify(context.Background(), "g-1", nil, []string{LabelUnread})

	if _, ok := asRefused(err); ok {
		t.Fatalf("a 401 was treated as a refusal about one message: %v", err)
	}
	if err == nil || !strings.Contains(err.Error(), "Invalid Credentials") {
		t.Fatalf("error = %v, want Gmail's sentence", err)
	}
}

// TestAnUnreachableGmailIsNotARefusal: a dropped connection says nothing about the
// message, so the pass stops instead of recording a refusal for every marker.
func TestAnUnreachableGmailIsNotARefusal(t *testing.T) {
	fake := &fakeGmail{fail: true}
	srv := fake.server(t)

	client := &Client{Base: srv.URL, Token: "token-abc"}
	err := client.Modify(context.Background(), "g-1", nil, []string{LabelUnread})

	if err == nil {
		t.Fatal("a dropped connection answered no error")
	}
	if _, ok := asRefused(err); ok {
		t.Fatalf("a dropped connection was treated as a refusal: %v", err)
	}
}

// TestFlagLabelsAssertBothHalves: read means UNREAD is absent, starred means
// STARRED is present, and both halves always go, so the server converges whichever
// way it was.
func TestFlagLabelsAssertBothHalves(t *testing.T) {
	cases := []struct {
		name    string
		seen    bool
		starred bool
		add     []string
		remove  []string
	}{
		{"unread and unstarred", false, false, []string{LabelUnread}, []string{LabelStarred}},
		{"read and starred", true, true, []string{LabelStarred}, []string{LabelUnread}},
		{"read only", true, false, nil, []string{LabelUnread, LabelStarred}},
		{"starred only", false, true, []string{LabelUnread, LabelStarred}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			add, remove := flagLabels(c.seen, c.starred)
			if !sameSet(add, c.add) {
				t.Errorf("add = %v, want %v", add, c.add)
			}
			if !sameSet(remove, c.remove) {
				t.Errorf("remove = %v, want %v", remove, c.remove)
			}
		})
	}
}

// sameSet compares two label lists as sets: the order the two halves are built in
// is not what either of them means.
func sameSet(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	seen := map[string]bool{}
	for _, label := range got {
		seen[label] = true
	}
	for _, label := range want {
		if !seen[label] {
			return false
		}
	}
	return true
}
