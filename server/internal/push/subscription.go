package push

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/muava12/pl_mail/server/internal/enc"
	"github.com/muava12/pl_mail/server/internal/store"
)

// PushSubscription/get and PushSubscription/set (RFC 8620 §7.2), over the frozen
// jmap_push_subscription row and the guard in guard.go.
//
// The two methods take no accountId: a subscription belongs to the authenticated
// user, not to a mail account, because one device hears about every account its
// owner has (PushSubscriptionGetMethod.php:18-21). The id a client gets back is
// the row's own.
//
// A create here is born verified, and that is the one place this port departs
// from the reference's shape. The reference mints a verification code, POSTs it
// to the endpoint and waits for the client to echo it back (RFC 8620 §7.2.2), so
// that an address nobody can read cannot be registered and used as a relay. This
// server requires the distributor's bearer token at create instead: the token is
// what the distributor checks on every POST, and a row without one is refused. The
// code round trip belongs with the client work in #27, which is the ticket that
// registers these endpoints from the phone.
//
// Every refusal is a JMAP SetError with a type and a sentence, never a serverFail:
// a client that sent a private address has to be able to tell that from a
// database that was down.

// The method names this package answers.
const (
	MethodGet = "PushSubscription/get"
	MethodSet = "PushSubscription/set"
)

// The method error types this package raises, spelled as JMAP spells them.
const (
	codeInvalidArguments    = "invalidArguments"
	codeInvalidProperties   = "invalidProperties"
	codeInvalidPatch        = "invalidPatch"
	codeNotFound            = "notFound"
	codeUnknownMethod       = "unknownMethod"
	maxDeviceClientIDLength = 255
	maxTokenLength          = 512
)

// MethodError is one method-level JMAP error: the "type" a client switches on and
// the "description" a person reads. The /jmap/api/ route reads JMAPType, which is
// the one thing it needs to write the type the client sees.
type MethodError struct {
	Type        string
	Description string
}

func (e *MethodError) Error() string    { return e.Description }
func (e *MethodError) JMAPType() string { return e.Type }

// SubscriptionStore is the slice of the store these methods need. *store.Store
// satisfies it, and a test drives the same rules over a fake.
type SubscriptionStore interface {
	SavePushSubscription(ctx context.Context, sub store.PushSubscription) (store.PushSubscription, error)
	PushSubscriptionsByUser(ctx context.Context, userID int32) ([]store.PushSubscription, error)
	DestroyPushSubscription(ctx context.Context, userID, id int32) (bool, error)
}

// Handler answers the two PushSubscription methods for one person.
//
// It is built per request from the account a credential proved, so UserID is the
// only scope it needs: a call can never name somebody else's row.
type Handler struct {
	Store SubscriptionStore
	Guard *Guard
	// UserID is whose subscriptions these calls read and write.
	UserID int32
	// MaxFailures is the failure count at which a row is disabled. Zero is
	// MaxFailures, the value the dispatcher retires on.
	MaxFailures int32
	// Seal seals the bearer token before it is stored. nil is SealToken, the
	// process key; a test names its own so it needs no APP_ENCRYPTION_KEY.
	Seal func(token string) (string, error)
}

// SealToken seals one secret with the process key, the way the reference stores a
// credential (EncryptedStringType). A server with no key cannot keep a push
// token, and says so rather than storing one in the clear.
func SealToken(token string) (string, error) {
	key, err := enc.KeyFromEnv()
	if err != nil {
		return "", fmt.Errorf("this server has no APP_ENCRYPTION_KEY, so it cannot store a push token: %w", err)
	}
	return enc.Seal(token, key)
}

// Handle runs one method call on the background context.
func (h *Handler) Handle(method string, args json.RawMessage) (any, error) {
	return h.HandleContext(context.Background(), method, args)
}

// HandleContext runs one method call on ctx, so the guard's lookups and the
// queries underneath stop when the client goes away.
func (h *Handler) HandleContext(ctx context.Context, method string, args json.RawMessage) (any, error) {
	switch method {
	case MethodGet:
		return h.get(ctx, args)
	case MethodSet:
		return h.set(ctx, args)
	default:
		return nil, &MethodError{Type: codeUnknownMethod}
	}
}

