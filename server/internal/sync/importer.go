// Package sync imports mail from a Source into the frozen schema.
//
// The unit of resumability is one page. The ledger is the mailbox row: the floor
// UID only moves after every UID in a page is stored, so a process that dies
// mid-page leaves nothing half-recorded and the next run refetches that page.
// Fetching the same UID twice is safe; (mailbox_id, imap_uid) is unique in the
// reference schema.
package sync

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"

	"github.com/muava12/pl_mail/server/internal/mailparse"
	"github.com/muava12/pl_mail/server/internal/render"
	"github.com/muava12/pl_mail/server/internal/sanitize"
	"github.com/muava12/pl_mail/server/internal/store"
)

// Source is one mailbox on a mail server. The IMAP client implements it; tests
// use a fake.
type Source interface {
	// HighestUID is the top UID currently in the mailbox.
	HighestUID(ctx context.Context) (uint32, error)
	// Count is the number of messages, used only for the ledger's total.
	Count(ctx context.Context) (int, error)
	// UIDValidity identifies one generation of the mailbox. A change means every
	// stored UID is stale and the import starts again from the top.
	UIDValidity(ctx context.Context) (uint32, error)
	// UIDs returns up to limit UIDs in [low, high], highest first.
	UIDs(ctx context.Context, low, high uint32, limit int) ([]uint32, error)
	// Fetch returns one raw message. The importer parses and stores it; the
	// source only has to hand over the bytes, idempotently.
	Fetch(ctx context.Context, uid uint32) (Fetched, error)
}

// Fetched is one raw message from a Source.
type Fetched struct {
	UID   uint32
	Raw   []byte
	Flags []string
}

// Importer drives one mailbox to a complete import.
type Importer struct {
	Store    *store.Store
	Source   Source
	PageSize int
}

// ErrHeld is returned when another worker holds the mailbox claim.
var ErrHeld = store.ErrBusy

