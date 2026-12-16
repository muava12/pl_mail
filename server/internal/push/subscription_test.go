package push

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"strings"
	"testing"

	"github.com/muava12/pl_mail/server/internal/enc"
	"github.com/muava12/pl_mail/server/internal/store"
)

// PushSubscription/set and PushSubscription/get, over a fake table: what a create
// stores, what a refusal says, and what a destroy removes (#217).
//
// The endpoint policy is the guard's, so the refusal cases here are the same rules
// guard_test.go proves one range at a time: this file checks that a refused
// endpoint never becomes a row.

// fakeSubscriptions is the table the two methods read and write.
type fakeSubscriptions struct {
	rows   map[int32]store.PushSubscription
	nextID int32
}

func newFakeSubscriptions() *fakeSubscriptions {
	return &fakeSubscriptions{rows: map[int32]store.PushSubscription{}, nextID: 1}
}

func (f *fakeSubscriptions) SavePushSubscription(ctx context.Context, sub store.PushSubscription) (store.PushSubscription, error) {
	for id, row := range f.rows {
		if row.UserID == sub.UserID && row.DeviceClientID == sub.DeviceClientID {
			sub.ID = id
			sub.Verified = true
			f.rows[id] = sub
			return sub, nil
		}
	}
	sub.ID = f.nextID
	f.nextID++
	f.rows[sub.ID] = sub
	return sub, nil
}

func (f *fakeSubscriptions) PushSubscriptionsByUser(ctx context.Context, userID int32) ([]store.PushSubscription, error) {
	var out []store.PushSubscription
	for id := int32(1); id < f.nextID; id++ {
		if row, ok := f.rows[id]; ok && row.UserID == userID {
			out = append(out, row)
		}
	}
	return out, nil
}

func (f *fakeSubscriptions) DestroyPushSubscription(ctx context.Context, userID, id int32) (bool, error) {
	row, ok := f.rows[id]
	if !ok || row.UserID != userID {
		return false, nil
	}
	delete(f.rows, id)
	return true, nil
}

// publicResolver is the guard a create is validated against: every name answers
// with the public address, so the test is about the method and not about DNS.
func publicResolver() *Guard {
	return &Guard{
		Lookup: func(ctx context.Context, host string) ([]netip.Addr, error) {
			return []netip.Addr{publicAddr}, nil
		},
	}
}

func testHandler(subscriptions SubscriptionStore) *Handler {
	return &Handler{
		Store:  subscriptions,
		Guard:  publicResolver(),
		UserID: 7,
		Seal: func(token string) (string, error) {
			key, err := enc.KeyFromEnv()
			if err != nil {
				return "", err
			}
			return enc.Seal(token, key)
		},
	}
}

// call runs one method and decodes its answer.
func call(t *testing.T, handler *Handler, method, args string) map[string]any {
	t.Helper()

	result, err := handler.HandleContext(context.Background(), method, json.RawMessage(args))
	if err != nil {
		t.Fatalf("%s: %v", method, err)
	}

	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatalf("%s: encode the answer: %v", method, err)
	}

	var answer map[string]any
	if err := json.Unmarshal(encoded, &answer); err != nil {
		t.Fatalf("%s: decode the answer: %v", method, err)
	}
	return answer
}

// refusal is the notCreated entry of the one create id a call sent.
func refusal(t *testing.T, answer map[string]any, creationID string) (string, string) {
	t.Helper()

	notCreated, _ := answer["notCreated"].(map[string]any)
	entry, ok := notCreated[creationID].(map[string]any)
	if !ok {
		t.Fatalf("the create was not refused: %v", answer)
	}
	return fmt.Sprint(entry["type"]), fmt.Sprint(entry["description"])
}

