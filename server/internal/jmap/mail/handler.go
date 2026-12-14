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
	"errors"
	"log"
	"sort"
	"strconv"
	"strings"

	jmap "git.sr.ht/~rockorager/go-jmap"
	jmapserver "github.com/yno9/go-jmapserver"

	"github.com/muava12/pl_mail/server/internal/blob"
	"github.com/muava12/pl_mail/server/internal/mailparse"
	"github.com/muava12/pl_mail/server/internal/sanitize"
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

// inboxTabGet answers InboxTab/get: the category strip's tabs as rows.
func (h *Handler) inboxTabGet(ctx context.Context, accountID int32) (any, error) {
	tabs, err := h.Store.InboxTabs(ctx, accountID)
	if err != nil {
		return nil, serverFail("InboxTab/get", err)
	}
	list := make([]map[string]any, 0, len(tabs))
	for i, t := range tabs {
		list = append(list, map[string]any{
			"id":        strconv.Itoa(int(t.ID)),
			"name":      t.Name,
			"sortOrder": i,
		})
	}
	return map[string]any{"accountId": strconv.Itoa(int(accountID)), "list": list, "notFound": []string{}}, nil
}

// unifiedInboxGet answers UnifiedInbox/get. The reference reports the accounts
// one reader sees; this port serves one account, so the list has one entry.
func (h *Handler) unifiedInboxGet(ctx context.Context, accountID int32) (any, error) {
	list := []map[string]any{{
		"id":        strconv.Itoa(int(accountID)),
		"accountId": strconv.Itoa(int(accountID)),
		"name":      "Inbox",
	}}
	return map[string]any{"accountId": strconv.Itoa(int(accountID)), "list": list, "notFound": []string{}}, nil
}

// inboxTabChanges answers InboxTab/changes with the same honesty as Email/changes:
// the port keeps no change log for tabs, so only the empty state is computable.
func (h *Handler) inboxTabChanges(ctx context.Context, accountID int32, args json.RawMessage) (any, error) {
	var req struct {
		SinceState string `json:"sinceState"`
	}
	_ = json.Unmarshal(args, &req)

	tabs, err := h.Store.InboxTabs(ctx, accountID)
	if err != nil {
		return nil, serverFail("InboxTab/changes", err)
	}
	current := "0"
	if len(tabs) > 0 {
		current = strconv.Itoa(int(tabs[len(tabs)-1].ID))
	}

	base := map[string]any{
		"accountId":      strconv.Itoa(int(accountID)),
		"oldState":       req.SinceState,
		"newState":       current,
		"hasMoreChanges": false,
		"updated":        []string{},
		"destroyed":      []string{},
	}
	if req.SinceState == "" {
		created := make([]string, 0, len(tabs))
		for _, t := range tabs {
			created = append(created, strconv.Itoa(int(t.ID)))
		}
		base["created"] = created
		return base, nil
	}
	if req.SinceState == current {
		base["created"] = []string{}
		return base, nil
	}
	return nil, &MethodError{Type: "cannotCalculateChanges", Description: "This server cannot calculate changes from that state."}
}

// SaveBlob stores an uploaded file under accountID and returns its id as a string,
// which is the blobId a client then uses in Email/import. A failure comes back as
// an error so the route can answer it, rather than as an empty id.
func (h *Handler) SaveBlob(ctx context.Context, accountID int32, contentType string, data []byte) (string, error) {
	if h.Blobs == nil {
		return "", errors.New("no blob store")
	}
	path, err := h.Blobs.Save(data)
	if err != nil {
		return "", err
	}
	id, err := h.Store.SaveUploadedBlob(ctx, accountID, path, contentType, len(data))
	if err != nil {
		return "", err
	}
	return strconv.Itoa(int(id)), nil
}

// UploadBlob stores an uploaded file under the account this handler files uploads
// for, and returns its id.
//
// It is the library's BlobHandler (go-jmapserver@v0.1.4 server.go:52-56), which
// carries no account, so the library's own upload route can only use
// DefaultAccount. The /jmap/upload/ route in cmd/plmail reads the account its URL
// names and calls SaveBlob instead (#174).
func (h *Handler) UploadBlob(contentType string, data []byte) string {
	id, err := h.SaveBlob(context.Background(), h.DefaultAccount, contentType, data)
	if err != nil {
		log.Printf("jmap: upload: %v", err)
		return ""
	}
	return id
}

