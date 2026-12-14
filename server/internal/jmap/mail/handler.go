// Package mail answers the JMAP Email methods the GO-1 slice covers: Email/query
// and Email/get (RFC 8621 §4) over the frozen schema.
//
// It imitates the two reference methods rather than inventing a shape:
//
//   - src/Jmap/Method/Mail/EmailQueryMethod.php:36-106 (argument checks and
//     their exact error text, response keys)
//   - src/Jmap/Method/Mail/EmailGetMethod.php:101-191 (ids are required, the
//     500-object ceiling, the notFound list)
//
// Argument validation for Email/query's envelope lives in internal/jmap/query,
// which is the C1 slice. This package resolves the account, runs the read and
// turns rows into JMAP objects.
package mail

import (
	"context"
	"encoding/json"
	"sort"

	jmap "git.sr.ht/~rockorager/go-jmap"
	jmapserver "github.com/yno9/go-jmapserver"

	"github.com/muava12/pl_mail/server/internal/blob"
	"github.com/muava12/pl_mail/server/internal/store"
)

// CapabilityURI is the only capability this slice advertises. The reference's
// mail capability is changed by nothing this slice answers, and the session
// object itself belongs to the protocol slice (docs/port/plan.md P03).
const CapabilityURI jmap.URI = "urn:ietf:params:jmap:mail"

// Method-level error types. Values are the JMAP "type" strings clients switch
// on, and the ones the reference raises for the same faults.
const (
	CodeInvalidArguments  = "invalidArguments"
	CodeRequestTooLarge   = "requestTooLarge"
	CodeAccountNotFound   = "accountNotFound"
	CodeUnsupportedFilter = "unsupportedFilter"
	CodeUnsupportedSort   = "unsupportedSort"
	CodeUnknownMethod     = "unknownMethod"
	CodeServerFail        = "serverFail"
)

// MethodError is one method-level JMAP error: the "type" a client switches on
// and the "description" a human reads.
//
// Type reaches the client through the /jmap/api/ route in cmd/plmail, which reads
// it with JMAPType and writes it as the response's type. The library's own writer
// cannot: it sends every error as serverFail with the message as description
// (go-jmapserver@v0.1.4 server.go:313-318, issue #193). Description is the
// reference's text, which is what a person reading a log or an error box sees.
type MethodError struct {
	Type        string
	Description string

	// cause is the failure underneath an unexpected error. It is never sent:
	// the description of a serverFail must not carry SQL or driver text. A
	// logger picks it up once the port has one.
	cause error
}

func (e *MethodError) Error() string { return e.Description }

// JMAPType is the "type" this error takes in a method response. It is the one
// thing the wire writer in cmd/plmail reads, which is why the type travels with
// the error rather than in its text.
func (e *MethodError) JMAPType() string { return e.Type }

// Unwrap exposes the underlying failure to errors.Is and errors.As.
func (e *MethodError) Unwrap() error { return e.cause }

// Handler answers Email/query and Email/get.
type Handler struct {
	// Store reads the frozen schema.
	Store *store.Store

	// Blobs keeps uploaded message bytes on disk. Left nil, upload and import are
	// refused rather than half-working.
	Blobs *blob.Store

	// DefaultAccount is the account an upload belongs to. The library's
	// BlobHandler carries no account (go-jmapserver@v0.1.4), and the reference
	// scopes uploads by URL, so the account the request proved it owns is named
	// here.
	DefaultAccount int32

	// AccountList is what Accounts() advertises, and the only accounts a call can
	// name. A handler is built per request from the accounts that request's
	// credential owns (cmd/plmail, jmapSurface), so a call that names another
	// user's account is refused before it reaches this package.
	AccountList []jmapserver.Account

	// Notify wakes the EventSource stream after a change, so a client does not
	// poll. Nil is fine: a handler built without a hub still answers.
	Notify func()
}

// Capabilities reports the mail capability. RFC 8620 core is added by the
// framework.
func (h *Handler) Capabilities() []jmap.URI { return []jmap.URI{CapabilityURI} }

// Accounts reports the accounts this handler answers for.
func (h *Handler) Accounts() []jmapserver.Account { return h.AccountList }

