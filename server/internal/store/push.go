package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// Push subscriptions and their delivery log, over the frozen tables (#217).
//
// jmap_push_subscription is the reference's own row (PushSubscription.php): a
// device, an address, a type filter, an expiry, a verification state and a
// failure count. Nothing here creates a column, so a row written by this port is
// a row the reference can read. Two things decide what a row holds:
//
//   - transport says which shape it is, and the two are exclusive. This slice
//     writes PushTransportUnifiedPush only: a plain HTTPS endpoint the client
//     owns, no RFC 8291 keys and no VAPID. A row that was a webpush one before
//     is overwritten into the unifiedpush shape, keys included, so a device
//     that moved distributors has one row and not two.
//   - the bearer token the POST carries has no column of its own, so it lives in
//     fcm_token: the one free-text column the schema gives a non-URL secret, and
//     the one the reference already seals there (PushSubscription.php:80-92).
//     It is sealed with internal/enc before it reaches this file, so the store
//     never sees the token and a database dump does not carry it.
//
// push_delivery is the record beside it: one row per attempt, the same four
// outcomes the reference writes (PushDeliveryOutcome.php), so the admin screen
// that already draws that table answers "did my phone get that".
//
// Every write here pairs with internal/push, which owns what the delivery means;
// the statements are here because the rows are store's (#173).

// PushTransportUnifiedPush is the transport column's value for an endpoint that
// speaks UnifiedPush: one HTTPS URL the client registered, and a POST per state
// change. It fits the column's 16 characters, so no migration is needed.
const PushTransportUnifiedPush = "unifiedpush"

// The four words a push_delivery row carries, the reference's own
// (PushDeliveryOutcome::value). Skipped is not a failure and must not be drawn
// as one; subscription-destroyed is the only one that is also the removal of the
// subscription's own right to hear from us again.
const (
	PushDeliveryAccepted   = "accepted"
	PushDeliveryFailed     = "failed"
	PushDeliveryDestroyed  = "subscription-destroyed"
	PushDeliverySkipped    = "skipped"
	PushPayloadStateChange = "StateChange"
)

// ErrNoSuchPushSubscription is an id that names no subscription of this person.
var ErrNoSuchPushSubscription = fmt.Errorf("no such push subscription")

