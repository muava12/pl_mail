package push

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/muava12/pl_mail/server/internal/enc"
	"github.com/muava12/pl_mail/server/internal/store"
)

// The delivery half: one StateChange per subscribed device, retried with backoff,
// and an endpoint that stops answering retired rather than retried forever.
//
// The trigger is the hub the EventSource stream already uses (cmd/plmail wires
// both). A change to a mailbox calls Notify, the hub wakes the open streams, and
// this dispatcher wakes whatever wakes have queued — one pass per change, however
// many rows moved, because a buffered channel of one coalesces a batch into a
// single wake-up. That is the reference's own rule (PushDispatcher.php:16-24):
// fifty imported messages are one notification, not fifty.
//
// Three numbers, and where they come from:
//
//   - MaxFailures is 10, the reference's ceiling (WebPushSender.php:44). A
//     distributor having a bad afternoon must not cost the device its
//     registration; a distributor that is gone must stop costing requests.
//   - The backoff is 1s then 4s, so one delivery makes three attempts inside five
//     seconds. A phone wake-up is not worth holding a worker longer than that, and
//     the next state change is its own retry.
//   - A 404 or a 410 retires the row at once. The distributor has said the address
//     will never work again, and nine more attempts are nine requests nobody can
//     act on. The reference deletes the row there; this port keeps it, with the
//     failure count at the ceiling, so PushSubscription/get can show the app that
//     its topic is gone (store.RetirePushSubscription).
//
// Every attempt, including the ones that send nothing, appends a push_delivery
// row. That table is the answer to "why did my phone not buzz", and it outlives
// the row it describes.

// MaxFailures is the failure count at which a subscription stops being delivered
// to. It is the reference's ceiling and the value the delivery query filters on,
// so "retired" needs no column of its own.
const MaxFailures int32 = 10

// DefaultBackoff is the wait after a failed attempt, in order: two retries, so
// three attempts per delivery.
var DefaultBackoff = []time.Duration{time.Second, 4 * time.Second}

// StateChangeTypes are the object types worth waking a client for, the reference's
// list (StateChangeBuilder.php:31-51). Identity is left out on purpose: it changes
// only when the person edits their own addresses, which they just did.
var StateChangeTypes = []string{"Mailbox", "Email", "Thread", "EmailSubmission", "InboxTab", "UnifiedInbox"}

// Source is the slice of the store one delivery pass needs: *store.Store
// satisfies it, and a test drives the same pass over a fake, which is what makes
// the retry sequence assertable without a database.
type Source interface {
	DeliverablePushSubscriptions(ctx context.Context, maxFailures int32) ([]store.PushSubscription, error)
	AccountsByUser(ctx context.Context, userID int32) ([]store.Account, error)
	ObjectState(ctx context.Context, accountID int32, objectType string) (string, error)
	ConfirmPushDelivery(ctx context.Context, id int32) error
	FailPushDelivery(ctx context.Context, id int32) (int32, error)
	RetirePushSubscription(ctx context.Context, id, maxFailures int32) (int32, error)
	RecordPushDelivery(ctx context.Context, delivery store.PushDelivery) error
}

// Dispatcher delivers state changes to the endpoints the frozen table holds.
type Dispatcher struct {
	Store Source
	Guard *Guard

	// Backoff is the wait after each failed attempt. nil is DefaultBackoff, and an
	// empty non-nil slice is no retry at all, which is what a test that counts one
	// request asks for.
	Backoff []time.Duration

	// MaxFailures is the count a row is retired at. Zero is MaxFailures.
	MaxFailures int32

	// Sleep waits between attempts. nil waits on the clock; a test names its own so
	// the backoff sequence is asserted without the seconds.
	Sleep func(ctx context.Context, d time.Duration) error

	wake chan struct{}
}

// NewDispatcher builds the dispatcher the server runs: one wake-up channel, the
// default backoff and the default failure ceiling.
func NewDispatcher(st Source, guard *Guard) *Dispatcher {
	return &Dispatcher{Store: st, Guard: guard, wake: make(chan struct{}, 1)}
}

// Wake asks for one delivery pass. It never blocks: a pass already queued covers
// this change too, which is how a batch of writes becomes one wake-up.
func (d *Dispatcher) Wake() {
	if d == nil || d.wake == nil {
		return
	}
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

// Run delivers until ctx is cancelled.
func (d *Dispatcher) Run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-d.wake:
			d.Dispatch(ctx)
		}
	}
}