// DownloadBlob returns the bytes behind a blob id, but only when an account this
// handler answers for owns the upload.
//
// The route carries no account of its own (go-jmapserver@v0.1.4 reads
// /jmap/download/{accountId}/{blobId}/{name} and passes only the blob id), so the
// answer is scoped to what this handler was built for: the accounts the request's
// credential proved it owns. A blob id from any other account is reported missing,
// which is the same answer an id that never existed gets.
func (h *Handler) DownloadBlob(blobID string) ([]byte, bool) {
	if h.Blobs == nil {
		return nil, false
	}
	id, err := strconv.Atoi(blobID)
	if err != nil {
		return nil, false
	}
	for _, accountID := range h.blobAccounts() {
		path, _, _, err := h.Store.UploadedBlobForAccount(context.Background(), int32(id), accountID)
		if err != nil {
			continue
		}
		data, err := h.Blobs.Read(path)
		if err != nil {
			return nil, false
		}
		return data, true
	}
	return nil, false
}

// blobAccounts is every account a download here may resolve a blob on: the ones
// this handler advertises, plus the account an upload is filed under.
func (h *Handler) blobAccounts() []int32 {
	seen := make(map[int32]bool, len(h.AccountList)+1)
	ids := make([]int32, 0, len(h.AccountList)+1)
	for _, account := range h.AccountList {
		id, err := strconv.ParseInt(string(account.ID), 10, 32)
		if err != nil || seen[int32(id)] {
			continue
		}
		seen[int32(id)] = true
		ids = append(ids, int32(id))
	}
	if h.DefaultAccount != 0 && !seen[h.DefaultAccount] {
		ids = append(ids, h.DefaultAccount)
	}
	return ids
}

// importRefusal is the notCreated entry for a mailbox the import cannot use.
//
// A mailbox id this account does not own is forbidden, not a description of what
// is wrong with it: the client named a folder it cannot see, and the answer must
// not become a way to learn which ids exist. A malformed id keeps the
// invalidProperties the parser gave it, because the client can fix that one.
func importRefusal(err error) map[string]any {
	var methodErr *MethodError
	if errors.As(err, &methodErr) {
		return map[string]any{"type": methodErr.Type, "description": methodErr.Description}
	}
	if errors.Is(err, errNoSuchMailbox) {
		return map[string]any{"type": "forbidden", "description": "mailboxIds names no mailbox of this account."}
	}
	return map[string]any{"type": CodeServerFail, "description": "mailboxIds could not be resolved."}
}

// emailImport turns an uploaded RFC 5322 blob into a stored message.
func (h *Handler) emailImport(ctx context.Context, accountID int32, args json.RawMessage) (any, error) {
	var req struct {
		Emails map[string]struct {
			BlobID     string          `json:"blobId"`
			MailboxIDs map[string]bool `json:"mailboxIds"`
			Keywords   map[string]bool `json:"keywords"`
		} `json:"emails"`
	}
	if err := json.Unmarshal(args, &req); err != nil || len(req.Emails) == 0 {
		return nil, &MethodError{Type: CodeInvalidArguments, Description: `A non-empty "emails" is required.`}
	}
	if h.Blobs == nil {
		return nil, &MethodError{Type: "serverUnavailable", Description: "blob upload is not configured on this server."}
	}

	created := map[string]any{}
	notCreated := map[string]any{}

	for tempID, item := range req.Emails {
		blobID, convErr := strconv.Atoi(item.BlobID)
		if convErr != nil {
			notCreated[tempID] = map[string]any{"type": "invalidProperties", "description": "blobId is not an id."}
			continue
		}
		// The blob is this account's or nothing: a blobId is a small integer, and
		// an upload by another account must read as a missing one.
		path, _, _, dbErr := h.Store.UploadedBlobForAccount(ctx, int32(blobID), accountID)
		if dbErr != nil {
			notCreated[tempID] = map[string]any{"type": "invalidProperties", "description": "blobId not found."}
			continue
		}
		data, readErr := h.Blobs.Read(path)
		if readErr != nil {
			notCreated[tempID] = map[string]any{"type": CodeServerFail, "description": "blob unreadable."}
			continue
		}

		// The mailbox is resolved through the same rule Email/set uses: a folder
		// this account does not own is refused, not written into.
		mailboxID, mailboxErr := h.ownedMailbox(ctx, accountID, item.MailboxIDs)
		if mailboxErr != nil {
			notCreated[tempID] = importRefusal(mailboxErr)
			continue
		}

		parsed, parseErr := mailparse.Parse(data)
		if parseErr != nil {
			// An unreadable message is refused here rather than stored blank: an
			// import is a deliberate act and the client can fix it.
			notCreated[tempID] = map[string]any{"type": "invalidEmail", "description": "message could not be parsed."}
			continue
		}
		id, saveErr := h.Store.SaveImportedMessage(ctx, mailboxID, accountID, parsed)
		if saveErr != nil {
			notCreated[tempID] = map[string]any{"type": CodeServerFail, "description": saveErr.Error()}
			continue
		}
		// Imported bytes land the same way an IMAP fetch does: the parts are stored
		// first, then the body is resolved and sanitised. Without this step an
		// uploaded message has no body_html_safe and its cid: images point at
		// nothing.
		if parsed.HTML != "" {
			safe, sanitiseErr := sanitize.MessageBody(ctx, h.Store, id, parsed.HTML)
			if sanitiseErr != nil {
				notCreated[tempID] = map[string]any{"type": CodeServerFail, "description": "body could not be sanitised."}
				continue
			}
			if err := h.Store.SetBodyHTMLSafe(ctx, id, safe); err != nil {
				notCreated[tempID] = map[string]any{"type": CodeServerFail, "description": "body could not be stored."}
				continue
			}
		}
		if err := h.Store.ThreadMessage(ctx, id); err != nil {
			notCreated[tempID] = errorObject(serverFail("Email/import", err))
			continue
		}
		created[tempID] = map[string]any{
			"id":     strconv.Itoa(int(id)),
			"blobId": item.BlobID,
		}
	}

	if h.Notify != nil && len(created) > 0 {
		h.Notify()
	}
	return map[string]any{
		"accountId":  strconv.Itoa(int(accountID)),
		"created":    created,
		"notCreated": notCreated,
	}, nil
}

