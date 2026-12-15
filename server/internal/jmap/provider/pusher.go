// The write-back for a JMAP account (#233).
//
// JMAP is the fourth provider and the first whose server is not a mail provider at
// all: it is an API on the incoming host, and what a message is lives in its
// keywords and its mailboxIds. Read is `$seen`, starred is `$flagged`, and a move
// is the mailboxIds entry leaving and the other arriving — one `Email/set` per
// message, and the same two markers on the row decide which message gets it.
//
// Nothing above this file knows any of that. Push answers the interface the IMAP,
// Gmail and Graph passes answer, the result is the same shape, and a refusal is
// still the provider's own sentence with the marker left in place for the next
// pass.
package provider

import (
	"context"
	"log"
	"net/http"

	"github.com/muava12/pl_mail/server/internal/store"
	"github.com/muava12/pl_mail/server/internal/sync"
)

// The two keywords this port's read and starred state are carried as (RFC 8621
// §4.1.1). They are the server's own names, not translated here, for the same
// reason the Gmail pass sends UNREAD and STARRED as Gmail spells them.
const (
	KeywordSeen    = "$seen"
	KeywordFlagged = "$flagged"
)

// Pusher carries one JMAP account's local changes to its server.
type Pusher struct {
	Store *store.Store
	// HTTP is the client the calls go out on, here so a test can hand the pass a
	// client of its own. nil is http.DefaultClient.
	HTTP *http.Client
}

// Push carries the account's pending read, starred and move changes.
func (p *Pusher) Push(ctx context.Context, accountID int32) (sync.Result, error) {
	var result sync.Result

	access, err := p.Store.JmapAccess(ctx, accountID)
	if err != nil {
		return result, err
	}
	client := &Client{
		SessionURL: access.SessionURL,
		Username:   access.Username,
		Password:   access.Password,
		TokenAuth:  access.TokenAuth,
		HTTP:       p.HTTP,
	}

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
	changes, err := p.Store.PendingJmapFlags(ctx, accountID)
	if err != nil {
		return err
	}

	var settled []int32
	for _, change := range changes {
		if err := client.SetPatch(ctx, change.JmapID, keywordPatch(change.Seen, change.Starred)); err != nil {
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

// pushMoves carries every pending move as the pair of mailboxIds entries it is.
//
// A destination no JMAP mailbox answers for is a folder this install created, which
// the server has never heard of, so the change is settled rather than retried
// forever; the same rule the other three passes apply to a folder with no server
// address.
func (p *Pusher) pushMoves(ctx context.Context, client *Client, accountID int32, result *sync.Result) error {
	changes, err := p.Store.PendingJmapMoves(ctx, accountID)
	if err != nil {
		return err
	}
	if len(changes) == 0 {
		return nil
	}
	mailboxes, err := p.Store.JmapMailboxIDs(ctx, accountID)
	if err != nil {
		return err
	}

	for _, change := range changes {
		to, known := mailboxes[change.To]
		from, sourceKnown := mailboxes[change.From]
		if !known || !sourceKnown || to == from {
			// Either folder is not one the server holds, or the message is already
			// in the mailbox it is going to. Nothing can be asserted, so the marker
			// is settled and the next pass does not see it again.
			if err := p.Store.SettleMove(ctx, accountID, change.MessageID); err != nil {
				return err
			}
			continue
		}
		if err := client.SetPatch(ctx, change.JmapID, mailboxPatch(from, to)); err != nil {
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
		if err := p.Store.ConfirmJmapMove(ctx, accountID, change.MessageID, change.To); err != nil {
			return err
		}
		result.Moves++
	}
	return nil
}

// keywordPatch is the two keywords one message must end up with.
//
// Both are always sent, so the server converges whichever way it was: a null in a
// JMAP patch takes the keyword off and a true puts it on. The IMAP pass asserts its
// two flags the same way, for the same reason.
func keywordPatch(seen, starred bool) map[string]any {
	patch := map[string]any{}
	if seen {
		patch["keywords/"+KeywordSeen] = true
	} else {
		patch["keywords/"+KeywordSeen] = nil
	}
	if starred {
		patch["keywords/"+KeywordFlagged] = true
	} else {
		patch["keywords/"+KeywordFlagged] = nil
	}
	return patch
}

// mailboxPatch is the pair of mailboxIds entries that makes one move: the mailbox
// the message leaves loses it, the one it arrives in gains it.
func mailboxPatch(from, to string) map[string]any {
	return map[string]any{
		"mailboxIds/" + from: nil,
		"mailboxIds/" + to:   true,
	}
}
