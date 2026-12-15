package store

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

// The contacts family is written here now (#173): internal/contacts keeps the
// vCard parser, the teardown of a CardDAV book and the ranking of an autocomplete
// answer, and holds no SQL.
//
// One rule shapes the import. Idempotency comes from the schema, not from a diff:
// uniq_contacts_contact_book_uid makes (address_book_id, uid) the identity of a
// contact, and a card whose vCard bytes equal the stored ones is left untouched.
// The emails of one contact are reconciled against the card in the same
// transaction, so a card that lost an address loses the row.

// ContactBook names one address book to import into. The book is identified by
// (owner, remote id), which is the collection URL: importing the same book twice
// finds the same row, so the second pass adds no duplicate.
type ContactBook struct {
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

// ContactCard is one parsed card, column for column.
type ContactCard struct {
	UID         string
	DisplayName string
	GivenName   string
	FamilyName  string
	MiddleName  string
	NamePrefix  string
	NameSuffix  string
	Nickname    string
	Company     string
	Department  string
	JobTitle    string
	Emails      []ContactEmail

	// Href and ETag are where the card lives and which version the server holds.
	// Raw is the vCard text itself, stored so a later sync compares bytes instead
	// of re-deriving the row.
	Href string
	ETag string
	Raw  string
}

// ContactEmail is one address of a card: the schema's label column (work, home or
// other) and the primary flag, which the importer reads from the card's PREF.
type ContactEmail struct {
	Address string
	Label   string
	Primary bool
}

// ContactImportResult is what one import did. A second import of an unchanged
// book answers Added 0, Updated 0 and the same Unchanged count.
type ContactImportResult struct {
	BookID    int32
	Added     int
	Updated   int
	Unchanged int
	// Duplicates is every address more than one live contact of the owner holds.
	Duplicates []ContactDuplicate
}

// ContactDuplicate is one email address two or more live contacts of one user
// share. The importer reports these and merges none of them: merging is the
// user's decision, and the schema records it as an undoable action in
// contacts_contact_merge_record.
type ContactDuplicate struct {
	Email    string
	Contacts []ContactAddress
}

// ContactAddress is one row the autocomplete ranks, and one member of a duplicate.
type ContactAddress struct {
	ContactID int32
	Name      string
	Email     string
}

// What one card did. It is unexported because the caller counts the three cases
// rather than reading them.
type contactChange int

const (
	contactUnchanged contactChange = iota
	contactAdded
	contactUpdated
)

// ImportContacts writes the cards into the book and reports what changed.
//
// Every text value in the book and in its cards arrives from a CardDAV server,
// so it is made storable once, here, before the first row is written: one NUL
// byte in a display name stopped a whole import at that card (#191).
//
// The whole import is one transaction: the book row, its cards, their addresses,
// the book's sync stamp and the duplicate report. A card the schema refuses
// therefore fails the import rather than being skipped: Postgres refuses every
// later command in an aborted transaction, so the rows written before it are no
// answer either. The caller decides what a card is at all (internal/contacts
// refuses the one with no UID before this runs).
func (s *Store) ImportContacts(ctx context.Context, book ContactBook, cards []ContactCard) (ContactImportResult, error) {
	book, cards = normalizeBook(book), normalizeCards(cards)

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return ContactImportResult{}, fmt.Errorf("contacts: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	bookID, err := ensureContactBook(ctx, tx, book)
	if err != nil {
		return ContactImportResult{}, err
	}
	result := ContactImportResult{BookID: bookID}

	for _, card := range cards {
		changed, err := writeContactCard(ctx, tx, bookID, book.Owner, card)
		if err != nil {
			return ContactImportResult{}, err
		}
		switch changed {
		case contactAdded:
			result.Added++
		case contactUpdated:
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
		return ContactImportResult{}, fmt.Errorf("contacts: stamp book: %w", err)
	}

	duplicates, err := contactDuplicates(ctx, tx, book.Owner)
	if err != nil {
		return ContactImportResult{}, err
	}
	result.Duplicates = duplicates

	if err := tx.Commit(ctx); err != nil {
		return ContactImportResult{}, fmt.Errorf("contacts: commit: %w", err)
	}
	return result, nil
}

// ensureContactBook finds or creates the address book row and returns its id.
func ensureContactBook(ctx context.Context, tx pgx.Tx, book ContactBook) (int32, error) {
	name := strings.TrimSpace(book.Name)
	if name == "" {
		name = book.RemoteID
	}
	name = truncateText(name, 120) // the column is varchar(120)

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

// writeContactCard reconciles one card with its row and answers what it did.
func writeContactCard(ctx context.Context, tx pgx.Tx, bookID, owner int32, card ContactCard) (contactChange, error) {
	var id int32
	var stored *string
	err := tx.QueryRow(ctx, `
		SELECT id, vcard FROM contacts_contact
		WHERE address_book_id = $1 AND uid = $2 FOR UPDATE`, bookID, card.UID).Scan(&id, &stored)

	added := errors.Is(err, pgx.ErrNoRows)
	if err != nil && !added {
		return contactUnchanged, fmt.Errorf("find contact: %w", err)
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
			return contactUnchanged, fmt.Errorf("insert contact: %w", err)
		}
	} else if stored != nil && *stored == card.Raw {
		// The bytes are the same, so every projection of them already agrees with
		// the row. This is what makes a second import write nothing.
		return contactUnchanged, nil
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
			return contactUnchanged, fmt.Errorf("update contact: %w", err)
		}
	}

	if err := writeContactEmails(ctx, tx, id, card.Emails); err != nil {
		return contactUnchanged, err
	}
	if added {
		return contactAdded, nil
	}
	return contactUpdated, nil
}

// writeContactEmails makes the contact's email rows equal to the card's addresses.
// Emails dropped from the card are deleted; the rest are upserted on the schema's
// own (contact_id, email) unique index.
func writeContactEmails(ctx context.Context, tx pgx.Tx, contactID int32, emails []ContactEmail) error {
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

// contactDuplicates reports every email that more than one live contact of this
// user holds. The same rule the reference applies: report, never merge.
func contactDuplicates(ctx context.Context, tx pgx.Tx, owner int32) ([]ContactDuplicate, error) {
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

	var out []ContactDuplicate
	byEmail := map[string]int{}
	for rows.Next() {
		var email, name string
		var id int32
		if err := rows.Scan(&email, &id, &name); err != nil {
			return nil, fmt.Errorf("contacts: read duplicate: %w", err)
		}
		at, seen := byEmail[email]
		if !seen {
			out = append(out, ContactDuplicate{Email: email})
			at = len(out) - 1
			byEmail[email] = at
		}
		out[at].Contacts = append(out[at].Contacts, ContactAddress{ContactID: id, Name: name, Email: email})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("contacts: read duplicates: %w", err)
	}
	return out, nil
}

// ContactSuggestions reads the superset the composer's autocomplete ranks: every
// email or name of the owner's live contacts that contains the typed text, capped
// so a broad query cannot read a whole address book.
//
// The ordering rules (exact address, then name, then prefix, then substring)
// belong to the product and stay in internal/contacts. The text is escaped here,
// with the same helper the mail search uses, because ILIKE reads three characters
// as syntax and a person typing % means a percent sign.
func (s *Store) ContactSuggestions(ctx context.Context, owner int32, needle string, limit int) ([]ContactAddress, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT c.id, c.display_name, e.email
		FROM contacts_contact_email e
		JOIN contacts_contact c ON c.id = e.contact_id
		WHERE c.usr_id = $1
		  AND c.trashed_at IS NULL
		  AND (e.email ILIKE $2 OR c.display_name ILIKE $2)
		ORDER BY c.display_name, e.email
		LIMIT $3`, owner, "%"+escapeLike(needle)+"%", limit)
	if err != nil {
		return nil, fmt.Errorf("contacts: suggest: %w", err)
	}
	defer rows.Close()

	var found []ContactAddress
	for rows.Next() {
		var a ContactAddress
		if err := rows.Scan(&a.ContactID, &a.Name, &a.Email); err != nil {
			return nil, fmt.Errorf("contacts: suggest: %w", err)
		}
		found = append(found, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("contacts: suggest: %w", err)
	}
	return found, nil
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

// normalizeBook returns the book with the text a column can hold. The name is
// what address_book.name shows and the column is varchar(120), so it is cut
// first and its characters are not split.
func normalizeBook(book ContactBook) ContactBook {
	book.RemoteID = sqlText(book.RemoteID)
	book.Name = truncateText(sqlText(book.Name), 120)
	return book
}

// normalizeCards returns the cards with the text a column can hold, in a slice
// of its own: the caller's cards are not this package's to rewrite.
func normalizeCards(cards []ContactCard) []ContactCard {
	out := make([]ContactCard, len(cards))
	for i, card := range cards {
		out[i] = normalizeCard(card)
	}
	return out
}

// normalizeCard returns one card, column for column, with every value made
// storable. The raw vCard bytes go through the same guard as the projections of
// them: both are text, and the idempotency rule compares like with like.
func normalizeCard(card ContactCard) ContactCard {
	card.UID = sqlText(card.UID)
	card.DisplayName = sqlText(card.DisplayName)
	card.GivenName = sqlText(card.GivenName)
	card.FamilyName = sqlText(card.FamilyName)
	card.MiddleName = sqlText(card.MiddleName)
	card.NamePrefix = sqlText(card.NamePrefix)
	card.NameSuffix = sqlText(card.NameSuffix)
	card.Nickname = sqlText(card.Nickname)
	card.Company = sqlText(card.Company)
	card.Department = sqlText(card.Department)
	card.JobTitle = sqlText(card.JobTitle)
	card.Href = sqlText(card.Href)
	card.ETag = sqlText(card.ETag)
	card.Raw = sqlText(card.Raw)

	if card.Emails != nil {
		emails := make([]ContactEmail, len(card.Emails))
		for i, email := range card.Emails {
			// The address keeps the case the card gives it: lower case is what the
			// duplicate report compares, not what the import stores.
			email.Address = sqlText(email.Address)
			email.Label = sqlText(email.Label)
			emails[i] = email
		}
		card.Emails = emails
	}
	return card
}