// Dispatch is one pass: every deliverable subscription, one POST each.
func (d *Dispatcher) Dispatch(ctx context.Context) {
	subscriptions, err := d.Store.DeliverablePushSubscriptions(ctx, d.failures())
	if err != nil {
		log.Printf("push: read the subscriptions: %v", err)
		return
	}

	// One snapshot per person, however many devices they registered: the state
	// tokens are the same rows for all of them.
	snapshots := map[int32]map[string]map[string]string{}

	for _, subscription := range subscriptions {
		snapshot, ok := snapshots[subscription.UserID]
		if !ok {
			snapshot, err = d.snapshot(ctx, subscription.UserID)
			if err != nil {
				log.Printf("push: build the state change for user %d: %v", subscription.UserID, err)
				continue
			}
			snapshots[subscription.UserID] = snapshot
		}

		body, err := stateChangeBody(snapshot, subscription.Types)
		if err != nil {
			log.Printf("push: encode the state change for subscription %d: %v", subscription.ID, err)
			continue
		}

		d.deliver(ctx, subscription, body)
	}
}

// snapshot is the state token of every type on every account this person owns:
// accountId => type => state, the map a StateChange carries.
func (d *Dispatcher) snapshot(ctx context.Context, userID int32) (map[string]map[string]string, error) {
	accounts, err := d.Store.AccountsByUser(ctx, userID)
	if err != nil {
		return nil, err
	}

	snapshot := make(map[string]map[string]string, len(accounts))
	for _, account := range accounts {
		accountID := strconv.Itoa(int(account.ID))
		states := make(map[string]string, len(StateChangeTypes))

		for _, objectType := range StateChangeTypes {
			state, err := d.Store.ObjectState(ctx, account.ID, objectType)
			if err != nil {
				return nil, fmt.Errorf("state of %s on account %d: %w", objectType, account.ID, err)
			}
			states[objectType] = state
		}
		snapshot[accountID] = states
	}
	return snapshot, nil
}

// stateChangeBody is the RFC 8620 §7.1 object, narrowed to the types the
// subscription asked for:
//
//	{"@type":"StateChange","changed":{"3":{"Email":"0","Mailbox":"0"}}}
//
// Deliberately tiny: JMAP never pushes mail, only the news that a state token
// moved, so the client calls Email/changes and this server is not a mail-content
// path. The body is bounded by the account count and StateChangeTypes, which is
// why it needs no size cap: six types on each of a person's accounts.
func stateChangeBody(snapshot map[string]map[string]string, wanted []string) ([]byte, error) {
	changed := make(map[string]map[string]string, len(snapshot))

	for accountID, states := range snapshot {
		filtered := make(map[string]string, len(states))
		for objectType, state := range states {
			if wanted != nil && !contains(wanted, objectType) {
				continue
			}
			filtered[objectType] = state
		}
		changed[accountID] = filtered
	}

	return json.Marshal(map[string]any{
		"@type":   store.PushPayloadStateChange,
		"changed": changed,
	})
}

// deliver sends one body to one endpoint, retrying on a failure that a retry can
// fix, and recording every attempt.
func (d *Dispatcher) deliver(ctx context.Context, subscription store.PushSubscription, body []byte) {
	// Taken before the first thing that can cost time, so the recorded latency is
	// what the endpoint waited for rather than what this pass did afterwards.
	started := time.Now()

	token, err := enc.Open(subscription.SealedToken)
	if err != nil {
		// The row cannot be authenticated, so a POST would reach a distributor that
		// answers 401 and looks like the topic's fault. Recorded and skipped.
		d.record(ctx, subscription, store.PushDeliverySkipped, "the stored token does not open: wrong APP_ENCRYPTION_KEY or an altered row", started)
		return
	}

	backoff := d.backoff()
	attempts := len(backoff) + 1

	for attempt := 0; attempt < attempts; attempt++ {
		if attempt > 0 {
			if err := d.sleep(ctx, backoff[attempt-1]); err != nil {
				return
			}
		}

		detail, retry, gone := d.post(ctx, subscription, token, body)
		switch {
		case detail == "" && !gone:
			// Accepted. The count resets, so a device that came back is not retired
			// for the failures it had while it was away.
			if err := d.Store.ConfirmPushDelivery(ctx, subscription.ID); err != nil {
				log.Printf("push: confirm delivery to subscription %d: %v", subscription.ID, err)
			}
			d.record(ctx, subscription, store.PushDeliveryAccepted, "", started)
			return

		case gone:
			// 404 or 410: the address is permanently dead, so the row is retired now
			// rather than after nine more attempts (WebPushSender.php:139-166).
			// Recorded before the retire, for the reason the reference records first:
			// the reader of that row looks the subscription up afterwards.
			d.record(ctx, subscription, store.PushDeliveryDestroyed, detail, started)
			if _, err := d.Store.RetirePushSubscription(ctx, subscription.ID, d.failures()); err != nil {
				log.Printf("push: retire subscription %d: %v", subscription.ID, err)
			}
			return

		case !retry || attempt == attempts-1:
			failures, err := d.Store.FailPushDelivery(ctx, subscription.ID)
			if err != nil {
				log.Printf("push: record a failure on subscription %d: %v", subscription.ID, err)
			}
			if failures >= d.failures() {
				log.Printf("push: subscription %d reached %d failures and is disabled", subscription.ID, failures)
			}
			d.record(ctx, subscription, store.PushDeliveryFailed, detail, started)
			return
		}
	}
}

