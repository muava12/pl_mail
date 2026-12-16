//go:build integration

package main

import (
	"context"
	"fmt"
	"testing"

	"github.com/muava12/pl_mail/server/internal/testdb"
)

// The two push methods over the real /jmap/api/ route, against real rows: the
// router carries PushSubscription/* to internal/push, a create that names a
// private endpoint is refused there, and a destroy removes the row the person
// owns (#217).
//
// The delivery behind a change is proved in internal/push against a local
// endpoint, and the composition that calls it in cmd/plmail's own unit test. What
// this file proves is that a JMAP client reaches all of it.

func TestPushSubscriptionOverTheJMAPRoute(t *testing.T) {
	t.Setenv("DATABASE_URL", testdb.DSN(t))

	st := openScopeStore(t)
	defer st.Close()

	user := newScopeUser(t, st, "t217-push", true)
	srv := newScopeServer(t)

	// A subscription the person already holds, written the way the store writes
	// one, so the get path has a row that is not a loopback endpoint.
	var id int32
	if err := st.DB().QueryRow(context.Background(), `
		INSERT INTO jmap_push_subscription
			(usr_id, device_client_id, transport, url, fcm_token, types, verified,
			 failure_count, created_at, updated_at)
		VALUES ($1, 'pixel', 'unifiedpush', 'https://ntfy.example.com/topic', 'enc:v1:c2VhbGVk',
		        '["Email"]'::json, true, 0, now(), now())
		RETURNING id`, user.userID).Scan(&id); err != nil {
		t.Fatalf("insert a subscription: %v", err)
	}

	_, answer := callJMAPWithArgs(t, srv, user, "PushSubscription/get", `{"ids":null}`)
	list, _ := answer.value["list"].([]any)
	if len(list) != 1 {
		t.Fatalf("list = %v, want the one subscription", answer.value["list"])
	}
	object, _ := list[0].(map[string]any)
	if object["id"] != fmt.Sprint(id) || object["transport"] != "unifiedpush" {
		t.Fatalf("the row came back as %v", object)
	}
	if _, leaked := object["token"]; leaked {
		t.Fatalf("the answer carries the token: %v", object)
	}

	// A create that names the box's own loopback is refused, and the sentence comes
	// from the endpoint policy rather than from a database fault.
	_, answer = callJMAPWithArgs(t, srv, user, "PushSubscription/set", `{"create":{"c1":{
		"deviceClientId":"phone","url":"https://127.0.0.1/topic","token":"tk_phone"}}}`)
	notCreated, _ := answer.value["notCreated"].(map[string]any)
	refusal, _ := notCreated["c1"].(map[string]any)
	if refusal == nil || refusal["type"] != "invalidProperties" {
		t.Fatalf("notCreated = %v, want invalidProperties for a loopback endpoint", answer.value["notCreated"])
	}
	if description, _ := refusal["description"].(string); description == "" {
		t.Fatalf("the refusal carries no sentence: %v", refusal)
	}

	// A plain http endpoint is refused for the other half of the same rule.
	_, answer = callJMAPWithArgs(t, srv, user, "PushSubscription/set", `{"create":{"c1":{
		"deviceClientId":"phone","url":"http://ntfy.example.com/topic","token":"tk_phone"}}}`)
	notCreated, _ = answer.value["notCreated"].(map[string]any)
	if _, refused := notCreated["c1"]; !refused {
		t.Fatalf("notCreated = %v, want http refused", answer.value["notCreated"])
	}

	// Nothing above was stored: one device, and it is the row this test wrote.
	var devices int
	if err := st.DB().QueryRow(context.Background(),
		`SELECT count(*) FROM jmap_push_subscription WHERE usr_id = $1`, user.userID).Scan(&devices); err != nil {
		t.Fatalf("count the rows: %v", err)
	}
	if devices != 1 {
		t.Fatalf("%d rows after two refused creates, want the 1 this test wrote", devices)
	}

	// The destroy removes it, and the row is gone on the next get.
	_, answer = callJMAPWithArgs(t, srv, user, "PushSubscription/set",
		fmt.Sprintf(`{"destroy":[%q]}`, fmt.Sprint(id)))
	destroyed, _ := answer.value["destroyed"].([]any)
	if len(destroyed) != 1 {
		t.Fatalf("destroyed = %v, want the id", answer.value["destroyed"])
	}

	_, answer = callJMAPWithArgs(t, srv, user, "PushSubscription/get", `{}`)
	if list, _ := answer.value["list"].([]any); len(list) != 0 {
		t.Fatalf("list = %v after the destroy, want it empty", answer.value["list"])
	}

	// And a method this package does not answer is still unknownMethod, so the
	// router did not swallow the family.
	_, answer = callJMAPWithArgs(t, srv, user, "PushSubscription/query", `{}`)
	if answer.value["type"] != "unknownMethod" {
		t.Fatalf("type = %v, want unknownMethod", answer.value["type"])
	}
}