// Run imports until the floor reaches zero. It is safe to call repeatedly.
func (im *Importer) Run(ctx context.Context, mailboxID int32) error {
	if im.PageSize <= 0 {
		im.PageSize = 50
	}

	claim, err := im.Store.ClaimMailbox(ctx, mailboxID)
	if err != nil {
		return err
	}
	defer claim.Release(ctx)

	ledger, err := im.Store.Ledger(ctx, mailboxID)
	if err != nil {
		return err
	}

	validity, err := im.Source.UIDValidity(ctx)
	if err != nil {
		return fmt.Errorf("uid validity: %w", err)
	}

	// A changed UIDVALIDITY invalidates every stored UID. The reference rebuilds
	// the folder in that case, and so do we: keep the ledger's counters honest by
	// starting the paged import over.
	stale := ledger.UIDValidity != 0 && validity != 0 && int64(validity) != ledger.UIDValidity

	// First run: record where the import starts, before fetching anything. A
	// crash right here still leaves a correct floor.
	if ledger.ImportFloorUID == 0 && (ledger.LastSeenUID == 0 || stale) {
		top, err := im.Source.HighestUID(ctx)
		if err != nil {
			return fmt.Errorf("highest uid: %w", err)
		}
		count, err := im.Source.Count(ctx)
		if err != nil {
			return fmt.Errorf("count: %w", err)
		}
		if stale {
			if err := im.Store.ResetSync(ctx, mailboxID); err != nil {
				return err
			}
		}
		if err := im.Store.BeginImport(ctx, mailboxID, int64(validity), int32(top), int32(count)); err != nil {
			return err
		}
		if ledger, err = im.Store.Ledger(ctx, mailboxID); err != nil {
			return err
		}
	}

	for ledger.ImportFloorUID > 0 {
		page, err := im.Source.UIDs(ctx, 1, uint32(ledger.ImportFloorUID), im.PageSize)
		if err != nil {
			return fmt.Errorf("list uids below %d: %w", ledger.ImportFloorUID, err)
		}
		if len(page) == 0 {
			return im.Store.FinishImport(ctx, mailboxID)
		}

		for _, uid := range page {
			fetched, err := im.Source.Fetch(ctx, uid)
			if err != nil {
				return fmt.Errorf("fetch uid %d: %w", uid, err)
			}
			parsed, perr := mailparse.Parse(fetched.Raw)
			if perr != nil {
				// A message the parser cannot read still gets a row: dropping it
				// would make the mailbox disagree with the server forever.
				parsed = mailparse.Parsed{Size: len(fetched.Raw)}
			}
			// The preview must cut the quote with the same rule the reader sees,
			// or a row previews text that opening the mail shows folded away
			// (QuoteCollapser::withoutQuote). Only the HTML-led case needs it: a
			// text part already had its > lines stripped at parse time.
			if parsed.HTML != "" && strings.TrimSpace(parsed.Text) == "" {
				cut := render.WithoutQuote(parsed.HTML)
				parsed.Preview = mailparse.Preview(mailparse.TextFromHTML(cut), mailparse.PreviewLength)
			}

			messageID, err := im.Store.SaveMessage(ctx, mailboxID, ledger.AccountID, uid, parsed)
			if err != nil {
				return err
			}
			// The server is the source of truth for read and starred state, so the
			// import carries those flags in rather than guessing from a header.
			for _, f := range fetched.Flags {
				switch f {
				case "\\Seen":
					if _, err := im.Store.SetSeen(ctx, ledger.AccountID, messageID, true); err != nil {
						return fmt.Errorf("set seen uid %d: %w", uid, err)
					}
				case "\\Flagged":
					if err := im.Store.SetStarred(ctx, ledger.AccountID, messageID, true); err != nil {
						return fmt.Errorf("set starred uid %d: %w", uid, err)
					}
				}
			}
			// Sanitising is a second step for the same reason the reference does it
			// after flush: a cid: reference needs the part id, which only exists
			// once the parts are stored.
			if parsed.HTML != "" {
				// A sanitise livelock is invisible otherwise: it is the only
				// step with no network wait, so it shows up as a stuck import.
				log.Printf("sanitise start uid=%d html=%d msg=%d", uid, len(parsed.HTML), messageID)
				safe, serr := im.safeBody(ctx, messageID, parsed.HTML)
				log.Printf("sanitise done uid=%d", uid)
				if serr != nil {
					return fmt.Errorf("sanitise uid %d: %w", uid, serr)
				}
				if err := im.Store.SetBodyHTMLSafe(ctx, messageID, safe); err != nil {
					return err
				}
			}

			// Threading is a second step because it reads other messages: a reply
			// can only join a thread once its parent is stored.
			if err := im.Store.ThreadMessage(ctx, messageID); err != nil {
				return err
			}
		}

		// Advance only after the whole page is stored. The page is highest first,
		// so page[0] is the highest UID this page proved stored.
		nextFloor := int32(page[len(page)-1]) - 1
		highestStored := int32(page[0])
		remaining := ledger.ImportRemaining - int32(len(page))
		if remaining < 0 {
			remaining = 0
		}
		if err := im.Store.AdvanceImport(ctx, mailboxID, nextFloor, highestStored, remaining); err != nil {
			return err
		}
		if ledger, err = im.Store.Ledger(ctx, mailboxID); err != nil {
			return err
		}
	}
	return im.Store.FinishImport(ctx, mailboxID)
}

// safeBody resolves the message's own cid: references, inlines its styles and
// sanitises it, in the reference's order (MailBodySanitizer.php:124-138).
func (im *Importer) safeBody(ctx context.Context, messageID int32, html string) (string, error) {
	ids, err := im.Store.PartIDs(ctx, messageID)
	if err != nil {
		return "", err
	}
	resolved := sanitize.ResolveCID(html, func(contentID string) (int64, bool) {
		id, ok := ids[contentID]
		return id, ok
	})
	return sanitize.BodyWithInline(resolved, sanitize.Options{})
}

// DryRun pages through the mailbox without storing anything, to size the work.
func (im *Importer) DryRun(ctx context.Context) (int, error) {
	top, err := im.Source.HighestUID(ctx)
	if err != nil {
		return 0, err
	}
	total := 0
	floor := top
	for floor > 0 {
		page, err := im.Source.UIDs(ctx, 1, floor, im.PageSize)
		if err != nil {
			return total, err
		}
		if len(page) == 0 {
			return total, nil
		}
		total += len(page)
		floor = page[len(page)-1] - 1
	}
	return total, nil
}

// ErrPageFailed is what the fake source returns when asked to fail on a page.
var ErrPageFailed = errors.New("source failed on this page (simulated crash)")