// PushSubscription is one row of jmap_push_subscription, as this slice reads and
// writes it.
//
// SealedToken is the value stored in the fcm_token column, still sealed: the
// caller opens it with internal/enc at the moment it builds the request, and no
// code path here can log or compare a bearer token.
type PushSubscription struct {
	ID             int32
	UserID         int32
	DeviceClientID string
	Transport      string
	URL            string
	SealedToken    string
	// Types is the type filter the client asked for; nil means every type.
	Types        []string
	Expires      *time.Time
	Verified     bool
	FailureCount int32
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// pushSubscriptionColumns is the projection every read below shares, in the
// order pushSubscriptionFrom scans it.
const pushSubscriptionColumns = `
	id, usr_id, device_client_id, transport, COALESCE(url, ''),
	COALESCE(fcm_token, ''), types, expires, verified, failure_count,
	created_at, updated_at`

// pushSubscriptionFrom reads one row of pushSubscriptionColumns.
func pushSubscriptionFrom(row pgx.Row) (PushSubscription, error) {
	var sub PushSubscription
	var types []byte

	if err := row.Scan(&sub.ID, &sub.UserID, &sub.DeviceClientID, &sub.Transport, &sub.URL,
		&sub.SealedToken, &types, &sub.Expires, &sub.Verified, &sub.FailureCount,
		&sub.CreatedAt, &sub.UpdatedAt); err != nil {
		return sub, err
	}

	// The column is json rather than jsonb: pgx hands it over as the text the
	// reference wrote, and a null is a subscription that wants every type.
	if len(types) > 0 {
		if err := json.Unmarshal(types, &sub.Types); err != nil {
			return sub, fmt.Errorf("read the types of push subscription %d: %w", sub.ID, err)
		}
	}
	return sub, nil
}

// SavePushSubscription writes one subscription for a device, replacing whatever
// that device had.
//
// (usr_id, device_client_id) is unique (uniq_push_device), so a reinstall
// replaces its own row instead of accumulating one dead endpoint per install.
// The replacement is total on purpose: a new address is a new endpoint, so the
// failure count restarts and the row becomes deliverable again — the reference's
// reissueVerification() does the same for the same reason.
func (s *Store) SavePushSubscription(ctx context.Context, sub PushSubscription) (PushSubscription, error) {
	// The column is timestamp without time zone and every reader of this schema
	// treats it as UTC, so the instant is converted here. Without this an expiry
	// the client sent with an offset — which RFC 3339 allows and time.Parse hands
	// over as that offset's wall clock — would be stored as the wrong instant, and
	// a row that had not expired would be filtered out of the delivery pass.
	if sub.Expires != nil {
		utc := sub.Expires.UTC()
		sub.Expires = &utc
	}

	types, err := json.Marshal(sub.Types)
	if err != nil {
		return PushSubscription{}, fmt.Errorf("write the types of push subscription: %w", err)
	}
	if sub.Types == nil {
		types = nil
	}

	row := s.pool.QueryRow(ctx, `
		INSERT INTO jmap_push_subscription
			(usr_id, device_client_id, transport, url, fcm_token, p256dh, auth, types,
			 expires, verified, verification_code, failure_count, arrivals_only,
			 created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, NULL, NULL, $6, $7, true, NULL, 0, false, now(), now())
		ON CONFLICT (usr_id, device_client_id) DO UPDATE SET
			transport = EXCLUDED.transport,
			url = EXCLUDED.url,
			fcm_token = EXCLUDED.fcm_token,
			p256dh = NULL,
			auth = NULL,
			types = EXCLUDED.types,
			expires = EXCLUDED.expires,
			verified = true,
			verification_code = NULL,
			failure_count = 0,
			updated_at = now()
		RETURNING `+pushSubscriptionColumns,
		sub.UserID, sub.DeviceClientID, sub.Transport, sub.URL, nullIfEmpty(sub.SealedToken), types,
		sub.Expires)

	saved, err := pushSubscriptionFrom(row)
	if err != nil {
		return PushSubscription{}, fmt.Errorf("save push subscription: %w", err)
	}
	return saved, nil
}

// PushSubscriptionsByUser is every subscription this person owns, deliverable or
// not: PushSubscription/get answers with the rows it holds, and a disabled one
// has to stay visible so the app can register again.
func (s *Store) PushSubscriptionsByUser(ctx context.Context, userID int32) ([]PushSubscription, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+pushSubscriptionColumns+`
		FROM jmap_push_subscription
		WHERE usr_id = $1
		ORDER BY id`, userID)
	if err != nil {
		return nil, fmt.Errorf("list push subscriptions of user %d: %w", userID, err)
	}
	defer rows.Close()

	var out []PushSubscription
	for rows.Next() {
		sub, err := pushSubscriptionFrom(rows)
		if err != nil {
			return nil, fmt.Errorf("read a push subscription of user %d: %w", userID, err)
		}
		out = append(out, sub)
	}
	return out, rows.Err()
}

// PushSubscriptionByID is one subscription this person owns, and never somebody
// else's: every answer and every write goes through this check.
func (s *Store) PushSubscriptionByID(ctx context.Context, userID, id int32) (PushSubscription, error) {
	sub, err := pushSubscriptionFrom(s.pool.QueryRow(ctx, `
		SELECT `+pushSubscriptionColumns+`
		FROM jmap_push_subscription
		WHERE id = $1 AND usr_id = $2`, id, userID))
	if err != nil {
		if err == pgx.ErrNoRows {
			return PushSubscription{}, ErrNoSuchPushSubscription
		}
		return PushSubscription{}, fmt.Errorf("read push subscription %d: %w", id, err)
	}
	return sub, nil
}