func TestCreateStoresTheEndpointWithASealedToken(t *testing.T) {
	subscriptions := newFakeSubscriptions()
	handler := testHandler(subscriptions)

	answer := call(t, handler, MethodSet, `{"create":{"c1":{
		"deviceClientId":"pixel",
		"url":"https://ntfy.example.com/my-topic",
		"token":"tk_phone"}}}`)

	created, _ := answer["created"].(map[string]any)
	object, ok := created["c1"].(map[string]any)
	if !ok {
		t.Fatalf("created = %v, want the new subscription's id", answer["created"])
	}
	if object["id"] != "1" {
		t.Fatalf("id = %v, want 1", object["id"])
	}

	row, ok := subscriptions.rows[1]
	if !ok {
		t.Fatal("no row was stored")
	}
	if row.Transport != store.PushTransportUnifiedPush {
		t.Fatalf("transport = %q, want %q", row.Transport, store.PushTransportUnifiedPush)
	}
	if row.URL != "https://ntfy.example.com/my-topic" {
		t.Fatalf("url = %q", row.URL)
	}
	if !row.Verified {
		t.Fatal("the row is not verified, so nothing would ever be delivered to it")
	}
	if !enc.HasPrefix(row.SealedToken) {
		t.Fatalf("the token is stored as %q, want a sealed value", row.SealedToken)
	}
	opened, err := enc.Open(row.SealedToken)
	if err != nil || opened != "tk_phone" {
		t.Fatalf("the stored token opens to %q, %v; want the token the client sent", opened, err)
	}
}

// A create that names an endpoint this server must not POST to is refused, and no
// row is written: the refusal is the point, so the test checks the type and the
// sentence, not only the failure.
func TestCreateRefusesAnEndpointTheGuardRefuses(t *testing.T) {
	refused := []struct {
		name string
		url  string
		want string
	}{
		{"loopback", "https://127.0.0.1/topic", "loopback"},
		{"private 10/8", "https://10.0.0.5/topic", "private"},
		{"link-local, the metadata address", "https://169.254.169.254/latest", "link-local"},
		{"a private name", "https://ntfy.internal/topic", "private"},
		{"plain http", "http://ntfy.sh/topic", "https"},
		{"a non-standard port", "https://ntfy.sh:8443/topic", "8443"},
	}

	for _, c := range refused {
		t.Run(c.name, func(t *testing.T) {
			subscriptions := newFakeSubscriptions()
			// One name answers with a private address; every other name is public.
			handler := testHandler(subscriptions)
			handler.Guard = &Guard{Lookup: func(ctx context.Context, host string) ([]netip.Addr, error) {
				if host == "ntfy.internal" {
					return []netip.Addr{netip.MustParseAddr("10.0.0.5")}, nil
				}
				return []netip.Addr{publicAddr}, nil
			}}

			answer := call(t, handler, MethodSet, fmt.Sprintf(
				`{"create":{"c1":{"deviceClientId":"pixel","url":%q,"token":"tk_phone"}}}`, c.url))

			typ, description := refusal(t, answer, "c1")
			if typ != codeInvalidProperties {
				t.Fatalf("type = %q, want %q", typ, codeInvalidProperties)
			}
			if !strings.Contains(description, c.want) {
				t.Fatalf("description = %q, want it to name %q", description, c.want)
			}
			if len(subscriptions.rows) != 0 {
				t.Fatalf("a refused endpoint was stored: %v", subscriptions.rows)
			}
		})
	}
}

// The token is required: it is the credential the distributor verifies, and a row
// without one would be a POST nobody authenticates.
func TestCreateRequiresATokenAndADevice(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"no token", `{"deviceClientId":"pixel","url":"https://ntfy.sh/t"}`, `"token" is required`},
		{"empty token", `{"deviceClientId":"pixel","url":"https://ntfy.sh/t","token":""}`, `"token" is required`},
		{"no device", `{"url":"https://ntfy.sh/t","token":"tk"}`, `"deviceClientId" is required`},
		{"no url", `{"deviceClientId":"pixel","token":"tk"}`, `"url" is required`},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			subscriptions := newFakeSubscriptions()
			answer := call(t, testHandler(subscriptions), MethodSet,
				fmt.Sprintf(`{"create":{"c1":%s}}`, c.body))

			_, description := refusal(t, answer, "c1")
			if !strings.Contains(description, c.want) {
				t.Fatalf("description = %q, want it to say %q", description, c.want)
			}
		})
	}
}

