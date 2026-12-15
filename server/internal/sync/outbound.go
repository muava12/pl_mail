// The write-back: what the person changed here must reach the server (#141).
//
// The reference pushes every local change outward at the moment it is made, one
// Messenger job per write. This port has no queue, and it must not grow one: the
// frozen schema has no table for a pending job, and the two columns the
// reference already keeps for exactly this reason say enough on their own.
// message.flags_touched_at means "read or starred state changed here and the
// server has not confirmed it"; labels_touched_at says the same about where the
// message sits. A pass therefore does not replay a log, it converges the server
// onto local truth: read the pending rows, assert the state they describe, and
// clear the marker for what the server accepted.
//
// That is why the pass is idempotent without an idempotency key. STORE asserts
// flags rather than toggling them, so running it twice leaves the same server
// state; a MOVE is driven by a row that is settled by the same write that makes
// it un-replayable. A run that dies between the server's answer and the database
// write costs one repeated assertion — or, for a move, one refusal the pass
// reports, because the message is already where it was going.
//
// A refusal is not an error. The server saying NO to one message means this
// message cannot be carried right now (a full mailbox, a folder that vanished),
// and the marker stays so the next pass tries again and the screen can say how
// many changes are waiting. Only a failure that says nothing about the message
// itself — the connection died, the login was refused — ends the pass with an
// error, and even that leaves every marker in place.
package sync

import (
	"context"
	"errors"
	"fmt"
	"log"

	goimap "github.com/emersion/go-imap/v2"

	"github.com/muava12/pl_mail/server/internal/store"
)

// Target is the server, seen from the write side. The IMAP client implements it;
// a test answers with a fake when it wants to prove the refusal rule.
type Target interface {
	// Select points the connection at one folder.
	Select(mailbox string) error
	// StoreFlags asserts the flags one message must carry: add is what it must
	// have, remove is what it must not.
	StoreFlags(uid uint32, add, remove []string) error
	// Move takes a message out of the selected folder and answers the UID it has
	// in its destination.
	Move(uid uint32, destination string) (uint32, error)
}

// The two flags this pass carries. They are the protocol's own names, which the
// schema also stores in message.flags and message_location.server_flags, so
// nothing has to translate between the database and the wire.
const (
	flagSeen    = `\Seen`
	flagFlagged = `\Flagged`
)

// Pusher carries one account's local changes to its mail server.
type Pusher struct {
	Store  *store.Store
	Target Target
}

// Refusal is one change the server would not accept. It is the state the person
// sees, so it names the message and the operation rather than the wire.
type Refusal struct {
	MessageID int32
	Operation string
	Mailbox   string
	Err       error
}

// Sentence is the refusal as a person reads it: which change, which message,
// where it sits, and the provider's own words. One place, because the screen and
// the sweep's log must not describe the same refusal two ways (#225).
func (r Refusal) Sentence() string {
	return fmt.Sprintf("%s of message %d in %s: %v", r.Operation, r.MessageID, r.Mailbox, r.Err)
}

// Result is what one pass did. Flags and Moves count what the server accepted.
type Result struct {
	Flags    int
	Moves    int
	Refusals []Refusal
}

// Err means the pass stopped for a reason that is not about one message. The
// caller reports it and retries on its own schedule; every marker is untouched.
func (p *Pusher) Run(ctx context.Context, accountID int32) (Result, error) {
	var result Result

	folders, err := p.Store.ProviderFolders(ctx, accountID)
	if err != nil {
		return result, err
	}

	if err := p.pushFlags(ctx, accountID, folders, &result); err != nil {
		return result, err
	}
	if err := p.pushMoves(ctx, accountID, folders, &result); err != nil {
		return result, err
	}

	for _, refusal := range result.Refusals {
		// A refusal is the provider's answer, not a bug: one line per message, at
		// warning level, because it is the thing somebody will ask about.
		log.Printf("write-back: %s of message %d in %s refused: %v",
			refusal.Operation, refusal.MessageID, refusal.Mailbox, refusal.Err)
	}
	return result, nil
}