// get answers PushSubscription/get: every subscription this person holds, or the
// ones the call names.
//
// The bearer token and the verification code are never in the answer. The URL is,
// because the reference returns it and a client that asks "which endpoint did I
// register" has no other way to find out; it is the caller's own row either way.
// failureCount and disabled are this port's additions: a row retired by its
// failures is still listed, and the app needs to see that rather than guess from a
// silence.
func (h *Handler) get(ctx context.Context, args json.RawMessage) (any, error) {
	var request struct {
		IDs json.RawMessage `json:"ids"`
	}
	if len(args) > 0 {
		if err := json.Unmarshal(args, &request); err != nil {
			return nil, &MethodError{Type: codeInvalidArguments, Description: "The arguments are not a PushSubscription/get object."}
		}
	}

	var wanted []string
	if len(request.IDs) > 0 && string(request.IDs) != "null" {
		if err := json.Unmarshal(request.IDs, &wanted); err != nil {
			return nil, &MethodError{Type: codeInvalidArguments, Description: `"ids" must be an array of ids or null.`}
		}
	}

	subscriptions, err := h.Store.PushSubscriptionsByUser(ctx, h.UserID)
	if err != nil {
		return nil, err
	}

	list := make([]map[string]any, 0, len(subscriptions))
	found := make(map[string]bool, len(subscriptions))
	for _, sub := range subscriptions {
		found[strconv.Itoa(int(sub.ID))] = true
		if wanted != nil && !contains(wanted, strconv.Itoa(int(sub.ID))) {
			continue
		}
		list = append(list, h.object(sub))
	}

	notFound := make([]string, 0, len(wanted))
	for _, id := range wanted {
		if !found[id] {
			notFound = append(notFound, id)
		}
	}

	return map[string]any{
		"list":     list,
		"notFound": notFound,
	}, nil
}

// object is one subscription as PushSubscription/get publishes it.
func (h *Handler) object(sub store.PushSubscription) map[string]any {
	object := map[string]any{
		"id":             strconv.Itoa(int(sub.ID)),
		"deviceClientId": sub.DeviceClientID,
		"transport":      sub.Transport,
		"url":            sub.URL,
		"types":          sub.Types,
		"expires":        nil,
		"failureCount":   sub.FailureCount,
		"disabled":       sub.FailureCount >= h.maxFailures(),
	}
	if sub.Expires != nil {
		object["expires"] = sub.Expires.UTC().Format(time.RFC3339)
	}
	return object
}

// set answers PushSubscription/set: create and destroy, which is the whole
// lifecycle the contract needs.
//
// An update is refused rather than half-supported. Where a payload goes is what a
// subscription is, so repointing one is a new create with the same
// deviceClientId, and that replaces the row; the reference refuses a url patch for
// the same reason (PushSubscriptionSetMethod.php:applyPatch).
func (h *Handler) set(ctx context.Context, args json.RawMessage) (any, error) {
	var request struct {
		Create  json.RawMessage `json:"create"`
		Update  json.RawMessage `json:"update"`
		Destroy json.RawMessage `json:"destroy"`
	}
	if err := json.Unmarshal(args, &request); err != nil {
		return nil, &MethodError{Type: codeInvalidArguments, Description: "The arguments are not a PushSubscription/set object."}
	}

	created := map[string]any{}
	notCreated := map[string]any{}
	destroyed := []string{}
	notDestroyed := map[string]any{}
	notUpdated := map[string]any{}

	// A "#creationId" names a subscription created earlier in this same call, so a
	// client can create and then destroy in one request.
	byCreationID := map[string]string{}

	if err := h.create(ctx, request.Create, created, notCreated, byCreationID); err != nil {
		return nil, err
	}

	if len(request.Update) > 0 && string(request.Update) != "null" {
		updates := map[string]json.RawMessage{}
		if err := json.Unmarshal(request.Update, &updates); err != nil {
			return nil, &MethodError{Type: codeInvalidArguments, Description: `"update" must be an object.`}
		}
		for id := range updates {
			notUpdated[id] = errorObject(codeInvalidPatch, "A push subscription cannot be updated. Create a new one with the same deviceClientId to move the device.")
		}
	}

	if err := h.destroy(ctx, request.Destroy, &destroyed, notDestroyed, byCreationID); err != nil {
		return nil, err
	}

	return map[string]any{
		"created":      created,
		"notCreated":   notCreated,
		"updated":      map[string]any{},
		"notUpdated":   notUpdated,
		"destroyed":    destroyed,
		"notDestroyed": notDestroyed,
	}, nil
}