// One device, one row: registering again with the same deviceClientId replaces the
// endpoint, and the failure count that retired the old one does not survive.
func TestCreateReplacesTheRowOfTheSameDevice(t *testing.T) {
	subscriptions := newFakeSubscriptions()
	subscriptions.rows[1] = store.PushSubscription{
		ID: 1, UserID: 7, DeviceClientID: "pixel", URL: "https://old.example.com/t",
		Transport: store.PushTransportUnifiedPush, FailureCount: MaxFailures,
	}
	subscriptions.nextID = 2

	answer := call(t, testHandler(subscriptions), MethodSet,
		`{"create":{"c1":{"deviceClientId":"pixel","url":"https://ntfy.example.com/new","token":"tk_phone"}}}`)

	created, _ := answer["created"].(map[string]any)
	if _, ok := created["c1"]; !ok {
		t.Fatalf("created = %v, want the replacement", answer["created"])
	}
	if len(subscriptions.rows) != 1 {
		t.Fatalf("%d rows for one device, want 1", len(subscriptions.rows))
	}
	if row := subscriptions.rows[1]; row.URL != "https://ntfy.example.com/new" {
		t.Fatalf("url = %q, want the new endpoint", row.URL)
	}
}

func TestDestroyRemovesTheRowAndReportsAnUnknownID(t *testing.T) {
	subscriptions := newFakeSubscriptions()
	subscriptions.rows[1] = store.PushSubscription{ID: 1, UserID: 7, DeviceClientID: "pixel"}
	subscriptions.nextID = 2
	handler := testHandler(subscriptions)

	answer := call(t, handler, MethodSet, `{"destroy":["1"]}`)
	if destroyed, _ := answer["destroyed"].([]any); len(destroyed) != 1 || destroyed[0] != "1" {
		t.Fatalf("destroyed = %v, want [\"1\"]", answer["destroyed"])
	}
	if len(subscriptions.rows) != 0 {
		t.Fatalf("the row survived the destroy: %v", subscriptions.rows)
	}

	answer = call(t, handler, MethodSet, `{"destroy":["1"]}`)
	notDestroyed, _ := answer["notDestroyed"].(map[string]any)
	entry, ok := notDestroyed["1"].(map[string]any)
	if !ok || entry["type"] != codeNotFound {
		t.Fatalf("notDestroyed = %v, want notFound for the id that is gone", answer["notDestroyed"])
	}
}

// An update is refused rather than half-supported: where a payload goes is what the
// subscription is, so moving a device is a new create.
func TestUpdateIsRefused(t *testing.T) {
	subscriptions := newFakeSubscriptions()
	subscriptions.rows[1] = store.PushSubscription{ID: 1, UserID: 7, DeviceClientID: "pixel"}
	subscriptions.nextID = 2

	answer := call(t, testHandler(subscriptions), MethodSet,
		`{"update":{"1":{"url":"https://elsewhere.example.com/t"}}}`)

	notUpdated, _ := answer["notUpdated"].(map[string]any)
	entry, ok := notUpdated["1"].(map[string]any)
	if !ok || entry["type"] != codeInvalidPatch {
		t.Fatalf("notUpdated = %v, want invalidPatch", answer["notUpdated"])
	}
}

