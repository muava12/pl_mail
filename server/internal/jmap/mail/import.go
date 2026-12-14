package mail

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"

	"github.com/muava12/pl_mail/server/internal/mailparse"
	"github.com/muava12/pl_mail/server/internal/sanitize"
)

// Email/import: an uploaded RFC 5322 blob into a stored message, its body sanitised
// the way an IMAP fetch sanitises it.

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