// submissionSet records a send request. Delivery itself is the transport slice:
// this answers the protocol honestly — the intent is stored, and nothing claims
// it left the building.
//
// The row is due after UndoWindow, so a client that offers undo has something
// real to cancel. The cancel is this method's own update: undoStatus "canceled"
// withdraws the request, and a request that already left is refused rather than
// answered with a cancellation that did not happen.
func (h *Handler) submissionSet(ctx context.Context, accountID int32, args json.RawMessage) (any, error) {
	var req struct {
		Create map[string]struct {
			EmailID json.RawMessage `json:"emailId"`
		} `json:"create"`
		Update map[string]struct {
			UndoStatus string `json:"undoStatus"`
		} `json:"update"`
		OnSuccessDestroyEmail []string `json:"onSuccessDestroyEmail"`
	}
	if err := json.Unmarshal(args, &req); err != nil {
		return nil, &MethodError{Type: CodeInvalidArguments, Description: "create must be an object."}
	}

	created := map[string]any{}
	notCreated := map[string]any{}
	updated := map[string]any{}
	notUpdated := map[string]any{}
	_ = req.OnSuccessDestroyEmail

	for _, tempID := range sortedKeys(req.Create) {
		patch := req.Create[tempID]
		var emailID string
		if err := json.Unmarshal(patch.EmailID, &emailID); err != nil || emailID == "" {
			notCreated[tempID] = map[string]any{"type": CodeInvalidArguments, "description": "emailId is required."}
			continue
		}
		id, convErr := strconv.Atoi(emailID)
		if convErr != nil {
			notCreated[tempID] = map[string]any{"type": "invalidProperties", "description": "emailId is not an id."}
			continue
		}
		if err := h.Store.MarkSubmission(ctx, accountID, int32(id), UndoWindow); err != nil {
			log.Printf("jmap: EmailSubmission/set: %v", err)
			notCreated[tempID] = map[string]any{"type": "invalidEmail", "description": serverFailDescription}
			continue
		}
		created[tempID] = map[string]any{"id": submissionID(int32(id)), "undoStatus": "pending"}
	}

	for _, rawID := range sortedKeys(req.Update) {
		patch := req.Update[rawID]
		messageID, ok := parseSubmissionID(rawID)
		if !ok {
			notUpdated[rawID] = map[string]any{"type": "notFound"}
			continue
		}
		if patch.UndoStatus != "canceled" {
			notUpdated[rawID] = map[string]any{
				"type":        "invalidProperties",
				"description": "Only undoStatus \"canceled\" can be set on a submission.",
			}
			continue
		}
		if err := h.Store.CancelSubmission(ctx, accountID, messageID); err != nil {
			if errors.Is(err, store.ErrNotPending) {
				notUpdated[rawID] = map[string]any{
					"type":        "cannotUnsend",
					"description": "This message is not waiting to be sent, so it cannot be taken back.",
				}
				continue
			}
			notUpdated[rawID] = errorObject(unexpected("EmailSubmission/set", err))
			continue
		}
		updated[rawID] = map[string]any{"undoStatus": "canceled"}
	}

	if (len(created) > 0 || len(updated) > 0) && h.Notify != nil {
		h.Notify()
	}
	return map[string]any{
		"accountId":  strconv.Itoa(int(accountID)),
		"created":    created,
		"notCreated": notCreated,
		"updated":    updated,
		"notUpdated": notUpdated,
	}, nil
}

