//go:build integration

package store

import (
	"context"
	"strings"
	"testing"
)

// The contact writes and the autocomplete read live here now (#173), so they are
// proved here: the idempotency the schema gives the import, the address rows it
// reconciles, the duplicate report, and the superset the composer ranks.
// internal/contacts' own integration test proves what the package makes of these
// answers.

// fixtureContactOwner is one user with one account, which address_book's account
// column takes.
func fixtureContactOwner(t *testing.T, s *Store) (userID, accountID int32) {
	t.Helper()
	ctx := context.Background()
	email := fixtureEmail("contacts-store")

	if err := s.pool.QueryRow(ctx, `
		INSERT INTO "user" (email, roles, password, name_first, name_last, created_at, updated_at)
		VALUES ($1, '["ROLE_USER"]'::json, 'x', 'Contacts', 'Test', now(), now())
		RETURNING id`, email).Scan(&userID); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	cleanupUser(t, s, userID)

	if err := s.pool.QueryRow(ctx, `
		INSERT INTO account (username, auth_type, created_at, updated_at, usr_id, is_primary,
		                     graph_delta_links, incoming_protocol)
		VALUES ($1, 'password', now(), now(), $2, true, '{}', 'imap')
		RETURNING id`, email, userID).Scan(&accountID); err != nil {
		t.Fatalf("insert account: %v", err)
	}
	return userID, accountID
}

// oneCard is one vCard's worth of row, which is what internal/contacts derives
// from the bytes a book sends.
func oneCard(uid, name, href, raw string, emails ...ContactEmail) ContactCard {
	return ContactCard{UID: uid, DisplayName: name, Href: href, ETag: "1", Raw: raw, Emails: emails}
}

func TestImportContactsIsIdempotentAndReconcilesAddresses(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	userID, accountID := fixtureContactOwner(t, s)
	book := ContactBook{Owner: userID, RemoteID: "http://carddav.test/book/", Name: "Book", AccountID: &accountID}

	raw := "BEGIN:VCARD\nVERSION:4.0\nUID:ada\nFN:Ada Lovelace\nEND:VCARD\n"
	cards := []ContactCard{oneCard("ada", "Ada Lovelace", "http://carddav.test/book/ada.vcf", raw,
		ContactEmail{Address: "ada@analytical.example", Label: "work", Primary: true},
		ContactEmail{Address: "ada@home.example", Label: "home"})}

	first, err := s.ImportContacts(ctx, book, cards)
	if err != nil {
		t.Fatalf("first import: %v", err)
	}
	if first.Added != 1 || first.Updated != 0 || first.Unchanged != 0 || first.BookID == 0 {
		t.Fatalf("first import = %+v, want one added card in a real book", first)
	}

	// The same bytes again: the schema's identity finds the row, and equal vCard
	// bytes mean there is nothing to write.
	second, err := s.ImportContacts(ctx, book, cards)
	if err != nil {
		t.Fatalf("second import: %v", err)
	}
	if second.Added != 0 || second.Updated != 0 || second.Unchanged != 1 {
		t.Fatalf("second import = %+v, want one unchanged card", second)
	}
	if second.BookID != first.BookID {
		t.Errorf("the second import made book %d, the first made %d: one book, one row", second.BookID, first.BookID)
	}

	// A changed card is written once, and an address it dropped loses its row.
	changed := "BEGIN:VCARD\nVERSION:4.0\nUID:ada\nFN:Ada Lovelace\nTITLE:Countess\nEND:VCARD\n"
	cards = []ContactCard{oneCard("ada", "Ada Lovelace", "http://carddav.test/book/ada.vcf", changed,
		ContactEmail{Address: "ada@analytical.example", Label: "work", Primary: true})}
	third, err := s.ImportContacts(ctx, book, cards)
	if err != nil {
		t.Fatalf("third import: %v", err)
	}
	if third.Added != 0 || third.Updated != 1 || third.Unchanged != 0 {
		t.Fatalf("third import = %+v, want one updated card", third)
	}

	var stored string
	if err := s.pool.QueryRow(ctx, `SELECT vcard FROM contacts_contact WHERE address_book_id = $1`,
		first.BookID).Scan(&stored); err != nil {
		t.Fatalf("read contact: %v", err)
	}
	if stored != changed {
		t.Errorf("stored vCard = %q, want the changed bytes", stored)
	}
	var emails int
	if err := s.pool.QueryRow(ctx, `
		SELECT count(*) FROM contacts_contact_email e
		JOIN contacts_contact c ON c.id = e.contact_id
		WHERE c.address_book_id = $1`, first.BookID).Scan(&emails); err != nil {
		t.Fatalf("count emails: %v", err)
	}
	if emails != 1 {
		t.Errorf("emails = %d, want 1: the dropped address must lose its row", emails)
	}

	// The book's own sync stamp is part of the same transaction.
	var synced bool
	if err := s.pool.QueryRow(ctx, `SELECT last_synced_at IS NOT NULL FROM address_book WHERE id = $1`,
		first.BookID).Scan(&synced); err != nil {
		t.Fatalf("read book stamp: %v", err)
	}
	if !synced {
		t.Error("the import did not stamp the book's last_synced_at")
	}
}

