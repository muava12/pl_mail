package contacts

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/muava12/pl_mail/server/internal/store"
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

// ImportStore is the persistence this package writes: the contact family of the
// frozen schema, written by internal/store. It is an interface so the package
// keeps no driver import and a test can drive the import over a narrow fake.
type ImportStore interface {
	ImportContacts(ctx context.Context, book store.ContactBook, cards []store.ContactCard) (store.ContactImportResult, error)
}

// Importer writes cards into the frozen contact tables.
type Importer struct {
	store ImportStore
}

// NewImporter wraps a store.
func NewImporter(s ImportStore) *Importer { return &Importer{store: s} }

// Import writes the cards into the book and reports what changed.
//
// The book, its cards, their addresses and the duplicate report are one
// transaction in internal/store. What this type adds is what the schema cannot
// know: which objects are cards at all, and which of them has no identity to
// write under.
func (im *Importer) Import(ctx context.Context, book Book, resources []Resource) (ImportResult, error) {
	if book.Owner == 0 {
		return ImportResult{}, errors.New("contacts: import needs an owner")
	}
	if strings.TrimSpace(book.RemoteID) == "" {
		return ImportResult{}, errors.New("contacts: import needs the book's remote id")
	}

	// A card the parser cannot read joins the same report as a card the database
	// refuses, so one answer says everything the import could not take.
	cards, unreadable := Cards(resources)
	result := ImportResult{Skipped: append([]string{}, unreadable...)}

	// A card with no UID is the ordinary case nothing in the schema can hold: the
	// identity of a contact is (address_book_id, uid). It is refused here, before
	// the transaction opens.
	ready := make([]store.ContactCard, 0, len(cards))
	for _, card := range cards {
		if strings.TrimSpace(card.UID) == "" {
			result.Skipped = append(result.Skipped, fmt.Sprintf("%s: %v", card.DisplayName, ErrNoUID))
			continue
		}
		ready = append(ready, contactCardOf(card))
	}

	written, err := im.store.ImportContacts(ctx, store.ContactBook{
		Owner:     book.Owner,
		RemoteID:  book.RemoteID,
		Name:      book.Name,
		AccountID: book.AccountID,
	}, ready)
	if err != nil {
		return ImportResult{}, err
	}

	result.BookID = written.BookID
	result.Added, result.Updated, result.Unchanged = written.Added, written.Updated, written.Unchanged
	for _, dup := range written.Duplicates {
		result.Duplicates = append(result.Duplicates, duplicateOf(dup))
	}
	return result, nil
}

// contactCardOf is one parsed card as the row it becomes. The columns the row
// does not name stay out: nothing else is parsed, so nothing else is written.
func contactCardOf(card Card) store.ContactCard {
	out := store.ContactCard{
		UID:         card.UID,
		DisplayName: card.DisplayName,
		GivenName:   card.GivenName,
		FamilyName:  card.FamilyName,
		MiddleName:  card.MiddleName,
		NamePrefix:  card.NamePrefix,
		NameSuffix:  card.NameSuffix,
		Nickname:    card.Nickname,
		Company:     card.Company,
		Department:  card.Department,
		JobTitle:    card.JobTitle,
		Href:        card.Href,
		ETag:        card.ETag,
		Raw:         card.Raw,
	}
	out.Emails = make([]store.ContactEmail, 0, len(card.Emails))
	for _, e := range card.Emails {
		out.Emails = append(out.Emails, store.ContactEmail{Address: e.Address, Label: e.Label, Primary: e.Primary})
	}
	return out
}

// duplicateOf is one reported duplicate as the answer names it.
func duplicateOf(dup store.ContactDuplicate) Duplicate {
	out := Duplicate{Email: dup.Email}
	for _, c := range dup.Contacts {
		out.Contacts = append(out.Contacts, Suggestion{ContactID: c.ContactID, Name: c.Name, Email: c.Email})
	}
	return out
}