// The get answer never carries the token: echoing it back would let anyone who can
// read one response forge a delivery to that device.
func TestGetListsTheRowsWithoutTheToken(t *testing.T) {
	subscriptions := newFakeSubscriptions()
	handler := testHandler(subscriptions)
	call(t, handler, MethodSet, `{"create":{"c1":{
		"deviceClientId":"pixel","url":"https://ntfy.example.com/t","token":"tk_phone",
		"expires":"2027-01-02T15:04:05Z"}}}`)

	answer := call(t, handler, MethodGet, `{"ids":null}`)
	list, _ := answer["list"].([]any)
	if len(list) != 1 {
		t.Fatalf("list = %v, want the one subscription", answer["list"])
	}

	object, _ := list[0].(map[string]any)
	for _, forbidden := range []string{"token", "verificationCode", "keys"} {
		if _, ok := object[forbidden]; ok {
			t.Fatalf("the answer carries %q: %v", forbidden, object)
		}
	}
	if object["url"] != "https://ntfy.example.com/t" {
		t.Fatalf("url = %v, want the endpoint the client registered", object["url"])
	}
	if object["transport"] != store.PushTransportUnifiedPush {
		t.Fatalf("transport = %v, want %q", object["transport"], store.PushTransportUnifiedPush)
	}
	if object["expires"] != "2027-01-02T15:04:05Z" {
		t.Fatalf("expires = %v, want the value the client asked for", object["expires"])
	}
	if object["disabled"] != false || object["failureCount"] != float64(0) {
		t.Fatalf("disabled = %v after %v failures, want an enabled row", object["disabled"], object["failureCount"])
	}
}

// A retired row stays in the list, and says so: the app has to be able to tell that
// its distributor dropped the topic from that it never registered.
func TestGetShowsARetiredSubscriptionAsDisabled(t *testing.T) {
	subscriptions := newFakeSubscriptions()
	subscriptions.rows[1] = store.PushSubscription{
		ID: 1, UserID: 7, DeviceClientID: "pixel", URL: "https://ntfy.example.com/t",
		Transport: store.PushTransportUnifiedPush, FailureCount: MaxFailures,
	}
	subscriptions.nextID = 2

	answer := call(t, testHandler(subscriptions), MethodGet, `{}`)
	list, _ := answer["list"].([]any)
	if len(list) != 1 {
		t.Fatalf("list = %v, want the retired row", answer["list"])
	}
	object, _ := list[0].(map[string]any)
	if object["disabled"] != true {
		t.Fatalf("disabled = %v, want true at %d failures", object["disabled"], MaxFailures)
	}
}

// A get naming an id this person does not hold answers notFound for that id, and a
// row of somebody else's is not in the list either.
func TestGetAnswersNotFoundForAnIDThatIsNotTheirs(t *testing.T) {
	subscriptions := newFakeSubscriptions()
	subscriptions.rows[1] = store.PushSubscription{ID: 1, UserID: 7, DeviceClientID: "pixel"}
	subscriptions.rows[2] = store.PushSubscription{ID: 2, UserID: 9, DeviceClientID: "other"}
	subscriptions.nextID = 3

	answer := call(t, testHandler(subscriptions), MethodGet, `{"ids":["1","2","99"]}`)
	list, _ := answer["list"].([]any)
	if len(list) != 1 {
		t.Fatalf("list = %v, want only this person's row", answer["list"])
	}
	notFound, _ := answer["notFound"].([]any)
	if len(notFound) != 2 || notFound[0] != "2" || notFound[1] != "99" {
		t.Fatalf("notFound = %v, want the other person's row and the unknown id", answer["notFound"])
	}
}

func TestAnUnknownPushMethodIsRefused(t *testing.T) {
	_, err := testHandler(newFakeSubscriptions()).HandleContext(context.Background(), "PushSubscription/query", nil)
	if err == nil {
		t.Fatal("PushSubscription/query was answered, want unknownMethod")
	}

	typed, ok := err.(*MethodError)
	if !ok || typed.Type != codeUnknownMethod {
		t.Fatalf("error = %v, want an unknownMethod MethodError", err)
	}
}