// Handle runs one method call on the background context.
//
// It exists because the library's Handler interface carries no context
// (go-jmapserver@v0.1.4 server.go:66-70), and it is the path every caller that
// has none takes. The /jmap/api/ route in cmd/plmail does not use it: it calls
// HandleContext with the request's context and a deadline.
func (h *Handler) Handle(method string, args json.RawMessage) (any, error) {
	return h.HandleContext(context.Background(), method, args)
}

// HandleContext runs one method call on ctx, so the request's cancellation and
// its deadline reach the queries underneath instead of a background context that
// outlives the client (#188).
func (h *Handler) HandleContext(ctx context.Context, method string, args json.RawMessage) (any, error) {
	// The reference answers an unregistered method before any method runs, so
	// it needs no account: a bare {"type":"unknownMethod"} and no description
	// (JmapProcessor.php:47-53). The framework always writes a description
	// key, so it is empty here.
	switch method {
	case "Email/query", "Email/get", "Mailbox/get", "Mailbox/set", "Thread/get", "Email/changes", "Email/set",
		"Identity/get", "Identity/set", "SearchSnippet/get",
		"EmailSubmission/set", "EmailSubmission/get", "Email/import",
		"InboxTab/get", "InboxTab/changes", "UnifiedInbox/get",
		// Registered with an answer rather than an empty failure: a client that
		// calls one of these gets a real result where the port has one
		// (Mailbox/query, the four /changes methods, EmailSubmission/query) and
		// a typed refusal naming the method it should use instead where it has
		// none (Email/queryChanges, Email/copy).
		"Mailbox/query", "Mailbox/changes", "Email/queryChanges", "Email/copy",
		"Thread/changes", "EmailSubmission/query", "Identity/changes":
	default:
		return nil, &MethodError{Type: CodeUnknownMethod}
	}

	account, number, err := h.resolveAccount(args)
	if err != nil {
		return nil, err
	}

	switch method {
	case "Email/query":
		return h.emailQuery(ctx, account, number, args)
	case "Email/get":
		return h.emailGet(ctx, account, number, args)
	case "Mailbox/get":
		return h.mailboxGet(ctx, number)
	case "Mailbox/set":
		return h.mailboxSet(ctx, number, args)
	case "Email/set":
		return h.emailSet(ctx, number, args)
	case "Identity/get":
		return h.identityGet(ctx, number)
	case "Identity/set":
		return h.identitySet(ctx, number, args)
	case "SearchSnippet/get":
		return h.searchSnippetGet(ctx, number, args)
	case "EmailSubmission/set":
		return h.submissionSet(ctx, number, args)
	case "EmailSubmission/get":
		return h.submissionGet(ctx, number)
	case "Email/import":
		return h.emailImport(ctx, number, args)
	case "InboxTab/get":
		return h.inboxTabGet(ctx, number)
	case "UnifiedInbox/get":
		return h.unifiedInboxGet(ctx, number)
	case "InboxTab/changes":
		return h.inboxTabChanges(ctx, number, args)
	case "Thread/get":
		return h.threadGet(ctx, number, args)
	case "Mailbox/query":
		return h.mailboxQuery(ctx, number, args)
	case "Mailbox/changes":
		return h.mailboxChanges(ctx, number, args)
	case "Thread/changes":
		return h.threadChanges(ctx, number, args)
	case "Identity/changes":
		return h.identityChanges(ctx, number, args)
	case "EmailSubmission/query":
		return h.submissionQuery(ctx, number, args)
	case "Email/queryChanges":
		return h.queryChanges(ctx, number, args)
	case "Email/copy":
		return h.emailCopy(ctx, number, args)
	case "Email/changes":
		return h.emailChanges(ctx, number, args)
	default:
		// Unreachable: the name was matched by the registry above. Answering
		// unknownMethod here keeps that true if a case is ever added to one
		// switch and forgotten in the other.
		return nil, &MethodError{Type: CodeUnknownMethod}
	}
}

// sortedKeys is the ids of a JMAP set object in a fixed order. A map has none,
// and a request that writes several messages must write them the same way twice.
func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