// DestroyPushSubscription removes one subscription this person owns. It answers
// whether a row was there, so the caller can tell notFound from destroy.
func (s *Store) DestroyPushSubscription(ctx context.Context, userID, id int32) (bool, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM jmap_push_subscription WHERE id = $1 AND usr_id = $2`, id, userID)
	if err != nil {
		return false, fmt.Errorf("destroy push subscription %d: %w", id, err)
	}
	return tag.RowsAffected() > 0, nil
}

// DeliverablePushSubscriptions is what one delivery pass sends to: a row that is
// verified, has an address, has not been retired by its failure count, and has
// not expired.
//
// The filter is the whole definition of "disabled" this port has, and it needs no
// extra column: a retired endpoint keeps its row, its address and a failure count
// at the ceiling, so the app still sees it in PushSubscription/get and can
// register again rather than being silently forgotten. Routing by transport here
// is what keeps an FCM row out of a UnifiedPush pass; no FCM sender exists in
// this port.
func (s *Store) DeliverablePushSubscriptions(ctx context.Context, maxFailures int32) ([]PushSubscription, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+pushSubscriptionColumns+`
		FROM jmap_push_subscription
		WHERE transport = $1
		  AND verified
		  AND url IS NOT NULL
		  AND url <> ''
		  AND failure_count < $2
		  -- The column is timestamp without time zone and holds UTC, so it is
		  -- compared against UTC: now() is timestamptz, and comparing the two
		  -- converts the column through the session's zone, which moved a
		  -- one-minute-old expiry hours into the future on a box whose time zone
		  -- is not UTC.
		  AND (expires IS NULL OR expires > (now() AT TIME ZONE 'UTC'))
		ORDER BY usr_id, id`, PushTransportUnifiedPush, maxFailures)
	if err != nil {
		return nil, fmt.Errorf("list deliverable push subscriptions: %w", err)
	}
	defer rows.Close()

	var out []PushSubscription
	for rows.Next() {
		sub, err := pushSubscriptionFrom(rows)
		if err != nil {
			return nil, fmt.Errorf("read a deliverable push subscription: %w", err)
		}
		out = append(out, sub)
	}
	return out, rows.Err()
}

// ConfirmPushDelivery clears an endpoint's failure count. One accepted POST is
// the proof the endpoint is back, and a count that outlived it would retire a
// working device on its next bad minute.
func (s *Store) ConfirmPushDelivery(ctx context.Context, id int32) error {
	if _, err := s.pool.Exec(ctx, `
		UPDATE jmap_push_subscription
		SET failure_count = 0, updated_at = now()
		WHERE id = $1 AND failure_count <> 0`, id); err != nil {
		return fmt.Errorf("confirm push delivery to subscription %d: %w", id, err)
	}
	return nil
}

// FailPushDelivery records one failed attempt against a subscription and answers
// the count it now holds.
//
// The count is read back rather than incremented in Go so two passes that overlap
// cannot lose one of them: the same reason every counter in this schema is
// incremented in SQL.
func (s *Store) FailPushDelivery(ctx context.Context, id int32) (int32, error) {
	var failures int32
	if err := s.pool.QueryRow(ctx, `
		UPDATE jmap_push_subscription
		SET failure_count = failure_count + 1, updated_at = now()
		WHERE id = $1
		RETURNING failure_count`, id).Scan(&failures); err != nil {
		return 0, fmt.Errorf("record a failed delivery to push subscription %d: %w", id, err)
	}
	return failures, nil
}

// RetirePushSubscription disables a subscription without removing it: the failure
// count goes to the ceiling the delivery query filters on, so the endpoint is
// never POSTed to again until the device registers anew, and the row stays where
// its owner can see what happened to it.
//
// A 404 or a 410 is this call with no failures before it: the distributor has
// said the address will never work again, and retrying it until ten attempts
// have failed would be nine requests nobody can act on. The reference deletes the
// row instead (WebPushSender.php:139-166); keeping it is this port's choice, made
// so the app can tell "the distributor dropped my topic" from "I never
// registered".
func (s *Store) RetirePushSubscription(ctx context.Context, id, maxFailures int32) (int32, error) {
	var failures int32
	if err := s.pool.QueryRow(ctx, `
		UPDATE jmap_push_subscription
		SET failure_count = GREATEST(failure_count, $2), updated_at = now()
		WHERE id = $1
		RETURNING failure_count`, id, maxFailures).Scan(&failures); err != nil {
		return 0, fmt.Errorf("retire push subscription %d: %w", id, err)
	}
	return failures, nil
}

// PushDelivery is one row of push_delivery: what became of one attempt to wake
// one device.
type PushDelivery struct {
	UserID         int32
	DeviceClientID string
	Transport      string
	PayloadType    string
	Outcome        string
	Detail         string
	LatencyMS      int32
}

// RecordPushDelivery appends one attempt to the delivery log.
//
// This table is the "last failure" the admin screen reads: the row carries the
// outcome, the status or the error the attempt ended on, and when. Nothing is
// updated in place, so the log is still complete after a subscription is retired
// or registered again — which is the one question a support conversation asks.
func (s *Store) RecordPushDelivery(ctx context.Context, delivery PushDelivery) error {
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO push_delivery
			(usr_id, device_client_id, transport, payload_type, outcome, detail,
			 latency_ms, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, now(), now())`,
		delivery.UserID, delivery.DeviceClientID, delivery.Transport,
		nullIfEmpty(delivery.PayloadType), delivery.Outcome, clipDetail(delivery.Detail),
		delivery.LatencyMS); err != nil {
		return fmt.Errorf("record a push delivery: %w", err)
	}
	return nil
}

// clipDetail keeps a failure reason inside the column's 128 characters. A
// transport error carries its own sentence, and a row that fails to insert would
// lose the only record of the attempt.
func clipDetail(detail string) string {
	const limit = 128
	if len(detail) <= limit {
		return detail
	}
	return detail[:limit]
}