// submissionID names one submission on the wire. The frozen schema records a
// send request on the message row, so the message id is the whole identity.
func submissionID(messageID int32) string { return "s" + strconv.Itoa(int(messageID)) }

// parseSubmissionID reads the id submissionSet minted. Anything else names no
// submission this server has.
func parseSubmissionID(raw string) (int32, bool) {
	if len(raw) < 2 || raw[0] != 's' {
		return 0, false
	}
	number, err := strconv.Atoi(raw[1:])
	if err != nil {
		return 0, false
	}
	return int32(number), true
}

// submissionGet lists the recorded send requests.
func (h *Handler) submissionGet(ctx context.Context, accountID int32) (any, error) {
	subs, err := h.Store.Submissions(ctx, accountID)
	if err != nil {
		return nil, serverFail("EmailSubmission/get", err)
	}
	list := make([]map[string]any, 0, len(subs))
	for _, sub := range subs {
		state := "pending"
		if sub.Cancelled {
			state = "canceled"
		}
		list = append(list, map[string]any{
			"id":             "s" + strconv.Itoa(int(sub.ID)),
			"emailId":        strconv.Itoa(int(sub.MessageID)),
			"sendAt":         sub.SendAt,
			"undoStatus":     map[bool]string{true: "canceled", false: "pending"}[sub.Cancelled],
			"deliveryStatus": map[string]any{},
			"_state":         state,
		})
	}
	return map[string]any{"accountId": strconv.Itoa(int(accountID)), "list": list, "notFound": []string{}}, nil
}

// searchSnippetGet answers SearchSnippet/get: for the ids the client already has,
// the subject and a body window with the matched words marked. The query text
// comes from the same filter shape Email/query took.
func (h *Handler) searchSnippetGet(ctx context.Context, accountID int32, args json.RawMessage) (any, error) {
	var req struct {
		EmailIDs []string        `json:"emailIds"`
		Filter   json.RawMessage `json:"filter"`
	}
	if err := json.Unmarshal(args, &req); err != nil {
		return nil, &MethodError{Type: CodeInvalidArguments, Description: "emailIds is required."}
	}
	if len(req.EmailIDs) == 0 {
		return nil, &MethodError{Type: CodeInvalidArguments, Description: `A non-empty "emailIds" is required.`}
	}

	query := ""
	if len(req.Filter) > 0 {
		var filter map[string]json.RawMessage
		if err := json.Unmarshal(req.Filter, &filter); err == nil {
			if raw, ok := filter["text"]; ok {
				_ = json.Unmarshal(raw, &query)
			}
		}
	}

	ids := make([]int32, 0, len(req.EmailIDs))
	for _, raw := range req.EmailIDs {
		id, convErr := strconv.Atoi(raw)
		if convErr != nil {
			continue
		}
		ids = append(ids, int32(id))
	}

	snippets, err := h.Store.Snippets(ctx, accountID, ids, query)
	if err != nil {
		return nil, serverFail("SearchSnippet/get", err)
	}

	found := map[int32]bool{}
	list := make([]map[string]any, 0, len(snippets))
	for _, sn := range snippets {
		found[sn.ID] = true
		list = append(list, map[string]any{
			"emailId": strconv.Itoa(int(sn.ID)),
			"subject": sn.Subject,
			"preview": sn.Preview,
		})
	}
	notFound := make([]string, 0)
	for _, raw := range req.EmailIDs {
		id, convErr := strconv.Atoi(raw)
		if convErr != nil || !found[int32(id)] {
			notFound = append(notFound, raw)
		}
	}

	return map[string]any{
		"accountId": strconv.Itoa(int(accountID)),
		"list":      list,
		"notFound":  notFound,
	}, nil
}

// identityGet answers Identity/get: who the account may send as. The reference
// builds it from the account plus the user's own name and signature.
func (h *Handler) identityGet(ctx context.Context, accountID int32) (any, error) {
	identities, err := h.Store.Identities(ctx, accountID)
	if err != nil {
		return nil, serverFail("Identity/get", err)
	}
	list := make([]map[string]any, 0, len(identities))
	for _, id := range identities {
		row := map[string]any{
			"id":    strconv.Itoa(int(id.AccountID)),
			"name":  id.Name,
			"email": id.Email,
		}
		if id.Signature != "" {
			row["textSignature"] = id.Signature
		}
		list = append(list, row)
	}
	return map[string]any{"accountId": strconv.Itoa(int(accountID)), "list": list, "notFound": []string{}}, nil
}