func TestImportContactsReportsDuplicatesAndMergesNothing(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	userID, _ := fixtureContactOwner(t, s)
	book := ContactBook{Owner: userID, RemoteID: "http://carddav.test/dupes/", Name: "Dupes"}

	cards := []ContactCard{
		oneCard("a", "Ada One", "http://carddav.test/dupes/a.vcf", "a",
			ContactEmail{Address: "shared@example.test", Label: "work"}),
		oneCard("b", "Ada Two", "http://carddav.test/dupes/b.vcf", "b",
			ContactEmail{Address: "shared@example.test", Label: "work"}),
	}

	result, err := s.ImportContacts(ctx, book, cards)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if result.Added != 2 {
		t.Fatalf("import = %+v, want two added cards", result)
	}
	if len(result.Duplicates) != 1 {
		t.Fatalf("duplicates = %+v, want the one shared address", result.Duplicates)
	}
	dup := result.Duplicates[0]
	if dup.Email != "shared@example.test" || len(dup.Contacts) != 2 {
		t.Fatalf("duplicate = %+v, want the address and both contacts", dup)
	}

	// Reported, never merged: both rows are still there.
	var contacts int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM contacts_contact WHERE address_book_id = $1`,
		result.BookID).Scan(&contacts); err != nil {
		t.Fatalf("count contacts: %v", err)
	}
	if contacts != 2 {
		t.Errorf("contacts = %d, want 2: a duplicate is reported, never merged", contacts)
	}
}

// A card the schema refuses fails the whole import. The rows written before it sit
// in an aborted transaction, so keeping them is not an option: the pass writes
// nothing.
func TestImportContactsFailsOnACardTheSchemaRefuses(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	userID, _ := fixtureContactOwner(t, s)
	book := ContactBook{Owner: userID, RemoteID: "http://carddav.test/skipped/", Name: "Skipped"}

	// label is varchar(32), so a longer one is the row the database will not take.
	long := strings.Repeat("work", 10)
	_, err := s.ImportContacts(ctx, book, []ContactCard{
		oneCard("ok", "Ada Fine", "http://carddav.test/skipped/ok.vcf", "ok",
			ContactEmail{Address: "ada@analytical.example", Label: "work"}),
		oneCard("bad", "Ada Refused", "http://carddav.test/skipped/bad.vcf", "bad",
			ContactEmail{Address: "refused@example.test", Label: long}),
	})
	if err == nil {
		t.Fatal("the import took a card the schema refuses")
	}
	if !strings.Contains(err.Error(), "value too long") {
		t.Errorf("the refusal does not name what the schema refused: %v", err)
	}

	// Nothing survives the rollback, the book row included.
	for _, query := range []string{
		`SELECT count(*) FROM address_book WHERE usr_id = $1`,
		`SELECT count(*) FROM contacts_contact WHERE usr_id = $1`,
	} {
		var rows int
		if err := s.pool.QueryRow(ctx, query, userID).Scan(&rows); err != nil {
			t.Fatalf("count after the failed import: %v", err)
		}
		if rows != 0 {
			t.Errorf("%q answered %d rows, want 0: the transaction left nothing behind", query, rows)
		}
	}
}

func TestContactSuggestionsAnswerTheOwnersLiveContacts(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	userID, _ := fixtureContactOwner(t, s)
	book := ContactBook{Owner: userID, RemoteID: "http://carddav.test/suggest/", Name: "Suggest"}

	_, err := s.ImportContacts(ctx, book, []ContactCard{
		oneCard("ada", "Ada Lovelace", "http://carddav.test/suggest/ada.vcf", "ada",
			ContactEmail{Address: "ada@analytical.example", Label: "work", Primary: true},
			ContactEmail{Address: "100%off@example.test", Label: "other"}),
		oneCard("grace", "Grace Hopper", "http://carddav.test/suggest/grace.vcf", "grace",
			ContactEmail{Address: "grace@navy.example", Label: "work"}),
	})
	if err != nil {
		t.Fatalf("import: %v", err)
	}

	// Ordered by name then address, which is the order the ranking keeps on a tie.
	found, err := s.ContactSuggestions(ctx, userID, "ada", 64)
	if err != nil {
		t.Fatalf("ContactSuggestions: %v", err)
	}
	if len(found) != 2 || found[0].Email != "100%off@example.test" || found[1].Email != "ada@analytical.example" {
		t.Fatalf("suggest = %+v, want both of Ada's addresses in name-then-address order", found)
	}

	// The limit is the cap the caller sets, not a page.
	if found, err := s.ContactSuggestions(ctx, userID, "a", 1); err != nil || len(found) != 1 {
		t.Fatalf("suggest with limit 1 = %+v, %v; want one row", found, err)
	}

	// A typed % is a percent sign, not a wildcard: without the escape every row
	// would answer.
	if found, err := s.ContactSuggestions(ctx, userID, "%", 64); err != nil || len(found) != 1 ||
		found[0].Email != "100%off@example.test" {
		t.Fatalf("suggest for a literal %% = %+v, %v; want the one address that holds it", found, err)
	}

	// Another user sees nothing: the query is scoped to the owner.
	otherUser, _ := fixtureContactOwner(t, s)
	if found, err := s.ContactSuggestions(ctx, otherUser, "ada", 64); err != nil || len(found) != 0 {
		t.Fatalf("another owner read %+v, %v; want none", found, err)
	}

	// A trashed contact is gone from the answer, the same rule the import's
	// duplicate report applies.
	if _, err := s.pool.Exec(ctx, `UPDATE contacts_contact SET trashed_at = now() WHERE uid = 'grace'`); err != nil {
		t.Fatalf("trash a contact: %v", err)
	}
	if found, err := s.ContactSuggestions(ctx, userID, "grace", 64); err != nil || len(found) != 0 {
		t.Fatalf("suggest for a trashed contact = %+v, %v; want none", found, err)
	}
}

// TestImportContactsStoresBytesPostgresRefuses is #191: a card or a book arrives
// with a NUL byte in its text, Postgres refuses 0x00 in a text column, and the
// whole import stopped at that row. The byte becomes U+FFFD, the character the
// message path has used since #45, and the card is stored.
func TestImportContactsStoresBytesPostgresRefuses(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	userID, accountID := fixtureContactOwner(t, s)

	book := ContactBook{
		Owner: userID, RemoteID: "http://carddav.test/nul/", Name: "Book\x00 One", AccountID: &accountID,
	}
	card := oneCard("nul", "Ada\x00 Lovelace", "http://carddav.test/nul/ada.vcf",
		"BEGIN:VCARD\nVERSION:4.0\nUID:nul\nFN:Ada\x00 Lovelace\nEND:VCARD\n",
		ContactEmail{Address: "ada\x00@analytical.example", Label: "work", Primary: true})
	card.Company = "Analytical\x00 Engines"

	if _, err := s.ImportContacts(ctx, book, []ContactCard{card}); err != nil {
		t.Fatalf("import a card holding a NUL byte: %v", err)
	}

	var name, company, address, bookName string
	if err := s.pool.QueryRow(ctx, `
		SELECT c.display_name, coalesce(c.company, ''), e.email, b.name
		FROM contacts_contact c
		JOIN address_book b ON b.id = c.address_book_id
		JOIN contacts_contact_email e ON e.contact_id = c.id
		WHERE c.usr_id = $1 AND c.uid = 'nul'`, userID).Scan(&name, &company, &address, &bookName); err != nil {
		t.Fatalf("read the card back: %v", err)
	}

	for _, got := range []struct{ column, value, want string }{
		{"display_name", name, "Ada\uFFFD Lovelace"},
		{"company", company, "Analytical\uFFFD Engines"},
		{"contacts_contact_email.email", address, "ada\uFFFD@analytical.example"},
		{"address_book.name", bookName, "Book\uFFFD One"},
	} {
		if got.value != got.want {
			t.Errorf("%s = %q, want %q", got.column, got.value, got.want)
		}
	}

	// The bytes are the card's own, so a second import still writes nothing: the
	// guard changes what is stored, not what makes two imports the same.
	again, err := s.ImportContacts(ctx, book, []ContactCard{card})
	if err != nil {
		t.Fatalf("second import of the same card: %v", err)
	}
	if again.Unchanged != 1 {
		t.Fatalf("second import = %+v, want the one card unchanged", again)
	}
}
