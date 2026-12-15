// The write-back for a Gmail account (#225).
//
// Gmail is the first provider whose model is not IMAP's, and that is the whole
// point of this file: a message is one id for its whole life, "read" is the absence
// of the UNREAD label, "starred" is the presence of STARRED, and a move is those
// labels changing rather than a copy arriving somewhere. So the pass is one
// `messages.modify` per message, and the two markers on the row are still what
// decides which message gets it.
//
// Nothing above this file knows any of that. Push is the same interface the IMAP
// runner answers, the result is the same shape, and a refusal is still the
// provider's own sentence with the marker left in place for the next pass.
package gmail

import (
	"context"
	"log"
	"net/http"

	"github.com/muava12/pl_mail/server/internal/store"
	"github.com/muava12/pl_mail/server/internal/sync"
)

// Pusher carries one Gmail account's local changes to Gmail.
type Pusher struct {
	Store *store.Store
	// Base and HTTP are the client's, here so a test can point the pass at a fake
	// server without a second way in.
	Base string
	HTTP *http.Client
}

// Push carries the account's pending read, starred and move changes.
func (p *Pusher) Push(ctx context.Context, accountID int32) (sync.Result, error) {
	var result sync.Result

	token, err := p.Store.GmailToken(ctx, accountID)
	if err != nil {
		return result, err
	}
	client := &Client{Base: p.Base, Token: token, HTTP: p.HTTP}

	if err := p.pushFlags(ctx, client, accountID, &result); err != nil {
		return result, err
	}
	if err := p.pushMoves(ctx, client, accountID, &result); err != nil {
		return result, err
	}

	for _, refusal := range result.Refusals {
		// The provider's answer, not a bug: one line per message, so the number on
		// the screen has a sentence beside it in the log.
		log.Printf("write-back: %s", refusal.Sentence())
	}
	return result, nil
}

// pushFlags asserts every pending read and starred change.
func (p *Pusher) pushFlags(ctx context.Context, client *Client, accountID int32, result *sync.Result) error {
	changes, err := p.Store.PendingGmailFlags(ctx, accountID)
	if err != nil {
		return err
	}

	var settled []int32
	for _, change := range changes {
		add, remove := flagLabels(change.Seen, change.Starred)
		if err := client.Modify(ctx, change.GmailID, add, remove); err != nil {
			if refusal, ok := asRefused(err); ok {
				result.Refusals = append(result.Refusals, sync.Refusal{
					MessageID: change.MessageID,
					Operation: "read and starred state",
					Mailbox:   change.Mailbox,
					Err:       refusal,
				})
				continue
			}
			return err
		}
		settled = append(settled, change.MessageID)
		result.Flags++
	}
	return p.Store.ConfirmFlags(ctx, accountID, settled)
}

// pushMoves carries every pending move as the label set it is.
//
// A destination outside the label map is a folder this install created, which Gmail
// has never heard of, so the change is settled rather than retried forever; the
// same rule the IMAP pass applies to a folder with no server path.
func (p *Pusher) pushMoves(ctx context.Context, client *Client, accountID int32, result *sync.Result) error {
	changes, err := p.Store.PendingGmailMoves(ctx, accountID)
	if err != nil {
		return err
	}
	if len(changes) == 0 {
		return nil
	}
	labels, err := p.Store.GmailFolderLabels(ctx, accountID)
	if err != nil {
		return err
	}

	for _, change := range changes {
		to, known := labels[change.To]
		from, sourceKnown := labels[change.From]
		if !known || !sourceKnown || to == from {
			// Either folder is not one Gmail holds, or the message is already
			// labelled where it is going. Nothing can be asserted, so the marker is
			// settled and the next pass does not see it again.
			if err := p.Store.SettleMove(ctx, accountID, change.MessageID); err != nil {
				return err
			}
			continue
		}
		if err := client.Modify(ctx, change.GmailID, []string{to}, []string{from}); err != nil {
			if refusal, ok := asRefused(err); ok {
				result.Refusals = append(result.Refusals, sync.Refusal{
					MessageID: change.MessageID,
					Operation: "move",
					Mailbox:   change.Mailbox,
					Err:       refusal,
				})
				continue
			}
			return err
		}
		if err := p.Store.ConfirmGmailMove(ctx, accountID, change.MessageID, change.To); err != nil {
			return err
		}
		result.Moves++
	}
	return nil
}

// flagLabels turns local state into the two halves of one modify call: a read
// message must not carry UNREAD, a starred one must carry STARRED.
//
// Both halves are always sent, so the server converges whichever way it was. The
// IMAP pass does the same with its STORE, for the same reason.
func flagLabels(seen, starred bool) (add, remove []string) {
	if seen {
		remove = append(remove, LabelUnread)
	} else {
		add = append(add, LabelUnread)
	}
	if starred {
		add = append(add, LabelStarred)
	} else {
		remove = append(remove, LabelStarred)
	}
	return add, remove
}
