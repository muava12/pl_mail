package contacts

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Book names one address book to import into. The book is identified by
// (owner, remote id), which is the collection URL: importing the same book twice
// finds the same row, so the second pass adds no duplicate.
type Book struct {
	// Owner is the user the rows belong to. Every row the import writes carries
	// it, so the autocomplete query is one index scan and never crosses users.
	Owner int32
	// RemoteID is the CardDAV collection URL.
	RemoteID string
	// Name is the label shown for the book.
	Name string
	// AccountID is optional. When set, a delete of that account takes the book
	// with it, which is the reference's rule.
	AccountID *int32
}

// Duplicate is one email address two or more contacts share. The importer
// reports these and merges none of them: merging is the user's decision, and the
// schema records it as an undoable action in contacts_contact_merge_record.
type Duplicate struct {
	Email    string       `json:"email"`
	Contacts []Suggestion `json:"contacts"`
}

// ImportResult is what one import did. A second import of an unchanged book
// answers Added 0, Updated 0 and the same Unchanged count.
type ImportResult struct {
	BookID    int32 `json:"bookId"`
	Added     int   `json:"added"`
	Updated   int   `json:"updated"`
	Unchanged int   `json:"unchanged"`
	// Skipped counts objects that could not be imported at all, with the reason.
	Skipped    []string    `json:"skipped"`
	Duplicates []Duplicate `json:"duplicates"`
}

// Importer writes cards into the frozen contact tables.
type Importer struct {
	Pool *pgxpool.Pool
}