// identitySet writes the two properties the port persists: name and
// textSignature. replyTo is refused: the reference refuses it too, because a
// reply-to that disagrees with the account is a forgery vector.
func (h *Handler) identitySet(ctx context.Context, accountID int32, args json.RawMessage) (any, error) {
	var req struct {
		Update map[string]struct {
			Name          string  `json:"name"`
			TextSignature *string `json:"textSignature"`
			ReplyTo       any     `json:"replyTo"`
		} `json:"update"`
	}
	if err := json.Unmarshal(args, &req); err != nil {
		return nil, &MethodError{Type: CodeInvalidArguments, Description: "update must be an object."}
	}

	updated := map[string]any{}
	notUpdated := map[string]any{}

	for rawID, patch := range req.Update {
		if rawID != strconv.Itoa(int(accountID)) {
			notUpdated[rawID] = map[string]any{"type": "notFound"}
			continue
		}
		if patch.ReplyTo != nil {
			notUpdated[rawID] = map[string]any{
				"type":        "invalidProperties",
				"description": "replyTo cannot be changed.",
			}
			continue
		}
		var name *string
		if patch.Name != "" {
			name = &patch.Name
		}
		if err := h.Store.UpdateIdentity(ctx, accountID, name, patch.TextSignature); err != nil {
			notUpdated[rawID] = errorObject(serverFail("Identity/set", err))
			continue
		}
		updated[rawID] = map[string]any{}
	}

	return map[string]any{
		"accountId":  strconv.Itoa(int(accountID)),
		"updated":    updated,
		"notUpdated": notUpdated,
	}, nil
}

// emailSet answers the part of Email/set the port can honour: creating a draft,
// editing one, the keywords it can store, and filing a message into any mailbox,
// Trash included.
//
// A request is checked whole before anything is written: a keyword or a mailbox
// the port cannot store refuses the message with invalidProperties and leaves it
// as it was. The only message a create can make is a draft, because every other
// message arrives from a server this port reads.
func (h *Handler) emailSet(ctx context.Context, accountID int32, args json.RawMessage) (any, error) {
	var req struct {
		Create  map[string]json.RawMessage `json:"create"`
		Update  map[string]json.RawMessage `json:"update"`
		Destroy json.RawMessage            `json:"destroy"`
	}
	if err := json.Unmarshal(args, &req); err != nil {
		return nil, &MethodError{Type: CodeInvalidArguments, Description: "create and update must be objects."}
	}

	created := map[string]any{}
	notCreated := map[string]any{}
	updated := map[string]any{}
	notUpdated := map[string]any{}

	for _, tempID := range sortedKeys(req.Create) {
		props, fields, parseErr := draftFromCreate(req.Create[tempID])
		if parseErr != nil {
			notCreated[tempID] = errorObject(parseErr)
			continue
		}
		h.createDraft(ctx, accountID, props, fields, created, notCreated, tempID)
	}

	for _, rawID := range sortedKeys(req.Update) {
		var patch struct {
			Keywords   map[string]bool `json:"keywords"`
			MailboxIDs map[string]bool `json:"mailboxIds"`
		}
		if err := json.Unmarshal(req.Update[rawID], &patch); err != nil {
			notUpdated[rawID] = map[string]any{"type": CodeInvalidArguments, "description": "Each update must be an object."}
			continue
		}

		number, err := strconv.Atoi(rawID)
		if err != nil {
			notUpdated[rawID] = map[string]any{"type": "notFound"}
			continue
		}
		id := int32(number)

		// Both halves of the patch are read before either is applied.
		ops, keyErr := keywordOps(patch.Keywords)
		if keyErr != nil {
			notUpdated[rawID] = errorObject(keyErr)
			continue
		}
		fields, fieldErr := draftFieldsFromPatch(req.Update[rawID])
		if fieldErr != nil {
			notUpdated[rawID] = errorObject(fieldErr)
			continue
		}
		hasMove := patch.MailboxIDs != nil
		to, moveErr := moveTarget(patch.MailboxIDs)
		if moveErr != nil {
			notUpdated[rawID] = errorObject(moveErr)
			continue
		}

		found, err := h.Store.MessageExists(ctx, accountID, id)
		if err != nil {
			notUpdated[rawID] = errorObject(unexpected("Email/set", err))
			continue
		}
		if !found {
			notUpdated[rawID] = map[string]any{"type": "notFound"}
			continue
		}

		// The draft edit runs first: it is the half that can refuse the patch, and a
		// refusal after a move would be a half-written update.
		if fields.touched() {
			if draftErr := h.updateDraft(ctx, accountID, id, fields); draftErr != nil {
				notUpdated[rawID] = errorObject(draftErr)
				continue
			}
		}

		if hasMove {
			if _, err := h.Store.MoveMessage(ctx, accountID, id, to); err != nil {
				if errors.Is(err, store.ErrNoMailbox) {
					notUpdated[rawID] = map[string]any{
						"type":        "invalidProperties",
						"description": "mailboxIds names no mailbox of this account.",
					}
				} else {
					notUpdated[rawID] = errorObject(unexpected("Email/set", err))
				}
				continue
			}
		}

		if opErr := h.applyKeywords(ctx, accountID, id, ops); opErr != nil {
			notUpdated[rawID] = errorObject(opErr)
			continue
		}
		updated[rawID] = map[string]any{}
	}

	destroyed := []string{}
	notDestroyed := map[string]any{}
	if !isNull(req.Destroy) {
		ids, listErr := idList(req.Destroy)
		if listErr != nil {
			return nil, &MethodError{Type: CodeInvalidArguments, Description: `"destroy" must be an array of ids.`}
		}
		h.destroyMessages(ctx, accountID, ids, &destroyed, notDestroyed)
	}

	if (len(updated) > 0 || len(destroyed) > 0) && h.Notify != nil {
		h.Notify()
	}

	return map[string]any{
		"accountId":    strconv.Itoa(int(accountID)),
		"created":      created,
		"notCreated":   notCreated,
		"updated":      updated,
		"notUpdated":   notUpdated,
		"destroyed":    destroyed,
		"notDestroyed": notDestroyed,
	}, nil
}

