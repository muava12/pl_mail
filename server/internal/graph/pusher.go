// The write-back for a Microsoft account (#233).
//
// Exchange is the third provider whose model is not IMAP's, and the second whose
// message id answers for the message's whole life. What the pass carries is the
// same two markers either way: `flags_touched_at` for read and starred state, and
// `labels_touched_at` for where the message sits.
//
// A move is where Exchange is not Gmail. Gmail carries a move as a label pair on
// one message; Exchange moves the copy and answers with the id the message has
// after the move, because a mailbox without immutable-id support mints a new one.
// The store writes that answer down, so the next pass addresses the message the
// mailbox holds rather than the one it used to.
package graph

import (
	"context"
	"log"
	"net/http"

	"github.com/muava12/pl_mail/server/internal/store"
	"github.com/muava12/pl_mail/server/internal/sync"
)

// Pusher carries one Microsoft account's local changes to Exchange.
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

	token, err := p.Store.GraphToken(ctx, accountID)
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
	changes, err := p.Store.PendingGraphFlags(ctx, accountID)
	if err != nil {
		return err
	}

	var settled []int32
	for _, change := range changes {
		if err := client.SetState(ctx, change.GraphID, change.Seen, change.Starred); err != nil {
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

// pushMoves carries every pending move as the destination folder Graph names.
//
// A destination no Exchange folder answers for is a folder this install created,
// which Exchange has never heard of, so the change is settled rather than retried
// forever; the same rule the IMAP and Gmail passes apply to a folder with no server
// address.
func (p *Pusher) pushMoves(ctx context.Context, client *Client, accountID int32, result *sync.Result) error {
	changes, err := p.Store.PendingGraphMoves(ctx, accountID)
	if err != nil {
		return err
	}
	if len(changes) == 0 {
		return nil
	}
	folders, err := p.Store.GraphFolderIDs(ctx, accountID)
	if err != nil {
		return err
	}

	for _, change := range changes {
		to, known := folders[change.To]
		if !known || to == folders[change.From] {
			// The destination is not one Exchange holds, or the message is already
			// in the folder it is going to. Nothing can be asserted, so the marker
			// is settled and the next pass does not see it again.
			if err := p.Store.SettleMove(ctx, accountID, change.MessageID); err != nil {
				return err
			}
			continue
		}
		moved, err := client.Move(ctx, change.GraphID, to)
		if err != nil {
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
		if err := p.Store.ConfirmGraphMove(ctx, accountID, change.MessageID, change.To, moved); err != nil {
			return err
		}
		result.Moves++
	}
	return nil
}