// post makes one attempt and answers the detail to record, whether the failure is
// worth another attempt, and whether the endpoint said it is gone for good.
//
// An empty detail with gone false is an accepted delivery. Everything else is a
// failure, and the detail is the one short string a person can look up: the status
// where there is one, the transport's cause where there is none.
func (d *Dispatcher) post(ctx context.Context, subscription store.PushSubscription, token string, body []byte) (detail string, retry, gone bool) {
	// The registration check ran once; this one runs before every request, because
	// a name that resolved publicly then may resolve to the box's own network now.
	if err := d.guard().CheckURL(ctx, subscription.URL); err != nil {
		return err.Error(), false, false
	}

	request, err := http.NewRequestWithContext(ctx, http.MethodPost, subscription.URL, bytes.NewReader(body))
	if err != nil {
		return "the endpoint URL cannot be requested", false, false
	}
	request.Header.Set("Content-Type", "application/json")
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}

	response, err := d.guard().Client().Do(request)
	if err != nil {
		return shortCause(err), true, false
	}
	defer func() {
		_ = response.Body.Close()
	}()

	switch {
	case response.StatusCode >= 200 && response.StatusCode < 300:
		return "", false, false
	case response.StatusCode == http.StatusNotFound, response.StatusCode == http.StatusGone:
		return fmt.Sprintf("HTTP %d", response.StatusCode), false, true
	case response.StatusCode >= 500 || response.StatusCode == http.StatusTooManyRequests,
		response.StatusCode == http.StatusRequestTimeout:
		// The distributor's problem, and one a later attempt can outlast.
		return fmt.Sprintf("HTTP %d", response.StatusCode), true, false
	default:
		// A 4xx this server cannot fix by asking again: a bad token, a topic the
		// distributor refuses. Retrying would repeat the same refusal three times
		// per state change, so the row takes one failure per pass instead.
		return fmt.Sprintf("HTTP %d", response.StatusCode), false, false
	}
}

// shortCause is a transport error as the one line a delivery row can hold. The
// error's own text names the address it dialled, which is the client's endpoint
// and no secret, so it is kept: "dial tcp ...: connect: connection refused" is
// the sentence that answers why a phone did not wake. A refusal keeps only its
// sentence, which names no address at all.
func shortCause(err error) string {
	var refusal *Refusal
	if errors.As(err, &refusal) {
		return refusal.Reason
	}
	return err.Error()
}

// record appends one attempt to the delivery log. A log write that fails is
// logged and nothing else: the delivery already happened, and losing the record is
// not a reason to repeat the POST.
func (d *Dispatcher) record(ctx context.Context, subscription store.PushSubscription, outcome, detail string, started time.Time) {
	delivery := store.PushDelivery{
		UserID:         subscription.UserID,
		DeviceClientID: subscription.DeviceClientID,
		Transport:      subscription.Transport,
		PayloadType:    store.PushPayloadStateChange,
		Outcome:        outcome,
		Detail:         detail,
		LatencyMS:      int32(time.Since(started).Milliseconds()),
	}
	if err := d.Store.RecordPushDelivery(ctx, delivery); err != nil {
		log.Printf("push: record a %s delivery to subscription %d: %v", outcome, subscription.ID, err)
	}
}

// contains is the membership test the type filter uses, on the wire's own order: a
// list of type names is short and order does not matter.
func contains(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

func (d *Dispatcher) guard() *Guard {
	if d.Guard != nil {
		return d.Guard
	}
	return &Guard{}
}

func (d *Dispatcher) failures() int32 {
	if d.MaxFailures > 0 {
		return d.MaxFailures
	}
	return MaxFailures
}

func (d *Dispatcher) backoff() []time.Duration {
	if d.Backoff != nil {
		return d.Backoff
	}
	return DefaultBackoff
}

// sleep waits one backoff interval, and answers the context's error when the pass
// is cancelled underneath it. The timer is stopped, so a wake that ends early does
// not leave one behind.
func (d *Dispatcher) sleep(ctx context.Context, wait time.Duration) error {
	if d.Sleep != nil {
		return d.Sleep(ctx, wait)
	}

	timer := time.NewTimer(wait)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