// create stores one subscription per entry of the create map, and answers with the
// id and the expiry the server settled on.
func (h *Handler) create(ctx context.Context, raw json.RawMessage, created, notCreated map[string]any, byCreationID map[string]string) error {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}

	creates := map[string]json.RawMessage{}
	if err := json.Unmarshal(raw, &creates); err != nil {
		return &MethodError{Type: codeInvalidArguments, Description: `"create" must be an object.`}
	}

	for creationID, body := range creates {
		var properties struct {
			DeviceClientID string   `json:"deviceClientId"`
			URL            string   `json:"url"`
			Token          *string  `json:"token"`
			Types          []string `json:"types"`
			Expires        string   `json:"expires"`
		}
		if err := json.Unmarshal(body, &properties); err != nil {
			notCreated[creationID] = errorObject(codeInvalidProperties, "Each create must be an object.")
			continue
		}

		refusal := h.checkCreate(ctx, properties.DeviceClientID, properties.URL, properties.Token)
		if refusal != nil {
			notCreated[creationID] = errorObject(refusal.Type, refusal.Description)
			continue
		}

		var expires *time.Time
		if properties.Expires != "" {
			parsed, err := time.Parse(time.RFC3339, properties.Expires)
			if err != nil {
				notCreated[creationID] = errorObject(codeInvalidProperties, `"expires" must be a UTCDate: "2026-01-02T15:04:05Z".`)
				continue
			}
			expires = &parsed
		}

		sealed, err := h.seal(*properties.Token)
		if err != nil {
			return err
		}

		saved, err := h.Store.SavePushSubscription(ctx, store.PushSubscription{
			UserID:         h.UserID,
			DeviceClientID: properties.DeviceClientID,
			Transport:      store.PushTransportUnifiedPush,
			URL:            properties.URL,
			SealedToken:    sealed,
			Types:          properties.Types,
			Expires:        expires,
			Verified:       true,
		})
		if err != nil {
			return err
		}

		object := map[string]any{
			"id":      strconv.Itoa(int(saved.ID)),
			"expires": nil,
		}
		if saved.Expires != nil {
			object["expires"] = saved.Expires.UTC().Format(time.RFC3339)
		}
		created[creationID] = object
		byCreationID[creationID] = strconv.Itoa(int(saved.ID))
	}
	return nil
}

// checkCreate is every rule a create has to meet, in the order a person would want
// to read them. It answers the refusal, or nil.
func (h *Handler) checkCreate(ctx context.Context, deviceClientID, rawURL string, token *string) *MethodError {
	switch {
	case deviceClientID == "":
		return setError(codeInvalidProperties, `"deviceClientId" is required and must not be empty.`)
	case len(deviceClientID) > maxDeviceClientIDLength:
		return setError(codeInvalidProperties, fmt.Sprintf(`"deviceClientId" must be at most %d characters.`, maxDeviceClientIDLength))
	case rawURL == "":
		return setError(codeInvalidProperties, `"url" is required: the endpoint this device's distributor answers on.`)
	case token == nil || *token == "":
		return setError(codeInvalidProperties, `"token" is required: the bearer token the distributor verifies on every delivery.`)
	case len(*token) > maxTokenLength:
		return setError(codeInvalidProperties, fmt.Sprintf(`"token" must be at most %d characters.`, maxTokenLength))
	}

	if err := h.guard().CheckURL(ctx, rawURL); err != nil {
		return setError(codeInvalidProperties, err.Error())
	}
	return nil
}

// destroy removes one subscription per entry of the destroy list. An id that
// names no row of this person's is notFound, and a "#creationId" is resolved to
// the id this call created.
func (h *Handler) destroy(ctx context.Context, raw json.RawMessage, destroyed *[]string, notDestroyed map[string]any, byCreationID map[string]string) error {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}

	var ids []string
	if err := json.Unmarshal(raw, &ids); err != nil {
		return &MethodError{Type: codeInvalidArguments, Description: `"destroy" must be an array of ids.`}
	}

	for _, id := range ids {
		resolved := id
		if mapped, ok := byCreationID[id]; ok {
			resolved = mapped
		}

		parsed, err := strconv.ParseInt(resolved, 10, 32)
		if err != nil {
			notDestroyed[id] = errorObject(codeNotFound, "No such PushSubscription.")
			continue
		}

		gone, err := h.Store.DestroyPushSubscription(ctx, h.UserID, int32(parsed))
		if err != nil {
			return err
		}
		if !gone {
			notDestroyed[id] = errorObject(codeNotFound, "No such PushSubscription.")
			continue
		}
		*destroyed = append(*destroyed, id)
	}
	return nil
}

func (h *Handler) guard() *Guard {
	if h.Guard != nil {
		return h.Guard
	}
	return &Guard{}
}

func (h *Handler) maxFailures() int32 {
	if h.MaxFailures > 0 {
		return h.MaxFailures
	}
	return MaxFailures
}

func (h *Handler) seal(token string) (string, error) {
	if h.Seal != nil {
		return h.Seal(token)
	}
	return SealToken(token)
}

// errorObject is one SetError: the type and the description a client reads.
func errorObject(typ, description string) map[string]any {
	return map[string]any{"type": typ, "description": description}
}

// setError is the same refusal as a method error, for the path that aborts the
// whole call instead of one entry of it.
func setError(typ, description string) *MethodError {
	return &MethodError{Type: typ, Description: description}
}
