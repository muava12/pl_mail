//go:build integration

package store

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// The push subscription rows and their delivery log, against the frozen tables
// (#217). What a create leaves behind, which rows a delivery pass picks, and how a
// failure count retires one without deleting it.
//
// Every deviceClientId here is unique to its test: the database under test is
// shared with the other packages of the run, so a row this file writes must never
// be one another test counts.

func pushSubscription(t *testing.T, userID int32, device string) PushSubscription {
	t.Helper()

	expires := time.Now().Add(24 * time.Hour).UTC().Truncate(time.Second)
	return PushSubscription{
		UserID:         userID,
		DeviceClientID: device,
		Transport:      PushTransportUnifiedPush,
		URL:            "https://ntfy.example.com/" + device,
		SealedToken:    "enc:v1:c2VhbGVk",
		Types:          []string{"Email", "Mailbox"},
		Expires:        &expires,
		Verified:       true,
	}
}

// savePushSubscription stores one row and fails the test when it cannot.
func savePushSubscription(t *testing.T, s *Store, sub PushSubscription) PushSubscription {
	t.Helper()

	saved, err := s.SavePushSubscription(context.Background(), sub)
	if err != nil {
		t.Fatalf("SavePushSubscription: %v", err)
	}
	return saved
}

func TestPushSubscriptionIsOneRowPerDevice(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	userID := fixtureUser(t, s, `["ROLE_USER"]`)

	first := savePushSubscription(t, s, pushSubscription(t, userID, "push-store-device-1"))
	if first.ID == 0 || !first.Verified || first.FailureCount != 0 {
		t.Fatalf("first row = %+v, want a verified row with no failures", first)
	}
	if len(first.Types) != 2 || first.Types[0] != "Email" {
		t.Fatalf("types = %v, want the filter the client asked for", first.Types)
	}
	if first.Expires == nil || !first.Expires.After(time.Now()) {
		t.Fatalf("expires = %v, want the value that was written", first.Expires)
	}

	// The same device registers again, at a new address, after ten failures: one
	// row, the new address, and a count that starts over.
	if _, err := s.FailPushDelivery(ctx, first.ID); err != nil {
		t.Fatalf("FailPushDelivery: %v", err)
	}
	replacement := pushSubscription(t, userID, "push-store-device-1")
	replacement.URL = "https://ntfy.example.com/moved"

	second := savePushSubscription(t, s, replacement)
	if second.ID != first.ID {
		t.Fatalf("id = %d, want the row the device already had (%d)", second.ID, first.ID)
	}
	if second.URL != "https://ntfy.example.com/moved" {
		t.Fatalf("url = %q, want the new endpoint", second.URL)
	}
	if second.FailureCount != 0 {
		t.Fatalf("failures = %d, want the count reset by the new registration", second.FailureCount)
	}

	rows, err := s.PushSubscriptionsByUser(ctx, userID)
	if err != nil {
		t.Fatalf("PushSubscriptionsByUser: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("%d rows for one device, want 1", len(rows))
	}
}

// The expiry is an instant, not a wall clock: a client may send it with any RFC
// 3339 offset, and the column holds UTC. Stored as the offset's wall clock, an
// hour-ahead expiry would read as three hours ahead in a +02:00 zone and a
// one-minute-old one as hours in the future, which is the bug this test pins.
func TestPushSubscriptionExpiryIsStoredAsTheInstant(t *testing.T) {
	s := openTestStore(t)
	userID := fixtureUser(t, s, `["ROLE_USER"]`)

	berlin := time.FixedZone("Europe/Berlin", 2*60*60)
	expiry := time.Now().Add(time.Hour).In(berlin).Truncate(time.Second)

	subscription := pushSubscription(t, userID, "push-store-offset")
	subscription.Expires = &expiry
	saved := savePushSubscription(t, s, subscription)

	if saved.Expires == nil {
		t.Fatal("the expiry was stored as NULL")
	}
	if !saved.Expires.Equal(expiry) {
		t.Fatalf("expires = %v, want the instant the client sent (%v)", saved.Expires, expiry)
	}
	if _, offset := saved.Expires.Zone(); offset != 0 {
		t.Fatalf("expires came back in a zone %d seconds off UTC", offset)
	}
}

// The delivery pass's filter is the whole definition of "deliverable": a row that
// is unverified, expired, missing an address, of another transport, or already at
// the failure ceiling is not in it.
func TestDeliverablePushSubscriptionsPicksOnlyLiveEndpoints(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	userID := fixtureUser(t, s, `["ROLE_USER"]`)

	live := savePushSubscription(t, s, pushSubscription(t, userID, "push-store-live"))

	retired := savePushSubscription(t, s, pushSubscription(t, userID, "push-store-retired"))
	if _, err := s.RetirePushSubscription(ctx, retired.ID, MaxFailuresForTest); err != nil {
		t.Fatalf("RetirePushSubscription: %v", err)
	}

	expired := pushSubscription(t, userID, "push-store-expired")
	past := time.Now().Add(-time.Minute)
	expired.Expires = &past
	savePushSubscription(t, s, expired)

	// The three rows the store's own writes do not produce, written here because the
	// filter is the thing under test.
	unverified := savePushSubscription(t, s, pushSubscription(t, userID, "push-store-unverified"))
	if _, err := s.pool.Exec(ctx, `
		UPDATE jmap_push_subscription SET verified = false WHERE id = $1`, unverified.ID); err != nil {
		t.Fatalf("unverify a fixture: %v", err)
	}

	webpush := pushSubscription(t, userID, "push-store-webpush")
	webpush.Transport = "webpush"
	savePushSubscription(t, s, webpush)

	addressed := savePushSubscription(t, s, pushSubscription(t, userID, "push-store-no-url"))
	if _, err := s.pool.Exec(ctx, `UPDATE jmap_push_subscription SET url = NULL WHERE id = $1`, addressed.ID); err != nil {
		t.Fatalf("clear an address: %v", err)
	}

	deliverable, err := s.DeliverablePushSubscriptions(ctx, MaxFailuresForTest)
	if err != nil {
		t.Fatalf("DeliverablePushSubscriptions: %v", err)
	}

	var got []int32
	for _, row := range deliverable {
		if row.UserID == userID {
			got = append(got, row.ID)
		}
	}
	if len(got) != 1 || got[0] != live.ID {
		t.Fatalf("deliverable rows %v, want only the live one (%d)", got, live.ID)
	}
}

// MaxFailuresForTest is the ceiling these tests pass: 10 is the shipping value, and
// naming it here keeps a change to the constant from moving the fixture.
const MaxFailuresForTest int32 = 10

func TestFailuresAreCountedResetAndRetired(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	userID := fixtureUser(t, s, `["ROLE_USER"]`)
	row := savePushSubscription(t, s, pushSubscription(t, userID, "push-store-failures"))

	failures, err := s.FailPushDelivery(ctx, row.ID)
	if err != nil || failures != 1 {
		t.Fatalf("FailPushDelivery = %d, %v; want 1", failures, err)
	}
	failures, err = s.FailPushDelivery(ctx, row.ID)
	if err != nil || failures != 2 {
		t.Fatalf("the second FailPushDelivery = %d, %v; want 2", failures, err)
	}

	if err := s.ConfirmPushDelivery(ctx, row.ID); err != nil {
		t.Fatalf("ConfirmPushDelivery: %v", err)
	}
	after, err := s.PushSubscriptionByID(ctx, userID, row.ID)
	if err != nil || after.FailureCount != 0 {
		t.Fatalf("failures after an accepted delivery = %d, %v; want 0", after.FailureCount, err)
	}

	retired, err := s.RetirePushSubscription(ctx, row.ID, MaxFailuresForTest)
	if err != nil || retired != MaxFailuresForTest {
		t.Fatalf("RetirePushSubscription = %d, %v; want %d", retired, err, MaxFailuresForTest)
	}
	after, err = s.PushSubscriptionByID(ctx, userID, row.ID)
	if err != nil {
		t.Fatalf("PushSubscriptionByID after the retire: %v", err)
	}
	if after.FailureCount != MaxFailuresForTest {
		t.Fatalf("failures after the retire = %d, want %d", after.FailureCount, MaxFailuresForTest)
	}
	if after.URL != row.URL {
		t.Fatalf("the retire changed the address to %q; a retired row keeps what it had", after.URL)
	}
}

func TestAPushSubscriptionBelongsToOneUser(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	owner := fixtureUser(t, s, `["ROLE_USER"]`)
	other := fixtureUser(t, s, `["ROLE_USER"]`)

	row := savePushSubscription(t, s, pushSubscription(t, owner, "push-store-ownership"))

	if _, err := s.PushSubscriptionByID(ctx, other, row.ID); !errors.Is(err, ErrNoSuchPushSubscription) {
		t.Fatalf("another user read the row: %v", err)
	}
	if gone, err := s.DestroyPushSubscription(ctx, other, row.ID); err != nil || gone {
		t.Fatalf("another user destroyed the row: %v, %v", gone, err)
	}
	if gone, err := s.DestroyPushSubscription(ctx, owner, row.ID); err != nil || !gone {
		t.Fatalf("the owner's destroy = %v, %v; want it gone", gone, err)
	}
}

// The delivery log is the record an operator reads: the outcome, the detail, the
// latency, and when. A detail longer than the column is clipped rather than lost.
func TestPushDeliveryRecordsTheAttempt(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	userID := fixtureUser(t, s, `["ROLE_USER"]`)

	detail := strings.Repeat("x", 200)
	if err := s.RecordPushDelivery(ctx, PushDelivery{
		UserID:         userID,
		DeviceClientID: "push-store-delivery",
		Transport:      PushTransportUnifiedPush,
		PayloadType:    PushPayloadStateChange,
		Outcome:        PushDeliveryFailed,
		Detail:         detail,
		LatencyMS:      42,
	}); err != nil {
		t.Fatalf("RecordPushDelivery: %v", err)
	}

	var outcome, stored, payload string
	var latency int32
	var createdAt time.Time
	if err := s.pool.QueryRow(ctx, `
		SELECT outcome, detail, payload_type, latency_ms, created_at
		FROM push_delivery
		WHERE usr_id = $1 AND device_client_id = $2`, userID, "push-store-delivery").
		Scan(&outcome, &stored, &payload, &latency, &createdAt); err != nil {
		t.Fatalf("read the delivery: %v", err)
	}

	if outcome != PushDeliveryFailed {
		t.Fatalf("outcome = %q, want %q", outcome, PushDeliveryFailed)
	}
	if len(stored) != 128 {
		t.Fatalf("detail is %d characters, want it clipped to the column's 128", len(stored))
	}
	if payload != PushPayloadStateChange || latency != 42 || createdAt.IsZero() {
		t.Fatalf("payload %q, latency %d, created %v", payload, latency, createdAt)
	}
}