// notFoundEmail is the notDestroyed entry for an id this account does not hold.
// The text is the reference's (EmailSetMethod.php:216).
var notFoundEmail = map[string]any{"type": "notFound", "description": "No such Email in this account."}

// destroyMessages files each id into Trash, which is what a destroy means on
// this server.
//
// plMail has no hard delete: the reference's destroy is a move to Trash, "so
// removing the row would discard the local copy of mail the provider still
// holds" (src/Jmap/Method/Mail/EmailSetMethod.php:36-39), and the Go port has
// the same one copy per message. The move is the store's, so the message leaves
// its old folder in the same statement that files it, and the next Email/query
// for that folder no longer lists it. A client that deleted a message therefore
// does not see it come back.
func (h *Handler) destroyMessages(ctx context.Context, accountID int32, ids []string, destroyed *[]string, notDestroyed map[string]any) {
	if len(ids) == 0 {
		return
	}

	// One Trash for the whole request: the folder is made when the account has
	// none, and a request that destroys twenty messages must not try twenty
	// times.
	trash, err := h.Store.EnsureTrashMailbox(ctx, accountID)
	if err != nil {
		for _, rawID := range ids {
			notDestroyed[rawID] = errorObject(unexpected("Email/set", err))
		}
		return
	}

	for _, rawID := range ids {
		number, convErr := strconv.Atoi(rawID)
		if convErr != nil {
			notDestroyed[rawID] = notFoundEmail
			continue
		}
		id := int32(number)

		found, err := h.Store.MessageExists(ctx, accountID, id)
		if err != nil {
			notDestroyed[rawID] = errorObject(unexpected("Email/set", err))
			continue
		}
		if !found {
			notDestroyed[rawID] = notFoundEmail
			continue
		}

		if _, err := h.Store.MoveMessage(ctx, accountID, id, trash); err != nil {
			notDestroyed[rawID] = errorObject(unexpected("Email/set", err))
			continue
		}
		*destroyed = append(*destroyed, rawID)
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

// keywordOp is one keyword write: the name a client sends and the value it sets.
type keywordOp struct {
	name string
	on   bool
}

// keywordOps lists the keyword writes a patch asks for, or refuses the patch.
//
// $seen, $flagged and $draft are the three the port stores: two columns and the
// flags mirror. Anything else is invalidProperties rather than a silent no-op,
// because a client that is told nothing believes the keyword was kept.
func keywordOps(patch map[string]bool) ([]keywordOp, error) {
	if len(patch) == 0 {
		return nil, nil
	}
	ops := make([]keywordOp, 0, len(patch))
	for keyword, on := range patch {
		switch keyword {
		case "$seen", "$flagged", "$draft":
			ops = append(ops, keywordOp{name: keyword, on: on})
		default:
			return nil, &MethodError{
				Type:        "invalidProperties",
				Description: "Only $seen, $flagged and $draft can be set, not " + keyword + ".",
			}
		}
	}
	// A map has no order; sort so one patch writes its keywords in one order.
	sort.Slice(ops, func(i, j int) bool { return ops[i].name < ops[j].name })
	return ops, nil
}

// moveTarget is the mailbox a move files the message into. Membership is
// replaced, not extended, so a patch must name exactly one mailbox.
func moveTarget(mailboxIDs map[string]bool) (int32, error) {
	if mailboxIDs == nil {
		return 0, nil
	}
	target := ""
	for mailboxID, on := range mailboxIDs {
		if !on {
			continue
		}
		if target != "" {
			return 0, &MethodError{Type: "invalidProperties", Description: "mailboxIds must name exactly one mailbox."}
		}
		target = mailboxID
	}
	if target == "" {
		return 0, &MethodError{Type: "invalidProperties", Description: "mailboxIds must name exactly one mailbox."}
	}
	number, err := strconv.Atoi(target)
	if err != nil {
		return 0, &MethodError{Type: "invalidProperties", Description: "mailboxIds is not an id."}
	}
	return int32(number), nil
}

// applyKeywords writes the keywords of one message.
func (h *Handler) applyKeywords(ctx context.Context, accountID, messageID int32, ops []keywordOp) error {
	for _, op := range ops {
		switch op.name {
		case "$seen":
			if _, err := h.Store.SetSeen(ctx, accountID, messageID, op.on); err != nil {
				return unexpected("Email/set", err)
			}
		case "$flagged":
			if err := h.Store.SetStarred(ctx, accountID, messageID, op.on); err != nil {
				return unexpected("Email/set", err)
			}
		case "$draft":
			if err := h.Store.SetDraft(ctx, accountID, messageID, op.on); err != nil {
				return unexpected("Email/set", err)
			}
		}
	}
	return nil
}

// serverFailDescription is the sentence a client reads when nothing about the
// failure is its business. One sentence, so a pool dial cannot name the host,
// the port or the database it wanted.
const serverFailDescription = "The server could not finish that. Try again."

// serverFail logs the cause where an operator reads it and answers with the one
// sentence above. The cause stays on the MethodError, which never goes on the
// wire (see MethodError).
func serverFail(what string, err error) *MethodError {
	log.Printf("jmap: %s: %v", what, err)
	return &MethodError{Type: CodeServerFail, Description: serverFailDescription, cause: err}
}

// errorObject is a notUpdated entry for a message fault. An error that carries
// no sentence of its own gets the fixed one: the store's text names the host it
// dialled, and a mail client has no use for that.
func errorObject(err error) map[string]any {
	var methodErr *MethodError
	if errors.As(err, &methodErr) {
		return map[string]any{"type": methodErr.Type, "description": methodErr.Description}
	}
	log.Printf("jmap: unexpected error: %v", err)
	return map[string]any{"type": CodeServerFail, "description": serverFailDescription}
}

// mailboxGet answers Mailbox/get: the account's mailboxes with their stored
// counters (MailboxGetMethod.php returns the row counters, not a recount).
// parentId comes from the paths, because the frozen schema has no parent column
// (mailbox_set.go:196-215).
func (h *Handler) mailboxGet(ctx context.Context, accountID int32) (any, error) {
	boxes, err := h.Store.Mailboxes(ctx, accountID)
	if err != nil {
		return nil, serverFail("Mailbox/get", err)
	}
	parents := mailboxParents(boxes)
	list := make([]map[string]any, 0, len(boxes))
	for _, b := range boxes {
		row := map[string]any{
			"id":           strconv.Itoa(int(b.ID)),
			"name":         b.Name,
			"totalEmails":  b.Total,
			"unreadEmails": b.Unread,
			"sortOrder":    int(b.ID),
		}
		if b.Role != "" {
			row["role"] = strings.TrimPrefix(b.Role, "\\")
		}
		if parent, ok := parents[b.ID]; ok {
			row["parentId"] = strconv.Itoa(int(parent))
		} else if b.ParentID != 0 {
			row["parentId"] = strconv.Itoa(int(b.ParentID))
		}
		list = append(list, row)
	}
	return map[string]any{"accountId": strconv.Itoa(int(accountID)), "list": list, "notFound": []string{}}, nil
}

// threadGet answers Thread/get. The reference's thread objects are the thread id
// plus its email ids; everything else a client shows comes from Email/get.
func (h *Handler) threadGet(ctx context.Context, accountID int32, args json.RawMessage) (any, error) {
	var req struct {
		IDs []string `json:"ids"`
	}
	if err := json.Unmarshal(args, &req); err != nil || len(req.IDs) == 0 {
		return nil, &MethodError{Type: CodeInvalidArguments, Description: "ids is required."}
	}

	list := make([]map[string]any, 0, len(req.IDs))
	notFound := make([]string, 0)
	for _, raw := range req.IDs {
		threadID, err := strconv.Atoi(raw)
		if err != nil {
			notFound = append(notFound, raw)
			continue
		}
		emailIDs, err := h.Store.EmailIDsByThread(ctx, accountID, int32(threadID))
		if err != nil || len(emailIDs) == 0 {
			notFound = append(notFound, raw)
			continue
		}
		list = append(list, map[string]any{"id": raw, "emailIds": emailIDs})
	}
	return map[string]any{"accountId": strconv.Itoa(int(accountID)), "list": list, "notFound": notFound}, nil
}

// emailChanges answers Email/changes. The port has no change log of its own yet:
// the reference's jmap_change_log is written by its ingest, not ours. So the
// honest answers are "nothing changed" and, for the empty state, "everything is
// new"; any other old state asks the client to refetch instead of inventing a
// delta it cannot compute (RFC 8620 §5.2 cannotCalculateChanges).
func (h *Handler) emailChanges(ctx context.Context, accountID int32, args json.RawMessage) (any, error) {
	var req struct {
		SinceState string `json:"sinceState"`
	}
	_ = json.Unmarshal(args, &req)

	current, err := h.Store.EmailState(ctx, accountID)
	if err != nil {
		return nil, serverFail("Email/changes", err)
	}
	currentString := current

	base := map[string]any{
		"accountId":      strconv.Itoa(int(accountID)),
		"oldState":       req.SinceState,
		"newState":       currentString,
		"hasMoreChanges": false,
	}

	if req.SinceState == currentString {
		base["created"] = []string{}
		base["updated"] = []string{}
		base["destroyed"] = []string{}
		return base, nil
	}
	if req.SinceState == "" {
		ids, err := h.Store.AllMessageIDs(ctx, accountID)
		if err != nil {
			return nil, serverFail("Email/changes", err)
		}
		base["created"] = ids
		base["updated"] = []string{}
		base["destroyed"] = []string{}
		return base, nil
	}
	return nil, &MethodError{Type: "cannotCalculateChanges", Description: "This server cannot calculate changes from that state."}
}

// resolveAccount reads "accountId" the way AccountResolver::resolve() does
// (src/Jmap/Account/AccountResolver.php:23-36): the string is required, and an
// id this handler does not serve is accountNotFound.
func (h *Handler) resolveAccount(args json.RawMessage) (jmapserver.Account, int32, error) {
	var envelope struct {
		AccountID json.RawMessage `json:"accountId"`
	}
	_ = json.Unmarshal(args, &envelope) // a malformed envelope reaches the required-string error below, as a missing one does

	var accountID string
	if isNull(envelope.AccountID) || json.Unmarshal(envelope.AccountID, &accountID) != nil || accountID == "" {
		return jmapserver.Account{}, 0, &MethodError{
			Type:        CodeInvalidArguments,
			Description: `A string "accountId" is required.`,
		}
	}

	for _, account := range h.AccountList {
		if string(account.ID) != accountID {
			continue
		}

		number, err := strconv.ParseInt(accountID, 10, 32)
		if err != nil {
			// A JMAP account id is the mail account row id in the reference
			// (AccountResolver compares the string, and every method then
			// casts it). A configured id that is not a number cannot name an
			// account row.
			return jmapserver.Account{}, 0, &MethodError{
				Type:        CodeAccountNotFound,
				Description: `No account "` + accountID + `" for this user.`,
			}
		}

		return account, int32(number), nil
	}

	return jmapserver.Account{}, 0, &MethodError{
		Type:        CodeAccountNotFound,
		Description: `No account "` + accountID + `" for this user.`,
	}
}

// isNull reports an absent or JSON null value. PHP's "??" and its null checks
// treat the two the same.
func isNull(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return true
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return false
	}
	return value == nil
}

// unexpected turns a failure the client must not read into a serverFail. The
// description names the method and nothing else: driver and SQL text stays in
// cause, and the cause is logged here. It is serverFail with the method's name in
// the sentence, which is what the reference answers.
func unexpected(method string, err error) *MethodError {
	log.Printf("jmap: %s: %v", method, err)
	return &MethodError{
		Type:        CodeServerFail,
		Description: "The server could not answer " + method + ".",
		cause:       err,
	}
}