// Import writes the cards into the book and reports what changed.
//
// Idempotency comes from the schema, not from a diff: uniq_contacts_contact_book_uid
// makes (address_book_id, uid) the identity of a contact, and a card whose vCard
// bytes equal the stored ones is left untouched. The emails of one contact are
// reconciled against the card in the same transaction, so a card that lost an
// address loses the row.
func (im *Importer) Import(ctx context.Context, book Book, resources []Resource) (ImportResult, error) {
	if book.Owner == 0 {
		return ImportResult{}, errors.New("contacts: import needs an owner")
	}
	if strings.TrimSpace(book.RemoteID) == "" {
		return ImportResult{}, errors.New("contacts: import needs the book's remote id")
	}

	tx, err := im.Pool.Begin(ctx)
	if err != nil {
		return ImportResult{}, fmt.Errorf("contacts: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	bookID, err := ensureBook(ctx, tx, book)
	if err != nil {
		return ImportResult{}, err
	}
	result := ImportResult{BookID: bookID, Skipped: []string{}}

	// A card the parser cannot read joins the same report as a card the database
	// refuses, so one answer says everything the import could not take.
	cards, unreadable := Cards(resources)
	result.Skipped = append(result.Skipped, unreadable...)

	for _, card := range cards {
		changed, err := writeCard(ctx, tx, bookID, book.Owner, card)
		if err != nil {
			// One bad card must not cost the other cards of the book. A card with no
			// UID is the ordinary case: nothing in the schema can hold it.
			result.Skipped = append(result.Skipped, fmt.Sprintf("%s: %v", card.DisplayName, err))
			continue
		}
		switch changed {
		case cardAdded:
			result.Added++
		case cardUpdated:
			result.Updated++
		default:
			result.Unchanged++
		}
	}

	// The book's own sync stamp, so a later pass can read how it went without
	// parsing the report.
	if _, err := tx.Exec(ctx, `
		UPDATE address_book SET last_synced_at = now(), last_sync_error = NULL, updated_at = now()
		WHERE id = $1`, bookID); err != nil {
		return ImportResult{}, fmt.Errorf("contacts: stamp book: %w", err)
	}

	duplicates, err := duplicates(ctx, tx, book.Owner)
	if err != nil {
		return ImportResult{}, err
	}
	result.Duplicates = duplicates

	if err := tx.Commit(ctx); err != nil {
		return ImportResult{}, fmt.Errorf("contacts: commit: %w", err)
	}
	return result, nil
}

// ensureBook finds or creates the address book row and returns its id.
func ensureBook(ctx context.Context, tx pgx.Tx, book Book) (int32, error) {
	name := strings.TrimSpace(book.Name)
	if name == "" {
		name = book.RemoteID
	}
	if len(name) > 120 {
		name = name[:120] // the column is varchar(120)
	}

	var id int32
	err := tx.QueryRow(ctx, `
		SELECT id FROM address_book WHERE usr_id = $1 AND remote_id = $2
		ORDER BY id LIMIT 1`, book.Owner, book.RemoteID).Scan(&id)
	switch {
	case err == nil:
		if _, err := tx.Exec(ctx, `
			UPDATE address_book SET name = $2, updated_at = now() WHERE id = $1`, id, name); err != nil {
			return 0, fmt.Errorf("contacts: update book: %w", err)
		}
		return id, nil
	case !errors.Is(err, pgx.ErrNoRows):
		return 0, fmt.Errorf("contacts: find book: %w", err)
	}

	// The two unique indexes over address_book are both account-scoped, so a book
	// with no account has no constraint to trip over. An import per user runs on
	// one worker, so the select-then-insert above is not a race in practice; the
	// row it might duplicate would still be one book per import.
	err = tx.QueryRow(ctx, `
		INSERT INTO address_book (remote_id, name, created_at, updated_at, usr_id, account_id)
		VALUES ($1, $2, now(), now(), $3, $4)
		RETURNING id`, book.RemoteID, name, book.Owner, book.AccountID).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("contacts: create book: %w", err)
	}
	return id, nil
}

type change int

const (
	cardUnchanged change = iota
	cardAdded
	cardUpdated
)

// writeCard reconciles one card with its row and answers what it did.
func writeCard(ctx context.Context, tx pgx.Tx, bookID, owner int32, card Card) (change, error) {
	if strings.TrimSpace(card.UID) == "" {
		return cardUnchanged, ErrNoUID
	}

	var id int32
	var stored *string
	err := tx.QueryRow(ctx, `
		SELECT id, vcard FROM contacts_contact
		WHERE address_book_id = $1 AND uid = $2 FOR UPDATE`, bookID, card.UID).Scan(&id, &stored)

	added := errors.Is(err, pgx.ErrNoRows)
	if err != nil && !added {
		return cardUnchanged, fmt.Errorf("find contact: %w", err)
	}

	if added {
		err = tx.QueryRow(ctx, `
			INSERT INTO contacts_contact (
				uid, href, etag, vcard, sync_state, display_name,
				given_name, family_name, middle_name, name_prefix, name_suffix,
				nickname, company, department, job_title,
				tags, source, created_at, updated_at, usr_id, address_book_id)
			VALUES ($1,$2,$3,$4,'clean',$5,
				$6,$7,$8,$9,$10,
				$11,$12,$13,$14,
				'[]'::json,'carddav',now(),now(),$15,$16)
			RETURNING id`,
			card.UID, card.Href, card.ETag, card.Raw, card.DisplayName,
			nullText(card.GivenName), nullText(card.FamilyName), nullText(card.MiddleName),
			nullText(card.NamePrefix), nullText(card.NameSuffix),
			nullText(card.Nickname), nullText(card.Company), nullText(card.Department),
			nullText(card.JobTitle), owner, bookID).Scan(&id)
		if err != nil {
			return cardUnchanged, fmt.Errorf("insert contact: %w", err)
		}
	} else if stored != nil && *stored == card.Raw {
		// The bytes are the same, so every projection of them already agrees with
		// the row. This is what makes a second import write nothing.
		return cardUnchanged, nil
	} else {
		if _, err := tx.Exec(ctx, `
			UPDATE contacts_contact SET
				href = $2, etag = $3, vcard = $4, display_name = $5,
				given_name = $6, family_name = $7, middle_name = $8,
				name_prefix = $9, name_suffix = $10, nickname = $11,
				company = $12, department = $13, job_title = $14,
				sync_state = 'clean', updated_at = now()
			WHERE id = $1`,
			id, card.Href, card.ETag, card.Raw, card.DisplayName,
			nullText(card.GivenName), nullText(card.FamilyName), nullText(card.MiddleName),
			nullText(card.NamePrefix), nullText(card.NameSuffix), nullText(card.Nickname),
			nullText(card.Company), nullText(card.Department), nullText(card.JobTitle),
		); err != nil {
			return cardUnchanged, fmt.Errorf("update contact: %w", err)
		}
	}

	if err := writeEmails(ctx, tx, id, card.Emails); err != nil {
		return cardUnchanged, err
	}
	if added {
		return cardAdded, nil
	}
	return cardUpdated, nil
}

// writeEmails makes the contact's email rows equal to the card's addresses.
// Emails dropped from the card are deleted; the rest are upserted on the schema's
// own (contact_id, email) unique index.
func writeEmails(ctx context.Context, tx pgx.Tx, contactID int32, emails []Email) error {
	kept := make([]string, 0, len(emails))
	for _, e := range emails {
		kept = append(kept, e.Address)
		if _, err := tx.Exec(ctx, `
			INSERT INTO contacts_contact_email (email, label, is_primary, created_at, updated_at, contact_id)
			VALUES ($1, $2, $3, now(), now(), $4)
			ON CONFLICT (contact_id, email) DO UPDATE SET
				label = EXCLUDED.label,
				is_primary = EXCLUDED.is_primary,
				updated_at = now()`,
			e.Address, e.Label, e.Primary, contactID); err != nil {
			return fmt.Errorf("upsert email %s: %w", e.Address, err)
		}
	}

	// email is varchar(320); a card may hold more addresses than kept, and length()
	// keeps the comparison inside the column's own type.
	if _, err := tx.Exec(ctx, `
		DELETE FROM contacts_contact_email
		WHERE contact_id = $1 AND NOT (email = ANY($2))`, contactID, kept); err != nil {
		return fmt.Errorf("drop stale emails: %w", err)
	}
	return nil
}

// duplicates reports every email that more than one live contact of this user
// holds. The same rule the reference applies: report, never merge.
func duplicates(ctx context.Context, tx pgx.Tx, owner int32) ([]Duplicate, error) {
	rows, err := tx.Query(ctx, `
		SELECT lower(e.email), c.id, c.display_name
		FROM contacts_contact_email e
		JOIN contacts_contact c ON c.id = e.contact_id
		WHERE c.usr_id = $1
		  AND c.trashed_at IS NULL
		  AND lower(e.email) IN (
			SELECT lower(x.email)
			FROM contacts_contact_email x
			JOIN contacts_contact y ON y.id = x.contact_id
			WHERE y.usr_id = $1 AND y.trashed_at IS NULL
			GROUP BY lower(x.email)
			HAVING count(DISTINCT x.contact_id) > 1)
		ORDER BY lower(e.email), c.id`, owner)
	if err != nil {
		return nil, fmt.Errorf("contacts: find duplicates: %w", err)
	}
	defer rows.Close()

	var out []Duplicate
	byEmail := map[string]int{}
	for rows.Next() {
		var email, name string
		var id int32
		if err := rows.Scan(&email, &id, &name); err != nil {
			return nil, fmt.Errorf("contacts: read duplicate: %w", err)
		}
		at, seen := byEmail[email]
		if !seen {
			out = append(out, Duplicate{Email: email})
			at = len(out) - 1
			byEmail[email] = at
		}
		out[at].Contacts = append(out[at].Contacts, Suggestion{ContactID: id, Name: name, Email: email})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("contacts: read duplicates: %w", err)
	}
	return out, nil
}

// nullText keeps an absent column NULL rather than "". The frozen schema allows
// both; an empty string and a missing value mean different things to a JMAP
// client that reads the contact back.
func nullText(s string) *string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	return &s
}