// pushFlags asserts every pending read and starred change, folder by folder so
// the connection is selected once per folder rather than once per message.
func (p *Pusher) pushFlags(ctx context.Context, accountID int32, folders map[int32]string, result *Result) error {
	changes, err := p.Store.PendingFlagChanges(ctx, accountID)
	if err != nil {
		return err
	}

	var settled []int32
	current := int32(0)
	selected := false

	for _, change := range changes {
		path, provider := folders[change.MailboxID]
		if !provider {
			// The message sits in a folder this install created, which exists on no
			// server: there is no UID there to talk about, so the change is settled
			// rather than carried, and the next pass does not see it again.
			settled = append(settled, change.MessageID)
			continue
		}
		if !selected || current != change.MailboxID {
			if err := p.Target.Select(path); err != nil {
				return fmt.Errorf("select %s: %w", path, err)
			}
			current, selected = change.MailboxID, true
		}

		// Local truth is the answer: the message either is read or is not, so the
		// pass sends both halves and the server converges whichever way it was.
		add, remove := wantedFlags(change.Seen, change.Starred)
		if err := p.Target.StoreFlags(change.UID, add, remove); err != nil {
			if refusal, ok := refusalOf(err); ok {
				result.Refusals = append(result.Refusals, Refusal{
					MessageID: change.MessageID,
					Operation: "read and starred state",
					Mailbox:   path,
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

// pushMoves carries every pending move, and settles the ones the server cannot
// be asked about because their destination exists only here.
func (p *Pusher) pushMoves(ctx context.Context, accountID int32, folders map[int32]string, result *Result) error {
	changes, err := p.Store.PendingMoveChanges(ctx, accountID)
	if err != nil {
		return err
	}

	for _, change := range changes {
		destination, provider := folders[change.ToMailboxID]
		if !provider {
			if err := p.Store.SettleMove(ctx, accountID, change.MessageID); err != nil {
				return err
			}
			continue
		}
		from, known := folders[change.FromMailboxID]
		if !known {
			// The folder the copy arrived in is not a provider folder any more, so
			// the UID names nothing on the server. Settling is the honest answer:
			// retrying would never succeed.
			if err := p.Store.SettleMove(ctx, accountID, change.MessageID); err != nil {
				return err
			}
			continue
		}

		if err := p.Target.Select(from); err != nil {
			return fmt.Errorf("select %s: %w", from, err)
		}
		newUID, err := p.Target.Move(change.UID, destination)
		if err != nil {
			if refusal, ok := refusalOf(err); ok {
				result.Refusals = append(result.Refusals, Refusal{
					MessageID: change.MessageID,
					Operation: "move",
					Mailbox:   from,
					Err:       refusal,
				})
				continue
			}
			return err
		}
		if err := p.Store.ConfirmMove(ctx, accountID, change.MessageID,
			change.FromMailboxID, change.ToMailboxID, newUID); err != nil {
			return err
		}
		result.Moves++
	}
	return nil
}

// wantedFlags turns local state into the two halves of a STORE. A message that
// must be read is asserted with +Seen and, being read, is not asserted with
// -Seen: sending both would make the order of the two commands decide the
// outcome.
func wantedFlags(seen, starred bool) (add, remove []string) {
	if seen {
		add = append(add, flagSeen)
	} else {
		remove = append(remove, flagSeen)
	}
	if starred {
		add = append(add, flagFlagged)
	} else {
		remove = append(remove, flagFlagged)
	}
	return add, remove
}

// refusalOf answers the server's own refusal, and false for a failure that says
// nothing about the message. A NO or a BAD from the protocol is a decision about
// this command; a closed connection is not, and it must end the pass instead of
// being recorded once per pending message.
func refusalOf(err error) (error, bool) {
	var refused *goimap.Error
	if errors.As(err, &refused) {
		return err, true
	}
	return nil, false
}
